/* BetterDesk Go console — notification centre.
 *
 * The topbar bell was dead markup: it opened an empty dropdown that never
 * loaded anything. This fills it from the Go audit stream (GET /api/audit/events)
 * and keeps it live over /ws/panel-events, which the Node console owns and the
 * Go console proxies (handler.go carve-out).
 *
 * All server-provided text is inserted with textContent, never innerHTML, so a
 * compromised device name cannot inject markup.
 */
(function () {
    'use strict';

    var MAX_ITEMS = 10;
    var state = { items: [], unread: 0, seen: {} };

    function msg (key, fallback) {
        if (typeof window._ === 'function') {
            var translated = window._(key);
            if (translated && translated !== key) return translated;
        }
        return fallback;
    }

    function el (tag, className, text) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (text != null) node.textContent = text;
        return node;
    }

    function formatTime (value) {
        if (!value) return '';
        var date = new Date(value);
        if (isNaN(date.getTime())) return '';
        var diff = Date.now() - date.getTime();
        if (diff < 60000) return msg('notifications.just_now', 'just now');
        if (diff < 3600000) return Math.floor(diff / 60000) + 'm';
        if (diff < 86400000) return Math.floor(diff / 3600000) + 'h';
        return date.toLocaleDateString();
    }

    function iconFor (action) {
        var value = String(action || '').toLowerCase();
        if (value.indexOf('ban') !== -1 || value.indexOf('revoke') !== -1 || value.indexOf('reject') !== -1) return 'block';
        if (value.indexOf('login') !== -1 || value.indexOf('session') !== -1) return 'login';
        if (value.indexOf('approve') !== -1 || value.indexOf('register') !== -1) return 'how_to_reg';
        if (value.indexOf('delete') !== -1) return 'delete';
        if (value.indexOf('update') !== -1 || value.indexOf('config') !== -1) return 'settings';
        return 'info';
    }

    function dom () {
        return {
            button: document.getElementById('notif-btn'),
            dropdown: document.getElementById('notif-dropdown'),
            list: document.getElementById('notif-list')
        };
    }

    function updateBadge () {
        var button = document.getElementById('notif-btn');
        if (!button) return;
        var existing = button.querySelector('.notif-badge');
        if (state.unread > 0) {
            if (!existing) {
                existing = el('span', 'notif-badge');
                button.appendChild(existing);
            }
            existing.textContent = state.unread > 99 ? '99+' : String(state.unread);
        } else if (existing) {
            existing.remove();
        }
    }

    function renderList () {
        var parts = dom();
        if (!parts.list) return;
        parts.list.innerHTML = '';
        if (!state.items.length) {
            parts.list.appendChild(el('div', 'notif-empty', msg('notifications.empty', 'No notifications')));
            return;
        }
        state.items.forEach(function (item) {
            var row = el('div', 'notif-item' + (state.seen[item.id] ? '' : ' notif-unread'));
            var icon = el('span', 'material-icons notif-item-icon');
            icon.setAttribute('aria-hidden', 'true');
            icon.textContent = iconFor(item.action);
            row.appendChild(icon);

            var body = el('div', 'notif-item-body');
            body.appendChild(el('div', 'notif-item-title', item.action || msg('notifications.title', 'Notification')));
            if (item.details) body.appendChild(el('div', 'notif-item-sub', item.details));
            body.appendChild(el('div', 'notif-item-time', formatTime(item.timestamp || item.created_at)));
            row.appendChild(body);

            row.addEventListener('click', function () {
                state.seen[item.id] = true;
                if (state.unread > 0) state.unread -= 1;
                updateBadge();
                renderList();
            });
            parts.list.appendChild(row);
        });
    }

    function load () {
        return fetch('/api/audit/events?limit=' + MAX_ITEMS, {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        }).then(function (response) {
            return response.ok ? response.json() : null;
        }).then(function (payload) {
            var events = (payload && payload.events) || [];
            state.items = events.map(function (event, index) {
                return {
                    id: event.id || (event.timestamp + ':' + index),
                    action: event.action,
                    details: event.details,
                    timestamp: event.timestamp
                };
            });
            state.unread = state.items.filter(function (item) { return !state.seen[item.id]; }).length;
            updateBadge();
            renderList();
        }).catch(function () { /* the bell stays quiet when the API is down */ });
    }

    // Live panel events. The Node console owns /ws/panel-events; the Go console
    // proxies it there, so the browser uses the same path in both modes.
    function initLive () {
        if (typeof WebSocket !== 'function') return;
        var proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        var socket = null;
        var retryDelay = 3000;

        function connect () {
            try {
                socket = new WebSocket(proto + '//' + window.location.host + '/ws/panel-events');
            } catch (e) {
                return;
            }
            socket.onopen = function () { retryDelay = 3000; };
            socket.onmessage = function (event) {
                try {
                    var payload = JSON.parse(event.data);
                    if (!payload || !payload.type) return;
                    state.items.unshift({
                        id: payload.timestamp + ':' + payload.type,
                        action: payload.type,
                        details: (payload.registration && (payload.registration.hostname || payload.registration.device_id)) || '',
                        timestamp: payload.timestamp || Date.now()
                    });
                    state.items = state.items.slice(0, MAX_ITEMS);
                    state.unread += 1;
                    updateBadge();
                    renderList();
                } catch (e) { /* ignore unparseable frames */ }
            };
            socket.onclose = function () {
                window.setTimeout(connect, retryDelay);
                retryDelay = Math.min(retryDelay * 2, 60000);
            };
            socket.onerror = function () { if (socket) socket.close(); };
        }

        connect();
    }

    function init () {
        var parts = dom();
        if (!parts.button || !parts.dropdown) return;
        // The dropdown open/close is handled by console.js; only the content is
        // this module's job.
        parts.button.addEventListener('click', function () {
            if (!parts.dropdown.hidden) load();
        });
        load();
        initLive();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
