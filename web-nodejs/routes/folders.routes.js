/**
 * BetterDesk Console - Folders Routes
 * Device folder organization
 *
 * Stage P2: folder CRUD and device assignments go through Go when
 * BACKEND_PANEL_GROUPING=go (default). Folder ACL still uses the mirrored
 * folder_<id> device group, also written via Go when available.
 */

const express = require('express');
const router = express.Router();
const db = require('../services/database');
const serverBackend = require('../services/serverBackend');
const deviceGroupService = require('../services/deviceGroupService');
const panelGrouping = require('../services/panelGrouping');
const { requireAuth, requirePermission } = require('../middleware/auth');

function folderGroupGuid(folderId) {
    return `folder_${folderId}`;
}

async function getFolderAllowedUsers(folderId) {
    try {
        if (panelGrouping.writesGoToGo()) {
            const acl = await panelGrouping.getGroupAclFromGo(folderGroupGuid(folderId));
            if (acl && Array.isArray(acl.allowed_users)) return acl.allowed_users;
        }
        const group = await db.getDeviceGroupByGuid(folderGroupGuid(folderId));
        return Array.isArray(group && group.allowed_users) ? group.allowed_users : [];
    } catch (_) {
        return [];
    }
}

async function ensureFolderDeviceGroup(folder, req) {
    const guid = folderGroupGuid(folder.id);
    const payload = {
        guid,
        name: folder.name,
        note: 'BetterDesk folder access scope',
        source_type: 'manual',
        tag_filter: '',
        allowed_users: Array.isArray(folder.allowed_users) ? folder.allowed_users : undefined,
        allowed_groups: Array.isArray(folder.allowed_groups) ? folder.allowed_groups : undefined,
    };

    if (panelGrouping.writesGoToGo()) {
        const saved = await panelGrouping.saveGroupToGo(payload, req);
        if (saved) return saved;
    }

    let group = await db.getDeviceGroupByGuid(guid);
    if (group) {
        await db.updateDeviceGroup(guid, {
            guid,
            name: folder.name,
            note: 'BetterDesk folder access scope',
            source_type: 'manual',
            tag_filter: ''
        });
        group = await db.getDeviceGroupByGuid(guid);
    } else {
        group = await db.createDeviceGroup({
            guid,
            name: folder.name,
            note: 'BetterDesk folder access scope',
            source_type: 'manual',
            tag_filter: ''
        });
    }
    return group;
}

async function setFolderAllowedUsers(folder, allowedUsers, req) {
    const usernames = deviceGroupService.normalizeUsernames(allowedUsers);
    if (panelGrouping.writesGoToGo()) {
        await ensureFolderDeviceGroup({ ...folder, allowed_users: usernames }, req);
        const saved = await panelGrouping.setGroupAclInGo(folderGroupGuid(folder.id), {
            allowed_users: usernames,
            allowed_user_groups: deviceGroupService.normalizeGroupGuids(folder.allowed_groups || [])
        }, req);
        if (saved) return saved;
    }
    const group = await ensureFolderDeviceGroup(folder, req);
    return db.setDeviceGroupUserAccess(group.guid, usernames);
}

async function getFolderAllowedGroups(folderId) {
    try {
        if (panelGrouping.writesGoToGo()) {
            const acl = await panelGrouping.getGroupAclFromGo(folderGroupGuid(folderId));
            if (acl && Array.isArray(acl.allowed_user_groups)) return acl.allowed_user_groups;
            if (acl && Array.isArray(acl.allowed_groups)) return acl.allowed_groups;
        }
        const group = await db.getDeviceGroupByGuid(folderGroupGuid(folderId));
        return Array.isArray(group && group.allowed_groups) ? group.allowed_groups : [];
    } catch (_) {
        return [];
    }
}

async function setFolderAllowedUserGroups(folder, allowedGroups, req) {
    const groups = deviceGroupService.normalizeGroupGuids(allowedGroups);
    if (panelGrouping.writesGoToGo()) {
        await ensureFolderDeviceGroup({ ...folder, allowed_groups: groups }, req);
        const saved = await panelGrouping.setGroupAclInGo(folderGroupGuid(folder.id), {
            allowed_users: deviceGroupService.normalizeUsernames(folder.allowed_users || []),
            allowed_user_groups: groups
        }, req);
        if (saved) return saved;
    }
    const group = await ensureFolderDeviceGroup(folder, req);
    return db.setDeviceGroupUserGroupAccess(group.guid, groups);
}

async function enrichFolderAccess(folder) {
    folder.allowed_users = await getFolderAllowedUsers(folder.id);
    folder.allowed_groups = await getFolderAllowedGroups(folder.id);
    return folder;
}

/**
 * GET /api/folders - Get all folders
 */
router.get('/api/folders', requireAuth, requirePermission('device.view'), async (req, res) => {
    try {
        let folders = null;
        let assignments = {};

        if (panelGrouping.writesGoToGo()) {
            const fromGo = await panelGrouping.listFoldersFromGo(req);
            if (fromGo && Array.isArray(fromGo.folders)) {
                folders = fromGo.folders;
                assignments = fromGo.assignments && typeof fromGo.assignments === 'object'
                    ? fromGo.assignments
                    : {};
            }
        }
        if (!Array.isArray(folders)) {
            folders = await db.getAllFolders();
            try {
                assignments = await db.getAllFolderAssignments();
            } catch (_) {
                assignments = {};
            }
        }

        const accessUser = await deviceGroupService.getUserAccessContext(db, req.session.user);

        const countMap = {};
        for (const [, folderIdRaw] of Object.entries(assignments || {})) {
            const folderId = Number(folderIdRaw);
            if (!Number.isFinite(folderId)) continue;
            countMap[folderId] = (countMap[folderId] || 0) + 1;
        }
        for (const f of folders) {
            f.device_count = countMap[Number(f.id)] || 0;
            await enrichFolderAccess(f);
        }

        folders = (folders || []).filter((folder) => deviceGroupService.groupAllowedForUser({
            allowed_users: folder.allowed_users,
            allowed_groups: folder.allowed_groups
        }, accessUser));

        try {
            const devices = await serverBackend.getAllDevices({});
            const scope = await deviceGroupService.getDeviceScopeForUser(db, req.session.user, devices);
            const visibleIds = new Set(
                deviceGroupService.filterDevicesByScope(devices, scope).map((d) => String(d.id))
            );
            const visibleCountByFolder = {};
            for (const [deviceId, folderIdRaw] of Object.entries(assignments || {})) {
                if (!visibleIds.has(String(deviceId))) continue;
                const folderId = Number(folderIdRaw);
                if (!Number.isFinite(folderId)) continue;
                visibleCountByFolder[folderId] = (visibleCountByFolder[folderId] || 0) + 1;
            }
            for (const folder of folders) {
                folder.device_count = visibleCountByFolder[Number(folder.id)] || 0;
            }
        } catch (err) {
            console.error('Failed to scope folder device counts:', err.message);
        }

        res.json({
            success: true,
            data: {
                folders,
                total: folders.length
            }
        });
    } catch (err) {
        console.error('Get folders error:', err);
        res.status(500).json({
            success: false,
            error: req.t('errors.server_error')
        });
    }
});

/**
 * POST /api/folders - Create new folder
 */
router.post('/api/folders', requireAuth, requirePermission('device.edit'), async (req, res) => {
    try {
        const { name, color, icon, allowed_users, allowed_groups } = req.body;

        if (!name || name.trim().length === 0) {
            return res.status(400).json({
                success: false,
                error: req.t('folders.name_required')
            });
        }

        if (name.length > 50) {
            return res.status(400).json({
                success: false,
                error: req.t('folders.name_too_long')
            });
        }

        let folder = null;
        if (panelGrouping.writesGoToGo()) {
            const created = await panelGrouping.createFolderInGo({
                name: name.trim(),
                color: color || '#6366f1',
                icon: icon || 'folder'
            }, req);
            if (created) {
                folder = {
                    id: created.id,
                    name: created.name || name.trim(),
                    color: created.color || color || '#6366f1',
                    icon: created.icon || icon || 'folder'
                };
            }
        }

        if (!folder) {
            const result = await db.createFolder(name.trim(), color || '#6366f1', icon || 'folder');
            folder = {
                id: result.id,
                name: name.trim(),
                color: color || '#6366f1',
                icon: icon || 'folder'
            };
        }

        if (Object.prototype.hasOwnProperty.call(req.body || {}, 'allowed_users')) {
            await setFolderAllowedUsers(folder, allowed_users, req);
        }
        if (Object.prototype.hasOwnProperty.call(req.body || {}, 'allowed_groups')) {
            await setFolderAllowedUserGroups(folder, allowed_groups, req);
        } else {
            await ensureFolderDeviceGroup(folder, req);
        }
        await enrichFolderAccess(folder);

        await db.logAction(req.session.userId, 'folder_created', `Created folder: ${name}`, req.ip);

        res.json({
            success: true,
            data: {
                ...folder
            }
        });
    } catch (err) {
        if (err && err.fromGo) {
            return res.status(err.status || 502).json({ success: false, error: err.message });
        }
        console.error('Create folder error:', err);
        res.status(500).json({
            success: false,
            error: req.t('errors.server_error')
        });
    }
});

/**
 * PATCH /api/folders/:id - Update folder
 */
router.patch('/api/folders/:id', requireAuth, requirePermission('device.edit'), async (req, res) => {
    try {
        const folderId = parseInt(req.params.id, 10);
        const { name, color, icon, allowed_users, allowed_groups } = req.body;

        let folder = null;
        if (panelGrouping.writesGoToGo()) {
            const listed = await panelGrouping.listFoldersFromGo(req);
            if (listed && Array.isArray(listed.folders)) {
                folder = listed.folders.find((f) => Number(f.id) === folderId) || null;
            }
        }
        if (!folder) {
            folder = await db.getFolderById(folderId);
        }
        if (!folder) {
            return res.status(404).json({
                success: false,
                error: req.t('folders.not_found')
            });
        }

        if (name !== undefined) {
            if (name.trim().length === 0) {
                return res.status(400).json({
                    success: false,
                    error: req.t('folders.name_required')
                });
            }
            if (name.length > 50) {
                return res.status(400).json({
                    success: false,
                    error: req.t('folders.name_too_long')
                });
            }
        }

        const next = {
            name: name !== undefined ? name.trim() : folder.name,
            color: color !== undefined ? color : folder.color,
            icon: icon !== undefined ? icon : folder.icon,
            sort_order: folder.sort_order || 0
        };

        let updatedViaGo = false;
        if (panelGrouping.writesGoToGo()) {
            const updated = await panelGrouping.updateFolderInGo(folderId, next, req);
            if (updated) updatedViaGo = true;
        }
        if (!updatedViaGo) {
            await db.updateFolder(folderId, {
                name: name !== undefined ? name.trim() : undefined,
                color,
                icon
            });
        }

        const updatedFolder = {
            ...folder,
            id: folderId,
            name: next.name,
            color: next.color,
            icon: next.icon
        };
        if (Object.prototype.hasOwnProperty.call(req.body || {}, 'allowed_users')) {
            await setFolderAllowedUsers(updatedFolder, allowed_users, req);
        }
        if (Object.prototype.hasOwnProperty.call(req.body || {}, 'allowed_groups')) {
            await setFolderAllowedUserGroups(updatedFolder, allowed_groups, req);
        } else {
            await ensureFolderDeviceGroup(updatedFolder, req);
        }

        await db.logAction(req.session.userId, 'folder_updated', `Updated folder: ${name || folder.name}`, req.ip);

        res.json({ success: true });
    } catch (err) {
        if (err && err.fromGo) {
            return res.status(err.status || 502).json({ success: false, error: err.message });
        }
        console.error('Update folder error:', err);
        res.status(500).json({
            success: false,
            error: req.t('errors.server_error')
        });
    }
});

/**
 * DELETE /api/folders/:id - Delete folder
 */
router.delete('/api/folders/:id', requireAuth, requirePermission('device.edit'), async (req, res) => {
    try {
        const folderId = parseInt(req.params.id, 10);

        let folder = null;
        if (panelGrouping.writesGoToGo()) {
            const listed = await panelGrouping.listFoldersFromGo(req);
            if (listed && Array.isArray(listed.folders)) {
                folder = listed.folders.find((f) => Number(f.id) === folderId) || null;
            }
        }
        if (!folder) {
            folder = await db.getFolderById(folderId);
        }
        if (!folder) {
            return res.status(404).json({
                success: false,
                error: req.t('folders.not_found')
            });
        }

        let deletedViaGo = false;
        if (panelGrouping.writesGoToGo()) {
            const deleted = await panelGrouping.deleteFolderInGo(folderId, req);
            if (deleted) deletedViaGo = true;
        }
        if (!deletedViaGo) {
            await db.unassignDevicesFromFolder(folderId);
            await db.deleteFolder(folderId);
        }

        try {
            if (panelGrouping.writesGoToGo()) {
                await panelGrouping.deleteGroupFromGo(folderGroupGuid(folderId), req);
            } else {
                await db.deleteDeviceGroup(folderGroupGuid(folderId));
            }
        } catch (_) { /* non-critical */ }

        await db.logAction(req.session.userId, 'folder_deleted', `Deleted folder: ${folder.name}`, req.ip);

        res.json({ success: true });
    } catch (err) {
        if (err && err.fromGo) {
            return res.status(err.status || 502).json({ success: false, error: err.message });
        }
        console.error('Delete folder error:', err);
        res.status(500).json({
            success: false,
            error: req.t('errors.server_error')
        });
    }
});

/**
 * POST /api/folders/:id/devices - Assign devices to folder
 */
router.post('/api/folders/:id/devices', requireAuth, requirePermission('device.edit'), async (req, res) => {
    try {
        const folderId = parseInt(req.params.id, 10);
        const { deviceIds } = req.body;

        if (!Array.isArray(deviceIds) || deviceIds.length === 0) {
            return res.status(400).json({
                success: false,
                error: req.t('folders.no_devices_selected')
            });
        }

        if (folderId !== 0) {
            let folder = null;
            if (panelGrouping.writesGoToGo()) {
                const listed = await panelGrouping.listFoldersFromGo(req);
                if (listed && Array.isArray(listed.folders)) {
                    folder = listed.folders.find((f) => Number(f.id) === folderId) || null;
                }
            }
            if (!folder) {
                folder = await db.getFolderById(folderId);
            }
            if (!folder) {
                return res.status(404).json({
                    success: false,
                    error: req.t('folders.not_found')
                });
            }
        }

        const assignFolderId = folderId === 0 ? 0 : folderId;

        if (panelGrouping.writesGoToGo()) {
            let allOk = true;
            for (const deviceId of deviceIds) {
                const saved = await panelGrouping.setDeviceFolderInGo(deviceId, assignFolderId, req);
                if (!saved) {
                    allOk = false;
                    break;
                }
            }
            if (allOk) {
                await db.logAction(req.session.userId, 'devices_moved',
                    `Moved ${deviceIds.length} device(s) to folder ID: ${folderId}`, req.ip);
                return res.json({
                    success: true,
                    data: { count: deviceIds.length }
                });
            }
        }

        await db.assignDevicesToFolder(deviceIds, folderId === 0 ? null : folderId);

        await db.logAction(req.session.userId, 'devices_moved',
            `Moved ${deviceIds.length} device(s) to folder ID: ${folderId}`, req.ip);

        res.json({
            success: true,
            data: { count: deviceIds.length }
        });
    } catch (err) {
        if (err && err.fromGo) {
            return res.status(err.status || 502).json({ success: false, error: err.message });
        }
        console.error('Assign devices error:', err);
        res.status(500).json({
            success: false,
            error: req.t('errors.server_error')
        });
    }
});

/**
 * PATCH /api/devices/:id/folder - Assign single device to folder
 */
router.patch('/api/devices/:id/folder', requireAuth, requirePermission('device.edit'), async (req, res) => {
    try {
        const deviceId = req.params.id;
        const { folderId } = req.body;

        const device = await serverBackend.getDeviceById(deviceId);
        if (!device) {
            return res.status(404).json({
                success: false,
                error: req.t('devices.not_found')
            });
        }

        if (folderId !== null && folderId !== undefined) {
            let folder = null;
            if (panelGrouping.writesGoToGo()) {
                const listed = await panelGrouping.listFoldersFromGo(req);
                if (listed && Array.isArray(listed.folders)) {
                    folder = listed.folders.find((f) => Number(f.id) === Number(folderId)) || null;
                }
            }
            if (!folder) {
                folder = await db.getFolderById(folderId);
            }
            if (!folder) {
                return res.status(404).json({
                    success: false,
                    error: req.t('folders.not_found')
                });
            }
        }

        const goFolderId = (folderId === null || folderId === undefined) ? 0 : Number(folderId);
        if (panelGrouping.writesGoToGo()) {
            const saved = await panelGrouping.setDeviceFolderInGo(deviceId, goFolderId, req);
            if (saved) {
                return res.json({ success: true });
            }
        }

        await db.assignDeviceToFolder(deviceId, folderId);

        res.json({ success: true });
    } catch (err) {
        if (err && err.fromGo) {
            return res.status(err.status || 502).json({ success: false, error: err.message });
        }
        console.error('Assign device folder error:', err);
        res.status(500).json({
            success: false,
            error: req.t('errors.server_error')
        });
    }
});

module.exports = router;
