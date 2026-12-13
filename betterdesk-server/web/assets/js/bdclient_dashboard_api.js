/**
 * BetterDesk Client — dashboard API adapter.
 *
 * Keeps the reused Node console islands byte-identical: this thin layer maps
 * the four endpoints the address book knows (/api/devices, /api/folders,
 * /api/device-groups, /api/tags) onto the Go panel API and normalises the
 * responses to the shapes the Node routes used to produce.
 */

(function (global) {
    'use strict';

    var Utils = global.Utils;
    if (!Utils || typeof Utils.api !== 'function') return;

    var nativeApi = Utils.api.bind(Utils);
    var NO_SIGNAL_MS = 5 * 60 * 1000;
    var CACHE_MS = 1500;
    var bundleCache = null;

    function asArray(value, key) {
        if (Array.isArray(value)) return value;
        if (value && Array.isArray(value[key])) return value[key];
        if (value && Array.isArray(value.data)) return value.data;
        return [];
    }

    function normalizeTags(value) {
        if (!value) return [];
        if (Array.isArray(value)) {
            return value.map(String).map(function (x) { return x.trim(); }).filter(Boolean);
        }
        if (typeof value === 'string') {
            try {
                var parsed = JSON.parse(value);
                if (Array.isArray(parsed)) {
                    return parsed.map(String).map(function (x) { return x.trim(); }).filter(Boolean);
                }
            } catch (_) { /* comma-separated */ }
            return value.split(',').map(function (x) { return x.trim(); }).filter(Boolean);
        }
        return [];
    }

    function recentLastOnline(lastOnline) {
        if (!lastOnline) return false;
        var t = new Date(lastOnline).getTime();
        return isFinite(t) && (Date.now() - t) < NO_SIGNAL_MS;
    }

    function folderFromAssignments(assignments, id) {
        if (assignments[id] === undefined) return null;
        var value = Number(assignments[id]);
        return isFinite(value) ? value : null;
    }

    function normalizePeer(peer, assignments) {
        var lastOnline = peer.last_online || '';
        var liveOnline = !!peer.live_online;
        var banned = !!peer.banned;
        var deviceType = String(peer.device_type || '').trim().toLowerCase() || 'rustdesk';
        return {
            id: peer.id || '',
            hostname: peer.hostname || '',
            display_name: peer.display_name || '',
            username: peer.user || '',
            platform: peer.os || '',
            os: peer.os || '',
            version: peer.version || '',
            ip: peer.ip || '',
            note: peer.note || '',
            online: liveOnline,
            banned: banned,
            no_signal: !liveOnline && !banned && recentLastOnline(lastOnline)
                && !(deviceType === 'os_agent' && peer.cdap_connected)
                && !(deviceType === 'mesh_agent' && peer.mesh_connected),
            last_online: lastOnline,
            folder_id: folderFromAssignments(assignments, peer.id),
            tags: peer.tags || '',
            soft_deleted: !!peer.soft_deleted,
            device_type: deviceType,
            groups: []
        };
    }

    function normalizeRemoteTarget(target, assignments) {
        var protocol = String(target.protocol || '').toLowerCase();
        return {
            id: target.id || '',
            hostname: target.name || target.host || '',
            display_name: target.name || target.host || '',
            platform: target.platform || '',
            os: target.platform || '',
            device_type: protocol,
            remote_target: true,
            remote_protocol: protocol,
            soft_deleted: target.enabled === false,
            online: false,
            banned: false,
            note: target.host ? (target.host + ':' + (target.port || '')) : '',
            last_online: target.last_test_at || '',
            folder_id: folderFromAssignments(assignments, target.id),
            tags: '',
            groups: []
        };
    }

    function visibleMemberCount(group, members, devices) {
        if ((group.source_type || 'manual') === 'tag') {
            var tag = String(group.tag_filter || '').toLowerCase();
            if (!tag) return 0;
            return devices.filter(function (d) {
                return normalizeTags(d.tags).some(function (x) { return x.toLowerCase() === tag; });
            }).length;
        }
        var visible = {};
        devices.forEach(function (d) { visible[d.id] = true; });
        return members.filter(function (id) { return visible[id]; }).length;
    }

    async function loadGroupEntries() {
        var data;
        try {
            data = await nativeApi('/api/panel/device-groups');
        } catch (_) {
            return [];
        }
        var groups = asArray(data, 'groups');
        var memberLists = await Promise.all(groups.map(function (group) {
            if ((group.source_type || 'manual') === 'tag') return Promise.resolve([]);
            return nativeApi('/api/panel/device-groups/' + encodeURIComponent(group.guid) + '/peers')
                .then(function (res) { return asArray(res, 'peers'); })
                .catch(function () { return []; });
        }));
        return groups.map(function (group, index) {
            return { group: group, members: memberLists[index] };
        });
    }

    async function buildBundle() {
        var results = await Promise.all([
            nativeApi('/api/peers'),
            nativeApi('/api/remote-targets').catch(function () { return { targets: [] }; }),
            nativeApi('/api/panel/folders').catch(function () { return { folders: [] }; }),
            loadGroupEntries()
        ]);

        var peers = asArray(results[0], 'data');
        var targets = asArray(results[1], 'targets');
        var foldersData = results[2] || {};
        var folderRows = asArray(foldersData, 'folders');
        var assignments = foldersData.assignments && typeof foldersData.assignments === 'object'
            ? foldersData.assignments
            : {};
        var groupEntries = results[3] || [];

        var devices = [];
        peers.forEach(function (peer) {
            var device = normalizePeer(peer, assignments);
            groupEntries.forEach(function (entry) {
                if (entry.members && entry.members.indexOf(device.id) !== -1) {
                    device.groups.push({ guid: entry.group.guid, name: entry.group.name });
                }
            });
            devices.push(device);
        });
        targets.forEach(function (target) {
            devices.push(normalizeRemoteTarget(target, assignments));
        });

        var folders = folderRows.map(function (folder) {
            var count = devices.filter(function (d) {
                return d.folder_id !== null && Number(d.folder_id) === Number(folder.id);
            }).length;
            return {
                id: folder.id,
                name: folder.name,
                color: folder.color,
                icon: folder.icon,
                sort_order: folder.sort_order,
                device_count: count
            };
        });

        var groups = groupEntries.map(function (entry) {
            var group = entry.group;
            return {
                guid: group.guid,
                name: group.name,
                note: group.note || '',
                source_type: group.source_type || 'manual',
                tag_filter: group.tag_filter || '',
                member_count: visibleMemberCount(group, entry.members || [], devices)
            };
        });

        var seen = {};
        var tags = [];
        devices.forEach(function (device) {
            normalizeTags(device.tags).forEach(function (tag) {
                var key = tag.toLowerCase();
                if (seen[key]) return;
                seen[key] = true;
                tags.push(tag);
            });
        });
        tags.sort(function (a, b) { return a.localeCompare(b); });

        return { devices: devices, folders: folders, groups: groups, tags: tags };
    }

    function currentBundle() {
        if (bundleCache && Date.now() - bundleCache.at < CACHE_MS) {
            return bundleCache.promise;
        }
        var promise = buildBundle();
        bundleCache = { at: Date.now(), promise: promise };
        promise.catch(function () { bundleCache = null; });
        return promise;
    }

    Utils.api = async function (endpoint, options) {
        var path = typeof endpoint === 'string' ? endpoint.split('?')[0] : '';
        if (path === '/api/devices') {
            var bundle = await currentBundle();
            return { devices: bundle.devices };
        }
        if (path === '/api/folders') {
            var folderBundle = await currentBundle();
            return { folders: folderBundle.folders };
        }
        if (path === '/api/device-groups') {
            var groupBundle = await currentBundle();
            return { groups: groupBundle.groups };
        }
        if (path === '/api/tags') {
            var tagBundle = await currentBundle();
            return { tags: tagBundle.tags };
        }
        return nativeApi(endpoint, options);
    };
})(window);
