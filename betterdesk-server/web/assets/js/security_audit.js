/* BetterDesk Go console — security audit page. */
(function () {
    'use strict';

    var page = document.getElementById('security-audit-page');
    if (!page) return;

    var activeTab = page.getAttribute('data-active-tab') || 'overview';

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

    function setText (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null ? '—' : String(value);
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

    function checkLabel (id) {
        return ({
            tls_api: 'API TLS',
            api_key_age: 'API key age',
            failed_logins: 'Failed logins',
            no_bans: 'No active bans',
            audit_log: 'Audit log reachable',
            blocklist: 'Blocklist reachable'
        })[id] || id || '-';
    }

    function loadOverview () {
        api('/api/panel/security-audit/overview').then(function (data) {
            var score = typeof data.score === 'number' ? data.score : 0;
            var circle = document.getElementById('score-circle');
            if (circle) {
                var circumference = 2 * Math.PI * 52;
                circle.style.strokeDashoffset = String(circumference - (score / 100) * circumference);
                circle.style.stroke = score >= 80 ? '#3fb950' : score >= 50 ? '#d29922' : '#f85149';
            }
            setText('score-value', score);

            var stats = data.stats || {};
            setText('stat-failed-logins', stats.failed_logins);
            setText('stat-bans', stats.bans);
            setText('stat-api-keys', stats.api_keys);
            setText('stat-old-keys', stats.old_keys);

            var grid = document.getElementById('checks-grid');
            if (grid) {
                grid.innerHTML = '';
                (data.checks || []).forEach(function (check) {
                    var passed = check.pass === true;
                    var card = el('div', 'secaudit-check');
                    card.appendChild(el('span', 'material-icons secaudit-check-icon ' + (passed ? 'pass' : 'fail'),
                        passed ? 'check_circle' : 'error'));
                    card.appendChild(el('span', 'secaudit-check-name', checkLabel(check.id)));
                    var badge = el('span', 'secaudit-check-badge ' + (passed ? 'pass' : 'fail'), passed ? 'Pass' : 'Fail');
                    card.appendChild(badge);
                    grid.appendChild(card);
                });
            }

            var tlsGrid = document.getElementById('tls-grid');
            if (tlsGrid) {
                tlsGrid.innerHTML = '';
                [
                    { label: 'Signal TLS', value: (data.tls || {}).signal },
                    { label: 'Relay TLS', value: (data.tls || {}).relay },
                    { label: 'API TLS', value: (data.tls || {}).api },
                    { label: 'WebSocket Secure', value: (data.tls || {}).wss }
                ].forEach(function (item) {
                    var card = el('div', 'secaudit-tls-card');
                    card.appendChild(el('div', 'tls-label', item.label));
                    var known = typeof item.value === 'boolean';
                    var value = el('div', 'tls-value' + (known ? (item.value ? ' enabled' : ' disabled') : ''),
                        known ? (item.value ? 'Enabled' : 'Disabled') : '—');
                    card.appendChild(value);
                    tlsGrid.appendChild(card);
                });
            }
        }).catch(function (error) {
            setText('score-value', error.status === 403 ? '—' : '!');
        });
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
                var row = el('tr');
                var cell = el('td', 'secaudit-empty', payload && payload.enabled ? 'No matching events.' : 'Audit logging is disabled on this server.');
                cell.colSpan = 5;
                row.appendChild(cell);
                body.appendChild(row);
                return;
            }
            events.forEach(function (event) {
                var row = el('tr');
                row.appendChild(el('td', null, formatDate(event.timestamp)));
                var actionCell = el('td');
                actionCell.appendChild(el('span', 'secaudit-action-badge info', event.action || '-'));
                row.appendChild(actionCell);
                row.appendChild(el('td', null, event.actor || '-'));
                row.appendChild(el('td', null, event.target || '-'));
                row.appendChild(el('td', null, detailsText(event.details) || '-'));
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            var row = el('tr');
            var cell = el('td', 'secaudit-empty', error.status === 403 ? 'No audit permission.' : 'Audit events are unavailable.');
            cell.colSpan = 5;
            row.appendChild(cell);
            body.appendChild(row);
        });
    }

    function loadHardening () {
        var list = document.getElementById('hardening-list');
        if (!list) return;
        api('/api/panel/security-audit/hardening').then(function (payload) {
            var items = (payload && payload.priorities) || [];
            list.innerHTML = '';
            if (!items.length) {
                list.appendChild(el('div', 'secaudit-empty', 'No hardening items available.'));
                return;
            }
            items.forEach(function (item) {
                var card = el('div', 'secaudit-harden-card');
                var status = el('div', 'secaudit-harden-status');
                status.appendChild(el('span', 'material-icons ' + (item.implemented ? 'done' : 'pending'),
                    item.implemented ? 'check_circle' : 'radio_button_unchecked'));
                card.appendChild(status);
                var body = el('div', 'secaudit-harden-body');
                var header = el('div', 'secaudit-harden-header');
                header.appendChild(el('span', 'secaudit-harden-name', item.name || item.id));
                header.appendChild(el('span', 'secaudit-harden-severity ' + (item.severity || 'medium'), String(item.severity || 'medium').toUpperCase()));
                if (item.category) header.appendChild(el('span', 'secaudit-harden-category', item.category));
                body.appendChild(header);
                body.appendChild(el('div', 'secaudit-harden-desc', item.description || ''));
                card.appendChild(body);
                list.appendChild(card);
            });
        }).catch(function (error) {
            list.innerHTML = '';
            list.appendChild(el('div', 'secaudit-empty', error.status === 403 ? 'No audit permission.' : 'Hardening data is unavailable.'));
        });
    }

    function loadVulnerabilities () {
        var summary = document.getElementById('vuln-summary');
        var list = document.getElementById('vuln-list');
        if (!summary || !list) return;
        api('/api/panel/security-audit/vulnerabilities').then(function (data) {
            var counts = data.counts || {};
            summary.innerHTML = '';
            [
                { label: 'Critical', key: 'critical' },
                { label: 'High', key: 'high' },
                { label: 'Medium', key: 'medium' },
                { label: 'Low', key: 'low' },
                { label: 'Total', key: 'total' }
            ].forEach(function (item) {
                var card = el('div', 'secaudit-vuln-card');
                card.appendChild(el('div', 'vuln-count ' + item.key, counts[item.key] || 0));
                card.appendChild(el('div', 'vuln-label', item.label));
                summary.appendChild(card);
            });
            list.innerHTML = '';
            if (data.scan_available === false) {
                list.appendChild(el('div', 'secaudit-empty',
                    'Dependency scans run in CI (govulncheck / npm audit). This server does not run scanners at request time.'));
                return;
            }
            var vulnerabilities = data.vulnerabilities || [];
            if (!vulnerabilities.length) {
                list.appendChild(el('div', 'secaudit-empty', 'No vulnerabilities found.'));
                return;
            }
            vulnerabilities.forEach(function (vulnerability) {
                var item = el('div', 'secaudit-vuln-item');
                var pkg = el('div', 'vuln-pkg', vulnerability.package || vulnerability.name || '-');
                if (vulnerability.severity) {
                    pkg.appendChild(el('span', 'secaudit-harden-severity ' + vulnerability.severity, String(vulnerability.severity).toUpperCase()));
                }
                item.appendChild(pkg);
                item.appendChild(el('div', 'vuln-detail', vulnerability.title || vulnerability.description || ''));
                list.appendChild(item);
            });
        }).catch(function (error) {
            list.innerHTML = '';
            list.appendChild(el('div', 'secaudit-empty', error.status === 403 ? 'No audit permission.' : 'Vulnerability data is unavailable.'));
        });
    }

    function bind () {
        var refresh = document.getElementById('audit-refresh');
        if (refresh) refresh.addEventListener('click', loadEvents);
        var action = document.getElementById('audit-action');
        if (action) action.addEventListener('change', loadEvents);
        var limit = document.getElementById('audit-limit');
        if (limit) limit.addEventListener('change', loadEvents);
    }

    bind();
    if (activeTab === 'events') loadEvents();
    else if (activeTab === 'hardening') loadHardening();
    else if (activeTab === 'vulnerabilities') loadVulnerabilities();
    else loadOverview();
})();
