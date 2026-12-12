/* BetterDesk Go console — dashboard page. */
(function () {
    'use strict';

    var KEY_MASK = '••••••••••••••••••••••••';
    var state = { config: null, keyVisible: false, pairTimer: null };

    function $ (id) { return document.getElementById(id); }
    function text (id, value) {
        var el = $(id);
        if (el) el.textContent = value;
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
        var host = $('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');
        item.setAttribute('role', 'status');
        item.textContent = message;
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function copy (value) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
            return navigator.clipboard.writeText(value);
        }
        var area = document.createElement('textarea');
        area.value = value;
        document.body.appendChild(area);
        area.select();
        try { document.execCommand('copy'); } finally { area.remove(); }
        return Promise.resolve();
    }

    function uptime (seconds) {
        seconds = Number(seconds) || 0;
        var d = Math.floor(seconds / 86400);
        var h = Math.floor((seconds % 86400) / 3600);
        var m = Math.floor((seconds % 3600) / 60);
        if (d > 0) return d + 'd ' + h + 'h';
        if (h > 0) return h + 'h ' + m + 'm';
        return m + 'm';
    }

    function ago (timestamp) {
        var then = new Date(timestamp).getTime();
        if (!then) return '';
        var secs = Math.floor((Date.now() - then) / 1000);
        if (secs < 60) return 'now';
        if (secs < 3600) return Math.floor(secs / 60) + 'm';
        if (secs < 86400) return Math.floor(secs / 3600) + 'h';
        return Math.floor(secs / 86400) + 'd';
    }

    function greeting () {
        var hour = new Date().getHours();
        var key = hour < 6 ? 'dashboard.greeting_night' : hour < 12 ? 'dashboard.greeting_morning' : hour < 18 ? 'dashboard.greeting_afternoon' : 'dashboard.greeting_evening';
        var el = $('welcome-greeting-text');
        if (!el) return;
        var value = el.getAttribute('data-' + key.replace(/[._]/g, '-')) || el.getAttribute('data-greeting') || '';
        var name = (window.BetterDesk && window.BetterDesk.user && window.BetterDesk.user.username) || 'Admin';
        el.textContent = (value || key).replace('{name}', name);
    }

    function initTip () {
        var tip = $('welcome-tip');
        var textEl = $('tip-text');
        var dismiss = $('tip-dismiss');
        if (!tip || !textEl) return;
        try {
            if (localStorage.getItem('bd_tip_dismissed') === new Date().toDateString()) {
                tip.style.display = 'none';
                return;
            }
        } catch (e) { /* ignore */ }
        textEl.textContent = tip.getAttribute('data-tip') || '';
        if (dismiss) {
            dismiss.addEventListener('click', function () {
                tip.style.display = 'none';
                try { localStorage.setItem('bd_tip_dismissed', new Date().toDateString()); } catch (e) { /* ignore */ }
            });
        }
    }

    function statusNode (id, running) {
        var el = $(id);
        if (!el) return;
        el.classList.remove('running', 'stopped', 'unknown');
        el.classList.add(running ? 'running' : 'stopped');
        var label = el.querySelector('.status-text');
        if (label) label.textContent = running ? 'Running' : 'Stopped';
    }

    function renderDashboard (data) {
        var devices = data.devices || {};
        text('stat-total', devices.total || 0);
        text('stat-online', devices.online || 0);
        text('stat-banned', devices.banned || 0);
        text('stat-connections', devices.offline || 0);
        text('stat-uptime', uptime((data.server || {}).uptime_seconds));

        var ports = data.ports || {};
        text('hbbs-port', ports.signal || '-');
        text('nat-port', ports.nat || '-');
        text('ws-signal-port', ports.ws_signal || '-');
        text('api-port', ports.api || '-');
        text('hbbr-port', ports.relay || '-');
        text('ws-relay-port', ports.ws_relay || '-');
        text('console-port', ports.console || '-');
        text('client-api-port', ports.client_api || '-');
        statusNode('hbbs-status', (data.server || {}).status === 'ok');
        statusNode('hbbr-status', (data.server || {}).status === 'ok');

        var config = data.client_config || {};
        state.config = {
            host: config.host || '',
            server_id: config.server_id || config.host || '',
            relay_server: config.relay_server || '',
            api_url: config.api_url || '',
            public_key: data.public_key || ''
        };
        text('betterdesk-server-url', state.config.host || '-');
        text('client-config-server-id', state.config.server_id || '-');
        text('client-config-relay-server', state.config.relay_server || '-');
        text('client-config-api-url', state.config.api_url || '-');
        var keyEl = $('client-config-public-key');
        if (keyEl) {
            if (state.config.public_key) {
                keyEl.dataset.raw = state.config.public_key;
                keyEl.textContent = KEY_MASK;
                keyEl.classList.add('is-masked');
            } else {
                keyEl.textContent = '-';
                keyEl.classList.remove('is-masked');
            }
        }
        var hostInput = $('dashboard-pair-code-host');
        if (hostInput && !hostInput.value) hostInput.value = state.config.host || '';
    }

    function loadActivity () {
        var host = $('activity-feed');
        if (!host) return;
        api('/api/audit/events?limit=8').then(function (payload) {
            var events = (payload && payload.events) || [];
            if (!events.length) {
                host.innerHTML = '<div class="activity-empty"><p>No recent activity.</p></div>';
                return;
            }
            host.innerHTML = '';
            events.forEach(function (event) {
                var row = document.createElement('div');
                row.className = 'activity-item';
                var icon = document.createElement('div');
                icon.className = 'activity-icon';
                var glyph = document.createElement('span');
                glyph.className = 'material-icons';
                glyph.textContent = 'history';
                icon.appendChild(glyph);
                var content = document.createElement('div');
                content.className = 'activity-content';
                var title = document.createElement('div');
                title.className = 'activity-title';
                title.textContent = String(event.action || 'event').replace(/_/g, ' ');
                var meta = document.createElement('div');
                meta.className = 'activity-meta';
                meta.textContent = [event.actor, event.target].filter(Boolean).join(' · ');
                var time = document.createElement('div');
                time.className = 'activity-time';
                time.textContent = ago(event.timestamp);
                content.appendChild(title);
                if (meta.textContent) content.appendChild(meta);
                content.appendChild(time);
                row.appendChild(icon);
                row.appendChild(content);
                host.appendChild(row);
            });
        }).catch(function (error) {
            host.innerHTML = '<div class="activity-empty"><p>' + (error.status === 403 ? 'No audit permission.' : 'Activity unavailable.') + '</p></div>';
        });
    }

    function initCopies () {
        Array.prototype.slice.call(document.querySelectorAll('[data-copy-target]')).forEach(function (button) {
            button.addEventListener('click', function () {
                var target = $(button.getAttribute('data-copy-target'));
                if (!target) return;
                var value = target.dataset.raw || target.textContent.trim();
                if (!value || value === KEY_MASK) value = state.config ? state.config.public_key : '';
                copy(value).then(function () { toast('Copied'); });
            });
        });

        var all = $('copy-client-config-btn');
        if (all) {
            all.addEventListener('click', function () {
                if (!state.config) return;
                var lines = [
                    'server: ' + state.config.server_id,
                    'relay: ' + state.config.relay_server,
                    'api: ' + state.config.api_url,
                    'key: ' + state.config.public_key
                ];
                copy(lines.join('\n')).then(function () { toast('Copied'); });
            });
        }

        var deploy = $('copy-deploy-string-btn');
        if (deploy) {
            deploy.addEventListener('click', function () {
                if (!state.config) return;
                var payload = {
                    host: state.config.server_id,
                    relay: state.config.relay_server,
                    api: state.config.api_url,
                    key: state.config.public_key
                };
                var encoded = btoa(unescape(encodeURIComponent(JSON.stringify(payload))));
                copy(encoded).then(function () { toast('Copied'); });
            });
        }

        var reveal = $('client-config-key-reveal');
        if (reveal) {
            reveal.addEventListener('click', function () {
                var el = $('client-config-public-key');
                if (!el || !state.config || !state.config.public_key) return;
                state.keyVisible = !state.keyVisible;
                el.textContent = state.keyVisible ? state.config.public_key : KEY_MASK;
                el.classList.toggle('is-masked', !state.keyVisible);
                reveal.setAttribute('aria-pressed', state.keyVisible ? 'true' : 'false');
            });
        }
    }

    function pairStatus (message, isError) {
        var el = $('dashboard-pair-code-status');
        if (!el) return;
        el.textContent = message || '';
        el.classList.toggle('is-error', Boolean(isError));
    }

    function openPairModal () {
        var modal = $('dashboard-pair-code-modal');
        if (!modal) return;
        modal.hidden = false;
        modal.classList.add('is-open');
        var hostInput = $('dashboard-pair-code-host');
        if (hostInput && !hostInput.value && state.config) hostInput.value = state.config.host || '';
    }

    function closePairModal () {
        var modal = $('dashboard-pair-code-modal');
        if (modal) {
            modal.hidden = true;
            modal.classList.remove('is-open');
        }
        if (state.pairTimer) {
            clearInterval(state.pairTimer);
            state.pairTimer = null;
        }
    }

    function ttl (seconds) {
        seconds = Math.max(0, Math.floor(Number(seconds) || 0));
        return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0');
    }

    function generatePairCode () {
        var button = $('dashboard-pair-code-generate');
        var labelInput = $('dashboard-pair-code-label');
        var hostInput = $('dashboard-pair-code-host');
        if (button) button.disabled = true;
        pairStatus('Generating…');
        api('/api/pairing/codes', {
            method: 'POST',
            body: { label: (labelInput && labelInput.value.trim()) || '' }
        }).then(function (payload) {
            var code = payload && payload.code;
            if (!code) throw new Error('No code returned');
            var result = $('dashboard-pair-code-result');
            if (result) result.hidden = false;
            text('dashboard-pair-code-value', code);
            text('dashboard-pair-code-host-out', (hostInput && hostInput.value.trim()) || payload.host || '');
            var remaining = Number(payload.expires_in) || 600;
            text('dashboard-pair-code-ttl', ttl(remaining));
            pairStatus('');
            if (state.pairTimer) clearInterval(state.pairTimer);
            state.pairTimer = setInterval(function () {
                remaining -= 1;
                if (remaining <= 0) {
                    clearInterval(state.pairTimer);
                    state.pairTimer = null;
                    text('dashboard-pair-code-ttl', 'expired');
                    return;
                }
                text('dashboard-pair-code-ttl', ttl(remaining));
            }, 1000);
            toast('Pairing code created');
        }).catch(function (error) {
            pairStatus('Could not create a code: ' + error.message, true);
        }).finally(function () {
            if (button) button.disabled = false;
        });
    }

    function initPairing () {
        var modal = $('dashboard-pair-code-modal');
        if (!modal) return;
        var open = $('activate-agent-code-btn');
        var close = $('dashboard-pair-code-close');
        var generate = $('dashboard-pair-code-generate');
        var copyButton = $('dashboard-pair-code-copy');
        if (open) open.addEventListener('click', openPairModal);
        if (close) close.addEventListener('click', closePairModal);
        if (generate) generate.addEventListener('click', generatePairCode);
        if (copyButton) {
            copyButton.addEventListener('click', function () {
                var value = $('dashboard-pair-code-value');
                if (value) copy(value.textContent.trim()).then(function () { toast('Copied'); });
            });
        }
        modal.addEventListener('click', function (event) {
            if (event.target === modal) closePairModal();
        });
        document.addEventListener('keydown', function (event) {
            if (event.key === 'Escape' && !modal.hidden) closePairModal();
        });
    }

    document.addEventListener('DOMContentLoaded', function () {
        greeting();
        initTip();
        initCopies();
        initPairing();
        api('/api/panel/dashboard').then(renderDashboard).catch(function (error) {
            ['stat-total', 'stat-online', 'stat-banned', 'stat-connections', 'stat-uptime'].forEach(function (id) { text(id, '-'); });
            statusNode('hbbs-status', false);
            statusNode('hbbr-status', false);
            if (error.status === 401) window.location.assign('/login');
        });
        loadActivity();
    });
})();
