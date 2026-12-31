/* BetterDesk Go console — organization policies. */
(function () {
    'use strict';

    var root = document.getElementById('policies-page');
    if (!root) return;

    var catalog = {};
    try {
        catalog = JSON.parse(document.getElementById('policies-i18n').textContent || '{}') || {};
    } catch (e) { catalog = {}; }

    function msg (key, fallback) {
        return catalog[key] || fallback;
    }

    function byId (id) {
        return document.getElementById(id);
    }

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (method, path, body) {
        var options = { method: method, credentials: 'same-origin', headers: { 'Accept': 'application/json' } };
        if (method !== 'GET' && method !== 'HEAD') options.headers['X-CSRF-Token'] = csrf();
        if (body !== undefined) {
            options.headers['Content-Type'] = 'application/json';
            options.body = JSON.stringify(body);
        }
        return fetch(path, options).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return data || {};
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
        window.setTimeout(function () { item.remove(); }, 3800);
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text !== undefined && text !== null) node.textContent = String(text);
        return node;
    }

    function formatDate (value) {
        if (!value) return '—';
        var date = new Date(value);
        if (isNaN(date.getTime())) return '—';
        try {
            var lang = (window.BetterDesk && window.BetterDesk.lang) || undefined;
            return date.toLocaleString(lang, {
                year: 'numeric', month: 'short', day: 'numeric',
                hour: '2-digit', minute: '2-digit'
            });
        } catch (e) {
            return '—';
        }
    }

    function getVal (id) {
        var node = byId(id);
        return node ? node.value : '';
    }

    function setVal (id, value) {
        var node = byId(id);
        if (node) node.value = value;
    }

    function isChecked (id) {
        var node = byId(id);
        return node ? !!node.checked : false;
    }

    function setChecked (id, value) {
        var node = byId(id);
        if (node) node.checked = !!value;
    }

    var orgSelect = byId('policies-org-select');
    var sections = byId('policies-sections');
    var auditList = byId('policies-audit-list');
    var deviceSelect = byId('policies-device-select');
    var effectiveStatus = byId('policies-effective-status');
    var effectiveOutput = byId('policies-effective-output');
    var effectiveLoad = byId('policies-effective-load');
    var currentOrg = '';

    // ------------------------------------------------------------------
    //  Organizations
    // ------------------------------------------------------------------
    function loadOrganizations () {
        return api('GET', '/api/org').then(function (payload) {
            var orgs = (payload && payload.organizations) || [];
            orgs.forEach(function (org) {
                var option = document.createElement('option');
                option.value = org.id;
                option.textContent = org.name || org.slug || org.id;
                orgSelect.appendChild(option);
            });
            selectRequestedOrg();
        }).catch(function (error) {
            toast(msg('loadFailed', 'Failed to load policies') + ': ' + error.message, 'error');
        });
    }

    function requestedOrgId () {
        var fromAttr = String(root.getAttribute('data-org-id') || '').trim();
        if (fromAttr) return fromAttr;
        try {
            return String(new URLSearchParams(window.location.search).get('org') || '').trim();
        } catch (_) {
            return '';
        }
    }

    function selectRequestedOrg () {
        var target = requestedOrgId();
        if (!target) return;
        var found = Array.prototype.some.call(orgSelect.options, function (option) {
            return option.value === target;
        });
        if (!found) return;
        orgSelect.value = target;
        onOrgChange();
    }

    function onOrgChange () {
        currentOrg = String(orgSelect.value || '').trim();
        effectiveOutput.hidden = true;
        effectiveOutput.textContent = '';
        if (effectiveStatus) effectiveStatus.textContent = '';
        if (!currentOrg) {
            sections.hidden = true;
            return;
        }
        sections.hidden = false;
        loadPolicy();
        loadAudit();
        loadDevices();
    }

    // ------------------------------------------------------------------
    //  Policy fetch and forms
    // ------------------------------------------------------------------
    function loadPolicy () {
        var orgId = currentOrg;
        if (!orgId) return;
        api('GET', '/api/org/' + encodeURIComponent(orgId) + '/policy').then(function (payload) {
            if (orgId !== currentOrg) return;
            populateForms(payload || {});
        }).catch(function (error) {
            toast(msg('loadFailed', 'Failed to load policies') + ': ' + error.message, 'error');
        });
    }

    function setBadge (id, section) {
        var badge = byId(id);
        if (!badge) return;
        var hasData = section && Object.keys(section).length > 0;
        badge.textContent = hasData ? msg('configured', 'Configured') : '—';
        badge.className = 'policy-status-badge' + (hasData ? ' configured' : '');
    }

    function populateForms (data) {
        var connection = data.connection || {};
        setVal('pol-connection-mode', connection.mode || 'attended');
        setVal('pol-max-session', connection.max_session_duration || 480);
        setVal('pol-idle-lock', connection.idle_lock_timeout || 15);
        setVal('pol-wallpaper', connection.wallpaper || 'show');
        setBadge('conn-status', connection);

        var features = data.features || {};
        setChecked('pol-file-transfer', features.allow_file_transfer !== false);
        setChecked('pol-clipboard', features.allow_clipboard !== false);
        setChecked('pol-audio', !!features.allow_audio);
        setChecked('pol-recording', features.allow_recording !== false);
        setBadge('feat-status', features);

        var security = data.security || {};
        setChecked('pol-require-2fa', security.require_2fa !== false);
        setVal('pol-pass-min', security.password_min_length || 12);
        setChecked('pol-pass-special', security.password_require_special !== false);
        setVal('pol-pass-age', security.password_max_age_days || 90);
        setVal('pol-allowed-ops', (security.allowed_operators || []).join(', '));
        setBadge('sec-status', security);

        var network = data.network || {};
        setChecked('pol-block-p2p', !!network.block_direct_p2p);
        setVal('pol-relay-servers', (network.allowed_relay_servers || []).join('\n'));
        setVal('pol-ip-allowlist', (network.ip_allowlist || []).join('\n'));
        setBadge('net-status', network);

        var update = data.update || {};
        setChecked('pol-auto-update', update.auto_update !== false);
        setVal('pol-update-channel', update.channel || 'stable');
        setBadge('upd-status', update);
    }

    // ------------------------------------------------------------------
    //  Save section
    // ------------------------------------------------------------------
    function buildSectionBody (section) {
        switch (section) {
        case 'connection':
            return {
                mode: getVal('pol-connection-mode'),
                max_session_duration: parseInt(getVal('pol-max-session'), 10) || 480,
                idle_lock_timeout: parseInt(getVal('pol-idle-lock'), 10) || 15,
                wallpaper: getVal('pol-wallpaper')
            };
        case 'features':
            return {
                allow_file_transfer: isChecked('pol-file-transfer'),
                allow_clipboard: isChecked('pol-clipboard'),
                allow_audio: isChecked('pol-audio'),
                allow_recording: isChecked('pol-recording')
            };
        case 'security':
            return {
                require_2fa: isChecked('pol-require-2fa'),
                password_min_length: parseInt(getVal('pol-pass-min'), 10) || 12,
                password_require_special: isChecked('pol-pass-special'),
                password_max_age_days: parseInt(getVal('pol-pass-age'), 10) || 0,
                allowed_operators: getVal('pol-allowed-ops').split(',').map(function (value) {
                    return value.trim();
                }).filter(Boolean)
            };
        case 'network':
            return {
                block_direct_p2p: isChecked('pol-block-p2p'),
                allowed_relay_servers: getVal('pol-relay-servers').split('\n').map(function (value) {
                    return value.trim();
                }).filter(Boolean),
                ip_allowlist: getVal('pol-ip-allowlist').split('\n').map(function (value) {
                    return value.trim();
                }).filter(Boolean)
            };
        case 'update':
            return {
                auto_update: isChecked('pol-auto-update'),
                channel: getVal('pol-update-channel')
            };
        default:
            return null;
        }
    }

    function saveSection (section) {
        if (!currentOrg) return;
        var body = buildSectionBody(section);
        if (!body) return;
        api('PUT', '/api/org/' + encodeURIComponent(currentOrg) + '/policy/' + encodeURIComponent(section), body).then(function () {
            toast(msg('saveSuccess', 'Policy saved successfully'), 'success');
            loadPolicy();
            loadAudit();
        }).catch(function (error) {
            toast(msg('saveFailed', 'Failed to save policy') + ': ' + error.message, 'error');
        });
    }

    // ------------------------------------------------------------------
    //  Audit log
    // ------------------------------------------------------------------
    function loadAudit () {
        var orgId = currentOrg;
        if (!orgId || !auditList) return;
        api('GET', '/api/org/' + encodeURIComponent(orgId) + '/policy/audit').then(function (payload) {
            if (orgId !== currentOrg) return;
            var entries = (payload && payload.entries) || [];
            auditList.textContent = '';
            if (!entries.length) {
                auditList.appendChild(el('p', 'policy-muted', msg('noAudit', 'No policy changes recorded.')));
                return;
            }
            entries.forEach(function (entry) {
                var row = el('div', 'audit-entry');
                row.appendChild(el('span', 'audit-time', formatDate(entry.timestamp)));
                row.appendChild(el('span', 'audit-actor', entry.actor || '—'));
                var details = entry.details || {};
                row.appendChild(el('span', 'audit-section badge', details.category || entry.action || '—'));
                row.appendChild(el('span', 'audit-detail', details.org_id || ''));
                auditList.appendChild(row);
            });
        }).catch(function () {
            if (orgId !== currentOrg) return;
            auditList.textContent = '';
            auditList.appendChild(el('p', 'policy-muted', msg('selectOrgFirst', 'Select an organization to view policy audit log.')));
        });
    }

    // ------------------------------------------------------------------
    //  Effective policy preview
    // ------------------------------------------------------------------
    function loadDevices () {
        var orgId = currentOrg;
        if (!orgId || !deviceSelect) return;
        deviceSelect.textContent = '';
        var placeholder = document.createElement('option');
        placeholder.value = '';
        placeholder.textContent = '—';
        deviceSelect.appendChild(placeholder);
        if (effectiveStatus) effectiveStatus.textContent = '';
        effectiveOutput.hidden = true;
        effectiveOutput.textContent = '';
        api('GET', '/api/org/' + encodeURIComponent(orgId) + '/devices').then(function (payload) {
            if (orgId !== currentOrg) return;
            var devices = (payload && payload.devices) || [];
            devices.forEach(function (device) {
                var option = document.createElement('option');
                option.value = device.device_id;
                option.textContent = device.device_id + (device.department ? ' — ' + device.department : '');
                deviceSelect.appendChild(option);
            });
            if (!devices.length && effectiveStatus) {
                effectiveStatus.textContent = msg('effectiveNone', 'No devices are assigned to this organization.');
            }
        }).catch(function () {
            if (orgId !== currentOrg || !effectiveStatus) return;
            effectiveStatus.textContent = msg('effectiveNone', 'No devices are assigned to this organization.');
        });
    }

    function previewEffective () {
        if (!currentOrg) return;
        var deviceId = String(deviceSelect.value || '').trim();
        if (!deviceId) return;
        var orgId = currentOrg;
        effectiveOutput.hidden = true;
        if (effectiveStatus) effectiveStatus.textContent = msg('effectiveLoading', 'Loading…');
        api('GET', '/api/org/' + encodeURIComponent(orgId) + '/policy/effective/' + encodeURIComponent(deviceId)).then(function (payload) {
            if (orgId !== currentOrg) return;
            if (effectiveStatus) effectiveStatus.textContent = '';
            effectiveOutput.textContent = JSON.stringify(payload, null, 2);
            effectiveOutput.hidden = false;
        }).catch(function (error) {
            if (orgId !== currentOrg) return;
            if (effectiveStatus) {
                effectiveStatus.textContent = msg('effectiveFailed', 'Failed to load the effective policy') + ': ' + error.message;
            }
        });
    }

    // ------------------------------------------------------------------
    //  Wiring
    // ------------------------------------------------------------------
    if (orgSelect) orgSelect.addEventListener('change', onOrgChange);

    Array.prototype.forEach.call(root.querySelectorAll('.policy-save'), function (button) {
        button.addEventListener('click', function () {
            saveSection(button.getAttribute('data-section'));
        });
    });

    if (effectiveLoad) effectiveLoad.addEventListener('click', previewEffective);
    if (deviceSelect) {
        deviceSelect.addEventListener('change', function () {
            effectiveOutput.hidden = true;
            if (effectiveStatus) effectiveStatus.textContent = '';
        });
    }

    loadOrganizations();
})();
