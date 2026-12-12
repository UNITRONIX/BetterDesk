/* BetterDesk Go console — security audit page. */
(function () {
    'use strict';

    var page = document.getElementById('security-audit-page');
    if (!page) return;

    function api (path) {
        return fetch(path, {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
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

    function el (tag, className, content) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (content !== undefined && content !== null) node.textContent = String(content);
        return node;
    }

    function emptyRow (message) {
        var row = el('tr');
        var cell = el('td', null, message);
        cell.colSpan = 5;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function detailsText (details) {
        if (!details) return '';
        var parts = [];
        Object.keys(details).forEach(function (key) {
            var value = details[key];
            if (value === undefined || value === null || value === '') return;
            parts.push(key + '=' + value);
        });
        return parts.join(' · ');
    }

    function loadEvents () {
        var body = document.getElementById('audit-events-body');
        var meta = document.getElementById('audit-meta');
        if (!body) return;
        var action = document.getElementById('audit-action').value;
        var limit = document.getElementById('audit-limit').value;
        var query = '?limit=' + encodeURIComponent(limit);
        if (action) query += '&action=' + encodeURIComponent(action);
        api('/api/audit/events' + query).then(function (payload) {
            if (meta) {
                meta.textContent = payload && payload.enabled
                    ? (payload.count + ' shown · ' + payload.total + ' buffered')
                    : 'audit log disabled';
            }
            var events = (payload && payload.events) || [];
            body.innerHTML = '';
            if (!events.length) {
                body.appendChild(emptyRow(payload && payload.enabled ? 'No matching events.' : 'Audit logging is disabled on this server.'));
                return;
            }
            events.forEach(function (event) {
                var row = el('tr');
                row.appendChild(el('td', 'cell-secondary', formatDate(event.timestamp)));
                row.appendChild(el('td', 'cell-primary', String(event.action || '-').replace(/_/g, ' ')));
                row.appendChild(el('td', null, event.actor || '-'));
                row.appendChild(el('td', null, event.target || '-'));
                row.appendChild(el('td', 'cell-secondary', detailsText(event.details) || '-'));
                body.appendChild(row);
            });
        }).catch(function (error) {
            if (meta) meta.textContent = '';
            body.innerHTML = '';
            body.appendChild(emptyRow(error.status === 403 ? 'No audit permission.' : 'Audit log is unavailable.'));
        });
    }

    var refresh = document.getElementById('audit-refresh');
    if (refresh) refresh.addEventListener('click', loadEvents);
    var action = document.getElementById('audit-action');
    if (action) action.addEventListener('change', loadEvents);
    var limit = document.getElementById('audit-limit');
    if (limit) limit.addEventListener('change', loadEvents);

    loadEvents();
})();
