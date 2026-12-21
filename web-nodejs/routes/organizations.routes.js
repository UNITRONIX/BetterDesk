/**
 * BetterDesk Console — Organization Management Routes (v3.0.0)
 *
 * Proxies organization CRUD operations to the Go server REST API.
 * Provides page routes for the web panel and API routes for AJAX calls.
 *
 * Page routes:
 *   GET /organizations          — Organizations management page
 *   GET /organizations/:id      — Organization detail page
 *
 * API routes (proxy to Go server /api/org/*):
 *   GET    /api/panel/org              — List organizations
 *   POST   /api/panel/org              — Create organization
 *   GET    /api/panel/org/:id          — Get organization
 *   PUT    /api/panel/org/:id          — Update organization
 *   DELETE /api/panel/org/:id          — Delete organization
 *   GET    /api/panel/org/:id/users    — List org users
 *   POST   /api/panel/org/:id/users    — Create org user
 *   PUT    /api/panel/org/:id/users/:uid — Update org user
 *   DELETE /api/panel/org/:id/users/:uid — Delete org user
 *   POST   /api/panel/org/:id/invite   — Create invitation
 *   GET    /api/panel/org/:id/invitations — List invitations
 *   POST   /api/panel/org/:id/devices  — Assign device to org
 *   GET    /api/panel/org/:id/devices  — List org devices
 *   DELETE /api/panel/org/:id/devices/:did — Unassign device
 *   GET    /api/panel/org/:id/settings — List org settings
 *   PUT    /api/panel/org/:id/settings — Set org setting
 *   GET    /api/panel/org/:id/address-book — Get shared org address book
 *   PUT    /api/panel/org/:id/address-book — Update shared org address book
 */

'use strict';

const express = require('express');
const router = express.Router();
const { apiClient } = require('../services/betterdeskApi');
const { assertSafeApiId } = require('../lib/goApiPath');
const { requireAuth, requirePermission, isSuperAdminRole } = require('../middleware/auth');
const panelTrust = require('../services/panelTrust');
const userSync = require('../services/userSync');
const db = require('../services/database');
const serverBackend = require('../services/serverBackend');
const deviceGroupService = require('../services/deviceGroupService');

// ---------------------------------------------------------------------------
//  Helper: proxy to Go server
// ---------------------------------------------------------------------------

function isGlobalOrgAdmin(req) {
    const role = req.session?.user?.role;
    return isSuperAdminRole(role) || role === 'global_admin';
}

/**
 * Options for a panel-originated Go call.
 *
 * The shared console API key authenticates as an administrator, so Go would
 * skip per-org membership and permission checks. Every signed-in operator is
 * therefore identified with the panel trust statement; Go then authorizes the
 * request as that operator. Only global org admins may fall back to the shared
 * key when the bridge is not configured.
 */
function panelTrustOptions(req, method, url) {
    const identity = panelTrust.identityFromRequest(req);
    if (panelTrust.panelTrustEnabled() && identity) {
        const headers = panelTrust.panelTrustHeaders(identity, String(method).toUpperCase(), `/api${url}`);
        if (Object.keys(headers).length) return { headers };
    }
    return isGlobalOrgAdmin(req) ? {} : null;
}

function trustNotConfigured(res) {
    return res.status(503).json({ success: false, error: 'Panel trust bridge is not configured' });
}

async function goApiProxy(req, res, method, pathBuilder, body) {
    let path;
    try {
        path = typeof pathBuilder === 'function' ? pathBuilder() : pathBuilder;
    } catch (err) {
        if (err.message && /^Invalid /.test(err.message)) {
            return res.status(400).json({ error: err.message });
        }
        throw err;
    }
    const trust = panelTrustOptions(req, method, path);
    if (!trust) return trustNotConfigured(res);
    try {
        const opts = { method, url: path, ...trust };
        if (body) opts.data = body;
        const resp = await apiClient(opts);
        res.status(resp.status).json(resp.data);
    } catch (err) {
        const status = err.response?.status || 500;
        const data = err.response?.data || { error: 'Go server unreachable' };
        res.status(status).json(data);
    }
}

/**
 * Verify the caller belongs to the organization for routes served locally by
 * Node (those cannot rely on the Go route's requireOrgMembership). The check
 * is a signed GET /api/org/{id}: Go answers 2xx for members and 403 otherwise.
 */
async function requireOrgMembership(req, res, next) {
    if (isGlobalOrgAdmin(req)) return next();
    let path;
    try {
        path = orgApiPath(req.params.id);
    } catch (err) {
        if (err.message && /^Invalid /.test(err.message)) {
            return res.status(400).json({ error: err.message });
        }
        return next(err);
    }
    const trust = panelTrustOptions(req, 'get', path);
    if (!trust) return trustNotConfigured(res);
    try {
        await apiClient({ method: 'get', url: path, ...trust });
        return next();
    } catch (err) {
        const status = err.response?.status;
        if (status === 403 || status === 404) {
            return res.status(status).json(err.response?.data || { error: 'Not a member of this organization' });
        }
        return res.status(status || 502).json(err.response?.data || { success: false, error: 'Organization membership check unavailable' });
    }
}

function orgApiPath(orgId, suffix = '') {
    const id = assertSafeApiId(orgId, 'orgId');
    return `/org/${encodeURIComponent(id)}${suffix}`;
}

function orgUserApiPath(orgId, userId) {
    return `${orgApiPath(orgId)}/users/${encodeURIComponent(assertSafeApiId(userId, 'userId'))}`;
}

function orgDeviceApiPath(orgId, deviceId) {
    return `${orgApiPath(orgId)}/devices/${encodeURIComponent(assertSafeApiId(deviceId, 'deviceId'))}`;
}

function orgMemberApiPath(orgId, userId) {
    return `${orgApiPath(orgId)}/members/${encodeURIComponent(assertSafeApiId(userId, 'userId'))}`;
}

async function resolveGoMemberId(userId) {
    const resolved = await userSync.resolveGoUserId(userId);
    return resolved || userId;
}

// ---------------------------------------------------------------------------
//  Page routes
// ---------------------------------------------------------------------------

router.get('/organizations', requireAuth, requirePermission('user.view'), (req, res) => {
    res.render('organizations', {
        title: 'Organizations',
        user: req.session.user,
        currentPage: 'organizations',
    });
});

router.get('/organizations/:id', requireAuth, requirePermission('user.view'), (req, res) => {
    try {
        const orgId = assertSafeApiId(req.params.id, 'orgId');
        res.render('organization-detail', {
            title: 'Organization Details',
            user: req.session.user,
            currentPage: 'organizations',
            orgId,
        });
    } catch (err) {
        if (err.message && /^Invalid /.test(err.message)) {
            return res.status(400).render('errors/404', {
                title: 'Bad Request',
                activePage: 'error',
            });
        }
        throw err;
    }
});

// ---------------------------------------------------------------------------
//  API routes (proxy to Go server)
// ---------------------------------------------------------------------------

// Organizations CRUD
router.get('/api/panel/org', requireAuth, requirePermission('user.view'), (req, res) =>
    goApiProxy(req, res, 'get', '/org'));
// Commercialization depends on org→default device group; packages attach to groups, not orgs/folders.
router.post('/api/panel/org', requireAuth, requirePermission('org.create'), async (req, res) => {
    const trust = panelTrustOptions(req, 'post', '/org');
    if (!trust) return trustNotConfigured(res);
    try {
        const resp = await apiClient({ method: 'post', url: '/org', data: req.body, ...trust });
        const org = resp.data;
        if (org && org.id && !org.company_group_guid) {
            try {
                const groupName = String(org.name || 'Organization').trim() || 'Organization';
                await db.createDeviceGroup(deviceGroupService.buildDeviceGroupCreateFields({
                    name: groupName,
                    team_id: org.id,
                    source_type: 'manual',
                    note: 'Default group created with organization (commercialization)',
                }));
            } catch (groupErr) {
                console.warn('[org] default device group create failed:', groupErr.message);
            }
        }
        res.status(resp.status).json(org);
    } catch (err) {
        const status = err.response?.status || 500;
        const data = err.response?.data || { error: 'Go server unreachable' };
        res.status(status).json(data);
    }
});
router.get('/api/panel/org/:id', requireAuth, requirePermission('user.view'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id)));
router.put('/api/panel/org/:id', requireAuth, requirePermission('org.edit'), (req, res) =>
    goApiProxy(req, res, 'put', () => orgApiPath(req.params.id), req.body));
router.delete('/api/panel/org/:id', requireAuth, requirePermission('org.delete'), (req, res) =>
    goApiProxy(req, res, 'delete', () => orgApiPath(req.params.id)));

// Org Users
router.get(
    '/api/panel/org/:id/users',
    requireAuth,
    requirePermission('user.view'),
    requirePermission('org.manage_users'),
    (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/users')));
router.post('/api/panel/org/:id/users', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'post', () => orgApiPath(req.params.id, '/users'), req.body));
router.put('/api/panel/org/:id/users/:uid', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'put', () => orgUserApiPath(req.params.id, req.params.uid), req.body));
router.delete('/api/panel/org/:id/users/:uid', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'delete', () => orgUserApiPath(req.params.id, req.params.uid)));

// User-Org Linking (Issue #106)
router.get('/api/panel/org/:id/available-users', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/available-users')));
router.post('/api/panel/org/:id/members', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'post', () => orgApiPath(req.params.id, '/members'), req.body));
router.delete('/api/panel/org/:id/members/:userId', requireAuth, requirePermission('org.manage_users'), async (req, res) => {
    try {
        const goUserId = await resolveGoMemberId(req.params.userId);
        return goApiProxy(req, res, 'delete', () => orgMemberApiPath(req.params.id, goUserId));
    } catch (err) {
        if (err.message && /^Invalid /.test(err.message)) {
            return res.status(400).json({ error: err.message });
        }
        res.status(500).json({ error: 'Failed to resolve user' });
    }
});

// Invitations
router.post('/api/panel/org/:id/invite', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'post', () => orgApiPath(req.params.id, '/invite'), req.body));
router.get('/api/panel/org/:id/invitations', requireAuth, requirePermission('org.manage_users'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/invitations')));

// Devices
router.post('/api/panel/org/:id/devices', requireAuth, requirePermission('org.manage_devices'), (req, res) =>
    goApiProxy(req, res, 'post', () => orgApiPath(req.params.id, '/devices'), req.body));
router.get('/api/panel/org/:id/devices', requireAuth, requirePermission('user.view'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/devices')));
router.delete('/api/panel/org/:id/devices/:did', requireAuth, requirePermission('org.manage_devices'), (req, res) =>
    goApiProxy(req, res, 'delete', () => orgDeviceApiPath(req.params.id, req.params.did)));

// Settings
router.get('/api/panel/org/:id/settings', requireAuth, requirePermission('user.view'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/settings')));
router.put('/api/panel/org/:id/settings', requireAuth, requirePermission('org.edit'), (req, res) =>
    goApiProxy(req, res, 'put', () => orgApiPath(req.params.id, '/settings'), req.body));

// Shared organization address book (Issue #190)
router.get('/api/panel/org/:id/address-book', requireAuth, requirePermission('user.view'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/address-book')));
router.put('/api/panel/org/:id/address-book', requireAuth, requirePermission('org.edit'), (req, res) =>
    goApiProxy(req, res, 'put', () => orgApiPath(req.params.id, '/address-book'), req.body));

// Encrypted org peer credential vault (#367)
router.get('/api/panel/org/:id/peer-credentials', requireAuth, requirePermission('user.view'), (req, res) =>
    goApiProxy(req, res, 'get', () => orgApiPath(req.params.id, '/peer-credentials')));
router.put('/api/panel/org/:id/peer-credentials/:peerId', requireAuth, requirePermission('org.edit'), (req, res) =>
    goApiProxy(req, res, 'put', () => orgApiPath(req.params.id, `/peer-credentials/${encodeURIComponent(req.params.peerId)}`), req.body));
router.delete('/api/panel/org/:id/peer-credentials/:peerId', requireAuth, requirePermission('org.edit'), (req, res) =>
    goApiProxy(req, res, 'delete', () => orgApiPath(req.params.id, `/peer-credentials/${encodeURIComponent(req.params.peerId)}`)));

/**
 * GET /api/panel/org/:id/device-groups
 * Device and user groups linked to this organization (team_id = org id).
 */
router.get('/api/panel/org/:id/device-groups', requireAuth, requirePermission('user.view'), requireOrgMembership, async (req, res) => {
    try {
        const orgId = assertSafeApiId(req.params.id, 'orgId');
        const devices = await serverBackend.getAllDevices({});
        const allGroups = (await db.getAllDeviceGroups())
            .filter(group => deviceGroupService.folderIdFromGroupGuid(group.guid) === null)
            .filter(group => String(group.team_id || '').trim() === orgId);

        const enriched = await deviceGroupService.enrichGroups(db, allGroups, devices);
        const deviceById = new Map();
        for (const device of devices || []) {
            const id = String(device && device.id || '').trim();
            if (id && id.length <= 128) deviceById.set(id, device);
        }
        const deviceGroups = [];
        const peerAliases = {};
        for (const group of enriched) {
            const peerIds = [];
            const seen = new Set();
            const ids = await deviceGroupService.getGroupPeerIds(db, group, devices);
            for (const raw of ids) {
                const id = String(raw || '').trim();
                if (!id || id.length > 128 || seen.has(id)) continue;
                seen.add(id);
                peerIds.push(id);
                if (!Object.prototype.hasOwnProperty.call(peerAliases, id)) {
                    const alias = deviceGroupService.addressBookAliasForDevice(deviceById.get(id));
                    if (alias) peerAliases[id] = alias;
                }
            }
            deviceGroups.push({ ...group, peer_ids: peerIds });
        }
        const userGroups = (await db.getAllUserGroups())
            .filter(group => String(group.team_id || '').trim() === orgId)
            .map(group => ({
                guid: group.guid,
                name: group.name,
                note: group.note || '',
                member_count: group.member_count || 0
            }));

        res.json({
            org_id: orgId,
            device_groups: deviceGroups,
            user_groups: userGroups,
            peer_aliases: peerAliases
        });
    } catch (err) {
        if (err.message && /^Invalid /.test(err.message)) {
            return res.status(400).json({ error: err.message });
        }
        console.error('[org] List org device groups error:', err);
        res.status(500).json({ error: 'Failed to load organization groups' });
    }
});

module.exports = router;
