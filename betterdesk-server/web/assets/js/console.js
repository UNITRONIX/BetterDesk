/* BetterDesk Go console — shared shell behaviour. */
(function () {
    'use strict';

    function $ (id) { return document.getElementById(id); }
    function all (selector) { return Array.prototype.slice.call(document.querySelectorAll(selector)); }

    function readCookie (name) {
        return document.cookie.split(';').some(function (part) {
            return part.trim().indexOf(name + '=') === 0;
        }) ? document.cookie.split(';').map(function (p) { return p.trim(); })
            .filter(function (p) { return p.indexOf(name + '=') === 0; })[0].slice(name.length + 1) : '';
    }

    /* Theme ------------------------------------------------------------- */
    function applyTheme (theme) {
        document.documentElement.setAttribute('data-theme', theme);
        document.documentElement.setAttribute('data-theme-mode', theme);
        document.documentElement.style.colorScheme = theme === 'light' ? 'light' : 'dark';
        var icon = $('ux35-theme-icon');
        if (icon) icon.textContent = theme === 'light' ? 'dark_mode' : 'light_mode';
        try { localStorage.setItem('bd_theme', theme); } catch (e) { /* ignore */ }
    }

    function initTheme () {
        var stored = '';
        try { stored = localStorage.getItem('bd_theme') || ''; } catch (e) { /* ignore */ }
        applyTheme(stored === 'light' ? 'light' : 'dark');
        var btn = $('ux35-theme-btn');
        if (btn) {
            btn.addEventListener('click', function () {
                var next = document.documentElement.getAttribute('data-theme') === 'light' ? 'dark' : 'light';
                applyTheme(next);
            });
        }
    }

    /* Popovers ---------------------------------------------------------- */
    function closePopovers (except) {
        [['lang-btn', 'lang-dropdown'], ['user-btn', 'user-dropdown'], ['notif-btn', 'notif-dropdown']].forEach(function (pair) {
            var button = $(pair[0]);
            var panel = $(pair[1]);
            if (!button || !panel || button === except) return;
            panel.hidden = true;
            panel.classList.remove('is-open');
            button.setAttribute('aria-expanded', 'false');
        });
    }

    function bindPopover (buttonId, panelId) {
        var button = $(buttonId);
        var panel = $(panelId);
        if (!button || !panel) return;
        button.addEventListener('click', function (event) {
            event.stopPropagation();
            var open = panel.hidden;
            closePopovers(button);
            panel.hidden = !open;
            panel.classList.toggle('is-open', open);
            button.setAttribute('aria-expanded', open ? 'true' : 'false');
        });
        panel.addEventListener('click', function (event) { event.stopPropagation(); });
    }

    /* Language ---------------------------------------------------------- */
    function initLanguage () {
        all('#lang-dropdown .lang-option').forEach(function (option) {
            option.addEventListener('click', function () {
                var code = option.getAttribute('data-lang');
                if (!code) return;
                try { localStorage.setItem('betterdesk_lang', code); } catch (e) { /* ignore */ }
                var url = new URL(window.location.href);
                url.searchParams.set('lang', code);
                window.location.assign(url.toString());
            });
            option.addEventListener('keydown', function (event) {
                if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); option.click(); }
            });
        });
    }

    /* Sign out ---------------------------------------------------------- */
    function initLogout () {
        var button = $('logout-btn');
        if (!button) return;
        button.addEventListener('click', function () {
            var token = (window.BetterDesk && window.BetterDesk.csrfToken) || readCookie('bd_console_csrf');
            button.style.pointerEvents = 'none';
            fetch('/api/panel/session/logout', {
                method: 'POST',
                credentials: 'same-origin',
                headers: { 'X-CSRF-Token': token }
            }).finally(function () {
                window.location.assign('/login');
            });
        });
        button.addEventListener('keydown', function (event) {
            if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); button.click(); }
        });
    }

    /* Sidebar drawer ---------------------------------------------------- */
    function setDrawer (open) {
        var shell = $('app');
        var overlay = $('ux35-sidebar-overlay');
        var menu = $('ux35-menu-btn');
        if (shell) {
            shell.classList.add('ux35-drawer-animating');
            shell.classList.toggle('ux35-drawer-open', open);
        }
        if (overlay) {
            overlay.hidden = !open;
            overlay.classList.toggle('visible', open);
        }
        if (menu) menu.setAttribute('aria-expanded', open ? 'true' : 'false');
        document.body.style.overflow = open && window.matchMedia('(max-width: 1024px)').matches ? 'hidden' : '';
        window.setTimeout(function () {
            if (shell) shell.classList.remove('ux35-drawer-animating');
        }, 220);
    }

    function initSidebar () {
        var menu = $('ux35-menu-btn');
        var more = $('mobile-more-btn');
        var overlay = $('ux35-sidebar-overlay');
        [menu, more].forEach(function (button) {
            if (!button) return;
            button.addEventListener('click', function (event) {
                event.stopPropagation();
                var shell = $('app');
                setDrawer(!(shell && shell.classList.contains('ux35-drawer-open')));
            });
        });
        if (overlay) overlay.addEventListener('click', function () { setDrawer(false); });

        all('.ux35-sidebar-heading-toggle').forEach(function (heading) {
            heading.addEventListener('click', function () {
                var section = heading.closest('.ux35-sidebar-section');
                if (!section) return;
                var collapsed = section.classList.toggle('is-collapsed');
                heading.setAttribute('aria-expanded', collapsed ? 'false' : 'true');
                var chevron = heading.querySelector('.ux35-section-chevron');
                if (chevron) chevron.textContent = collapsed ? 'expand_more' : 'expand_less';
            });
        });

        var filter = $('ux35-sidebar-filter-input');
        if (filter) {
            filter.addEventListener('input', function () {
                var words = filter.value.trim().toLowerCase().split(/\s+/).filter(Boolean);
                all('.ux35-sidebar-section').forEach(function (section) {
                    var visible = 0;
                    all('.ux35-sidebar-item').forEach(function (item) {
                        if (item.closest('.ux35-sidebar-section') !== section) return;
                        var text = (item.textContent || '').toLowerCase();
                        var match = words.every(function (word) { return text.indexOf(word) !== -1; });
                        item.classList.toggle('is-filter-hidden', words.length > 0 && !match);
                        if (match) visible++;
                    });
                    section.classList.toggle('is-filter-empty', words.length > 0 && visible === 0);
                    if (words.length) section.classList.remove('is-collapsed');
                });
            });
        }

        var resize = $('ux35-sidebar-resize');
        if (resize) initResize(resize);
    }

    /* Sidebar width ------------------------------------------------------ */
    var WIDTH_MIN = 200;
    var WIDTH_MAX = 320;
    var WIDTH_DEFAULT = 220;
    var WIDTH_KEY = 'bd_ux35_sidebar_width';

    function clampWidth (px) {
        return Math.max(WIDTH_MIN, Math.min(WIDTH_MAX, px));
    }

    function applyWidth (px) {
        var width = clampWidth(Math.round(px));
        document.documentElement.style.setProperty('--ux35-sidebar-width', width + 'px');
        var handle = $('ux35-sidebar-resize');
        if (handle) handle.setAttribute('aria-valuenow', String(width));
        return width;
    }

    function currentWidth () {
        var raw = getComputedStyle(document.documentElement)
            .getPropertyValue('--ux35-sidebar-width').trim();
        var n = parseInt(raw, 10);
        return (n && !isNaN(n)) ? n : WIDTH_DEFAULT;
    }

    function initResize (handle) {
        var drawer = window.matchMedia('(max-width: 1099px)');
        var dragging = false;
        var startX = 0;
        var startWidth = WIDTH_DEFAULT;
        var pendingWidth = null;
        var lastApplied = 0;
        var rafId = 0;
        var activePointerId = null;

        /* ux35.css gates will-change and the main-column pointer lock on .ux35-shell. */
        function setResizing (on) {
            var shell = $('app');
            if (shell) shell.classList.toggle('ux35-is-resizing', on);
            document.body.classList.toggle('ux35-is-resizing', on);
            handle.classList.toggle('active', on);
        }

        function persist () {
            try { localStorage.setItem(WIDTH_KEY, String(lastApplied)); } catch (e) { /* ignore */ }
        }

        function flushWidth () {
            rafId = 0;
            if (pendingWidth == null) return;
            lastApplied = applyWidth(pendingWidth);
            pendingWidth = null;
        }

        function endDrag (keepWidth) {
            if (!dragging) return;
            dragging = false;
            if (rafId) {
                cancelAnimationFrame(rafId);
                rafId = 0;
            }
            if (pendingWidth != null) {
                lastApplied = applyWidth(pendingWidth);
                pendingWidth = null;
            }
            setResizing(false);
            if (activePointerId != null) {
                try {
                    if (handle.hasPointerCapture && handle.hasPointerCapture(activePointerId)) {
                        handle.releasePointerCapture(activePointerId);
                    }
                } catch (e) { /* ignore */ }
                activePointerId = null;
            }
            if (keepWidth && lastApplied) persist();
        }

        handle.addEventListener('pointerdown', function (event) {
            if (drawer.matches) return;
            if (event.button != null && event.button !== 0) return;
            dragging = true;
            startX = event.clientX;
            startWidth = currentWidth();
            lastApplied = startWidth;
            pendingWidth = null;
            activePointerId = event.pointerId;
            setResizing(true);
            try { handle.setPointerCapture(event.pointerId); } catch (e) { /* ignore */ }
            event.preventDefault();
        });

        handle.addEventListener('pointermove', function (event) {
            if (!dragging) return;
            pendingWidth = startWidth + (event.clientX - startX);
            if (!rafId) rafId = requestAnimationFrame(flushWidth);
        });

        handle.addEventListener('pointerup', function () { endDrag(true); });
        handle.addEventListener('pointercancel', function () { endDrag(true); });

        handle.addEventListener('keydown', function (event) {
            if (drawer.matches) return;
            var current = currentWidth();
            var next = null;
            if (event.key === 'ArrowLeft') next = current - 10;
            else if (event.key === 'ArrowRight') next = current + 10;
            else if (event.key === 'Home') next = WIDTH_MIN;
            else if (event.key === 'End') next = WIDTH_MAX;
            if (next == null) return;
            event.preventDefault();
            lastApplied = applyWidth(next);
            persist();
        });

        document.addEventListener('keydown', function (event) {
            if (!dragging || event.key !== 'Escape') return;
            if (rafId) {
                cancelAnimationFrame(rafId);
                rafId = 0;
            }
            pendingWidth = null;
            applyWidth(startWidth);
            lastApplied = startWidth;
            endDrag(false);
        });
    }

    function restoreSidebarWidth () {
        if (window.matchMedia('(max-width: 1099px)').matches) return;
        var stored = 0;
        try { stored = parseInt(localStorage.getItem(WIDTH_KEY) || '', 10); } catch (e) { stored = 0; }
        if (stored >= WIDTH_MIN && stored <= WIDTH_MAX) applyWidth(stored);
    }

    /* Help panel -------------------------------------------------------- */
    function setHelp (open) {
        var panel = $('bd-help-panel');
        var overlay = $('bd-help-overlay');
        if (!panel) return;
        panel.classList.toggle('is-open', open);
        panel.setAttribute('aria-hidden', open ? 'false' : 'true');
        if (overlay) overlay.hidden = !open;
    }

    function initHelp () {
        var open = $('ux35-help-btn');
        var close = $('bd-help-panel-close');
        var overlay = $('bd-help-overlay');
        if (open) open.addEventListener('click', function () { setHelp(true); });
        if (close) close.addEventListener('click', function () { setHelp(false); });
        if (overlay) overlay.addEventListener('click', function () { setHelp(false); });
    }

    /* Database ceiling banner ------------------------------------------- */
    function initDBBanner () {
        var main = $('ux35-content');
        if (!main || !window.fetch) return;
        var dismissed = '';
        try { dismissed = sessionStorage.getItem('bd_db_banner_dismissed') || ''; } catch (e) { /* ignore */ }
        if (dismissed === '1') return;
        fetch('/api/panel/dashboard', { credentials: 'same-origin', headers: { 'Accept': 'application/json' } })
            .then(function (response) { return response.ok ? response.json() : null; })
            .then(function (data) {
                if (!data || !data.database || data.database.engine !== 'sqlite') return;
                var limit = Number(data.database.device_limit || 0);
                var total = Number((data.devices && data.devices.total) || 0);
                if (!limit || total < Math.ceil(limit * 0.8)) return;
                var banner = document.createElement('div');
                banner.className = 'db-ceiling-banner';
                banner.setAttribute('role', 'status');
                var icon = document.createElement('span');
                icon.className = 'material-icons';
                icon.setAttribute('aria-hidden', 'true');
                icon.textContent = 'warning';
                var copy = document.createElement('div');
                copy.className = 'db-ceiling-copy';
                var strong = document.createElement('strong');
                strong.textContent = 'SQLite device ceiling: ' + total + ' of ' + limit + ' slots used.';
                var hint = document.createElement('span');
                hint.textContent = ' Install PostgreSQL before the ceiling blocks new enrollments.';
                copy.appendChild(strong);
                copy.appendChild(hint);
                var link = document.createElement('a');
                link.href = '/settings';
                link.className = 'db-ceiling-link';
                link.textContent = 'Open settings';
                var close = document.createElement('button');
                close.type = 'button';
                close.className = 'btn-icon-sm';
                close.setAttribute('aria-label', 'Dismiss');
                var closeIcon = document.createElement('span');
                closeIcon.className = 'material-icons';
                closeIcon.textContent = 'close';
                close.appendChild(closeIcon);
                close.addEventListener('click', function () {
                    banner.remove();
                    try { sessionStorage.setItem('bd_db_banner_dismissed', '1'); } catch (e) { /* ignore */ }
                });
                banner.appendChild(icon);
                banner.appendChild(copy);
                banner.appendChild(link);
                banner.appendChild(close);
                main.parentNode.insertBefore(banner, main);
            })
            .catch(function () { /* banner is advisory only */ });
    }

    /* One-time upgrade notice ------------------------------------------ */
    function initNoticeAck () {
        all('[data-notice-ack]').forEach(function (button) {
            button.addEventListener('click', function () {
                var key = button.getAttribute('data-notice-ack');
                if (!key) return;
                var banner = button.closest('.deployment-upgrade-notice');
                var token = (window.BetterDesk && window.BetterDesk.csrfToken) || readCookie('bd_console_csrf');
                button.disabled = true;
                fetch('/api/panel/notices/' + encodeURIComponent(key) + '/ack', {
                    method: 'POST',
                    credentials: 'same-origin',
                    headers: { 'X-CSRF-Token': token, 'Accept': 'application/json' }
                }).then(function (response) {
                    if (!response.ok) throw new Error('HTTP ' + response.status);
                    if (banner) banner.hidden = true;
                }).catch(function () {
                    button.disabled = false;
                });
            });
        });
    }

    document.addEventListener('click', function () { closePopovers(null); });
    document.addEventListener('keydown', function (event) {
        if (event.key === 'Escape') { closePopovers(null); setDrawer(false); setHelp(false); }
    });

    document.addEventListener('DOMContentLoaded', function () {
        initTheme();
        bindPopover('lang-btn', 'lang-dropdown');
        bindPopover('user-btn', 'user-dropdown');
        bindPopover('notif-btn', 'notif-dropdown');
        initLanguage();
        initLogout();
        restoreSidebarWidth();
        initSidebar();
        initHelp();
        initDBBanner();
        initNoticeAck();
    });
})();
