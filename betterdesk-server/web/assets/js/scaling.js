/* BetterDesk Go console — scaling, relay inventory and cluster instances. */
(function () {
    'use strict';

    var page = document.getElementById('scaling-page');
    if (!page) return;

    var tab = page.getAttribute('data-tab') || 'overview';
    var canWrite = page.getAttribute('data-can-write') === 'true';
    var canManageAcl = page.getAttribute('data-can-manage') === 'true';
    var I = window.BetterDeskScalingI18n || {};

    var CAPABILITIES = [
        'write_global_config',
        'manage_instances',
        'serve_signal',
        'serve_relay',
        'serve_api',
        'serve_console',
        'run_jobs'
    ];

    var state = {
        relays: [],
        rules: [],
        instances: [],
        meta: {},
        overview: null,
        capacity: null
    };

    function t(key, fallback) {
        var value = I[key];
        return value === undefined || value === null || value === '' ? (fallback || key) : value;
    }

    function csrf() {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api(path, options) {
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
                    error.code = data && data.code;
                    error.data = data;
                    throw error;
                }
                return data;
            });
        });
    }

    function toast(message, kind) {
        if (!message) return;
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');
        item.setAttribute('role', 'status');
        item.textContent = message;
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3600);
    }

    function el(tag, className, content) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (content !== undefined && content !== null) node.textContent = String(content);
        return node;
    }

    function setText(id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function showError(id, message) {
        var node = document.getElementById(id);
        if (!node) return;
        node.textContent = message || '';
        node.hidden = !message;
    }

    function emptyRow(colspan, message) {
        var row = el('tr');
        var cell = el('td', 'scaling-empty', message);
        cell.colSpan = colspan;
        row.appendChild(cell);
        return row;
    }

    function formatDate(value) {
        if (!value) return t('never', 'Never');
        var date = new Date(value);
        if (isNaN(date.getTime()) || date.getFullYear() < 2000) return t('never', 'Never');
        return date.toLocaleString();
    }

    function formatNumber(value, digits) {
        var n = Number(value);
        if (!isFinite(n)) return '0';
        return digits ? n.toFixed(digits) : String(Math.round(n));
    }

    function openModal(id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = false;
        modal.classList.add('open', 'is-open');
    }

    function closeModal(id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = true;
        modal.classList.remove('open', 'is-open');
    }

    document.querySelectorAll('[data-close-modal]').forEach(function (button) {
        button.addEventListener('click', function () {
            closeModal(button.getAttribute('data-close-modal'));
        });
    });

    function iconButton(icon, label, handler, extraClass) {
        var button = el('button', 'btn-icon' + (extraClass ? ' ' + extraClass : ''));
        button.type = 'button';
        button.title = label;
        button.setAttribute('aria-label', label);
        button.appendChild(el('span', 'material-icons', icon));
        button.addEventListener('click', handler);
        return button;
    }

    function reloadCurrentTab() {
        if (tab === 'overview') loadOverview();
        else if (tab === 'instances') loadInstances();
        else if (tab === 'relays') loadRelays();
        else if (tab === 'rules') loadRules();
        else if (tab === 'capacity') loadCapacity();
    }

    function init() {
        var refresh = document.getElementById('scaling-refresh');
        if (refresh) refresh.addEventListener('click', reloadCurrentTab);
        reloadCurrentTab();
        if (tab === 'instances') {
            window.setInterval(function () {
                if (!document.hidden) loadInstances(true);
            }, 15000);
        }
    }

    /* ── Overview ───────────────────────────────────────── */

    function loadOverview() {
        Promise.all([
            api('/api/panel/scaling/overview').then(function (r) { return r.data || {}; }).catch(function () { return null; }),
            loadRelaysData()
        ]).then(function (results) {
            state.overview = results[0];
            var ov = state.overview || {};
            setText('scaling-stat-relays', ov.relay_count !== undefined ? ov.relay_count : state.relays.length);
            if (ov.instances_total !== undefined) {
                setText('scaling-stat-instances', (ov.instances_online || 0) + ' / ' + ov.instances_total);
            } else {
                setText('scaling-stat-instances', '-');
            }
            setText('scaling-stat-devices', ov.devices_total !== undefined ? ov.devices_total : '-');
            var sessions = state.relays.reduce(function (sum, r) { return sum + (Number(r.active_sessions) || 0); }, 0);
            setText('scaling-stat-sessions', state.relays.length ? sessions : '-');
            renderArchDiagram();
            renderRelayHealth();
        });
    }

    function renderArchDiagram() {
        var container = document.getElementById('scaling-arch-diagram');
        if (!container) return;
        container.innerHTML = '';
        if (!state.relays.length) {
            container.appendChild(el('div', 'arch-empty', t('no_relays', 'No relay nodes configured.')));
            return;
        }
        var shown = state.relays.slice(0, 10);
        var width = Math.max(720, shown.length * 150);
        var height = 260;
        var ns = 'http://www.w3.org/2000/svg';

        function svgEl(tag, attrs) {
            var node = document.createElementNS(ns, tag);
            Object.keys(attrs || {}).forEach(function (k) { node.setAttribute(k, attrs[k]); });
            return node;
        }

        var svg = svgEl('svg', { viewBox: '0 0 ' + width + ' ' + height, xmlns: ns });
        var cx = width / 2;
        var masterY = 54;
        var relayY = 176;
        var spacing = Math.min(150, (width - 100) / shown.length);
        var startX = cx - ((shown.length - 1) * spacing) / 2;

        svg.appendChild(svgEl('rect', { x: cx - 78, y: masterY - 22, width: 156, height: 44, rx: 10, fill: 'rgba(88,166,255,.15)', stroke: '#58a6ff', 'stroke-width': 1.5 }));
        var masterText = svgEl('text', { x: cx, y: masterY + 4, 'text-anchor': 'middle', fill: '#58a6ff', 'font-size': '12', 'font-weight': '600' });
        masterText.textContent = t('arch_master', 'Master Server');
        svg.appendChild(masterText);

        shown.forEach(function (relay, index) {
            var rx = startX + index * spacing;
            var status = relay.status || 'unknown';
            var color = status === 'online' ? '#3fb950' : status === 'degraded' ? '#d29922' : '#f85149';
            var fill = status === 'online' ? 'rgba(63,185,80,.1)' : status === 'degraded' ? 'rgba(210,153,34,.1)' : 'rgba(248,81,73,.1)';
            svg.appendChild(svgEl('line', { x1: cx, y1: masterY + 22, x2: rx, y2: relayY - 20, stroke: color, 'stroke-width': 1, 'stroke-dasharray': '4,3', opacity: '.5' }));
            svg.appendChild(svgEl('rect', { x: rx - 62, y: relayY - 20, width: 124, height: 38, rx: 7, fill: fill, stroke: color, 'stroke-width': 1 }));
            svg.appendChild(svgEl('circle', { cx: rx - 46, cy: relayY, r: 4, fill: color }));
            var label = svgEl('text', { x: rx - 36, y: relayY + 4, fill: '#e6edf3', 'font-size': '10', 'font-weight': '500' });
            label.textContent = String(relay.name || relay.id || '').slice(0, 14);
            svg.appendChild(label);
            var devices = svgEl('text', { x: rx, y: relayY + 34, 'text-anchor': 'middle', fill: '#8b949e', 'font-size': '9' });
            devices.textContent = (Number(relay.connected_devices) || 0) + ' ' + t('col_devices', 'Devices').toLowerCase();
            svg.appendChild(devices);
        });
        container.appendChild(svg);
    }

    function renderRelayHealth() {
        var grid = document.getElementById('scaling-relay-health');
        if (!grid) return;
        grid.innerHTML = '';
        if (!state.relays.length) {
            grid.appendChild(el('div', 'scaling-empty', t('no_relays', 'No relay nodes configured.')));
            return;
        }
        state.relays.forEach(function (relay) {
            var card = el('div', 'relay-health-card');
            var header = el('div', 'relay-health-header');
            var nameWrap = el('div', 'relay-health-name');
            var status = relay.status || 'offline';
            nameWrap.appendChild(el('span', 'relay-health-dot ' + status));
            nameWrap.appendChild(document.createTextNode(relay.name || relay.id || '-'));
            header.appendChild(nameWrap);
            header.appendChild(el('div', 'relay-health-location', relay.location || ''));
            card.appendChild(header);

            var metrics = el('div', 'relay-health-metrics');
            var bwPct = relay.max_bandwidth_mbps ? Math.round((Number(relay.bandwidth_mbps) || 0) / relay.max_bandwidth_mbps * 100) : 0;
            var sessPct = relay.max_sessions ? Math.round((Number(relay.active_sessions) || 0) / relay.max_sessions * 100) : 0;
            metrics.appendChild(metricBar('CPU', Number(relay.cpu) || 0));
            metrics.appendChild(metricBar(t('col_bandwidth', 'Bandwidth'), bwPct));
            metrics.appendChild(metricBar('RAM', Number(relay.memory) || 0));
            metrics.appendChild(metricBar(t('col_sessions', 'Sessions'), sessPct));
            card.appendChild(metrics);
            grid.appendChild(card);
        });
    }

    function metricBar(label, pct) {
        pct = Math.max(0, Math.min(100, Number(pct) || 0));
        var row = el('div', 'relay-metric');
        row.appendChild(el('div', 'relay-metric-label', label));
        var bar = el('div', 'relay-metric-bar');
        var fill = el('div', 'relay-metric-fill' + (pct > 85 ? ' high' : pct > 60 ? ' med' : ''));
        fill.style.width = pct + '%';
        bar.appendChild(fill);
        row.appendChild(bar);
        row.appendChild(el('div', 'relay-metric-value', pct + '%'));
        return row;
    }

    /* ── Relays ─────────────────────────────────────────── */

    function loadRelaysData() {
        return api('/api/panel/scaling/relays').then(function (payload) {
            state.relays = Array.isArray(payload) ? payload : ((payload && payload.data) || []);
            return state.relays;
        }).catch(function () {
            state.relays = [];
            return [];
        });
    }

    function loadRelays() {
        loadRelaysData().then(renderRelays);
    }

    function renderRelays() {
        var body = document.getElementById('scaling-relays-body');
        if (!body) return;
        body.innerHTML = '';
        var query = ((document.getElementById('scaling-relay-search') || {}).value || '').trim().toLowerCase();
        var relays = state.relays.filter(function (relay) {
            if (!query) return true;
            return [relay.name, relay.address, relay.location].some(function (value) {
                return String(value || '').toLowerCase().indexOf(query) >= 0;
            });
        });
        if (!relays.length) {
            body.appendChild(emptyRow(8, t('no_relays', 'No relay nodes configured.')));
            return;
        }
        relays.forEach(function (relay) {
            var row = el('tr');
            var nameCell = el('td');
            nameCell.appendChild(el('strong', null, relay.name || relay.id || '-'));
            row.appendChild(nameCell);
            var addressCell = el('td');
            addressCell.appendChild(el('code', null, relay.address || '-'));
            row.appendChild(addressCell);
            row.appendChild(el('td', null, relay.location || '-'));
            row.appendChild(el('td', null, Number(relay.connected_devices) || 0));
            row.appendChild(el('td', null, (Number(relay.active_sessions) || 0) + (relay.max_sessions ? ' / ' + relay.max_sessions : '')));
            row.appendChild(el('td', null, formatNumber(relay.bandwidth_mbps || 0, 1) + ' Mbps'));
            var statusCell = el('td');
            var status = relay.status || 'offline';
            statusCell.appendChild(el('span', 'scaling-status ' + status, t('status_' + status, status)));
            row.appendChild(statusCell);
            var actions = el('td', 'col-actions');
            if (canWrite) {
                actions.appendChild(iconButton('edit', t('edit', 'Edit'), function () { openRelayModal(relay); }));
                actions.appendChild(iconButton('delete', t('delete', 'Delete'), function () { deleteRelay(relay); }));
            }
            row.appendChild(actions);
            body.appendChild(row);
        });
    }

    function openRelayModal(relay) {
        var editing = relay && relay.id;
        document.getElementById('scaling-relay-modal-title').textContent = editing ?
            (I.relay_edit || t('edit', 'Edit')) : (I.relay_add || 'Add Relay');
        document.getElementById('scaling-relay-id').value = editing ? relay.id : '';
        document.getElementById('scaling-relay-name').value = editing ? (relay.name || '') : '';
        document.getElementById('scaling-relay-address').value = editing ? (relay.address || '') : '';
        document.getElementById('scaling-relay-location').value = editing ? (relay.location || '') : '';
        document.getElementById('scaling-relay-max-sessions').value = editing ? (relay.max_sessions || 50) : 50;
        document.getElementById('scaling-relay-max-bw').value = editing ? (relay.max_bandwidth_mbps || 100) : 100;
        showError('scaling-relay-error', '');
        openModal('scaling-relay-modal');
    }

    function submitRelay(event) {
        event.preventDefault();
        var id = document.getElementById('scaling-relay-id').value;
        var body = {
            name: document.getElementById('scaling-relay-name').value.trim(),
            address: document.getElementById('scaling-relay-address').value.trim(),
            location: document.getElementById('scaling-relay-location').value.trim(),
            max_sessions: parseInt(document.getElementById('scaling-relay-max-sessions').value, 10) || 50,
            max_bandwidth_mbps: parseInt(document.getElementById('scaling-relay-max-bw').value, 10) || 100
        };
        if (!body.name || !body.address) {
            showError('scaling-relay-error', t('relay_name_required', 'Name and address are required.'));
            return;
        }
        var url = id ? '/api/panel/scaling/relays/' + encodeURIComponent(id) : '/api/panel/scaling/relays';
        api(url, { method: id ? 'PUT' : 'POST', body: body }).then(function () {
            closeModal('scaling-relay-modal');
            toast(t('relay_saved', 'Relay node saved.'), 'success');
            loadRelays();
        }).catch(function (error) {
            showError('scaling-relay-error', error.message || t('relay_save_failed', 'Failed to save relay node.'));
        });
    }

    function deleteRelay(relay) {
        if (!window.confirm(t('confirm_relay', 'Are you sure you want to delete this relay node?'))) return;
        api('/api/panel/scaling/relays/' + encodeURIComponent(relay.id), { method: 'DELETE' }).then(function () {
            toast(t('relay_deleted', 'Relay node deleted.'), 'success');
            loadRelays();
        }).catch(function (error) {
            toast(error.message || t('relay_delete_failed', 'Failed to delete relay node.'), 'error');
        });
    }

    /* ── Rules ──────────────────────────────────────────── */

    function loadRules() {
        Promise.all([
            api('/api/panel/scaling/rules').then(function (payload) {
                state.rules = Array.isArray(payload) ? payload : ((payload && payload.data) || []);
            }).catch(function () { state.rules = []; }),
            loadRelaysData()
        ]).then(renderRules);
    }

    function renderRules() {
        var body = document.getElementById('scaling-rules-body');
        if (!body) return;
        body.innerHTML = '';
        var rules = state.rules.slice().sort(function (a, b) { return (a.priority || 0) - (b.priority || 0); });
        if (!rules.length) {
            body.appendChild(emptyRow(7, t('no_rules', 'No assignment rules.')));
            return;
        }
        var relayNames = {};
        state.relays.forEach(function (relay) { relayNames[relay.id] = relay.name || relay.id; });
        rules.forEach(function (rule) {
            var row = el('tr');
            row.appendChild(el('td', null, rule.priority || 0));
            var nameCell = el('td');
            nameCell.appendChild(el('strong', null, rule.name || rule.id || '-'));
            row.appendChild(nameCell);
            var matchCell = el('td');
            matchCell.appendChild(el('code', null, (rule.match_type || '') + ':' + (rule.match_value || '')));
            row.appendChild(matchCell);
            row.appendChild(el('td', null, relayNames[rule.target_relay] || rule.target_relay || '-'));
            row.appendChild(el('td', null, t('fallback_' + (rule.fallback || 'master'), rule.fallback || 'master')));
            var statusCell = el('td');
            var enabled = rule.enabled !== false;
            statusCell.appendChild(el('span', 'scaling-status ' + (enabled ? 'enabled' : 'disabled'),
                enabled ? t('status_enabled', 'Enabled') : t('status_disabled', 'Disabled')));
            row.appendChild(statusCell);
            var actions = el('td', 'col-actions');
            if (canWrite) {
                actions.appendChild(iconButton('edit', t('edit', 'Edit'), function () { openRuleModal(rule); }));
                actions.appendChild(iconButton('delete', t('delete', 'Delete'), function () { deleteRule(rule); }));
            }
            row.appendChild(actions);
            body.appendChild(row);
        });
    }

    function populateRelaySelect(selected) {
        var select = document.getElementById('scaling-rule-target');
        if (!select) return;
        select.innerHTML = '';
        if (!state.relays.length) {
            var option = el('option', null, '-');
            option.value = '';
            select.appendChild(option);
            return;
        }
        state.relays.forEach(function (relay) {
            var option = el('option', null, relay.name || relay.id);
            option.value = relay.id;
            if (relay.id === selected) option.selected = true;
            select.appendChild(option);
        });
    }

    function openRuleModal(rule) {
        var editing = rule && rule.id;
        document.getElementById('scaling-rule-modal-title').textContent = editing ?
            (I.rule_edit || t('edit', 'Edit')) : (I.rule_add || 'Add Rule');
        document.getElementById('scaling-rule-id').value = editing ? rule.id : '';
        document.getElementById('scaling-rule-name').value = editing ? (rule.name || '') : '';
        document.getElementById('scaling-rule-match-type').value = editing ? (rule.match_type || 'subnet') : 'subnet';
        document.getElementById('scaling-rule-match-value').value = editing ? (rule.match_value || '') : '';
        document.getElementById('scaling-rule-fallback').value = editing ? (rule.fallback || 'master') : 'master';
        document.getElementById('scaling-rule-priority').value = editing ? (rule.priority || 10) : 10;
        populateRelaySelect(editing ? rule.target_relay : '');
        showError('scaling-rule-error', '');
        openModal('scaling-rule-modal');
    }

    function submitRule(event) {
        event.preventDefault();
        var id = document.getElementById('scaling-rule-id').value;
        var existing = id ? state.rules.filter(function (r) { return r.id === id; })[0] : null;
        var body = {
            name: document.getElementById('scaling-rule-name').value.trim(),
            match_type: document.getElementById('scaling-rule-match-type').value,
            match_value: document.getElementById('scaling-rule-match-value').value.trim(),
            target_relay: document.getElementById('scaling-rule-target').value,
            fallback: document.getElementById('scaling-rule-fallback').value,
            priority: parseInt(document.getElementById('scaling-rule-priority').value, 10) || 10,
            enabled: existing ? existing.enabled !== false : true
        };
        if (!body.name || !body.match_value) {
            showError('scaling-rule-error', t('rule_required', 'Rule name and match value are required.'));
            return;
        }
        var url = id ? '/api/panel/scaling/rules/' + encodeURIComponent(id) : '/api/panel/scaling/rules';
        api(url, { method: id ? 'PUT' : 'POST', body: body }).then(function () {
            closeModal('scaling-rule-modal');
            toast(t('rule_saved', 'Rule saved.'), 'success');
            loadRules();
        }).catch(function (error) {
            showError('scaling-rule-error', error.message || t('rule_save_failed', 'Failed to save rule.'));
        });
    }

    function deleteRule(rule) {
        if (!window.confirm(t('confirm_rule', 'Are you sure you want to delete this assignment rule?'))) return;
        api('/api/panel/scaling/rules/' + encodeURIComponent(rule.id), { method: 'DELETE' }).then(function () {
            toast(t('rule_deleted', 'Rule deleted.'), 'success');
            loadRules();
        }).catch(function (error) {
            toast(error.message || t('rule_delete_failed', 'Failed to delete rule.'), 'error');
        });
    }

    /* ── Capacity ───────────────────────────────────────── */

    function loadCapacity() {
        Promise.all([
            api('/api/panel/scaling/capacity').then(function (payload) { return payload.data || payload || {}; }).catch(function () { return {}; }),
            loadRelaysData(),
            api('/api/panel/scaling/overview').then(function (payload) { return payload.data || {}; }).catch(function () { return {}; })
        ]).then(function (results) {
            state.capacity = results[0];
            state.overview = results[2];
            renderCapacity();
        });
    }

    function renderCapacity() {
        var cap = state.capacity || {};
        var ov = state.overview || {};
        var devices = Number(ov.devices_total) || 0;
        var sessions = state.relays.reduce(function (sum, r) { return sum + (Number(r.active_sessions) || 0); }, 0);
        var bandwidth = state.relays.reduce(function (sum, r) { return sum + (Number(r.bandwidth_mbps) || 0); }, 0);
        var maxDevices = Number(cap.max_devices) || 500;
        var maxSessions = Number(cap.max_sessions) || 50;
        var maxBandwidth = Number(cap.max_bandwidth_mbps) || 100;

        var tiersBox = document.getElementById('scaling-capacity-tiers');
        if (tiersBox) {
            tiersBox.innerHTML = '';
            [
                { name: t('cap_tier_devices', 'Device Capacity'), current: devices, max: maxDevices },
                { name: t('cap_tier_sessions', 'Session Capacity'), current: sessions, max: maxSessions },
                { name: t('cap_tier_bandwidth', 'Bandwidth Capacity'), current: bandwidth, max: maxBandwidth }
            ].forEach(function (tier) {
                var pct = tier.max > 0 ? Math.round(tier.current / tier.max * 100) : 0;
                var item = el('div', 'capacity-tier');
                var head = el('div', 'capacity-tier-header');
                head.appendChild(el('span', 'capacity-tier-name', tier.name));
                head.appendChild(el('span', 'capacity-tier-pct', formatNumber(tier.current, 1) + ' / ' + formatNumber(tier.max) + ' (' + pct + '%)'));
                item.appendChild(head);
                var bar = el('div', 'capacity-tier-bar');
                var fill = el('div', 'capacity-tier-fill' + (pct > 85 ? ' crit' : pct > 60 ? ' warn' : ''));
                fill.style.width = Math.min(pct, 100) + '%';
                bar.appendChild(fill);
                item.appendChild(bar);
                tiersBox.appendChild(item);
            });
        }

        var recsBox = document.getElementById('scaling-capacity-recs');
        if (recsBox) {
            recsBox.innerHTML = '';
            var recs = [];
            if (!state.relays.length) recs.push({ type: 'info', icon: 'info', text: t('rec_no_relays', 'No relay nodes configured.') });
            if (maxDevices > 0 && devices / maxDevices > 0.8) recs.push({ type: 'warn', icon: 'warning', text: t('rec_devices_high', 'Device utilization is high.') });
            if (maxSessions > 0 && sessions / maxSessions > 0.8) recs.push({ type: 'crit', icon: 'error', text: t('rec_sessions_high', 'Session capacity is nearing its limit.') });
            state.relays.forEach(function (relay) {
                if ((Number(relay.cpu) || 0) > 80) {
                    recs.push({ type: 'warn', icon: 'warning', text: (relay.name || relay.id) + ': ' + t('rec_cpu_high', 'High CPU usage reported.') });
                }
            });
            if (!recs.length) recs.push({ type: 'info', icon: 'check_circle', text: t('rec_all_good', 'All systems operating within normal parameters.') });
            recs.forEach(function (rec) {
                var row = el('div', 'capacity-rec ' + rec.type);
                row.appendChild(el('span', 'material-icons', rec.icon));
                row.appendChild(el('span', null, rec.text));
                recsBox.appendChild(row);
            });
        }

        var body = document.getElementById('scaling-capacity-body');
        if (body) {
            body.innerHTML = '';
            [
                { config: t('cap_single_sqlite', 'Single Server (SQLite)'), maxDev: 200, maxSess: 30 },
                { config: t('cap_single_pg', 'Single Server (PostgreSQL)'), maxDev: 1000, maxSess: 50 },
                { config: t('cap_master_3', 'Master + 3 Relays'), maxDev: 5000, maxSess: 150 },
                { config: t('cap_master_10', 'Master + 10 Relays'), maxDev: 20000, maxSess: 500 }
            ].forEach(function (tier) {
                var pct = tier.maxDev > 0 ? Math.round(devices / tier.maxDev * 100) : 0;
                var row = el('tr');
                var cfgCell = el('td');
                cfgCell.appendChild(el('strong', null, tier.config));
                row.appendChild(cfgCell);
                row.appendChild(el('td', null, tier.maxDev.toLocaleString()));
                row.appendChild(el('td', null, '~' + tier.maxSess));
                row.appendChild(el('td', null, devices + ' / ' + sessions));
                var utilCell = el('td');
                var bar = el('div', 'capacity-tier-bar capacity-inline-bar');
                var fill = el('div', 'capacity-tier-fill' + (pct > 85 ? ' crit' : pct > 60 ? ' warn' : ''));
                fill.style.width = Math.min(pct, 100) + '%';
                bar.appendChild(fill);
                utilCell.appendChild(bar);
                utilCell.appendChild(el('span', null, ' ' + pct + '%'));
                row.appendChild(utilCell);
                body.appendChild(row);
            });
        }
    }

    /* ── Instances ──────────────────────────────────────── */

    function loadInstances(silent) {
        return loadInstancesData(silent).then(function (ok) {
            if (ok) renderInstances();
        });
    }

    function loadInstancesData(silent) {
        return api('/api/panel/scaling/instances').then(function (payload) {
            state.instances = (payload && payload.data) || [];
            state.meta = (payload && payload.meta) || {};
            return true;
        }).catch(function (error) {
            if (!silent) {
                state.instances = [];
                renderInstancesError(error);
            }
            return false;
        });
    }

    function loadAudit() {
        var body = document.getElementById('scaling-audit-body');
        if (!body) return;
        api('/api/panel/scaling/audit?limit=50').then(function (payload) {
            var entries = (payload && payload.data) || [];
            body.innerHTML = '';
            if (!entries.length) {
                body.appendChild(emptyRow(6, t('audit_empty', 'No cluster management activity recorded yet.')));
                return;
            }
            entries.forEach(function (entry) {
                var row = el('tr');
                row.appendChild(el('td', null, formatDate(entry.timestamp || entry.created_at)));
                row.appendChild(el('td', null, entry.actor || '-'));
                var action = el('td');
                action.appendChild(el('code', null, entry.action || '-'));
                row.appendChild(action);
                row.appendChild(el('td', null, entry.target_instance || '-'));
                row.appendChild(el('td', null, entry.outcome || '-'));
                row.appendChild(el('td', null, entry.details || '-'));
                body.appendChild(row);
            });
        }).catch(function () {
            body.innerHTML = '';
            body.appendChild(emptyRow(6, t('audit_failed', 'Could not load the cluster audit trail.')));
        });
    }

    function renderInstancesError(error) {
        var body = document.getElementById('scaling-instances-body');
        if (!body) return;
        body.innerHTML = '';
        body.appendChild(emptyRow(7, (error && error.message) || t('network_error', 'Could not load scaling data.')));
    }

    function statusLabel(status) {
        return t('status_' + status, status || 'offline');
    }

    function capabilityLabel(cap) {
        return t('cap_' + cap, cap);
    }

    function renderInstances() {
        var meta = state.meta || {};
        var canManage = canManageAcl && meta.can_manage !== false;
        var canEditConfig = canWrite && meta.can_write_global_config !== false && !meta.read_only;
        var banner = document.getElementById('scaling-readonly-banner');
        if (banner) banner.hidden = !meta.read_only;

        setText('scaling-inst-online', meta.online !== undefined ? meta.online : '-');
        setText('scaling-inst-total', meta.total !== undefined ? meta.total : state.instances.length);
        setText('scaling-inst-pending', meta.pending !== undefined ? meta.pending : '-');
        setText('scaling-inst-revoked', meta.revoked !== undefined ? meta.revoked : '-');

        var tokenButton = document.getElementById('scaling-join-token-open');
        if (tokenButton) tokenButton.disabled = !canManage;

        var body = document.getElementById('scaling-instances-body');
        if (!body) return;
        body.innerHTML = '';
        if (!state.instances.length) {
            body.appendChild(emptyRow(7, t('no_instances', 'No server instances registered yet.')));
            loadAudit();
            return;
        }

        state.instances.slice().sort(function (a, b) {
            if (a.is_self && !b.is_self) return -1;
            if (b.is_self && !a.is_self) return 1;
            return String(a.name || a.id).localeCompare(String(b.name || b.id));
        }).forEach(function (inst) {
            var row = el('tr');
            var effective = inst.effective_status || inst.status || 'offline';

            var nameCell = el('td');
            var nameWrap = el('div', 'scaling-instance-name');
            nameWrap.appendChild(el('strong', null, inst.name || inst.id));
            if (inst.is_self) nameWrap.appendChild(el('span', 'scaling-badge self', t('self_badge', 'This instance')));
            if (inst.role === 'primary') nameWrap.appendChild(el('span', 'scaling-badge primary', t('role_primary', 'Primary')));
            if (meta.leader_instance_id && meta.leader_instance_id === inst.id) nameWrap.appendChild(el('span', 'scaling-badge leader', t('leader_badge', 'Leader')));
            nameCell.appendChild(nameWrap);
            nameCell.appendChild(el('span', 'scaling-instance-id', inst.id));
            row.appendChild(nameCell);

            var statusCell = el('td');
            statusCell.appendChild(el('span', 'scaling-status ' + effective, statusLabel(effective)));
            row.appendChild(statusCell);

            row.appendChild(el('td', null, t('role_' + (inst.role || 'member'), inst.role || 'member')));

            var capsCell = el('td');
            var capsWrap = el('div', 'scaling-caps');
            var caps = inst.role === 'primary' ? CAPABILITIES : (inst.capabilities || []);
            caps.forEach(function (cap) {
                capsWrap.appendChild(el('span', 'scaling-cap-chip', capabilityLabel(cap)));
            });
            if (!caps.length) capsWrap.appendChild(el('span', 'scaling-cap-chip', '-'));
            capsCell.appendChild(capsWrap);
            row.appendChild(capsCell);

            var hostCell = el('td');
            hostCell.appendChild(el('span', null, inst.hostname || '-'));
            if (inst.version) hostCell.appendChild(el('span', 'scaling-instance-id', 'v' + inst.version));
            row.appendChild(hostCell);

            row.appendChild(el('td', null, formatDate(inst.last_heartbeat_at)));

            var actions = el('td', 'col-actions');
            var actionWrap = el('div', 'scaling-instance-actions');
            if (canEditConfig && inst.status !== 'revoked') {
                actionWrap.appendChild(iconButton('edit', t('rename', 'Rename'), function () { openRenameModal(inst); }));
            }
            if (canManage && inst.status === 'pending') {
                actionWrap.appendChild(iconButton('check', t('approve', 'Approve'), function () { approveInstance(inst); }));
                actionWrap.appendChild(iconButton('close', t('reject', 'Reject'), function () { rejectInstance(inst); }, 'btn-danger-icon'));
            }
            if (canManage && inst.status === 'active') {
                if (!inst.is_self) {
                    if (inst.role !== 'primary') {
                        actionWrap.appendChild(iconButton('star', t('promote', 'Make primary'), function () { promoteInstance(inst); }));
                    } else {
                        actionWrap.appendChild(iconButton('undo', t('demote', 'Change to member'), function () { demoteInstance(inst); }));
                    }
                    actionWrap.appendChild(iconButton('tune', t('capabilities', 'Capabilities'), function () { openCapabilitiesModal(inst); }));
                    actionWrap.appendChild(iconButton('block', t('revoke', 'Revoke'), function () { openRevokeModal(inst); }, 'btn-danger-icon'));
                }
            }
            actions.appendChild(actionWrap);
            row.appendChild(actions);
            body.appendChild(row);
        });
        loadAudit();
    }

    function reloadInstancesAfterAction() {
        loadInstances(true).then(function () { loadAudit(); });
    }

    function openRenameModal(inst) {
        document.getElementById('scaling-rename-id').value = inst.id;
        document.getElementById('scaling-rename-name').value = inst.name || '';
        showError('scaling-rename-error', '');
        openModal('scaling-rename-modal');
        var input = document.getElementById('scaling-rename-name');
        if (input) input.focus();
    }

    function submitRename(event) {
        event.preventDefault();
        var id = document.getElementById('scaling-rename-id').value;
        var name = document.getElementById('scaling-rename-name').value.trim();
        if (!name) {
            showError('scaling-rename-error', 'Name is required.');
            return;
        }
        api('/api/panel/scaling/instances/' + encodeURIComponent(id), { method: 'PATCH', body: { name: name } }).then(function () {
            closeModal('scaling-rename-modal');
            toast(t('saved', 'Instance renamed.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            showError('scaling-rename-error', error.message || t('action_failed', 'The instance operation failed.'));
        });
    }

    function approveInstance(inst) {
        api('/api/panel/scaling/instances/' + encodeURIComponent(inst.id) + '/approve', { method: 'POST' }).then(function () {
            toast(t('saved', 'Instance approved.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            toast(error.message || t('action_failed', 'The instance operation failed.'), 'error');
        });
    }

    function rejectInstance(inst) {
        if (!window.confirm(t('confirm_reject', 'Reject this pending instance request?'))) return;
        api('/api/panel/scaling/instances/' + encodeURIComponent(inst.id) + '/reject', { method: 'POST' }).then(function () {
            toast(t('saved', 'Instance rejected.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            toast(error.message || t('action_failed', 'The instance operation failed.'), 'error');
        });
    }

    function promoteInstance(inst) {
        if (!window.confirm(t('confirm_promote', 'Make this instance the single primary configuration authority?'))) return;
        api('/api/panel/scaling/instances/' + encodeURIComponent(inst.id) + '/promote', { method: 'POST' }).then(function () {
            toast(t('saved', 'Instance role updated.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            toast(error.message || t('action_failed', 'The instance operation failed.'), 'error');
        });
    }

    function demoteInstance(inst) {
        api('/api/panel/scaling/instances/' + encodeURIComponent(inst.id) + '/role', { method: 'POST', body: { role: 'member' } }).then(function () {
            toast(t('saved', 'Instance role updated.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            toast(error.message || t('action_failed', 'The instance operation failed.'), 'error');
        });
    }

    function openCapabilitiesModal(inst) {
        document.getElementById('scaling-capabilities-id').value = inst.id;
        document.getElementById('scaling-capabilities-title').textContent = t('capabilities', 'Capabilities') + ' — ' + (inst.name || inst.id);
        var primary = inst.role === 'primary';
        var hint = document.getElementById('scaling-capabilities-primary-hint');
        if (hint) hint.hidden = !primary;
        var list = document.getElementById('scaling-capabilities-list');
        list.innerHTML = '';
        var held = {};
        (inst.capabilities || []).forEach(function (cap) { held[cap] = true; });
        CAPABILITIES.forEach(function (cap) {
            var row = el('label', 'scaling-capability-row');
            var checkbox = document.createElement('input');
            checkbox.type = 'checkbox';
            checkbox.setAttribute('data-capability', cap);
            checkbox.checked = primary || held[cap] === true;
            checkbox.disabled = primary;
            row.appendChild(checkbox);
            row.appendChild(el('span', null, capabilityLabel(cap)));
            row.appendChild(el('code', null, cap));
            list.appendChild(row);
        });
        var save = document.getElementById('scaling-capabilities-save');
        if (save) save.disabled = primary;
        showError('scaling-capabilities-error', '');
        openModal('scaling-capabilities-modal');
    }

    function saveCapabilities() {
        var id = document.getElementById('scaling-capabilities-id').value;
        var inst = state.instances.filter(function (item) { return item.id === id; })[0];
        if (!inst) return;
        var current = {};
        (inst.capabilities || []).forEach(function (cap) { current[cap] = true; });
        var changes = [];
        document.querySelectorAll('#scaling-capabilities-list input[data-capability]').forEach(function (checkbox) {
            var cap = checkbox.getAttribute('data-capability');
            var before = current[cap] === true;
            if (checkbox.checked !== before) {
                changes.push({ capability: cap, enabled: checkbox.checked });
            }
        });
        if (!changes.length) {
            closeModal('scaling-capabilities-modal');
            return;
        }
        var chain = Promise.resolve();
        changes.forEach(function (change) {
            chain = chain.then(function () {
                return api('/api/panel/scaling/instances/' + encodeURIComponent(id) + '/capability', {
                    method: 'POST',
                    body: { capability: change.capability, enabled: change.enabled }
                });
            });
        });
        chain.then(function () {
            closeModal('scaling-capabilities-modal');
            toast(t('saved', 'Capabilities updated.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            showError('scaling-capabilities-error', error.message || t('action_failed', 'The instance operation failed.'));
            reloadInstancesAfterAction();
        });
    }

    function openRevokeModal(inst) {
        document.getElementById('scaling-revoke-id').value = inst.id;
        document.getElementById('scaling-revoke-title').textContent = t('revoke', 'Revoke') + ' — ' + (inst.name || inst.id);
        document.getElementById('scaling-revoke-reason').value = '';
        showError('scaling-revoke-error', '');
        openModal('scaling-revoke-modal');
    }

    function submitRevoke(event) {
        event.preventDefault();
        var id = document.getElementById('scaling-revoke-id').value;
        var reason = document.getElementById('scaling-revoke-reason').value.trim();
        if (!reason) {
            showError('scaling-revoke-error', t('reason_required', 'Enter a reason for revocation.'));
            return;
        }
        api('/api/panel/scaling/instances/' + encodeURIComponent(id) + '/revoke', { method: 'POST', body: { reason: reason } }).then(function () {
            closeModal('scaling-revoke-modal');
            toast(t('saved', 'Instance revoked. Its credentials were destroyed.'), 'success');
            reloadInstancesAfterAction();
        }).catch(function (error) {
            showError('scaling-revoke-error', error.message || t('action_failed', 'The instance operation failed.'));
        });
    }

    function openTokenModal() {
        document.getElementById('scaling-token-result').hidden = true;
        document.getElementById('scaling-token-value').textContent = '';
        document.getElementById('scaling-token-expires').textContent = '';
        document.getElementById('scaling-token-ttl').value = 30;
        showError('scaling-token-error', '');
        openModal('scaling-token-modal');
    }

    function createJoinToken() {
        var ttl = parseInt(document.getElementById('scaling-token-ttl').value, 10) || 30;
        api('/api/panel/scaling/join-token', { method: 'POST', body: { ttl_minutes: ttl } }).then(function (payload) {
            var data = (payload && payload.data) || payload || {};
            document.getElementById('scaling-token-value').textContent = data.token || '';
            document.getElementById('scaling-token-expires').textContent = data.expires_at ?
                t('token_expires', 'Expires') + ': ' + formatDate(data.expires_at) : '';
            document.getElementById('scaling-token-result').hidden = false;
            showError('scaling-token-error', '');
        }).catch(function (error) {
            showError('scaling-token-error', error.message || t('action_failed', 'The instance operation failed.'));
        });
    }

    function copyJoinToken() {
        var token = document.getElementById('scaling-token-value').textContent || '';
        if (!token) return;
        if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(token).then(function () { toast(t('copied', 'Copied to clipboard'), 'success'); }).catch(function () {});
        }
    }

    /* ── Wiring ─────────────────────────────────────────── */

    function wire() {
        var relaySearch = document.getElementById('scaling-relay-search');
        if (relaySearch) relaySearch.addEventListener('input', renderRelays);
        var relayAdd = document.getElementById('scaling-relay-add');
        if (relayAdd) {
            if (!canWrite) relayAdd.hidden = true;
            relayAdd.addEventListener('click', function () { openRelayModal(null); });
        }
        var relayForm = document.getElementById('scaling-relay-form');
        if (relayForm) relayForm.addEventListener('submit', submitRelay);
        var relayCancel = document.getElementById('scaling-relay-cancel');
        if (relayCancel) relayCancel.addEventListener('click', function () { closeModal('scaling-relay-modal'); });
        var relayClose = document.getElementById('scaling-relay-modal-close');
        if (relayClose) relayClose.addEventListener('click', function () { closeModal('scaling-relay-modal'); });

        var ruleAdd = document.getElementById('scaling-rule-add');
        if (ruleAdd) {
            if (!canWrite) ruleAdd.hidden = true;
            ruleAdd.addEventListener('click', function () { openRuleModal(null); });
        }
        var ruleForm = document.getElementById('scaling-rule-form');
        if (ruleForm) ruleForm.addEventListener('submit', submitRule);
        var ruleCancel = document.getElementById('scaling-rule-cancel');
        if (ruleCancel) ruleCancel.addEventListener('click', function () { closeModal('scaling-rule-modal'); });
        var ruleClose = document.getElementById('scaling-rule-modal-close');
        if (ruleClose) ruleClose.addEventListener('click', function () { closeModal('scaling-rule-modal'); });

        var renameForm = document.getElementById('scaling-rename-form');
        if (renameForm) renameForm.addEventListener('submit', submitRename);
        var capSave = document.getElementById('scaling-capabilities-save');
        if (capSave) capSave.addEventListener('click', saveCapabilities);
        var revokeForm = document.getElementById('scaling-revoke-form');
        if (revokeForm) revokeForm.addEventListener('submit', submitRevoke);
        var tokenOpen = document.getElementById('scaling-join-token-open');
        if (tokenOpen) tokenOpen.addEventListener('click', openTokenModal);
        var tokenCreate = document.getElementById('scaling-token-create');
        if (tokenCreate) tokenCreate.addEventListener('click', createJoinToken);
        var tokenCopy = document.getElementById('scaling-token-copy');
        if (tokenCopy) tokenCopy.addEventListener('click', copyJoinToken);
    }

    wire();
    init();
})();
