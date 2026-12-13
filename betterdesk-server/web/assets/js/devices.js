/* BetterDesk Go console — devices page. */
(function () {
    'use strict';

    var page = document.getElementById('devices-page');
    if (!page) return;

    var canBan = page.dataset.canBan === 'true';
    var canDelete = page.dataset.canDelete === 'true';
    var canWake = page.dataset.canWol === 'true';
    var nodeURL = (page.dataset.nodeUrl || '').replace(/\/+$/, '');

    var tbody = document.getElementById('devices-tbody');
    var emptyState = document.getElementById('devices-empty');
    var countEl = document.getElementById('devices-count');
    var searchInput = document.getElementById('device-search');
    var statusFilter = document.getElementById('device-status-filter');
    var showDeleted = document.getElementById('device-show-deleted');
    var refreshBtn = document.getElementById('device-refresh-btn');
    var pagerInfo = document.getElementById('devices-pagination-info');
    var pagerControls = document.getElementById('devices-pagination-controls');

    var state = { devices: [], page: 1, pageSize: 20, loading: false };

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
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text !== undefined && text !== null) node.textContent = String(text);
        return node;
    }

    function icon (name) {
        var span = el('span', 'material-icons', name);
        span.setAttribute('aria-hidden', 'true');
        return span;
    }

    function relativeTime (timestamp) {
        var then = new Date(timestamp || 0).getTime();
        if (!then) return '-';
        var diff = Math.max(0, Date.now() - then);
        var mins = Math.floor(diff / 60000);
        if (mins < 1) return 'now';
        if (mins < 60) return mins + 'm ago';
        var hours = Math.floor(mins / 60);
        if (hours < 24) return hours + 'h ago';
        var days = Math.floor(hours / 24);
        if (days < 30) return days + 'd ago';
        return new Date(then).toLocaleDateString();
    }

    function statusInfo (device) {
        if (device.soft_deleted) return { className: 'banned', label: 'Deleted' };
        if (device.banned) return { className: 'banned', label: 'Banned' };
        if (device.disabled) return { className: 'no_signal', label: 'Disabled' };
        if (device.live_online) return { className: 'online', label: 'Online' };
        return { className: 'offline', label: 'Offline' };
    }

    function matches (device, query, status) {
        if (status === 'online' && !device.live_online) return false;
        if (status === 'offline' && device.live_online) return false;
        if (status === 'banned' && !device.banned) return false;
        if (!query) return true;
        var haystack = [device.id, device.hostname, device.display_name, device.os, device.note, device.tags]
            .filter(Boolean).join(' ').toLowerCase();
        return haystack.indexOf(query) !== -1;
    }

    function filtered () {
        var query = (searchInput && searchInput.value || '').trim().toLowerCase();
        var status = statusFilter ? statusFilter.value : 'all';
        return state.devices.filter(function (device) { return matches(device, query, status); });
    }

    function copy (value) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
            return navigator.clipboard.writeText(value);
        }
        var area = document.createElement('textarea');
        area.value = value;
        document.body.appendChild(area);
        area.select();
        try { document.execCommand('copy'); } finally { area.remove(); }
        return Promise.resolve();
    }

    function menuItem (label, iconName, className, onClick) {
        var button = el('button', 'kebab-menu-item ' + (className || ''));
        button.type = 'button';
        button.appendChild(icon(iconName));
        button.appendChild(document.createTextNode(' ' + label));
        button.addEventListener('click', function (event) {
            event.stopPropagation();
            closeMenus();
            onClick();
        });
        return button;
    }

    function closeMenus () {
        Array.prototype.slice.call(document.querySelectorAll('.kebab-menu.open')).forEach(function (menu) {
            menu.classList.remove('open');
        });
    }

    function actionMenu (device) {
        var wrapper = el('div', 'kebab-wrapper');
        var button = el('button', 'kebab-btn');
        button.type = 'button';
        button.title = 'Actions';
        button.appendChild(icon('more_vert'));
        var menu = el('div', 'kebab-menu');

        button.addEventListener('click', function (event) {
            event.stopPropagation();
            var open = menu.classList.contains('open');
            closeMenus();
            if (!open) menu.classList.add('open');
        });

        menu.appendChild(menuItem('Copy ID', 'content_copy', 'info', function () {
            copy(device.id).then(function () { toast('Copied'); });
        }));
        if (nodeURL) {
            menu.appendChild(menuItem('Open in Node console', 'open_in_new', 'info', function () {
                window.open(nodeURL + '/devices?device=' + encodeURIComponent(device.id), '_blank', 'noopener');
            }));
        }
        if (canWake && device.live_online === false && !device.soft_deleted) {
            menu.appendChild(menuItem('Wake on LAN', 'power_settings_new', 'connect', function () {
                return act(device, 'POST', '/api/peers/' + encodeURIComponent(device.id) + '/wol', 'Wake signal sent');
            }));
        }
        if (canBan && !device.soft_deleted) {
            menu.appendChild(menuItem(device.banned ? 'Unban' : 'Ban', device.banned ? 'lock_open' : 'block', 'ban', function () {
                if (!device.banned && !window.confirm('Ban device ' + device.id + '?')) return;
                return act(device, 'POST', '/api/peers/' + encodeURIComponent(device.id) + (device.banned ? '/unban' : '/ban'), device.banned ? 'Device unbanned' : 'Device banned');
            }));
        }
        if (canDelete) {
            menu.appendChild(menuItem(device.soft_deleted ? 'Restore' : 'Delete', device.soft_deleted ? 'restore' : 'delete', 'ban', function () {
                if (!device.soft_deleted && !window.confirm('Delete device ' + device.id + '? It can be restored later.')) return;
                var path = '/api/peers/' + encodeURIComponent(device.id);
                if (device.soft_deleted) {
                    return act(device, 'POST', path + '/restore', 'Device restored');
                }
                return act(device, 'DELETE', path, 'Device deleted');
            }));
        }
        wrapper.appendChild(button);
        wrapper.appendChild(menu);
        return wrapper;
    }

    function act (device, method, path, successMessage) {
        return api(path, { method: method }).then(function () {
            toast(successMessage);
            load();
        }).catch(function (error) {
            toast(error.message || 'Action failed', 'error');
        });
    }

    function renderRow (device) {
        var info = statusInfo(device);
        var row = el('tr');
        row.dataset.id = device.id;
        if (device.banned) row.classList.add('banned-row');
        if (device.soft_deleted) row.classList.add('deleted-row');

        var idCell = el('td');
        idCell.dataset.column = 'id';
        var idWrap = el('div', 'device-id');
        idWrap.appendChild(el('span', 'device-status-dot ' + info.className));
        idWrap.appendChild(el('span', 'device-id-text', device.id));
        if (device.soft_deleted) idWrap.appendChild(el('span', 'device-deleted-badge', 'Deleted'));
        var copyBtn = el('button', 'copy-btn');
        copyBtn.type = 'button';
        copyBtn.title = 'Copy ID';
        copyBtn.appendChild(icon('content_copy'));
        copyBtn.addEventListener('click', function (event) {
            event.stopPropagation();
            copy(device.id).then(function () { toast('Copied'); });
        });
        idWrap.appendChild(copyBtn);
        idCell.appendChild(idWrap);

        var hostCell = el('td', null, device.display_name || device.hostname || device.note || '-');
        hostCell.dataset.column = 'hostname';

        var platformCell = el('td');
        platformCell.dataset.column = 'platform';
        var platform = el('div', 'platform-icon');
        platform.appendChild(icon(device.os ? 'computer' : 'devices_other'));
        platform.appendChild(el('span', null, device.os || '-'));
        platformCell.appendChild(platform);

        var seenCell = el('td');
        seenCell.dataset.column = 'last_online';
        var seen = el('span', 'last-seen-text', relativeTime(device.last_online));
        seen.title = device.last_online ? new Date(device.last_online).toLocaleString() : '';
        seenCell.appendChild(seen);

        var statusCell = el('td');
        statusCell.dataset.column = 'status';
        var badge = el('span', 'status-badge ' + info.className);
        badge.appendChild(el('span', 'status-dot'));
        badge.appendChild(document.createTextNode(info.label));
        statusCell.appendChild(badge);

        var actionsCell = el('td');
        actionsCell.dataset.column = 'actions';
        actionsCell.appendChild(actionMenu(device));

        row.appendChild(idCell);
        row.appendChild(hostCell);
        row.appendChild(platformCell);
        row.appendChild(seenCell);
        row.appendChild(statusCell);
        row.appendChild(actionsCell);
        return row;
    }

    function render () {
        var devices = filtered();
        if (countEl) countEl.textContent = String(devices.length);
        var pages = Math.max(1, Math.ceil(devices.length / state.pageSize));
        if (state.page > pages) state.page = pages;
        var start = (state.page - 1) * state.pageSize;
        var slice = devices.slice(start, start + state.pageSize);

        tbody.innerHTML = '';
        slice.forEach(function (device) { tbody.appendChild(renderRow(device)); });
        if (emptyState) emptyState.classList.toggle('hidden', devices.length > 0);

        if (pagerInfo) pagerInfo.textContent = devices.length === 0 ? '0 of 0' : (start + 1) + '-' + (start + slice.length) + ' of ' + devices.length;
        if (pagerControls) {
            pagerControls.innerHTML = '';
            var prev = el('button', 'btn btn-secondary btn-sm', 'Previous');
            prev.disabled = state.page <= 1;
            prev.addEventListener('click', function () { state.page -= 1; render(); });
            var next = el('button', 'btn btn-secondary btn-sm', 'Next');
            next.disabled = state.page >= pages;
            next.addEventListener('click', function () { state.page += 1; render(); });
            pagerControls.appendChild(prev);
            pagerControls.appendChild(el('span', 'pagination-page', state.page + ' / ' + pages));
            pagerControls.appendChild(next);
        }
    }

    function load () {
        if (state.loading) return;
        state.loading = true;
        if (refreshBtn) refreshBtn.disabled = true;
        var query = showDeleted && showDeleted.checked ? '?include_deleted=true&limit=500' : '?limit=500';
        api('/api/peers' + query).then(function (payload) {
            state.devices = Array.isArray(payload) ? payload : ((payload && payload.data) || []);
            state.page = 1;
            render();
        }).catch(function (error) {
            tbody.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, error.status === 403 ? 'No device permission.' : 'Could not load devices: ' + error.message);
            cell.colSpan = 6;
            cell.style.textAlign = 'center';
            cell.style.padding = '32px';
            row.appendChild(cell);
            tbody.appendChild(row);
            if (emptyState) emptyState.classList.add('hidden');
        }).finally(function () {
            state.loading = false;
            if (refreshBtn) refreshBtn.disabled = false;
        });
    }

    var searchTimer = null;
    if (searchInput) {
        searchInput.addEventListener('input', function () {
            window.clearTimeout(searchTimer);
            searchTimer = window.setTimeout(function () { state.page = 1; render(); }, 120);
        });
    }
    if (statusFilter) statusFilter.addEventListener('change', function () { state.page = 1; render(); });
    if (showDeleted) showDeleted.addEventListener('change', load);
    if (refreshBtn) refreshBtn.addEventListener('click', load);
    document.addEventListener('click', closeMenus);
    document.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') closeMenus();
    });
    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', load);
    } else {
        load();
    }
})();
