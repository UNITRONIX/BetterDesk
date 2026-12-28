/**
 * BetterDesk Console - unified notification engine.
 *
 * Single source of truth for transient toasts and the bell dropdown:
 *  - renders one consistent toast structure for every page
 *  - dispatches a `betterdesk:notification` event that notif-center.js adds
 *    to the bell (persisted locally per user)
 *  - exposes Notifications (message-first helpers), Toast (title-first
 *    compatibility helper) and a global `showToast(message, type)`.
 */
(function () {
    'use strict';

    const TYPES = {
        success: { icon: 'check_circle', duration: 5000 },
        error: { icon: 'error', duration: 8000 },
        warning: { icon: 'warning', duration: 6000 },
        info: { icon: 'info', duration: 5000 },
    };

    const active = new Map();
    let container = null;
    let seq = 0;

    function typeOf(value) {
        const key = String(value || 'info').toLowerCase();
        return Object.prototype.hasOwnProperty.call(TYPES, key) ? key : 'info';
    }

    function closeLabel() {
        try {
            if (typeof window._ === 'function') {
                const label = window._('common.close');
                if (label && label !== 'common.close') return label;
            }
        } catch { /* i18n is optional */ }
        return 'Close';
    }

    function makeId() {
        seq += 1;
        return 'toast-' + Date.now().toString(36) + '-' + seq.toString(36);
    }

    function getContainer() {
        container = document.getElementById('toast-container');
        if (!container) {
            container = document.createElement('div');
            container.id = 'toast-container';
            container.className = 'toast-container';
            container.setAttribute('aria-live', 'polite');
            document.body.appendChild(container);
        }
        return container;
    }

    function normalize(input, maybeType) {
        if (typeof input === 'string' || typeof input === 'number') {
            return {
                type: typeOf(maybeType),
                title: '',
                message: String(input),
                duration: undefined,
                bell: true,
            };
        }
        const opts = input && typeof input === 'object' ? input : {};
        let title = opts.title != null ? String(opts.title) : '';
        let message = opts.message != null ? String(opts.message) : '';
        if (!title && message) {
            title = message;
            message = '';
        }
        return {
            type: typeOf(opts.type),
            title,
            message,
            icon: opts.icon ? String(opts.icon) : '',
            duration: Number.isFinite(Number(opts.duration)) ? Number(opts.duration) : undefined,
            link: opts.link ? String(opts.link) : '',
            kind: opts.kind ? String(opts.kind) : 'notice',
            source: opts.source ? String(opts.source) : 'panel',
            device_id: opts.device_id ? String(opts.device_id) : '',
            bell: opts.bell !== false,
        };
    }

    function dispatchBell(entry) {
        if (!entry.bell || typeof window.dispatchEvent !== 'function') return;
        try {
            const detail = {
                id: 'panel:' + entry.id,
                title: entry.title || entry.message,
                message: entry.message || '',
                type: entry.type,
                icon: entry.icon || TYPES[entry.type].icon,
                kind: entry.kind,
                source: entry.source,
                link: entry.link || '',
                device_id: entry.device_id || '',
                read: false,
                created_at: new Date().toISOString(),
            };
            window.dispatchEvent(new CustomEvent('betterdesk:notification', { detail }));
        } catch { /* CustomEvent unavailable: toast still works */ }
    }

    function attachLifecycle(toast, id, duration) {
        const progress = toast.querySelector('.toast-progress');
        const record = {
            timer: 0,
            raf: 0,
            paused: false,
            remaining: duration,
            started: 0,
            closed: false,
        };

        function stop() {
            clearTimeout(record.timer);
            if (record.raf) cancelAnimationFrame(record.raf);
            record.raf = 0;
            record.timer = 0;
        }

        function tick() {
            if (record.closed) return;
            record.raf = requestAnimationFrame(frame);
        }

        function frame(now) {
            if (record.closed) return;
            if (!record.paused && record.remaining > 0) {
                const elapsed = now - record.started;
                const left = Math.max(0, record.remaining - elapsed);
                progress.style.width = ((left / duration) * 100).toFixed(2) + '%';
            }
            tick();
        }

        function schedule() {
            record.started = performance.now();
            clearTimeout(record.timer);
            record.timer = setTimeout(() => dismiss(id), record.remaining);
        }

        if (duration > 0) {
            toast.dataset.duration = String(duration);
            schedule();
            tick();
            toast.addEventListener('mouseenter', () => {
                if (record.paused || record.closed) return;
                record.paused = true;
                clearTimeout(record.timer);
                record.remaining = Math.max(0, record.remaining - (performance.now() - record.started));
                progress.style.width = ((record.remaining / duration) * 100).toFixed(2) + '%';
            });
            toast.addEventListener('mouseleave', () => {
                if (!record.paused || record.closed) return;
                record.paused = false;
                if (record.remaining > 0) schedule();
                else dismiss(id);
            });
        } else if (progress) {
            progress.hidden = true;
        }

        record.stop = stop;
        active.set(id, record);
    }

    function buildToast(entry, id) {
        const cfg = TYPES[entry.type];
        const duration = entry.duration !== undefined ? entry.duration : cfg.duration;

        const toast = document.createElement('div');
        toast.id = id;
        toast.className = 'toast toast-' + entry.type;
        toast.setAttribute('role', entry.type === 'error' ? 'alert' : 'status');
        toast.dataset.type = entry.type;

        const icon = document.createElement('span');
        icon.className = 'material-icons toast-icon';
        icon.setAttribute('aria-hidden', 'true');
        icon.textContent = entry.icon || cfg.icon;

        const body = document.createElement('div');
        body.className = 'toast-body toast-content';

        if (entry.title) {
            const title = document.createElement('div');
            title.className = 'toast-title';
            title.textContent = entry.title;
            body.appendChild(title);
        }
        if (entry.message) {
            const message = document.createElement('div');
            message.className = 'toast-message';
            message.textContent = entry.message;
            body.appendChild(message);
        }

        const close = document.createElement('button');
        close.type = 'button';
        close.className = 'toast-close';
        close.setAttribute('aria-label', closeLabel());
        const closeIcon = document.createElement('span');
        closeIcon.className = 'material-icons';
        closeIcon.setAttribute('aria-hidden', 'true');
        closeIcon.textContent = 'close';
        close.appendChild(closeIcon);
        close.addEventListener('click', (event) => {
            event.stopPropagation();
            dismiss(id);
        });

        const progress = document.createElement('div');
        progress.className = 'toast-progress';
        progress.setAttribute('aria-hidden', 'true');

        toast.appendChild(icon);
        toast.appendChild(body);
        toast.appendChild(close);
        toast.appendChild(progress);

        getContainer().appendChild(toast);
        attachLifecycle(toast, id, duration);
        return { toast, entry };
    }

    function show(input, maybeType) {
        if (!document.body) return null;
        const entry = normalize(input, maybeType);
        if (!entry.title && !entry.message) return null;
        const id = makeId();
        buildToast(entry, id);
        dispatchBell(entry);
        return id;
    }

    function dismiss(id) {
        const record = active.get(id);
        if (record) {
            record.closed = true;
            if (typeof record.stop === 'function') record.stop();
            active.delete(id);
        }
        const toast = document.getElementById(id);
        if (!toast) return;
        toast.classList.add('toast-leaving');
        setTimeout(() => {
            if (toast.parentNode) toast.parentNode.removeChild(toast);
        }, 180);
    }

    function dismissAll() {
        Array.from(active.keys()).forEach(dismiss);
        const root = document.getElementById('toast-container');
        if (root) root.textContent = '';
    }

    function helper(type) {
        return function (message, title, options) {
            if (title && typeof title === 'object') {
                const opts = title;
                return show({
                    type,
                    title: opts.title != null ? opts.title : '',
                    message: message != null ? message : '',
                    duration: opts.duration,
                    link: opts.link,
                    kind: opts.kind,
                    bell: opts.bell,
                    icon: opts.icon,
                });
            }
            return show({
                type,
                title: title != null ? title : '',
                message: message != null ? message : '',
            });
        };
    }

    const Notifications = {
        show,
        dismiss,
        dismissAll,
        normalizeType: typeOf,
        ICONS: Object.freeze({
            success: TYPES.success.icon,
            error: TYPES.error.icon,
            warning: TYPES.warning.icon,
            info: TYPES.info.icon,
        }),
        success: helper('success'),
        error: helper('error'),
        warning: helper('warning'),
        info: helper('info'),
    };

    // Title-first compatibility facade used by older page scripts.
    function legacyShow(type, title, message, duration) {
        return show({
            type: typeOf(type),
            title: title != null ? title : '',
            message: message != null ? message : '',
            duration,
        });
    }

    const Toast = {
        show: legacyShow,
        success: (title, message, duration) => legacyShow('success', title, message, duration),
        error: (title, message, duration) => legacyShow('error', title, message, duration),
        warning: (title, message, duration) => legacyShow('warning', title, message, duration),
        info: (title, message, duration) => legacyShow('info', title, message, duration),
        dismiss,
        dismissAll,
    };

    function legacyToast(message, type) {
        return show({ type: typeOf(type), message: message != null ? String(message) : '' });
    }

    window.Notifications = Notifications;
    window.Toast = Toast;
    window.showToast = legacyToast;
    window.BetterDeskNotifications = Notifications;
    if (window.BetterDesk && typeof window.BetterDesk === 'object') {
        window.BetterDesk.notify = (message, type) => legacyToast(message, type);
    }
})();
