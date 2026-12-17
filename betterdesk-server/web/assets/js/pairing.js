/* BetterDesk Go console — short-code pairing. */
(function () {
    'use strict';

    var page = document.getElementById('pairing-page');
    if (!page) return;
    if (page.getAttribute('data-can-approve') !== 'true') return;

    var catalog = {};
    try {
        catalog = JSON.parse(document.getElementById('pairing-i18n').textContent || '{}') || {};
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
                if (!response.ok || (data && data.success === false)) {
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
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    var countdown = null;
    var currentCode = '';

    function formatRemaining (seconds) {
        if (!isFinite(seconds) || seconds <= 0) return '0:00';
        var minutes = Math.floor(seconds / 60);
        var rest = seconds % 60;
        return minutes + ':' + (rest < 10 ? '0' : '') + rest;
    }

    function renderCode (code) {
        var el = byId('pairing-code');
        if (!el) return;
        currentCode = code || '';
        el.classList.remove('is-expired');
        if (!currentCode) {
            el.textContent = '';
            var empty = document.createElement('span');
            empty.className = 'pairing-code-loading';
            empty.textContent = msg('unavailable', 'No code available');
            el.appendChild(empty);
            return;
        }
        var groups = currentCode.match(/.{1,3}/g) || [currentCode];
        el.textContent = '';
        groups.forEach(function (group, index) {
            if (index) {
                var sep = document.createElement('span');
                sep.className = 'pairing-code-sep';
                sep.textContent = '–';
                sep.setAttribute('aria-hidden', 'true');
                el.appendChild(sep);
            }
            var span = document.createElement('span');
            span.className = 'pairing-code-group';
            span.textContent = group;
            el.appendChild(span);
        });
    }

    function startCountdown (expiresIn) {
        var remaining = Number(expiresIn) || 600;
        var ttl = byId('pairing-code-ttl');
        if (ttl) ttl.textContent = formatRemaining(remaining);
        if (countdown) window.clearInterval(countdown);
        countdown = window.setInterval(function () {
            remaining -= 1;
            if (remaining <= 0) {
                window.clearInterval(countdown);
                countdown = null;
                if (ttl) ttl.textContent = msg('expired', 'Expired');
                var el = byId('pairing-code');
                if (el) el.classList.add('is-expired');
                currentCode = '';
                return;
            }
            if (ttl) ttl.textContent = formatRemaining(remaining);
        }, 1000);
    }

    function isLoopbackHost (value) {
        var host = String(value || '').trim().toLowerCase();
        return host === 'localhost' ||
            host.indexOf('127.') === 0 ||
            host === '::1' ||
            host === '[::1]' ||
            host === '0.0.0.0';
    }

    function renderHost (host) {
        var el = byId('pairing-code-host');
        if (!el) return;
        var rendered = String(el.textContent || '').trim();
        if (rendered && rendered !== '—' && !isLoopbackHost(rendered)) return;
        var fromServer = String(host || '').trim();
        if (fromServer && !isLoopbackHost(fromServer)) {
            el.textContent = fromServer;
            return;
        }
        if (!rendered || rendered === '—') el.textContent = msg('hostUnknown', 'Ask your administrator');
    }

    function generate () {
        var button = byId('pairing-generate');
        if (button) button.disabled = true;
        var labelField = byId('pairing-label');
        var label = labelField ? labelField.value.trim().slice(0, 64) : '';
        api('POST', '/api/pairing/codes', { label: label }).then(function (payload) {
            renderCode(payload.code);
            renderHost(payload.host);
            startCountdown(payload.expires_in);
            var labelOut = byId('pairing-code-label-out');
            if (labelOut) labelOut.textContent = payload.label || '';
            toast(msg('created', 'Pairing code created'), 'success');
            return loadCodes();
        }).catch(function (error) {
            toast(msg('createFailed', 'Could not create a pairing code') + ': ' + error.message, 'error');
        }).then(function () {
            if (button) button.disabled = false;
        });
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

    function formatCreatedBy (value) {
        var raw = String(value || '').trim();
        if (!raw) return '—';
        if (raw === 'apikey:console-bridge') return msg('actorConsole', 'Console');
        if (raw.toLowerCase().indexOf('apikey:') === 0) {
            var name = raw.slice('apikey:'.length).trim() || 'API';
            return msg('actorApiKey', 'API key: {{name}}').replace(/\{\{\s*name\s*\}\}/g, name);
        }
        return raw;
    }

    function emptyRow (text) {
        var row = document.createElement('tr');
        var cell = document.createElement('td');
        cell.colSpan = 5;
        cell.className = 'pairing-muted';
        cell.textContent = text;
        row.appendChild(cell);
        return row;
    }

    function loadCodes () {
        var tbody = byId('pairing-tbody');
        if (!tbody) return Promise.resolve();
        return api('GET', '/api/pairing/codes').then(function (payload) {
            var codes = payload.codes || [];
            tbody.textContent = '';
            if (!codes.length) {
                tbody.appendChild(emptyRow(msg('empty', 'No active codes')));
                return;
            }
            codes.forEach(function (item) {
                var row = document.createElement('tr');
                [item.label || '—', formatDate(item.created_at), formatDate(item.expires_at), formatCreatedBy(item.created_by)].forEach(function (value) {
                    var cell = document.createElement('td');
                    cell.textContent = value;
                    row.appendChild(cell);
                });
                var actions = document.createElement('td');
                actions.className = 'col-actions';
                var revoke = document.createElement('button');
                revoke.type = 'button';
                revoke.className = 'btn btn-secondary btn-sm';
                revoke.textContent = msg('revoke', 'Revoke');
                revoke.addEventListener('click', function () { revokeCode(item.id); });
                actions.appendChild(revoke);
                row.appendChild(actions);
                tbody.appendChild(row);
            });
        }).catch(function (error) {
            tbody.textContent = '';
            tbody.appendChild(emptyRow(error.message));
        });
    }

    function revokeCode (id) {
        if (!id) return;
        api('DELETE', '/api/pairing/codes/' + encodeURIComponent(id)).then(function () {
            toast(msg('revoked', 'Pairing code revoked'), 'success');
            return loadCodes();
        }).catch(function (error) {
            toast(msg('revokeFailed', 'Could not revoke the code') + ': ' + error.message, 'error');
        });
    }

    function copyCode () {
        var text = currentCode || '';
        if (!text) {
            toast(msg('copyFailed', 'Select the code and copy it manually'), 'warning');
            return;
        }
        if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(text).then(function () {
                toast(msg('copied', 'Code copied'), 'success');
            }).catch(function () {
                toast(msg('copyFailed', 'Select the code and copy it manually'), 'warning');
            });
            return;
        }
        toast(msg('copyFailed', 'Select the code and copy it manually'), 'warning');
    }

    byId('pairing-generate').addEventListener('click', generate);
    byId('pairing-refresh').addEventListener('click', loadCodes);
    byId('pairing-copy').addEventListener('click', copyCode);

    generate();
    loadCodes();
})();
