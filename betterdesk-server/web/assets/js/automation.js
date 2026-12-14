/* BetterDesk Go console — automation page. */
(function () {
    'use strict';

    var page = document.getElementById('automation-page');
    if (!page) return;

    var canWrite = page.getAttribute('data-can-write') === 'true';
    var state = { rules: [], editing: null };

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

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function conditionLabel (type) {
        return ({ cpu_usage: 'CPU usage', memory_usage: 'Memory usage', disk_usage: 'Disk usage', offline_duration: 'Offline duration', idle_duration: 'Idle duration', custom: 'Custom' })[type] || type || '-';
    }

    function operatorLabel (op) {
        return ({ gt: '>', gte: '≥', lt: '<', lte: '≤', eq: '=', neq: '≠' })[op] || op || '';
    }

    function severityBadge (severity) {
        var badge = el('span', 'status-badge');
        badge.classList.add(severity === 'critical' ? 'banned' : severity === 'info' ? 'online' : 'no_signal');
        badge.appendChild(el('span', 'status-dot'));
        badge.appendChild(document.createTextNode(severity || 'warning'));
        return badge;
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

    function loadRules () {
        var body = document.getElementById('automation-rules-body');
        if (!body) return;
        api('/api/panel/automation/rules').then(function (payload) {
            state.rules = (payload && payload.rules) || [];
            body.innerHTML = '';
            if (!state.rules.length) {
                body.appendChild(emptyRow(7, 'No alert rules yet.'));
                return;
            }
            state.rules.forEach(function (rule) {
                var row = el('tr');
                var nameCell = el('td');
                nameCell.appendChild(el('div', 'cell-primary', rule.name || '-'));
                if (rule.description) nameCell.appendChild(el('div', 'cell-secondary', rule.description));
                row.appendChild(nameCell);
                row.appendChild(el('td', null, conditionLabel(rule.condition_type)));
                row.appendChild(el('td', null, operatorLabel(rule.condition_op) + ' ' + rule.condition_value));
                var severityCell = el('td');
                severityCell.appendChild(severityBadge(rule.severity));
                row.appendChild(severityCell);
                row.appendChild(el('td', null, rule.scope_device_id || 'All devices'));
                var enabledCell = el('td');
                var enabled = el('span', 'status-badge ' + (rule.enabled ? 'online' : 'offline'));
                enabled.appendChild(el('span', 'status-dot'));
                enabled.appendChild(document.createTextNode(rule.enabled ? 'Enabled' : 'Disabled'));
                enabledCell.appendChild(enabled);
                row.appendChild(enabledCell);
                var actions = el('td', 'col-actions');
                if (canWrite) {
                    actions.appendChild(actionButton('edit', 'Edit', function () { openModal(rule); }));
                    actions.appendChild(actionButton('delete', 'Delete', function () { removeRule(rule); }));
                }
                row.appendChild(actions);
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(7, error.status === 403 ? 'No automation permission.' : 'Automation storage is unavailable.'));
        });
    }

    function actionButton (icon, label, handler) {
        var button = el('button', 'btn-icon');
        button.type = 'button';
        button.title = label;
        button.setAttribute('aria-label', label);
        var glyph = el('span', 'material-icons', icon);
        button.appendChild(glyph);
        button.addEventListener('click', handler);
        return button;
    }

    function loadAlerts () {
        var body = document.getElementById('automation-alerts-body');
        if (!body) return;
        api('/api/panel/automation/alerts?limit=50').then(function (payload) {
            var alerts = (payload && payload.alerts) || [];
            body.innerHTML = '';
            if (!alerts.length) {
                body.appendChild(emptyRow(6, 'No alerts recorded.'));
                return;
            }
            alerts.forEach(function (alert) {
                var row = el('tr');
                row.appendChild(el('td', null, formatDate(alert.triggered_at)));
                row.appendChild(el('td', null, alert.rule_name || '-'));
                row.appendChild(el('td', null, alert.device_id || '-'));
                var severityCell = el('td');
                severityCell.appendChild(severityBadge(alert.severity));
                row.appendChild(severityCell);
                row.appendChild(el('td', null, alert.message || '-'));
                var actions = el('td', 'col-actions');
                if (!alert.acknowledged) {
                    actions.appendChild(actionButton('done', 'Acknowledge', function () { acknowledge(alert); }));
                } else {
                    actions.appendChild(el('span', 'cell-secondary', 'ack'));
                }
                row.appendChild(actions);
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(6, error.status === 403 ? 'No automation permission.' : 'Alert history is unavailable.'));
        });
    }

    function loadCommands () {
        var body = document.getElementById('automation-commands-body');
        if (!body) return;
        var error = document.getElementById('automation-commands-error');
        if (error) error.hidden = true;
        api('/api/panel/automation/commands?limit=100').then(function (payload) {
            var commands = (payload && payload.commands) || [];
            body.innerHTML = '';
            if (!commands.length) {
                body.appendChild(emptyRow(4, 'No remote commands queued.'));
                return;
            }
            commands.forEach(function (command) {
                var row = el('tr');
                row.appendChild(el('td', null, command.device_id || '-'));
                row.appendChild(el('td', null, command.kind || command.command || '-'));
                var statusCell = el('td');
                statusCell.appendChild(el('span', 'badge ' + (command.status === 'delivered' || command.status === 'applied' ? 'badge-success' : 'badge-muted'),
                    command.status || 'queued'));
                row.appendChild(statusCell);
                row.appendChild(el('td', null, formatDate(command.created_at)));
                body.appendChild(row);
            });
        }).catch(function (err) {
            body.innerHTML = '';
            body.appendChild(emptyRow(4, err.status === 403 ? 'No automation permission.' : 'Remote commands are unavailable.'));
        });
    }

    function removeRule (rule) {
        window.UI.modal.confirm({
            title: 'Delete alert rule',
            message: 'Delete alert rule "' + (rule.name || rule.id) + '"?',
            confirmLabel: 'Delete',
            danger: true
        }).then(function (ok) {
            if (!ok) return;
            return api('/api/panel/automation/rules/' + rule.id, { method: 'DELETE' }).then(function () {
                toast('Rule deleted');
                loadRules();
            }).catch(function (error) {
                toast(error.message || 'Could not delete rule', 'error');
            });
        });
    }

    function acknowledge (alert) {
        api('/api/panel/automation/alerts/' + alert.id + '/ack', { method: 'POST', body: {} }).then(function () {
            toast('Alert acknowledged');
            loadAlerts();
        }).catch(function (error) {
            toast(error.message || 'Could not acknowledge alert', 'error');
        });
    }

    function openModal (rule) {
        var modal = document.getElementById('automation-rule-modal');
        if (!modal) return;
        state.editing = rule || null;
        var title = document.getElementById('automation-rule-title');
        if (title) title.textContent = rule ? 'Edit rule' : 'Add rule';
        document.getElementById('automation-rule-name').value = rule ? rule.name || '' : '';
        document.getElementById('automation-rule-description').value = rule ? rule.description || '' : '';
        document.getElementById('automation-rule-condition').value = rule ? rule.condition_type || 'cpu_usage' : 'cpu_usage';
        document.getElementById('automation-rule-operator').value = rule ? rule.condition_op || 'gt' : 'gt';
        document.getElementById('automation-rule-value').value = rule ? rule.condition_value : 90;
        document.getElementById('automation-rule-severity').value = rule ? rule.severity || 'warning' : 'warning';
        document.getElementById('automation-rule-cooldown').value = rule ? rule.cooldown_secs : 300;
        document.getElementById('automation-rule-scope').value = rule && rule.scope_device_id ? rule.scope_device_id : '';
        document.getElementById('automation-rule-emails').value = rule ? rule.notify_emails || '' : '';
        document.getElementById('automation-rule-enabled').checked = rule ? Boolean(rule.enabled) : true;
        var error = document.getElementById('automation-rule-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        modal.hidden = false;
        modal.classList.add('is-open');
    }

    function closeModal () {
        var modal = document.getElementById('automation-rule-modal');
        if (modal) {
            modal.hidden = true;
            modal.classList.remove('is-open');
        }
        state.editing = null;
    }

    function submitRule (event) {
        event.preventDefault();
        var error = document.getElementById('automation-rule-error');
        var submit = document.getElementById('automation-rule-submit');
        if (error) { error.hidden = true; error.textContent = ''; }
        if (submit) submit.disabled = true;
        var scope = document.getElementById('automation-rule-scope').value.trim();
        var body = {
            name: document.getElementById('automation-rule-name').value.trim(),
            description: document.getElementById('automation-rule-description').value.trim(),
            condition_type: document.getElementById('automation-rule-condition').value,
            condition_op: document.getElementById('automation-rule-operator').value,
            condition_value: parseFloat(document.getElementById('automation-rule-value').value) || 0,
            severity: document.getElementById('automation-rule-severity').value,
            cooldown_secs: parseInt(document.getElementById('automation-rule-cooldown').value, 10) || 0,
            scope_device_id: scope || null,
            notify_emails: document.getElementById('automation-rule-emails').value.trim(),
            enabled: document.getElementById('automation-rule-enabled').checked
        };
        var request = state.editing
            ? api('/api/panel/automation/rules/' + state.editing.id, { method: 'PATCH', body: body })
            : api('/api/panel/automation/rules', { method: 'POST', body: body });
        request.then(function () {
            toast(state.editing ? 'Rule updated' : 'Rule created');
            closeModal();
            loadRules();
        }).catch(function (err) {
            if (error) {
                error.textContent = err.message || 'Could not save rule';
                error.hidden = false;
            }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function bind () {
        var add = document.getElementById('automation-add-rule');
        if (add) add.addEventListener('click', function () { openModal(null); });
        var refresh = document.getElementById('automation-refresh');
        if (refresh) refresh.addEventListener('click', function () { loadRules(); loadAlerts(); });
        var commandsRefresh = document.getElementById('automation-commands-refresh');
        if (commandsRefresh) commandsRefresh.addEventListener('click', loadCommands);
        var close = document.getElementById('automation-rule-close');
        if (close) close.addEventListener('click', closeModal);
        var cancel = document.getElementById('automation-rule-cancel');
        if (cancel) cancel.addEventListener('click', closeModal);
        var form = document.getElementById('automation-rule-form');
        if (form) form.addEventListener('submit', submitRule);
        var modal = document.getElementById('automation-rule-modal');
        if (modal) {
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeModal();
            });
            document.addEventListener('keydown', function (event) {
                if (event.key === 'Escape' && !modal.hidden) closeModal();
            });
        }
    }

    bind();
    loadRules();
    loadAlerts();
    loadCommands();
})();
