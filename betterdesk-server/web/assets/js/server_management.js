/* BetterDesk Go console — server management page. */
(function () {
    'use strict';

    var page = document.getElementById('server-management-page');
    if (!page) return;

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
                    var error = new Error((data && (data.error || data.message || data.code)) || ('HTTP ' + response.status));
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

    function text (id, value) {
        var el = document.getElementById(id);
        if (el) el.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function el (tag, className, content) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (content !== undefined && content !== null) node.textContent = String(content);
        return node;
    }

    function indicator (id, ok, label) {
        var el = document.getElementById(id);
        if (!el) return;
        el.classList.remove('running', 'stopped', 'unknown');
        el.classList.add(ok ? 'running' : 'stopped');
        var labelEl = el.querySelector('.status-text');
        if (labelEl) labelEl.textContent = label;
    }

    function uptime (seconds) {
        seconds = Number(seconds) || 0;
        var days = Math.floor(seconds / 86400);
        var hours = Math.floor((seconds % 86400) / 3600);
        var minutes = Math.floor((seconds % 3600) / 60);
        if (days > 0) return days + 'd ' + hours + 'h';
        if (hours > 0) return hours + 'h ' + minutes + 'm';
        return minutes + 'm';
    }

    function formatSize (bytes) {
        bytes = Number(bytes) || 0;
        if (bytes < 1024) return bytes + ' B';
        if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB';
        return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function loadRuntime () {
        api('/api/panel/dashboard').then(function (data) {
            var ports = data.ports || {};
            text('sm-port-signal', ports.signal);
            text('sm-port-relay', ports.relay);
            text('sm-port-api', ports.api);
            text('sm-port-console', ports.console);
            text('sm-port-ws', ports.ws_signal && ports.ws_relay ? ports.ws_signal + ' / ' + ports.ws_relay : '');
            text('sm-uptime', uptime((data.server || {}).uptime_seconds));
        }).catch(function () {
            text('sm-uptime', 'unavailable');
        });
    }

    function loadDatabase () {
        api('/api/system/database-status').then(function (status) {
            text('sm-db-engine', status.engine);
            text('sm-db-devices', status.activeDevices);
            text('sm-db-limit', status.limit || 'unlimited');
            var migration = status.migrationRequired ? 'Required' : (status.migrationAvailable ? 'Available' : 'Not available');
            text('sm-db-migration', migration);
            indicator('sm-db-indicator', true, 'Connected');
        }).catch(function (error) {
            indicator('sm-db-indicator', false, error.status === 403 ? 'No access' : 'Unavailable');
        });
    }

    function loadBackups () {
        var body = document.getElementById('sm-backup-rows');
        if (!body) return;
        api('/api/system/backup/list').then(function (payload) {
            var backups = (payload && payload.backups) || [];
            body.innerHTML = '';
            if (!backups.length) {
                var row = el('tr');
                var cell = el('td', null, 'No backups yet.');
                cell.colSpan = 3;
                cell.style.textAlign = 'center';
                cell.style.padding = '24px';
                row.appendChild(cell);
                body.appendChild(row);
                return;
            }
            backups.forEach(function (backup) {
                var row = el('tr');
                row.appendChild(el('td', null, backup.name || '-'));
                row.appendChild(el('td', null, formatSize(backup.size)));
                row.appendChild(el('td', null, formatDate(backup.createdAt)));
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, error.status === 403 ? 'No backup permission.' : 'Could not list backups: ' + error.message);
            cell.colSpan = 3;
            cell.style.textAlign = 'center';
            cell.style.padding = '24px';
            row.appendChild(cell);
            body.appendChild(row);
        });
    }

    function loadUpdater () {
        api('/api/system/updater/check', { method: 'POST', body: {} }).then(function (status) {
            text('sm-version', status.version);
            text('sm-update-owner', status.owner || '-');
            text('sm-update-native', status.nativeInstall ? 'Yes' : 'No');
            indicator('sm-update-indicator', true, 'Ready');
        }).catch(function () {
            indicator('sm-update-indicator', false, 'Unavailable');
        });
    }

    var createBtn = document.getElementById('sm-backup-create');
    if (createBtn) {
        createBtn.addEventListener('click', function () {
            createBtn.disabled = true;
            api('/api/system/backup/create', { method: 'POST', body: {} }).then(function (backup) {
                toast('Backup created: ' + (backup && backup.name ? backup.name : 'done'));
                loadBackups();
            }).catch(function (error) {
                toast(error.message || 'Backup failed', 'error');
            }).finally(function () {
                createBtn.disabled = false;
            });
        });
    }

    function start () {
        loadRuntime();
        loadDatabase();
        loadBackups();
        loadUpdater();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', start);
    } else {
        start();
    }
})();
