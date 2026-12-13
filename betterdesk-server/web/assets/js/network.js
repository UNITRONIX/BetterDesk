/* BetterDesk Go console — network monitoring. */
(function () {
    'use strict';

    var page = document.getElementById('network-page');
    if (!page) return;

    var canWrite = page.getAttribute('data-can-write') === 'true';
    var state = { targets: [], editing: null, historyTarget: null };

    var typeLabels = { ping: 'Ping (ICMP)', tcp: 'TCP Port', http: 'HTTP', https: 'HTTPS' };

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
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function el (tag, className, content) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (content !== undefined && content !== null) node.textContent = String(content);
        return node;
    }

    function setText (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null ? '-' : String(value);
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function formatLatency (value) {
        if (value === null || value === undefined) return '-';
        var number = Number(value);
        if (!isFinite(number)) return '-';
        return (Math.round(number * 10) / 10) + ' ms';
    }

    function formatInterval (ms) {
        var value = Number(ms) || 0;
        if (value <= 0) return '-';
        if (value < 60000) return Math.round(value / 1000) + ' s';
        if (value < 3600000) return Math.round(value / 60000) + ' min';
        return Math.round(value / 3600000) + ' h';
    }

    function emptyRow (colspan, message) {
        var row = el('tr');
        var cell = el('td', null, message);
        cell.colSpan = colspan;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
    }

    function statusBadge (status) {
        var map = { up: 'online', down: 'banned', unknown: 'offline' };
        var labels = { up: 'Up', down: 'Down', unknown: 'Unknown' };
        var key = status || 'unknown';
        var badge = el('span', 'status-badge ' + (map[key] || 'offline'));
        badge.appendChild(el('span', 'status-dot'));
        badge.appendChild(document.createTextNode(labels[key] || key));
        return badge;
    }

    function openModal (id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = false;
        modal.classList.add('open');
        modal.classList.add('is-open');
    }

    function closeModal (id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = true;
        modal.classList.remove('open');
        modal.classList.remove('is-open');
    }

    function loadStats () {
        api('/api/panel/network/stats').then(function (data) {
            setText('network-stat-total', data.total);
            setText('network-stat-up', data.up);
            setText('network-stat-down', data.down);
            setText('network-stat-avg', data.avg_latency === null || data.avg_latency === undefined ? '-' : formatLatency(data.avg_latency));
        }).catch(function (error) {
            setText('network-stat-total', error.status === 403 ? '—' : '!');
            setText('network-stat-up', '-');
            setText('network-stat-down', '-');
            setText('network-stat-avg', '-');
        });
    }

    function loadTargets () {
        var body = document.getElementById('network-targets-body');
        if (!body) return;
        var filter = document.getElementById('network-filter-type');
        var query = filter && filter.value ? '?check_type=' + encodeURIComponent(filter.value) : '';
        api('/api/panel/network/targets' + query).then(function (payload) {
            state.targets = Array.isArray(payload) ? payload : [];
            renderTargets();
            loadStats();
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(8, error.status === 403 ? 'No network permission.' : 'Network targets are unavailable.'));
        });
    }

    function renderTargets () {
        var body = document.getElementById('network-targets-body');
        if (!body) return;
        var search = (document.getElementById('network-search').value || '').trim().toLowerCase();
        var targets = state.targets.filter(function (target) {
            if (!search) return true;
            return (target.name || '').toLowerCase().indexOf(search) >= 0 ||
                (target.host || '').toLowerCase().indexOf(search) >= 0 ||
                (target.url || '').toLowerCase().indexOf(search) >= 0;
        });

        body.innerHTML = '';
        if (!targets.length) {
            body.appendChild(emptyRow(8, 'No monitoring targets configured'));
            return;
        }
        targets.forEach(function (target) {
            var row = el('tr');

            var nameCell = el('td');
            var nameWrap = el('div', 'network-target-name');
            nameWrap.appendChild(el('span', 'cell-primary', target.name || '-'));
            var endpoint = target.url || '';
            if (!endpoint && target.host) endpoint = target.host + (target.port ? ':' + target.port : '');
            if (endpoint) nameWrap.appendChild(el('span', 'network-target-endpoint', endpoint));
            nameCell.appendChild(nameWrap);
            row.appendChild(nameCell);

            row.appendChild(el('td', null, typeLabels[target.check_type] || target.check_type || '-'));

            var statusCell = el('td');
            statusCell.appendChild(statusBadge(target.last_status));
            row.appendChild(statusCell);

            row.appendChild(el('td', null, formatDate(target.last_check_at)));
            row.appendChild(el('td', null, formatLatency(target.last_rtt_ms)));
            row.appendChild(el('td', null, formatInterval(target.interval_ms)));
            var enabledCell = el('td');
            enabledCell.appendChild(el('span', 'network-pill ' + (target.enabled ? 'on' : 'off'), target.enabled ? 'Enabled' : 'Disabled'));
            row.appendChild(enabledCell);

            var actions = el('td', 'col-actions');
            if (canWrite && target.enabled && target.check_type !== 'ping') {
                actions.appendChild(actionButton('play_arrow', 'Check Now', function () { runCheck(target); }));
            }
            actions.appendChild(actionButton('history', 'Check History', function () { openHistory(target); }));
            if (canWrite) {
                actions.appendChild(actionButton('edit', 'Edit', function () { openTarget(target); }));
                actions.appendChild(actionButton('delete', 'Delete', function () { removeTarget(target); }));
            }
            row.appendChild(actions);
            body.appendChild(row);
        });
    }

    function runCheck (target) {
        api('/api/panel/network/targets/' + target.id + '/run-check', { method: 'POST' }).then(function (check) {
            toast('Check completed: ' + (check.status === 'up' ? 'Up' : 'Down'));
            loadTargets();
        }).catch(function (error) {
            toast(error.message || 'Could not run check', 'error');
        });
    }

    function actionButton (icon, label, handler) {
        var button = el('button', 'btn-icon');
        button.type = 'button';
        button.title = label;
        button.setAttribute('aria-label', label);
        button.appendChild(el('span', 'material-icons', icon));
        button.addEventListener('click', handler);
        return button;
    }

    function openTarget (target) {
        state.editing = target || null;
        var title = document.getElementById('network-target-title');
        if (title) title.textContent = target ? 'Edit Target' : 'Add Target';
        document.getElementById('network-form-name').value = target ? (target.name || '') : '';
        document.getElementById('network-form-host').value = target ? (target.host || '') : '';
        document.getElementById('network-form-port').value = target && target.port ? target.port : '';
        document.getElementById('network-form-url').value = target && target.url ? target.url : '';
        document.getElementById('network-form-type').value = target ? (target.check_type || 'ping') : 'ping';
        document.getElementById('network-form-timeout').value = target && target.timeout_ms ? target.timeout_ms : 5000;
        document.getElementById('network-form-interval').value = target && target.interval_ms ? target.interval_ms : 60000;
        document.getElementById('network-form-enabled').checked = target ? target.enabled !== false : true;
        var error = document.getElementById('network-form-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        openModal('network-target-modal');
    }

    function submitTarget (event) {
        event.preventDefault();
        if (!canWrite) return;
        var error = document.getElementById('network-form-error');
        var submit = document.getElementById('network-target-submit');
        if (error) { error.hidden = true; error.textContent = ''; }
        if (submit) submit.disabled = true;

        var portRaw = document.getElementById('network-form-port').value.trim();
        var body = {
            name: document.getElementById('network-form-name').value.trim(),
            host: document.getElementById('network-form-host').value.trim(),
            port: portRaw ? parseInt(portRaw, 10) : null,
            url: document.getElementById('network-form-url').value.trim(),
            check_type: document.getElementById('network-form-type').value,
            timeout_ms: parseInt(document.getElementById('network-form-timeout').value, 10) || 5000,
            interval_ms: parseInt(document.getElementById('network-form-interval').value, 10) || 60000,
            enabled: document.getElementById('network-form-enabled').checked
        };
        var target = state.editing;
        var request = target
            ? api('/api/panel/network/targets/' + target.id, { method: 'PATCH', body: body })
            : api('/api/panel/network/targets', { method: 'POST', body: body });

        request.then(function () {
            toast(target ? 'Target updated' : 'Target created');
            closeModal('network-target-modal');
            state.editing = null;
            loadTargets();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not save target'; error.hidden = false; }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function removeTarget (target) {
        if (!window.confirm('Delete target "' + (target.name || target.host) + '"? Its check history is removed with it.')) return;
        api('/api/panel/network/targets/' + target.id, { method: 'DELETE' }).then(function () {
            toast('Target deleted');
            loadTargets();
        }).catch(function (error) {
            toast(error.message || 'Could not delete target', 'error');
        });
    }

    function openHistory (target) {
        state.historyTarget = target;
        var title = document.getElementById('network-history-title');
        if (title) title.textContent = 'Check History · ' + (target.name || target.host || '');
        openModal('network-history-modal');
        loadHistory();
    }

    function historyQuery () {
        var params = ['limit=200'];
        var from = document.getElementById('network-history-from').value;
        var to = document.getElementById('network-history-to').value;
        if (from) params.push('from=' + encodeURIComponent(from));
        if (to) params.push('to=' + encodeURIComponent(to));
        return params.join('&');
    }

    function loadHistory () {
        var body = document.getElementById('network-history-body');
        if (!body || !state.historyTarget) return;
        body.innerHTML = '';
        body.appendChild(emptyRow(5, 'Loading…'));
        api('/api/panel/network/targets/' + state.historyTarget.id + '/history?' + historyQuery()).then(function (payload) {
            var checks = Array.isArray(payload) ? payload : [];
            body.innerHTML = '';
            if (!checks.length) {
                body.appendChild(emptyRow(5, 'No check history available'));
                return;
            }
            checks.forEach(function (check) {
                var row = el('tr');
                row.appendChild(el('td', null, formatDate(check.checked_at)));
                var statusCell = el('td');
                statusCell.appendChild(statusBadge(check.status));
                row.appendChild(statusCell);
                row.appendChild(el('td', null, formatLatency(check.rtt_ms)));
                row.appendChild(el('td', null, check.status_code === null || check.status_code === undefined ? '-' : check.status_code));
                row.appendChild(el('td', null, check.error_msg || '-'));
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(5, error.status === 403 ? 'No network permission.' : 'Check history is unavailable.'));
        });
    }

    function bind () {
        var add = document.getElementById('network-add-target');
        if (add) add.addEventListener('click', function () { openTarget(null); });
        var form = document.getElementById('network-target-form');
        if (form) form.addEventListener('submit', submitTarget);
        var refresh = document.getElementById('network-refresh');
        if (refresh) refresh.addEventListener('click', loadTargets);
        var filter = document.getElementById('network-filter-type');
        if (filter) filter.addEventListener('change', loadTargets);
        var search = document.getElementById('network-search');
        if (search) search.addEventListener('input', renderTargets);

        [['network-target-close', 'network-target-modal'], ['network-target-cancel', 'network-target-modal'],
         ['network-history-close', 'network-history-modal'], ['network-history-done', 'network-history-modal']].forEach(function (pair) {
            var button = document.getElementById(pair[0]);
            if (button) button.addEventListener('click', function () { closeModal(pair[1]); });
        });
        ['network-target-modal', 'network-history-modal'].forEach(function (id) {
            var modal = document.getElementById(id);
            if (!modal) return;
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeModal(id);
            });
        });
        document.addEventListener('keydown', function (event) {
            if (event.key !== 'Escape') return;
            ['network-target-modal', 'network-history-modal'].forEach(closeModal);
        });

        var historyRefresh = document.getElementById('network-history-refresh');
        if (historyRefresh) historyRefresh.addEventListener('click', loadHistory);
        ['network-history-from', 'network-history-to'].forEach(function (id) {
            var input = document.getElementById(id);
            if (input) input.addEventListener('change', loadHistory);
        });
    }

    bind();
    loadTargets();
})();
