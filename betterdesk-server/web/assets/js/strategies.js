/* BetterDesk Go console — access control strategies page. */
(function () {
    'use strict';

    var page = document.getElementById('strategies-page');
    if (!page) return;

    var canEdit = page.dataset.canEdit === 'true';

    var messages = {};
    try {
        var raw = document.getElementById('strategies-i18n');
        if (raw) messages = JSON.parse(raw.textContent || '{}');
    } catch (e) { messages = {}; }
    function msg (key, fallback, params) {
        var text = messages[key] || fallback || '';
        if (params) {
            Object.keys(params).forEach(function (name) {
                text = text.split('{' + name + '}').join(String(params[name]));
            });
        }
        return text;
    }

    var PERMISSION_KEYS = [
        { key: 'enable-file-transfer', label: 'permFileTransfer' },
        { key: 'disable-clipboard', label: 'permDisableClipboard' },
        { key: 'enable-clipboard', label: 'permEnableClipboard' },
        { key: 'enable-audio', label: 'permAudio' },
        { key: 'enable-tunnel', label: 'permTunnel' },
        { key: 'enable-camera', label: 'permCamera' },
        { key: 'enable-remote-restart', label: 'permRestart' },
        { key: 'enable-block-input', label: 'permBlockInput' }
    ];

    var listEl = document.getElementById('devices-strategies-list');
    var modal = document.getElementById('strategy-modal');
    var form = document.getElementById('strategy-form');
    var formError = document.getElementById('strategy-form-error');
    var assignModal = document.getElementById('strategy-assign-modal');
    var assignForm = document.getElementById('strategy-assign-form');
    var assignError = document.getElementById('strategy-assign-error');

    var strategies = [];
    var userGroups = [];
    var deviceGroups = [];
    var devices = [];
    var editing = null;
    var assigning = null;

    function api (path, options) {
        options = options || {};
        var headers = { 'Accept': 'application/json' };
        if (options.body) headers['Content-Type'] = 'application/json';
        if (options.method && options.method !== 'GET') {
            headers['X-CSRF-Token'] = (window.BetterDesk && window.BetterDesk.csrfToken) || '';
        }
        return fetch(path, {
            method: options.method || 'GET',
            credentials: 'same-origin',
            headers: headers,
            body: options.body ? JSON.stringify(options.body) : undefined
        }).then(function (response) {
            return response.text().then(function (rawBody) {
                var data = null;
                try { data = rawBody ? JSON.parse(rawBody) : null; } catch (e) { data = null; }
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
        if (window.UI && window.UI.toast) {
            var fn = window.UI.toast[kind === 'error' ? 'error' : 'success'] || window.UI.toast.info;
            fn(message);
            return;
        }
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');
        item.setAttribute('role', 'status');
        item.textContent = message;
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function escapeHtml (value) {
        if (window.Utils && window.Utils.escapeHtml) return window.Utils.escapeHtml(value);
        var div = document.createElement('div');
        div.textContent = value === undefined || value === null ? '' : String(value);
        return div.innerHTML;
    }

    function listFrom (payload, key) {
        if (!payload) return [];
        if (Array.isArray(payload[key])) return payload[key];
        if (payload.data && Array.isArray(payload.data[key])) return payload.data[key];
        return [];
    }

    // ── Data ──────────────────────────────────────────────────────────────

    function loadUserGroups () {
        return api('/api/panel/user-groups').then(function (payload) {
            userGroups = listFrom(payload, 'groups');
        }).catch(function () { userGroups = []; });
    }

    function loadDeviceGroups () {
        return api('/api/panel/device-groups').then(function (payload) {
            deviceGroups = listFrom(payload, 'groups');
        }).catch(function () { deviceGroups = []; });
    }

    function loadDevices () {
        if (devices.length) return Promise.resolve();
        return api('/api/peers').then(function (payload) {
            devices = listFrom(payload, 'peers');
        }).catch(function () { devices = []; });
    }

    function loadStrategies () {
        return api('/api/panel/strategies').then(function (payload) {
            strategies = listFrom(payload, 'strategies');
            render();
        }).catch(function (error) {
            strategies = [];
            render();
            toast(error.message || msg('requestFailed', 'Error'), 'error');
        });
    }

    // ── List ──────────────────────────────────────────────────────────────

    function groupName (collection, guid, fallbackKey) {
        if (!guid) return msg(fallbackKey);
        var found = collection.filter(function (item) { return item.guid === guid; })[0];
        return found ? found.name : guid;
    }

    function render () {
        if (!listEl) return;
        if (!strategies.length) {
            listEl.innerHTML = '<div class="empty-state">' +
                '<span class="material-icons" aria-hidden="true">policy</span>' +
                '<h3>' + escapeHtml(msg('emptyTitle')) + '</h3>' +
                '<p>' + escapeHtml(msg('emptyText')) + '</p></div>';
            return;
        }

        listEl.innerHTML = strategies.map(function (strategy) {
            var enabled = strategy.enabled !== false;
            var permCount = Object.keys(strategy.permissions || {}).length;
            var actions = canEdit
                ? '<div class="strategy-manager-actions">' +
                    '<button type="button" class="action-btn" data-action="assign" data-guid="' + escapeHtml(strategy.guid) + '" title="' + escapeHtml(msg('assign')) + '">' +
                        '<span class="material-icons" aria-hidden="true">link</span></button>' +
                    '<button type="button" class="action-btn" data-action="edit" data-guid="' + escapeHtml(strategy.guid) + '" title="' + escapeHtml(msg('edit')) + '">' +
                        '<span class="material-icons" aria-hidden="true">edit</span></button>' +
                    '<button type="button" class="action-btn danger" data-action="delete" data-guid="' + escapeHtml(strategy.guid) + '" title="' + escapeHtml(msg('delete')) + '">' +
                        '<span class="material-icons" aria-hidden="true">delete</span></button>' +
                  '</div>'
                : '';
            return '<div class="strategy-manager-item' + (enabled ? '' : ' strategy-disabled') + '" data-guid="' + escapeHtml(strategy.guid) + '">' +
                '<div class="strategy-manager-main">' +
                    '<span class="material-icons" aria-hidden="true">policy</span>' +
                    '<div class="strategy-manager-text">' +
                        '<strong>' + escapeHtml(strategy.name) + '</strong>' +
                        '<span>' + escapeHtml(groupName(userGroups, strategy.user_group_guid, 'anyUserGroup')) +
                            ' &rarr; ' + escapeHtml(groupName(deviceGroups, strategy.device_group_guid, 'anyDeviceGroup')) + '</span>' +
                        '<span class="strategy-perm-count">' + escapeHtml(msg('permCount', '{count} settings', { count: permCount })) + '</span>' +
                        '<span class="strategy-assign-count" data-guid="' + escapeHtml(strategy.guid) + '">' + escapeHtml(msg('assignNone')) + '</span>' +
                    '</div>' +
                '</div>' +
                '<span class="strategy-status-badge ' + (enabled ? 'enabled' : 'disabled') + '">' +
                    escapeHtml(enabled ? msg('enabled') : msg('disabled')) + '</span>' +
                actions +
            '</div>';
        }).join('');

        listEl.querySelectorAll('[data-action]').forEach(function (btn) {
            btn.addEventListener('click', function () {
                var strategy = strategies.filter(function (item) { return item.guid === btn.dataset.guid; })[0];
                if (!strategy) return;
                if (btn.dataset.action === 'edit') openStrategyModal(strategy);
                else if (btn.dataset.action === 'assign') openAssignModal(strategy);
                else if (btn.dataset.action === 'delete') deleteStrategy(strategy);
            });
        });

        refreshAssignCounts();
    }

    function refreshAssignCounts () {
        var badges = listEl.querySelectorAll('.strategy-assign-count[data-guid]');
        Array.prototype.forEach.call(badges, function (el) {
            api('/api/panel/strategies/' + encodeURIComponent(el.dataset.guid)).then(function (payload) {
                var st = (payload && payload.strategy) || {};
                var total = (st.peer_count || 0) + (st.user_count || 0) + (st.device_group_count || 0);
                el.textContent = total
                    ? msg('assignCounts', '{peers} devices, {users} users, {groups} groups', {
                        peers: st.peer_count || 0,
                        users: st.user_count || 0,
                        groups: st.device_group_count || 0
                    })
                    : msg('assignNone');
            }).catch(function () {
                el.textContent = msg('assignNone');
            });
        });
    }

    // ── Edit dialog ───────────────────────────────────────────────────────

    function renderPermissionOptions (permissions) {
        permissions = permissions || {};
        return PERMISSION_KEYS.map(function (item) {
            var current = permissions[item.key];
            var allowed = current === 'Y' || current === true;
            var denied = current === 'N' || current === false;
            return '<label class="strategy-perm-option">' +
                '<span>' + escapeHtml(msg(item.label)) + '</span>' +
                '<select class="form-select strategy-perm-select" data-perm-key="' + escapeHtml(item.key) + '">' +
                    '<option value=""' + (!allowed && !denied ? ' selected' : '') + '>' + escapeHtml(msg('permDefault')) + '</option>' +
                    '<option value="Y"' + (allowed ? ' selected' : '') + '>' + escapeHtml(msg('permAllow')) + '</option>' +
                    '<option value="N"' + (denied ? ' selected' : '') + '>' + escapeHtml(msg('permDeny')) + '</option>' +
                '</select></label>';
        }).join('');
    }

    function fillGroupSelect (select, groups, selected, anyLabel) {
        if (!select) return;
        var options = ['<option value="">' + escapeHtml(anyLabel) + '</option>'];
        groups.forEach(function (group) {
            options.push('<option value="' + escapeHtml(group.guid) + '"' +
                (group.guid === selected ? ' selected' : '') + '>' + escapeHtml(group.name) + '</option>');
        });
        select.innerHTML = options.join('');
    }

    function openStrategyModal (strategy) {
        editing = strategy || null;
        Promise.all([loadUserGroups(), loadDeviceGroups()]).then(function () {
            document.getElementById('strategy-modal-title').textContent =
                editing ? msg('edit') : msg('create', 'Add strategy');
            document.getElementById('strategy-name').value = editing ? editing.name : '';
            fillGroupSelect(document.getElementById('strategy-user-group'), userGroups,
                editing ? editing.user_group_guid : '', msg('anyUserGroup'));
            fillGroupSelect(document.getElementById('strategy-device-group'), deviceGroups,
                editing ? editing.device_group_guid : '', msg('anyDeviceGroup'));
            document.getElementById('strategy-enabled').checked = !editing || editing.enabled !== false;
            document.getElementById('strategy-perm-grid').innerHTML =
                renderPermissionOptions(editing ? editing.permissions : {});
            hideError(formError);
            showModal(modal);
            document.getElementById('strategy-name').focus();
        });
    }

    function readPermissions () {
        var permissions = {};
        document.querySelectorAll('.strategy-perm-select').forEach(function (select) {
            var key = select.dataset.permKey;
            if (key && (select.value === 'Y' || select.value === 'N')) permissions[key] = select.value;
        });
        return permissions;
    }

    function saveStrategy (event) {
        event.preventDefault();
        var name = (document.getElementById('strategy-name').value || '').trim();
        if (!name) {
            showError(formError, msg('nameRequired'));
            return;
        }
        var payload = {
            name: name,
            user_group_guid: document.getElementById('strategy-user-group').value || '',
            device_group_guid: document.getElementById('strategy-device-group').value || '',
            enabled: document.getElementById('strategy-enabled').checked,
            permissions: readPermissions()
        };
        var path = editing
            ? '/api/panel/strategies/' + encodeURIComponent(editing.guid)
            : '/api/panel/strategies';
        api(path, { method: editing ? 'PATCH' : 'POST', body: payload }).then(function () {
            toast(editing ? msg('updated') : msg('created'));
            hideModal(modal);
            return loadStrategies();
        }).catch(function (error) {
            showError(formError, error.message || msg('requestFailed', 'Error'));
        });
    }

    function deleteStrategy (strategy) {
        var message = msg('deleteConfirm', 'Delete strategy {name}?', { name: strategy.name });
        var proceed = window.UI && window.UI.modal
            ? window.UI.modal.confirm({ title: msg('delete'), message: message, danger: true })
            : Promise.resolve(window.confirm(message));        Promise.resolve(proceed).then(function (confirmed) {
            if (!confirmed) return;
            return api('/api/panel/strategies/' + encodeURIComponent(strategy.guid), { method: 'DELETE' })
                .then(function () {
                    toast(msg('deleted'));
                    return loadStrategies();
                })
                .catch(function (error) {
                    toast(error.message || msg('requestFailed', 'Error'), 'error');
                });
        });
    }

    // ── Assign dialog ─────────────────────────────────────────────────────

    function renderCheckboxList (items, selected, inputClass, labelFn) {
        if (!items.length) {
            return '<div class="empty-state-inline">' + escapeHtml(msg('noResults')) + '</div>';
        }
        return items.map(function (item) {
            var checked = selected.indexOf(item.key) >= 0 ? ' checked' : '';
            return '<label class="strategy-assign-option">' +
                '<input type="checkbox" class="' + inputClass + '" value="' + escapeHtml(item.key) + '"' + checked + '>' +
                '<span>' + escapeHtml(labelFn(item)) + '</span></label>';
        }).join('');
    }

    function openAssignModal (strategy) {
        assigning = strategy;
        Promise.all([loadDeviceGroups(), loadDevices(), loadUserGroups()]).then(function () {
            return api('/api/panel/strategies/' + encodeURIComponent(strategy.guid));
        }).then(function (payload) {
            var detail = (payload && payload.strategy) || {};
            document.getElementById('strategy-assign-title').textContent =
                msg('assign') + ': ' + strategy.name;
            document.getElementById('strategy-assign-devices').innerHTML = renderCheckboxList(
                devices.slice(0, 500).map(function (d) {
                    return { key: d.id, label: d.id + (d.hostname ? ' \u2014 ' + d.hostname : '') };
                }),
                detail.peer_ids || [], 'strategy-assign-peer', function (i) { return i.label; });
            document.getElementById('strategy-assign-users').innerHTML = renderCheckboxList(
                userGroups.map(function (g) { return { key: g.name, label: g.name }; }),
                detail.user_names || [], 'strategy-assign-user', function (i) { return i.label; });
            document.getElementById('strategy-assign-groups').innerHTML = renderCheckboxList(
                deviceGroups.map(function (g) { return { key: g.guid, label: g.name || g.guid }; }),
                detail.group_guids || [], 'strategy-assign-group', function (i) { return i.label; });
            hideError(assignError);
            showModal(assignModal);
        }).catch(function (error) {
            toast(error.message || msg('requestFailed', 'Error'), 'error');
        });
    }

    function saveAssignments (event) {
        event.preventDefault();
        if (!assigning) return;
        var peers = checkedValues('.strategy-assign-peer');
        var users = checkedValues('.strategy-assign-user');
        var groups = checkedValues('.strategy-assign-group');
        if (!peers.length && !users.length && !groups.length) {
            showError(assignError, msg('assignHint', 'Select at least one target.'));
            return;
        }        api('/api/panel/strategies/' + encodeURIComponent(assigning.guid) + '/assign', {
            method: 'POST',
            body: { peers: peers, users: users, groups: groups }
        }).then(function () {
            toast(msg('assignSaved'));
            hideModal(assignModal);
            refreshAssignCounts();
        }).catch(function (error) {
            showError(assignError, error.message || msg('requestFailed', 'Error'));
        });
    }

    function checkedValues (selector) {
        return Array.prototype.map.call(
            document.querySelectorAll(selector + ':checked'),
            function (el) { return el.value; });
    }

    // ── Modal helpers ─────────────────────────────────────────────────────

    function showModal (el) { if (el) el.hidden = false; }
    function hideModal (el) { if (el) el.hidden = true; }
    function showError (el, message) {
        if (!el) return;
        el.textContent = message;
        el.hidden = false;
    }
    function hideError (el) { if (el) el.hidden = true; }

    // ── Boot ──────────────────────────────────────────────────────────────

    function init () {
        var addBtn = document.getElementById('add-strategy-btn');
        if (addBtn) addBtn.addEventListener('click', function () { openStrategyModal(null); });

        if (form) form.addEventListener('submit', saveStrategy);
        if (assignForm) assignForm.addEventListener('submit', saveAssignments);

        bindClose('strategy-modal-close', modal);
        bindClose('strategy-form-cancel', modal);
        bindClose('strategy-assign-close', assignModal);
        bindClose('strategy-assign-cancel', assignModal);

        [modal, assignModal].forEach(function (overlay) {
            if (!overlay) return;
            overlay.addEventListener('click', function (event) {
                if (event.target === overlay) hideModal(overlay);
            });
        });

        loadUserGroups();
        loadDeviceGroups();
        loadStrategies();
    }

    function bindClose (id, overlay) {
        var btn = document.getElementById(id);
        if (btn) btn.addEventListener('click', function () { hideModal(overlay); });
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
