/**
 * Navbar notification center.
 *
 * One bell feeds both server notifications (help requests, pending
 * registrations, automation alerts) and local panel feedback dispatched by
 * public/js/notifications.js (`betterdesk:notification`). Local items are kept
 * per user in localStorage so panel actions remain visible after a reload.
 *
 * Defense in depth:
 *  - All dynamic text is inserted via textContent (never innerHTML).
 *  - CSRF token is sent with mutation requests (read / mark-all).
 */
(function () {
    'use strict';

    const MAX_ITEMS = 12;
    const LOCAL_LIMIT = 30;
    const ICONS = {
        success: 'check_circle',
        error: 'error',
        warning: 'warning',
        info: 'info',
    };

    const state = {
        serverItems: [],
        localItems: [],
        serverUnread: 0,
        items: [],
        unreadCount: 0,
    };

    let dom = null;

    function _(key) {
        try {
            return (window.BetterDesk && window._) ? window._(key) : key;
        } catch {
            return key;
        }
    }

    function csrf() {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function storageKey() {
        const user = (window.BetterDesk && window.BetterDesk.user) || {};
        const id = user.id || user.userId || user.username || 'anonymous';
        return 'betterdesk.notifications.v1:' + String(id);
    }

    function loadLocal() {
        try {
            const raw = localStorage.getItem(storageKey());
            if (!raw) return [];
            const parsed = JSON.parse(raw);
            return Array.isArray(parsed) ? parsed.filter(Boolean).slice(0, LOCAL_LIMIT) : [];
        } catch {
            return [];
        }
    }

    function persistLocal() {
        try {
            localStorage.setItem(storageKey(), JSON.stringify(state.localItems.slice(0, LOCAL_LIMIT)));
        } catch {
            // Storage unavailable or full: items still live in memory.
        }
    }

    function typeForItem(item) {
        const explicit = String(item.type || '').toLowerCase();
        if (Object.prototype.hasOwnProperty.call(ICONS, explicit)) return explicit;
        if (item.kind === 'automation_alert') {
            const severity = String(item.severity || '').toLowerCase();
            if (severity === 'critical' || severity === 'error') return 'error';
            if (severity === 'info') return 'info';
            return 'warning';
        }
        if (item.severity) {
            const severity = String(item.severity).toLowerCase();
            if (severity === 'critical' || severity === 'error') return 'error';
            if (severity === 'warning') return 'warning';
            if (severity === 'success') return 'success';
        }
        return 'info';
    }

    function iconForItem(item, type) {
        return item.icon || ICONS[type] || ICONS.info;
    }

    function formatTime(iso) {
        try {
            const d = new Date(iso);
            if (Number.isNaN(d.getTime())) return '';
            const diff = Date.now() - d.getTime();
            if (diff < 60_000) return _('notifications.just_now');
            if (diff < 3_600_000) return Math.floor(diff / 60_000) + 'm';
            if (diff < 86_400_000) return Math.floor(diff / 3_600_000) + 'h';
            return d.toLocaleDateString();
        } catch {
            return '';
        }
    }

    function normalizeItem(item) {
        const type = typeForItem(item);
        return {
            ...item,
            type,
            icon: iconForItem(item, type),
            read: !!item.read,
            created_at: item.created_at || new Date().toISOString(),
        };
    }

    function updateBadge() {
        if (!dom) return;
        const count = state.unreadCount;
        if (count > 0) {
            dom.badge.textContent = count > 99 ? '99+' : String(count);
            dom.badge.hidden = false;
            dom.badge.removeAttribute('aria-hidden');
        } else {
            dom.badge.textContent = '';
            dom.badge.hidden = true;
            dom.badge.setAttribute('aria-hidden', 'true');
        }
    }

    function renderList() {
        if (!dom) return;
        dom.list.textContent = '';

        if (state.items.length === 0) {
            const empty = document.createElement('div');
            empty.className = 'notif-empty';
            empty.textContent = _('notifications.empty');
            dom.list.appendChild(empty);
            return;
        }

        for (const item of state.items.slice(0, MAX_ITEMS)) {
            const type = item.type || typeForItem(item);
            const hasLink = Boolean(item.link);
            const row = document.createElement(hasLink ? 'a' : 'button');
            if (hasLink) {
                row.href = item.link;
            } else {
                row.type = 'button';
            }
            row.className = 'notif-item notif-item-' + type + (item.read ? '' : ' notif-unread');
            row.dataset.id = String(item.id);
            row.dataset.type = type;

            const icon = document.createElement('span');
            icon.className = 'material-icons notif-item-icon';
            icon.setAttribute('aria-hidden', 'true');
            icon.textContent = item.icon || ICONS[type] || ICONS.info;

            const body = document.createElement('div');
            body.className = 'notif-item-body';

            const title = document.createElement('div');
            title.className = 'notif-item-title';
            title.textContent = item.title || _('notifications.help_request');

            const sub = document.createElement('div');
            sub.className = 'notif-item-sub';
            sub.textContent = item.message || '';

            const time = document.createElement('div');
            time.className = 'notif-item-time';
            time.textContent = formatTime(item.created_at);

            body.appendChild(title);
            if (item.message) body.appendChild(sub);
            body.appendChild(time);

            row.appendChild(icon);
            row.appendChild(body);

            row.addEventListener('click', (event) => {
                if (!item.read) {
                    markRead(item.id).catch(() => { /* best effort */ });
                }
                const deviceId = item.device_id || '';
                if (item.kind === 'help_request' && deviceId) {
                    event.preventDefault();
                    openHelpRequestDevice(deviceId);
                }
            });

            dom.list.appendChild(row);
        }
    }

    function recompute() {
        const server = state.serverItems.map(normalizeItem);
        const local = state.localItems.map(normalizeItem);
        state.items = server.concat(local)
            .sort((a, b) => new Date(b.created_at).getTime() - new Date(a.created_at).getTime())
            .slice(0, MAX_ITEMS);
        const localUnread = local.filter((item) => !item.read).length;
        state.unreadCount = Math.max(0, state.serverUnread) + localUnread;
        updateBadge();
        renderList();
    }

    async function fetchNotifications() {
        try {
            const resp = await fetch('/api/bd/notifications?limit=' + MAX_ITEMS, {
                credentials: 'same-origin',
                headers: { Accept: 'application/json' },
            });
            if (!resp.ok) return;
            const data = await resp.json();
            const items = Array.isArray(data.items) ? data.items : (Array.isArray(data) ? data : []);
            state.serverItems = items;
            const serverUnreadCount = Number(data.unread_count);
            state.serverUnread = Number.isFinite(serverUnreadCount) && serverUnreadCount >= 0
                ? serverUnreadCount
                : items.filter(i => !i.read).length;
            state.localItems = loadLocal();
            recompute();
        } catch {
            // Silent — existing items stay visible.
        }
    }

    function isLocalId(id) {
        return String(id || '').startsWith('panel:');
    }

    async function markRead(id) {
        if (!id) return;
        const sid = String(id);
        const local = state.localItems.find(i => String(i.id) === sid);
        if (local || isLocalId(sid)) {
            if (local && !local.read) {
                local.read = true;
                persistLocal();
                recompute();
            }
            return;
        }
        try {
            const resp = await fetch('/api/bd/notifications/' + encodeURIComponent(id) + '/read', {
                method: 'POST',
                credentials: 'same-origin',
                headers: {
                    'Content-Type': 'application/json',
                    'X-CSRF-Token': csrf(),
                },
            });
            if (!resp.ok) return;
            const item = state.serverItems.find(i => String(i.id) === sid);
            const wasUnread = item ? !item.read : true;
            if (item) item.read = true;
            if (wasUnread) state.serverUnread = Math.max(0, state.serverUnread - 1);
            recompute();
        } catch {
            // Silent; user can retry.
        }
    }

    async function markAllRead() {
        try {
            await fetch('/api/bd/notifications/read-all', {
                method: 'POST',
                credentials: 'same-origin',
                headers: {
                    'Content-Type': 'application/json',
                    'X-CSRF-Token': csrf(),
                },
            });
        } catch {
            // Local items can still be acknowledged below.
        }
        state.serverItems = state.serverItems.map(i => ({ ...i, read: true }));
        state.localItems = state.localItems.map(i => ({ ...i, read: true }));
        state.serverUnread = 0;
        persistLocal();
        recompute();
    }

    function pulseBell() {
        if (dom && dom.btn) {
            dom.btn.classList.remove('notif-pulse');
            void dom.btn.offsetWidth;
            dom.btn.classList.add('notif-pulse');
        }
    }

    function pushLiveItem(item) {
        const sid = String(item.id);
        const existingIndex = state.serverItems.findIndex((entry) => String(entry.id) === sid);
        if (existingIndex >= 0) {
            state.serverItems.splice(existingIndex, 1);
        } else {
            state.serverUnread += 1;
        }
        state.serverItems.unshift(item);
        if (state.serverItems.length > MAX_ITEMS) {
            state.serverItems = state.serverItems.slice(0, MAX_ITEMS);
        }
        recompute();
        pulseBell();
    }

    function addClientItem(raw) {
        if (!raw || typeof raw !== 'object') return;
        const item = { ...raw };
        if (!item.id) item.id = 'panel:' + Date.now().toString(36) + ':' + Math.random().toString(36).slice(2, 7);
        if (!isLocalId(item.id)) item.id = 'panel:' + item.id;
        item.title = item.title || item.message || '';
        item.read = false;
        item.kind = item.kind || 'notice';
        item.source = item.source || 'panel';
        item.created_at = item.created_at || new Date().toISOString();
        const type = typeForItem(item);
        item.type = type;
        item.icon = item.icon || ICONS[type] || ICONS.info;

        state.localItems = state.localItems.filter(entry => String(entry.id) !== String(item.id));
        state.localItems.unshift(item);
        state.localItems = state.localItems.slice(0, LOCAL_LIMIT);
        persistLocal();
        recompute();
        pulseBell();
    }

    function showToastForAlert(item) {
        try {
            const severity = String(item.severity || '').toLowerCase();
            const type = severity === 'critical' ? 'error' : (severity === 'info' ? 'info' : 'warning');
            if (window.Notifications && typeof window.Notifications.show === 'function') {
                window.Notifications.show({
                    type,
                    title: item.title || _('notifications.automation_alert'),
                    message: item.message || '',
                    duration: 8000,
                    // Already in the server-backed bell feed.
                    bell: false,
                });
            }
        } catch {
            // Toast is best-effort.
        }
    }

    function openHelpRequestDevice(deviceId) {
        if (!deviceId) return;
        if (typeof DeviceDetail !== 'undefined' && typeof DeviceDetail.open === 'function'
            && document.getElementById('devices-tbody')) {
            DeviceDetail.open(deviceId);
            return;
        }
        try {
            sessionStorage.setItem('betterdesk-open-device', deviceId);
        } catch {
            // sessionStorage may be unavailable
        }
        if (window.DesktopMode && typeof window.DesktopMode.openAppByRoute === 'function'
            && window.DesktopMode.isActive && window.DesktopMode.isActive()) {
            window.DesktopMode.openAppByRoute('/devices');
            return;
        }
        window.location.href = '/devices?device=' + encodeURIComponent(deviceId);
    }

    function onHelpRequestEvent(payload) {
        try {
            const deviceId = payload.device_id || '';
            const item = {
                id: payload.id || Date.now(),
                title: payload.device_name || payload.hostname || _('notifications.help_request'),
                message: payload.description || payload.message || '',
                icon: 'support_agent',
                type: 'info',
                link: deviceId
                    ? ('/devices?device=' + encodeURIComponent(deviceId))
                    : '/tickets?tab=help-requests',
                read: false,
                created_at: payload.timestamp || new Date().toISOString(),
                kind: 'help_request',
                device_id: deviceId,
            };
            pushLiveItem(item);
        } catch {
            // Ignore malformed payloads.
        }
    }

    function onAutomationAlertEvent(payload) {
        try {
            const item = {
                id: payload.id || (`automation:alert:${payload.alert_id || Date.now()}`),
                title: payload.title || _('notifications.automation_alert'),
                message: payload.message || '',
                icon: payload.icon || 'notifications_active',
                link: payload.link || '/automation?tab=alerts',
                read: false,
                created_at: payload.created_at || new Date().toISOString(),
                severity: payload.severity || 'warning',
                kind: 'automation_alert',
            };
            pushLiveItem(item);
            showToastForAlert(item);
        } catch {
            // Ignore malformed payloads.
        }
    }

    function attachPanelEvents() {
        window.addEventListener('betterdesk:panel-event', (event) => {
            const payload = event.detail || {};
            if (payload.type === 'help_request') {
                onHelpRequestEvent(payload);
            } else if (payload.type === 'automation_alert') {
                onAutomationAlertEvent(payload);
            } else if (payload.type === 'registration_pending' ||
                payload.type === 'registration_changed') {
                // The API is the source of truth for read state and the
                // aggregate count; reload it instead of guessing locally.
                fetchNotifications();
            }
        });
        window.addEventListener('betterdesk:notification', (event) => {
            if (event && event.detail) addClientItem(event.detail);
        });
        window.addEventListener('storage', (event) => {
            if (event.key === storageKey()) {
                state.localItems = loadLocal();
                recompute();
            }
        });
    }

    function toggleDropdown(open) {
        if (!dom) return;
        const isOpen = open !== undefined ? open : dom.dropdown.hidden;
        if (isOpen && window.BetterDesk && typeof window.BetterDesk.closeAllTopbarPopovers === 'function') {
            window.BetterDesk.closeAllTopbarPopovers(dom.dropdown);
        }
        dom.dropdown.hidden = !isOpen;
        dom.btn.setAttribute('aria-expanded', isOpen ? 'true' : 'false');
        if (isOpen) {
            state.localItems = loadLocal();
            recompute();
            fetchNotifications();
        }
    }

    function init() {
        dom = {
            wrapper: document.querySelector('.notif-wrapper'),
            btn: document.getElementById('notif-btn'),
            badge: document.getElementById('notif-badge'),
            dropdown: document.getElementById('notif-dropdown'),
            list: document.getElementById('notif-list'),
            markAll: document.getElementById('notif-mark-all'),
        };
        if (!dom.btn || !dom.dropdown || !dom.list) {
            dom = null;
            return;
        }

        dom.btn.addEventListener('click', (e) => {
            e.stopPropagation();
            toggleDropdown();
        });

        if (dom.markAll) {
            dom.markAll.addEventListener('click', (e) => {
                e.preventDefault();
                e.stopPropagation();
                markAllRead();
            });
        }

        document.addEventListener('click', (e) => {
            if (!dom.wrapper.contains(e.target)) {
                toggleDropdown(false);
            }
        });

        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') toggleDropdown(false);
        });

        state.localItems = loadLocal();
        state.serverItems = [];
        state.serverUnread = 0;
        state.unreadCount = 0;
        recompute();
        fetchNotifications();
        attachPanelEvents();

        // Polling fallback: survives a disconnected panel event stream.
        setInterval(fetchNotifications, 30000);
    }

    window.NotificationCenter = {
        refresh: fetchNotifications,
        push: addClientItem,
        markAllRead,
        iconForType: (type) => ICONS[type] || ICONS.info,
        typeForItem,
        get unreadCount() { return state.unreadCount; },
    };

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
