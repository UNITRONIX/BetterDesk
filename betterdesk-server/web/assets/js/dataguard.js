/* BetterDesk Go console — DataGuard DLP. */
(function () {
    'use strict';

    var page = document.getElementById('dataguard-page');
    if (!page) return;

    var canWrite = page.getAttribute('data-can-write') === 'true';
    var activeTab = page.getAttribute('data-active-tab') || 'policies';
    var state = { policies: [], editing: null };

    var typeLabels = {
        usb: 'USB',
        file_type: 'File Type',
        clipboard: 'Clipboard',
        screen_share: 'Screen Share',
        file_transfer: 'File Transfer'
    };
    var actionLabels = { allow: 'Allow', block: 'Block', log: 'Log Only' };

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

    function emptyRow (colspan, message) {
        var row = el('tr');
        var cell = el('td', null, message);
        cell.colSpan = colspan;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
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

    function actionBadge (action) {
        var key = action || 'log';
        return el('span', 'dataguard-action-badge ' + key, actionLabels[key] || action || '-');
    }

    function typeBadge (type) {
        return el('span', 'dataguard-type-badge', typeLabels[type] || type || '-');
    }

    function loadStats () {
        if (!document.getElementById('dg-stat-total')) return;
        api('/api/panel/dataguard/stats').then(function (data) {
            setText('dg-stat-total', data.total);
            setText('dg-stat-blocked', data.blocked);
            setText('dg-stat-logged', data.logged);
            setText('dg-stat-usb', data.usb_events);
            setText('dg-stat-file', data.file_events);
        }).catch(function (error) {
            setText('dg-stat-total', error.status === 403 ? '—' : '!');
            ['dg-stat-blocked', 'dg-stat-logged', 'dg-stat-usb', 'dg-stat-file'].forEach(function (id) {
                setText(id, '-');
            });
        });
    }

    function loadPolicies () {
        var body = document.getElementById('dataguard-policies-body');
        if (!body) return;
        api('/api/panel/dataguard/policies').then(function (payload) {
            state.policies = Array.isArray(payload) ? payload : [];
            renderPolicies();
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(7, error.status === 403 ? 'No device permission.' : 'DLP policies are unavailable.'));
        });
    }

    function renderPolicies () {
        var body = document.getElementById('dataguard-policies-body');
        if (!body) return;
        var search = (document.getElementById('dataguard-policy-search').value || '').trim().toLowerCase();
        var policies = state.policies.filter(function (policy) {
            if (!search) return true;
            return (policy.name || '').toLowerCase().indexOf(search) >= 0 ||
                (policy.description || '').toLowerCase().indexOf(search) >= 0 ||
                (policy.scope || '').toLowerCase().indexOf(search) >= 0;
        });

        body.innerHTML = '';
        if (!policies.length) {
            body.appendChild(emptyRow(7, 'No DLP policies configured'));
            return;
        }
        policies.forEach(function (policy) {
            var row = el('tr');

            var nameCell = el('td');
            var nameWrap = el('div', 'dataguard-policy-name');
            nameWrap.appendChild(el('span', 'cell-primary', policy.name || '-'));
            if (policy.description) nameWrap.appendChild(el('span', 'dataguard-policy-desc', policy.description));
            nameCell.appendChild(nameWrap);
            row.appendChild(nameCell);

            var typeCell = el('td');
            typeCell.appendChild(typeBadge(policy.policy_type));
            row.appendChild(typeCell);

            var actionCell = el('td');
            actionCell.appendChild(actionBadge(policy.action));
            row.appendChild(actionCell);

            row.appendChild(el('td', null, policy.scope || 'All Devices'));

            var statusCell = el('td');
            statusCell.appendChild(el('span', 'dataguard-pill ' + (policy.enabled ? 'on' : 'off'), policy.enabled ? 'Enabled' : 'Disabled'));
            row.appendChild(statusCell);

            row.appendChild(el('td', null, formatDate(policy.updated_at || policy.created_at)));

            var actions = el('td', 'col-actions');
            if (canWrite) {
                actions.appendChild(actionButton('edit', 'Edit', function () { openPolicy(policy); }));
                actions.appendChild(actionButton('delete', 'Delete', function () { removePolicy(policy); }));
            }
            row.appendChild(actions);
            body.appendChild(row);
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

    function openPolicy (policy) {
        state.editing = policy || null;
        var title = document.getElementById('dataguard-policy-title');
        if (title) title.textContent = policy ? 'Edit Policy' : 'Create Policy';
        document.getElementById('dataguard-form-name').value = policy ? (policy.name || '') : '';
        document.getElementById('dataguard-form-description').value = policy ? (policy.description || '') : '';
        document.getElementById('dataguard-form-type').value = policy ? (policy.policy_type || 'usb') : 'usb';
        document.getElementById('dataguard-form-action').value = policy ? (policy.action || 'log') : 'log';
        document.getElementById('dataguard-form-scope').value = policy ? (policy.scope || '') : '';
        document.getElementById('dataguard-form-enabled').checked = policy ? policy.enabled !== false : true;
        var rules = document.getElementById('dataguard-form-rules');
        rules.value = policy && Array.isArray(policy.rules) && policy.rules.length ? JSON.stringify(policy.rules, null, 2) : '[]';
        var error = document.getElementById('dataguard-form-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        openModal('dataguard-policy-modal');
    }

    function submitPolicy (event) {
        event.preventDefault();
        if (!canWrite) return;
        var error = document.getElementById('dataguard-form-error');
        var submit = document.getElementById('dataguard-policy-submit');
        if (error) { error.hidden = true; error.textContent = ''; }

        var rulesRaw = document.getElementById('dataguard-form-rules').value.trim() || '[]';
        var rules;
        try {
            rules = JSON.parse(rulesRaw);
        } catch (e) {
            if (error) { error.textContent = 'Rules must be valid JSON.'; error.hidden = false; }
            return;
        }
        if (!Array.isArray(rules)) {
            if (error) { error.textContent = 'Rules must be a JSON array.'; error.hidden = false; }
            return;
        }

        if (submit) submit.disabled = true;
        var body = {
            name: document.getElementById('dataguard-form-name').value.trim(),
            description: document.getElementById('dataguard-form-description').value.trim(),
            policy_type: document.getElementById('dataguard-form-type').value,
            action: document.getElementById('dataguard-form-action').value,
            scope: document.getElementById('dataguard-form-scope').value.trim(),
            enabled: document.getElementById('dataguard-form-enabled').checked,
            rules: rules
        };
        var policy = state.editing;
        var request = policy
            ? api('/api/panel/dataguard/policies/' + policy.id, { method: 'PATCH', body: body })
            : api('/api/panel/dataguard/policies', { method: 'POST', body: body });

        request.then(function () {
            toast(policy ? 'Policy updated' : 'Policy created');
            closeModal('dataguard-policy-modal');
            state.editing = null;
            loadPolicies();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not save policy'; error.hidden = false; }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function removePolicy (policy) {
        if (!window.confirm('Delete policy "' + (policy.name || policy.id) + '"?')) return;
        api('/api/panel/dataguard/policies/' + policy.id, { method: 'DELETE' }).then(function () {
            toast('Policy deleted');
            loadPolicies();
        }).catch(function (error) {
            toast(error.message || 'Could not delete policy', 'error');
        });
    }

    function eventQuery () {
        var params = ['limit=200'];
        var device = document.getElementById('dataguard-event-device').value.trim();
        var source = document.getElementById('dataguard-event-source').value;
        var type = document.getElementById('dataguard-event-type').value.trim();
        var from = document.getElementById('dataguard-event-from').value;
        var to = document.getElementById('dataguard-event-to').value;
        if (device) params.push('device_id=' + encodeURIComponent(device));
        if (source) params.push('event_source=' + encodeURIComponent(source));
        if (type) params.push('event_type=' + encodeURIComponent(type));
        if (from) params.push('from=' + encodeURIComponent(from));
        if (to) params.push('to=' + encodeURIComponent(to));
        return params.join('&');
    }

    function loadEvents () {
        var body = document.getElementById('dataguard-events-body');
        if (!body) return;
        api('/api/panel/dataguard/events?' + eventQuery()).then(function (payload) {
            var events = Array.isArray(payload) ? payload : [];
            body.innerHTML = '';
            if (!events.length) {
                body.appendChild(emptyRow(7, 'No DLP events recorded'));
                return;
            }
            events.forEach(function (event) {
                var row = el('tr');
                row.appendChild(el('td', null, formatDate(event.created_at)));
                row.appendChild(el('td', 'cell-primary', event.device_id || '-'));
                row.appendChild(el('td', null, event.event_source || '-'));

                var typeCell = el('td');
                typeCell.appendChild(typeBadge(event.event_type));
                row.appendChild(typeCell);

                row.appendChild(el('td', null, event.policy_name || (event.policy_id ? '#' + event.policy_id : '-')));

                var actionCell = el('td');
                actionCell.appendChild(actionBadge(event.action));
                row.appendChild(actionCell);

                var detail = '';
                if (event.details && typeof event.details === 'object' && Object.keys(event.details).length) {
                    detail = JSON.stringify(event.details);
                }
                var detailCell = el('td');
                detailCell.appendChild(el('span', 'dataguard-detail', detail || '-'));
                row.appendChild(detailCell);

                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(7, error.status === 403 ? 'No audit permission.' : 'DLP events are unavailable.'));
        });
    }

    function bind () {
        var add = document.getElementById('dataguard-add-policy');
        if (add) add.addEventListener('click', function () { openPolicy(null); });
        var form = document.getElementById('dataguard-policy-form');
        if (form) form.addEventListener('submit', submitPolicy);
        [['dataguard-policy-close', 'dataguard-policy-modal'], ['dataguard-policy-cancel', 'dataguard-policy-modal']].forEach(function (pair) {
            var button = document.getElementById(pair[0]);
            if (button) button.addEventListener('click', function () { closeModal(pair[1]); });
        });
        var modal = document.getElementById('dataguard-policy-modal');
        if (modal) {
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeModal('dataguard-policy-modal');
            });
        }
        document.addEventListener('keydown', function (event) {
            if (event.key === 'Escape') closeModal('dataguard-policy-modal');
        });

        var policyRefresh = document.getElementById('dataguard-policies-refresh');
        if (policyRefresh) policyRefresh.addEventListener('click', loadPolicies);
        var policySearch = document.getElementById('dataguard-policy-search');
        if (policySearch) policySearch.addEventListener('input', renderPolicies);

        var eventRefresh = document.getElementById('dataguard-events-refresh');
        if (eventRefresh) eventRefresh.addEventListener('click', loadEvents);
        ['dataguard-event-source', 'dataguard-event-from', 'dataguard-event-to'].forEach(function (id) {
            var control = document.getElementById(id);
            if (control) control.addEventListener('change', loadEvents);
        });
        ['dataguard-event-device', 'dataguard-event-type'].forEach(function (id) {
            var input = document.getElementById(id);
            if (!input) return;
            var timer = null;
            input.addEventListener('input', function () {
                window.clearTimeout(timer);
                timer = window.setTimeout(loadEvents, 300);
            });
        });
    }

    bind();
    loadStats();
    if (activeTab === 'events') loadEvents();
    else loadPolicies();
})();
