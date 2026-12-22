/* BetterDesk Go console — fleet page (mesh devices, groups, recordings). */
(function () {
    'use strict';

    var page = document.getElementById('fleet-page');
    if (!page) return;

    var tab = page.getAttribute('data-tab') || 'nodes';
    var canManage = page.getAttribute('data-can-manage') === 'true';
    var canConnect = page.getAttribute('data-can-connect') === 'true';

    var msgs = {};
    try {
        msgs = JSON.parse((document.getElementById('fleet-i18n') || { textContent: '{}' }).textContent || '{}') || {};
    } catch (e) { msgs = {}; }

    function msg (key, fallback) {
        return msgs[key] || fallback;
    }

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (path, options) {
        options = options || {};
        var headers = { 'Accept': 'application/json' };
        if (options.body) headers['Content-Type'] = 'application/json';
        if (options.method && options.method !== 'GET') headers['X-CSRF-Token'] = csrf();
        return fetch(path, {
            method: options.method || 'GET',
            credentials: 'same-origin',
            headers: headers,
            body: options.body ? JSON.stringify(options.body) : undefined
        }).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return data;
            });
        });
    }

    function toast (message, kind) {
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');
        item.setAttribute('role', 'status');
        item.textContent = message;
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function showError (message) {
        var node = document.getElementById('fleet-error');
        if (!node) return;
        node.textContent = message || '';
        node.hidden = !message;
    }

    function formatSize (bytes) {
        if (!bytes) return '0 B';
        var units = ['B', 'KB', 'MB', 'GB'];
        var value = bytes;
        var index = 0;
        while (value >= 1024 && index < units.length - 1) { value /= 1024; index++; }
        return (index === 0 ? value : value.toFixed(1)) + ' ' + units[index];
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    /* ── Nodes tab ──────────────────────────────────────── */

    var fleetGroups = [];
    var fleetDeviceGroups = {};

    function loadGroups () {
        if (!canManage) return Promise.resolve([]);
        return api('/api/mesh/groups').then(function (payload) {
            fleetGroups = (payload && payload.groups) || [];
            fleetDeviceGroups = (payload && payload.device_groups) || {};
            return fleetGroups;
        }).catch(function () {
            fleetGroups = [];
            fleetDeviceGroups = {};
            return fleetGroups;
        });
    }

    function transportBadges (tr, device) {
        if (device.mesh_connected) {
            tr.appendChild(badge(msg('transport_mesh', 'mesh'), 'ok'));
        }
        if (device.signal_ready || device.live_online) {
            tr.appendChild(badge(msg('transport_signal', 'signal'), 'muted'));
        }
        if (device.cdap_connected) {
            tr.appendChild(badge(msg('transport_cdap', 'cdap'), 'muted'));
        }
    }

    function badge (label, kind) {
        var span = document.createElement('span');
        span.className = 'settings-adv-badge settings-adv-badge-' + (kind || 'muted');
        span.textContent = label;
        return span;
    }

    function openDesktop (device) {
        var button = document.createElement('button');
        button.type = 'button';
        button.className = 'btn btn-secondary btn-sm';
        button.textContent = msg('desktop', 'Open desktop');
        button.disabled = !device.mesh_connected;
        button.addEventListener('click', function () {
            button.disabled = true;
            api('/api/mesh/devices/' + encodeURIComponent(device.id) + '/desktop', { method: 'POST', body: {} })
                .then(function (result) {
                    if (result && result.browser_url) {
                        window.open(result.browser_url, '_blank', 'noopener');
                    }
                    toast(msg('desktopSent', 'Desktop session opened in a new tab'), 'success');
                })
                .catch(function (error) {
                    toast(error.message || String(error), 'error');
                })
                .finally(function () {
                    button.disabled = false;
                });
        });
        return button;
    }

    function groupAssign (device) {
        var wrap = document.createElement('span');
        wrap.className = 'fleet-group-assign';
        var select = document.createElement('select');
        select.className = 'form-input fleet-group-select';
        var current = fleetDeviceGroups[device.id] || '';
        var blank = document.createElement('option');
        blank.value = '';
        blank.textContent = msg('groupDefault', 'Default group');
        select.appendChild(blank);
        fleetGroups.forEach(function (group) {
            var opt = document.createElement('option');
            opt.value = group.id;
            opt.textContent = group.name || group.id;
            if (current && group.id === current) opt.selected = true;
            select.appendChild(opt);
        });
        var assign = document.createElement('button');
        assign.type = 'button';
        assign.className = 'btn btn-secondary btn-sm';
        assign.textContent = msg('groupAssign', 'Assign');
        assign.addEventListener('click', function () {
            assign.disabled = true;
            api('/api/mesh/devices/' + encodeURIComponent(device.id) + '/group', {
                method: 'POST',
                body: { group_id: select.value }
            }).then(function () {
                if (select.value) fleetDeviceGroups[device.id] = select.value;
                else delete fleetDeviceGroups[device.id];
                toast(msg('groupSaved', 'Device group updated'), 'success');
            }).catch(function (error) {
                toast(error.message || String(error), 'error');
            }).finally(function () {
                assign.disabled = false;
            });
        });
        wrap.appendChild(select);
        wrap.appendChild(assign);
        return wrap;
    }

    function renderNodes (devices) {
        var body = document.getElementById('fleet-nodes-body');
        if (!body) return;
        body.innerHTML = '';
        if (!devices.length) {
            appendMessageRow(body, 6, msg('noDevices', 'No devices registered yet.'));
            return;
        }
        devices.forEach(function (device) {
            var tr = document.createElement('tr');

            var name = document.createElement('td');
            var strong = document.createElement('strong');
            strong.textContent = device.display_name || device.hostname || device.id;
            name.appendChild(strong);
            var sub = document.createElement('div');
            sub.className = 'fleet-device-sub';
            sub.textContent = device.id + (device.os ? ' · ' + device.os : '');
            name.appendChild(sub);
            tr.appendChild(name);

            var status = document.createElement('td');
            status.appendChild(badge(
                device.live_online ? msg('online', 'online') : msg('offline', 'offline'),
                device.live_online ? 'ok' : 'muted'
            ));
            tr.appendChild(status);

            var transport = document.createElement('td');
            transportBadges(transport, device);
            tr.appendChild(transport);

            var last = document.createElement('td');
            last.textContent = formatDate(device.last_online);
            tr.appendChild(last);

            if (canManage) {
                var group = document.createElement('td');
                group.appendChild(groupAssign(device));
                tr.appendChild(group);
            }

            var actions = document.createElement('td');
            if (canConnect) actions.appendChild(openDesktop(device));
            tr.appendChild(actions);

            body.appendChild(tr);
        });
    }

    function appendMessageRow (body, columns, text) {
        var row = document.createElement('tr');
        var cell = document.createElement('td');
        cell.colSpan = columns;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        cell.className = 'settings-muted';
        cell.textContent = text;
        row.appendChild(cell);
        body.appendChild(row);
    }

    function loadNodes () {
        return loadGroups().then(function () {
            return api('/api/peers?limit=500&page=1');
        }).then(function (payload) {
            var devices = Array.isArray(payload) ? payload : ((payload && (payload.data || payload.peers)) || []);
            renderNodes(devices);
        }).catch(function (error) {
            renderNodes([]);
            showError(error.message || msg('loadFailed', 'Could not load the fleet data.'));
        });
    }

    /* ── Groups tab ─────────────────────────────────────── */

    var groupsDraft = null;

    function renderGroups () {
        var host = document.getElementById('fleet-groups');
        if (!host) return;
        host.innerHTML = '';
        var groups = groupsDraft || [];
        if (!groups.length) {
            var empty = document.createElement('p');
            empty.className = 'settings-muted';
            empty.textContent = msg('noGroups', 'No groups defined yet.');
            host.appendChild(empty);
            return;
        }
        groups.forEach(function (group, index) {
            var row = document.createElement('div');
            row.className = 'fleet-group-row';
            var input = document.createElement('input');
            input.className = 'form-input';
            input.type = 'text';
            input.maxLength = 64;
            input.value = group.name || '';
            input.setAttribute('aria-label', msg('groupColName', 'Group name'));
            input.addEventListener('input', function () {
                groupsDraft[index].name = input.value;
            });
            var meshId = document.createElement('code');
            meshId.className = 'fleet-group-meshid';
            meshId.textContent = group.mesh_id ? group.mesh_id.slice(0, 16) + '…' : '—';
            var remove = document.createElement('button');
            remove.type = 'button';
            remove.className = 'btn btn-secondary btn-sm';
            remove.textContent = msg('groupRemove', 'Remove');
            remove.addEventListener('click', function () {
                groupsDraft.splice(index, 1);
                renderGroups();
            });
            row.appendChild(input);
            row.appendChild(meshId);
            row.appendChild(remove);
            host.appendChild(row);
        });
    }

    function loadGroupsTab () {
        return api('/api/mesh/groups').then(function (payload) {
            groupsDraft = ((payload && payload.groups) || []).map(function (group) {
                return { id: group.id, name: group.name, mesh_id: group.mesh_id };
            });
            renderGroups();
        }).catch(function (error) {
            if (error.status === 404) {
                showError(msg('meshDisabled', 'The mesh compatibility layer is disabled on this server.'));
                return;
            }
            showError(error.message || msg('loadFailed', 'Could not load the fleet data.'));
        });
    }

    function bindGroupsTab () {
        var add = document.getElementById('fleet-group-add');
        var nameInput = document.getElementById('fleet-group-name');
        if (add && nameInput) {
            add.addEventListener('click', function () {
                var name = (nameInput.value || '').trim();
                if (!name) {
                    showError(msg('nameRequired', 'Enter a group name.'));
                    return;
                }
                groupsDraft = groupsDraft || [];
                var exists = groupsDraft.some(function (group) {
                    return (group.name || '').toLowerCase() === name.toLowerCase();
                });
                if (exists) {
                    showError(msg('nameDuplicate', 'A group with this name already exists.'));
                    return;
                }
                showError('');
                groupsDraft.push({ id: '', name: name, mesh_id: '' });
                nameInput.value = '';
                renderGroups();
            });
        }
        var save = document.getElementById('fleet-groups-save');
        if (save) {
            save.addEventListener('click', function () {
                showError('');
                save.disabled = true;
                api('/api/mesh/groups', { method: 'POST', body: { groups: groupsDraft || [] } })
                    .then(function () {
                        toast(msg('groupsSaved', 'Mesh groups saved'), 'success');
                        return loadGroupsTab();
                    })
                    .catch(function (error) {
                        showError(error.message || String(error));
                    })
                    .finally(function () {
                        save.disabled = false;
                    });
            });
        }
        loadGroupsTab();
    }

    /* ── Recordings tab ─────────────────────────────────── */

    function loadRecordings () {
        var body = document.getElementById('fleet-recordings-body');
        if (!body) return Promise.resolve();
        return api('/api/mesh/recordings').then(function (payload) {
            var items = (payload && payload.recordings) || [];
            body.innerHTML = '';
            if (!items.length) {
                appendMessageRow(body, 5, msg('noRecordings', 'No recordings on this server.'));
                return;
            }
            items.forEach(function (item) {
                var tr = document.createElement('tr');
                var file = document.createElement('td');
                file.textContent = item.filename || item.id;
                tr.appendChild(file);
                var peer = document.createElement('td');
                peer.textContent = item.peer_id || '-';
                tr.appendChild(peer);
                var size = document.createElement('td');
                size.textContent = formatSize(item.size);
                tr.appendChild(size);
                var modified = document.createElement('td');
                modified.textContent = formatDate(item.modified);
                tr.appendChild(modified);
                var actions = document.createElement('td');
                if (canConnect) {
                    var link = document.createElement('a');
                    link.className = 'btn btn-secondary btn-sm';
                    link.href = '/api/mesh/recordings/' + encodeURIComponent(item.id);
                    link.textContent = msg('download', 'Download');
                    actions.appendChild(link);
                }
                tr.appendChild(actions);
                body.appendChild(tr);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            if (error.status === 404) {
                appendMessageRow(body, 5, msg('meshDisabled', 'The mesh compatibility layer is disabled on this server.'));
                return;
            }
            showError(error.message || msg('loadFailed', 'Could not load the fleet data.'));
        });
    }

    /* ── Init ───────────────────────────────────────────── */

    var refresh = document.getElementById('fleet-refresh');
    if (refresh) refresh.addEventListener('click', function () { loadNodes(); });
    var recRefresh = document.getElementById('fleet-rec-refresh');
    if (recRefresh) recRefresh.addEventListener('click', function () { loadRecordings(); });

    if (tab === 'nodes') {
        loadNodes();
    } else if (tab === 'groups' && canManage) {
        bindGroupsTab();
    } else if (tab === 'recordings') {
        loadRecordings();
    }
})();
