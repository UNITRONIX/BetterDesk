/* BetterDesk Go console — registrations page. */
(function () {
    'use strict';

    var page = document.getElementById('registrations-page');
    if (!page) return;

    var tbody = document.getElementById('registrations-body');
    var countEl = document.getElementById('registrations-count');
    var searchInput = document.getElementById('registrations-search');
    var refreshBtn = document.getElementById('registrations-refresh');
    var filterButtons = Array.prototype.slice.call(document.querySelectorAll('.filter-btn'));
    var state = { rows: [], status: '' };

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

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function matches (row) {
        if (state.status && row.status !== state.status) return false;
        var query = (searchInput && searchInput.value || '').trim().toLowerCase();
        if (!query) return true;
        return [row.device_id, row.hostname, row.platform, row.ip]
            .filter(Boolean).join(' ').toLowerCase().indexOf(query) !== -1;
    }

    function statusBadge (status) {
        var badge = el('span', 'badge ');
        if (status === 'approved') badge.className += 'badge-success';
        else if (status === 'rejected') badge.className += 'badge-danger';
        else badge.className += 'badge-warning';
        badge.textContent = status;
        return badge;
    }

    function renderRow (row) {
        var tr = el('tr');
        var idCell = el('td');
        idCell.appendChild(el('code', null, row.device_id || '-'));
        tr.appendChild(idCell);
        tr.appendChild(el('td', null, row.hostname || '-'));
        tr.appendChild(el('td', 'col-platform', row.platform || '-'));
        tr.appendChild(el('td', null, row.ip || '-'));
        tr.appendChild(el('td', 'col-version', row.version || '-'));
        var statusCell = el('td', 'col-status');
        statusCell.appendChild(statusBadge(row.status));
        tr.appendChild(statusCell);
        var when = row.status === 'pending' ? row.created_at : row.decided_at;
        tr.appendChild(el('td', 'col-requested', formatDate(when)));

        var actions = el('td', 'col-actions');
        if (row.status === 'pending') {
            var approve = el('button', 'btn btn-primary btn-sm');
            approve.type = 'button';
            approve.appendChild(icon('check'));
            approve.appendChild(document.createTextNode(' Approve'));
            approve.addEventListener('click', function () {
                if (!window.confirm('Approve device ' + row.device_id + '?')) return;
                act(row, '/api/enrollment/approve/' + encodeURIComponent(row.device_id), 'Device approved');
            });
            var reject = el('button', 'btn btn-secondary btn-sm');
            reject.type = 'button';
            reject.appendChild(icon('close'));
            reject.appendChild(document.createTextNode(' Reject'));
            reject.addEventListener('click', function () {
                if (!window.confirm('Reject device ' + row.device_id + '?')) return;
                act(row, '/api/enrollment/reject/' + encodeURIComponent(row.device_id), 'Device rejected', { ban: false });
            });
            actions.appendChild(approve);
            actions.appendChild(reject);
        } else {
            actions.appendChild(el('span', 'form-hint', row.actor || '-'));
        }
        tr.appendChild(actions);
        return tr;
    }

    function act (row, path, successMessage, body) {
        return api(path, { method: 'POST', body: body || {} }).then(function () {
            toast(successMessage);
            load();
        }).catch(function (error) {
            toast(error.message || 'Action failed', 'error');
        });
    }

    function render () {
        var rows = state.rows.filter(matches);
        if (countEl) countEl.textContent = String(rows.length);
        tbody.innerHTML = '';
        if (!rows.length) {
            var emptyRow = el('tr', 'empty-row');
            var cell = el('td');
            cell.colSpan = 8;
            var empty = el('div', 'empty-state');
            empty.appendChild(icon('how_to_reg'));
            empty.appendChild(el('p', null, 'No registrations to review.'));
            cell.appendChild(empty);
            emptyRow.appendChild(cell);
            tbody.appendChild(emptyRow);
            return;
        }
        rows.sort(function (a, b) {
            return new Date(b.decided_at || b.created_at || 0) - new Date(a.decided_at || a.created_at || 0);
        }).forEach(function (row) { tbody.appendChild(renderRow(row)); });
    }

    function load () {
        if (refreshBtn) refreshBtn.disabled = true;
        Promise.all([
            api('/api/enrollment/pending'),
            api('/api/enrollment/history?status=approved').catch(function () { return { devices: [] }; }),
            api('/api/enrollment/history?status=rejected').catch(function () { return { devices: [] }; })
        ]).then(function (results) {
            var pending = (results[0] && results[0].devices || []).map(function (device) {
                device.status = 'pending';
                return device;
            });
            var approved = (results[1] && results[1].devices) || [];
            var rejected = (results[2] && results[2].devices) || [];
            state.rows = pending.concat(approved, rejected);
            render();
        }).catch(function (error) {
            tbody.innerHTML = '';
            var row = el('tr');
            var cell = el('td', null, error.status === 403 ? 'No registration permission.' : 'Could not load registrations: ' + error.message);
            cell.colSpan = 8;
            cell.style.textAlign = 'center';
            cell.style.padding = '32px';
            row.appendChild(cell);
            tbody.appendChild(row);
        }).finally(function () {
            if (refreshBtn) refreshBtn.disabled = false;
        });
    }

    filterButtons.forEach(function (button) {
        button.addEventListener('click', function () {
            filterButtons.forEach(function (other) { other.classList.remove('active'); });
            button.classList.add('active');
            state.status = button.getAttribute('data-status') || '';
            render();
        });
    });
    if (searchInput) searchInput.addEventListener('input', render);
    if (refreshBtn) refreshBtn.addEventListener('click', load);

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', load);
    } else {
        load();
    }
})();
