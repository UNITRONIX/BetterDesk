/* BetterDesk Go console — agents page (mesh status, browser agents). */
(function () {
    'use strict';

    var page = document.getElementById('agents-page');
    if (!page) return;

    var canEdit = page.getAttribute('data-can-edit') === 'true';

    var msgs = {};
    try {
        msgs = JSON.parse((document.getElementById('agents-i18n') || { textContent: '{}' }).textContent || '{}') || {};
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

    function text (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    /* ── Mesh status ────────────────────────────────────── */

    function loadMeshStatus () {
        return api('/api/mesh/status').then(function (status) {
            status = status || {};
            text('agents-mesh-enabled', status.enabled ? msg('yes', 'Yes') : msg('no', 'No'));
            text('agents-mesh-core', status.core_version);
            text('agents-mesh-online', status.enabled ? (status.agents_online || 0) : '-');
            text('agents-mesh-server-id', status.server_id);
        }).catch(function () {
            text('agents-mesh-enabled', '-');
        });
    }

    /* ── Browser agent enrollments ──────────────────────── */

    function renderEnrollments (items) {
        var body = document.getElementById('agents-browser-body');
        if (!body) return;
        body.innerHTML = '';
        if (!items.length) {
            var row = document.createElement('tr');
            var cell = document.createElement('td');
            cell.colSpan = 5;
            cell.style.textAlign = 'center';
            cell.style.padding = '24px';
            cell.className = 'settings-muted';
            cell.textContent = msg('empty', 'No active enrollment links.');
            row.appendChild(cell);
            body.appendChild(row);
            return;
        }
        items.forEach(function (item) {
            var tr = document.createElement('tr');
            var label = document.createElement('td');
            label.textContent = item.label || item.token_prefix || item.id;
            tr.appendChild(label);
            var created = document.createElement('td');
            created.textContent = formatDate(item.created_at);
            tr.appendChild(created);
            var by = document.createElement('td');
            by.textContent = item.created_by || '-';
            tr.appendChild(by);
            var expires = document.createElement('td');
            expires.textContent = formatDate(item.expires_at);
            tr.appendChild(expires);
            var actions = document.createElement('td');
            if (canEdit) {
                var button = document.createElement('button');
                button.type = 'button';
                button.className = 'btn btn-secondary btn-sm';
                button.textContent = msg('revoke', 'Revoke');
                button.addEventListener('click', function () {
                    if (!window.confirm(msg('confirmRevoke', 'Revoke this enrollment link?'))) return;
                    button.disabled = true;
                    api('/api/browser-agents/enrollments/' + encodeURIComponent(item.id), { method: 'DELETE' })
                        .then(function () {
                            toast(msg('revoked', 'Enrollment revoked'), 'success');
                            return loadEnrollments();
                        })
                        .catch(function (error) {
                            toast(error.message || String(error), 'error');
                            button.disabled = false;
                        });
                });
                actions.appendChild(button);
            }
            tr.appendChild(actions);
            body.appendChild(tr);
        });
    }

    function loadEnrollments () {
        return api('/api/browser-agents/enrollments').then(function (payload) {
            renderEnrollments((payload && payload.enrollments) || []);
        }).catch(function (error) {
            renderEnrollments([]);
            if (error.status !== 403) {
                toast(error.message || msg('loadFailed', 'Could not load agent data.'), 'error');
            }
        });
    }

    function bindEnrollForm () {
        var form = document.getElementById('agents-enroll-form');
        if (!form) return;
        form.addEventListener('submit', function (event) {
            event.preventDefault();
            var label = (document.getElementById('agents-enroll-label').value || '').trim();
            var ttl = parseInt(document.getElementById('agents-enroll-ttl').value, 10) || 60;
            var errorNode = document.getElementById('agents-enroll-error');
            var resultNode = document.getElementById('agents-enroll-result');
            if (errorNode) { errorNode.hidden = true; errorNode.textContent = ''; }
            if (!label) {
                if (errorNode) {
                    errorNode.textContent = msg('labelRequired', 'Enter a label for the enrollment link.');
                    errorNode.hidden = false;
                }
                return;
            }
            api('/api/browser-agents/enrollments', { method: 'POST', body: { label: label, ttl_minutes: ttl } })
                .then(function (result) {
                    if (resultNode && result && result.path) {
                        var origin = window.location.origin;
                        resultNode.textContent = msg('created', 'Enrollment link created — open it on the target browser:') + ' ' + origin + result.path;
                        resultNode.hidden = false;
                    }
                    document.getElementById('agents-enroll-label').value = '';
                    return loadEnrollments();
                })
                .catch(function (error) {
                    if (errorNode) {
                        errorNode.textContent = error.message || String(error);
                        errorNode.hidden = false;
                    }
                });
        });
    }

    loadMeshStatus();
    loadEnrollments();
    bindEnrollForm();
})();
