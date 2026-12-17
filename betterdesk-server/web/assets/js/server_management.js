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

    /* ── Terminal ────────────────────────────────────────────────────── */

    var terminalSocket = null;

    function terminalOutput (text, className) {
        var host = document.getElementById('sm-terminal-output');
        if (!host) return;
        var line = el('div', 'sm-terminal-line' + (className ? ' ' + className : ''), text);
        host.appendChild(line);
        host.scrollTop = host.scrollHeight;
    }

    function setTerminalOpen (open) {
        var panel = document.getElementById('sm-terminal');
        var connect = document.getElementById('sm-terminal-connect');
        var disconnect = document.getElementById('sm-terminal-disconnect');
        if (panel) panel.hidden = !open;
        if (connect) connect.hidden = open;
        if (disconnect) disconnect.hidden = !open;
    }

    function closeTerminal () {
        if (terminalSocket) {
            try { terminalSocket.send(JSON.stringify({ type: 'close' })); } catch (e) { /* ignore */ }
            try { terminalSocket.close(); } catch (e) { /* ignore */ }
            terminalSocket = null;
        }
        setTerminalOpen(false);
    }

    function openTerminal () {
        if (typeof WebSocket !== 'function') return;
        var error = document.getElementById('sm-terminal-error');
        if (error) error.hidden = true;
        var proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        var socket = new WebSocket(proto + '//' + window.location.host + '/ws/server-management/terminal');
        terminalSocket = socket;

        socket.onopen = function () {
            socket.send(JSON.stringify({ type: 'init', cols: 100, rows: 30 }));
        };
        socket.onmessage = function (event) {
            var payload = null;
            try { payload = JSON.parse(event.data); } catch (e) { return; }
            if (!payload) return;
            if (payload.type === 'ready') {
                setTerminalOpen(true);
                terminalOutput('Connected as ' + (payload.user || '?') + ' (' + (payload.shell || 'shell') + ')', 'is-muted');
                var input = document.getElementById('sm-terminal-input');
                if (input) input.focus();
                return;
            }
            if (payload.type === 'output') {
                terminalOutput(payload.data);
                return;
            }
            if (payload.type === 'end') {
                terminalOutput('Session ended (' + (payload.reason || 'closed') + ')', 'is-muted');
                closeTerminal();
                return;
            }
            if (payload.type === 'error') {
                if (error) {
                    error.textContent = payload.error || 'Terminal unavailable';
                    error.hidden = false;
                }
                closeTerminal();
            }
        };
        socket.onclose = function () { setTerminalOpen(false); terminalSocket = null; };
        socket.onerror = function () { if (socket) socket.close(); };
    }

    function bindTerminal () {
        var connect = document.getElementById('sm-terminal-connect');
        var disconnect = document.getElementById('sm-terminal-disconnect');
        var form = document.getElementById('sm-terminal-form');
        if (connect) connect.addEventListener('click', openTerminal);
        if (disconnect) disconnect.addEventListener('click', closeTerminal);
        if (form) {
            form.addEventListener('submit', function (event) {
                event.preventDefault();
                var input = document.getElementById('sm-terminal-input');
                if (!input || !terminalSocket) return;
                terminalSocket.send(JSON.stringify({ type: 'input', data: input.value + '\n' }));
                terminalOutput('$ ' + input.value, 'is-echo');
                input.value = '';
            });
        }
    }

    /* ── Files ───────────────────────────────────────────────────────── */

    function loadFiles () {
        var list = document.getElementById('sm-files-list');
        var pathEl = document.getElementById('sm-files-path');
        var error = document.getElementById('sm-files-error');
        if (!list) return;
        api('/api/system/files?path=/').then(function (payload) {
            list.innerHTML = '';
            if (pathEl) pathEl.textContent = (payload && payload.path) || '/';
            var entries = (payload && payload.entries) || [];
            if (!entries.length) {
                list.appendChild(el('li', 'sm-files-empty', 'No entries'));
                return;
            }
            entries.forEach(function (entry) {
                var item = el('li', 'sm-files-item');
                var icon = el('span', 'material-icons');
                icon.setAttribute('aria-hidden', 'true');
                icon.textContent = entry.directory ? 'folder' : 'description';
                item.appendChild(icon);
                item.appendChild(el('span', 'sm-files-name', entry.name));
                if (entry.size != null) item.appendChild(el('span', 'sm-files-size', formatSize(entry.size)));
                list.appendChild(item);
            });
        }).catch(function (err) {
            list.innerHTML = '';
            if (error) {
                error.textContent = err.status === 404 || err.status === 501
                    ? 'File browsing needs the privileged host daemon, which is not part of this release yet.'
                    : (err.message || 'Could not list files.');
                error.hidden = false;
            }
        });
    }

    /* ── Services ────────────────────────────────────────────────────── */

    function serviceAction (name, action) {
        var error = document.getElementById('sm-services-error');
        if (error) error.hidden = true;
        api('/api/system/service/' + action, { method: 'POST', body: { service: name } }).then(function () {
            toast('Service ' + name + ': ' + action + ' requested');
            loadServices();
        }).catch(function (err) {
            if (error) {
                error.textContent = err.status === 503 || err.status === 501
                    ? 'Service control needs the privileged host daemon, which is not part of this release yet.'
                    : (err.message || 'Action failed');
                error.hidden = false;
            }
        });
    }

    function loadServices () {
        var body = document.getElementById('sm-services-body');
        if (!body) return;
        api('/api/system/host/status').then(function (status) {
            body.innerHTML = '';
            var services = (status && status.services) || [];
            if (!services.length) {
                var row = el('tr');
                var cell = el('td', null, 'No service information available.');
                cell.colSpan = 3;
                cell.style.textAlign = 'center';
                row.appendChild(cell);
                body.appendChild(row);
                return;
            }
            services.forEach(function (service) {
                var row = el('tr');
                row.appendChild(el('td', null, service.name || service.unit || '-'));
                var stateCell = el('td');
                stateCell.appendChild(el('span', 'badge ' + (service.active ? 'badge-success' : 'badge-muted'),
                    service.active ? 'active' : 'inactive'));
                row.appendChild(stateCell);
                var actions = el('td', 'col-actions');
                ['restart', 'stop'].forEach(function (action) {
                    var button = el('button', 'btn btn-secondary btn-sm', action);
                    button.type = 'button';
                    button.addEventListener('click', function () { serviceAction(service.name || service.unit, action); });
                    actions.appendChild(button);
                });
                row.appendChild(actions);
                body.appendChild(row);
            });
        }).catch(function (err) {
            body.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, err.status === 503 || err.status === 501
                ? 'Service control needs the privileged host daemon, which is not part of this release yet.'
                : (err.message || 'Could not load services.'));
            cell.colSpan = 3;
            cell.style.textAlign = 'center';
            row.appendChild(cell);
            body.appendChild(row);
        });
    }

    function bindServices () {
        var refresh = document.getElementById('sm-services-refresh');
        if (refresh) refresh.addEventListener('click', loadServices);
    }

    function start () {
        loadRuntime();
        loadDatabase();
        loadBackups();
        loadUpdater();
        bindTerminal();
        loadFiles();
        bindServices();
        loadServices();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', start);
    } else {
        start();
    }
})();
