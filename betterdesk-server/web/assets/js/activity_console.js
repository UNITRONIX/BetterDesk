/* BetterDesk Go console — device activity page. */
(function () {
    'use strict';

    var page = document.getElementById('activity-console-page');
    if (!page) return;

    var state = { deviceId: '' };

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

    function emptyRow (colspan, message) {
        var row = el('tr');
        var cell = el('td', null, message);
        cell.colSpan = colspan;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
    }

    function duration (seconds) {
        seconds = Math.max(0, Math.floor(Number(seconds) || 0));
        var hours = Math.floor(seconds / 3600);
        var minutes = Math.floor((seconds % 3600) / 60);
        if (hours > 0) return hours + 'h ' + minutes + 'm';
        if (minutes > 0) return minutes + 'm ' + (seconds % 60) + 's';
        return seconds + 's';
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function rangeQuery () {
        var params = [];
        var from = document.getElementById('activity-from').value;
        var to = document.getElementById('activity-to').value;
        if (from) params.push('from=' + encodeURIComponent(from));
        if (to) params.push('to=' + encodeURIComponent(to));
        return params.length ? '?' + params.join('&') : '';
    }

    function loadSummaries () {
        var body = document.getElementById('activity-summary-body');
        if (!body) return;
        api('/api/panel/activity' + rangeQuery()).then(function (payload) {
            var summaries = (payload && payload.summaries) || [];
            body.innerHTML = '';
            if (!summaries.length) {
                body.appendChild(emptyRow(6, 'No activity reported in this period.'));
                return;
            }
            summaries.forEach(function (summary) {
                var row = el('tr', 'activity-row');
                row.style.cursor = 'pointer';
                row.addEventListener('click', function () { openDevice(summary.device_id, summary.hostname); });
                row.appendChild(el('td', 'cell-primary', summary.hostname || summary.device_id));
                row.appendChild(el('td', null, duration(summary.idle_seconds)));
                row.appendChild(el('td', null, summary.session_count));
                row.appendChild(el('td', null, duration(summary.total_active_secs)));
                row.appendChild(el('td', null, summary.detail_count));
                row.appendChild(el('td', null, formatDate(summary.reported_at)));
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(6, error.status === 403 ? 'No activity permission.' : 'Activity storage is unavailable.'));
        });
    }

    function openDevice (deviceId, hostname) {
        state.deviceId = deviceId;
        var detail = document.getElementById('activity-detail');
        if (!detail) return;
        detail.hidden = false;
        var title = document.getElementById('activity-detail-title');
        if (title) title.textContent = hostname || deviceId;
        var topBody = document.getElementById('activity-top-body');
        var sessionBody = document.getElementById('activity-sessions-body');
        if (topBody) topBody.innerHTML = emptyRow(4, 'Loading…').outerHTML;
        if (sessionBody) sessionBody.innerHTML = emptyRow(4, 'Loading…').outerHTML;
        var query = rangeQuery();
        api('/api/panel/activity/' + encodeURIComponent(deviceId) + '/top' + query).then(function (payload) {
            var apps = (payload && payload.top_apps) || [];
            topBody.innerHTML = '';
            if (!apps.length) {
                topBody.appendChild(emptyRow(4, 'No application data.'));
                return;
            }
            apps.forEach(function (app) {
                var row = el('tr');
                row.appendChild(el('td', 'cell-primary', app.app_name || '-'));
                row.appendChild(el('td', null, app.category || '-'));
                row.appendChild(el('td', null, duration(app.total_secs)));
                row.appendChild(el('td', null, app.session_count));
                topBody.appendChild(row);
            });
        }).catch(function () {
            topBody.innerHTML = '';
            topBody.appendChild(emptyRow(4, 'Could not load top applications.'));
        });
        api('/api/panel/activity/' + encodeURIComponent(deviceId) + query).then(function (payload) {
            var sessions = (payload && payload.sessions) || [];
            sessionBody.innerHTML = '';
            if (!sessions.length) {
                sessionBody.appendChild(emptyRow(4, 'No sessions recorded.'));
                return;
            }
            sessions.slice(0, 50).forEach(function (session) {
                var row = el('tr');
                row.appendChild(el('td', 'cell-primary', session.app_name || '-'));
                row.appendChild(el('td', 'cell-secondary', session.window_title || '-'));
                row.appendChild(el('td', null, formatDate(session.started_at)));
                row.appendChild(el('td', null, duration(session.duration_secs)));
                sessionBody.appendChild(row);
            });
        }).catch(function () {
            sessionBody.innerHTML = '';
            sessionBody.appendChild(emptyRow(4, 'Could not load sessions.'));
        });
    }

    var refresh = document.getElementById('activity-refresh');
    if (refresh) refresh.addEventListener('click', loadSummaries);
    var close = document.getElementById('activity-detail-close');
    if (close) {
        close.addEventListener('click', function () {
            var detail = document.getElementById('activity-detail');
            if (detail) detail.hidden = true;
            state.deviceId = '';
        });
    }

    loadSummaries();
})();
