/**
 * BetterDesk Console — UX 3.5 Shell Controller
 * Drawer (tablet/mobile), sidebar resize, theme icon sync.
 */
(function () {
    'use strict';

    var STORAGE_WIDTH = 'bd_ux35_sidebar_width';
    var WIDTH_MIN = 200;
    var WIDTH_MAX = 320;
    var WIDTH_DEFAULT = 220;
    var MQ_DRAWER = window.matchMedia('(max-width: 1099px)');

    function t(key, fb) {
        return (typeof _ === 'function' ? _(key) : fb) || fb;
    }

    function clamp(n, min, max) {
        return Math.min(max, Math.max(min, n));
    }

    function applySidebarWidth(px) {
        var w = clamp(px, WIDTH_MIN, WIDTH_MAX);
        document.documentElement.style.setProperty('--ux35-sidebar-width', w + 'px');
        var handle = document.getElementById('ux35-sidebar-resize');
        if (handle) handle.setAttribute('aria-valuenow', String(w));
        return w;
    }

    function restoreSidebarWidth() {
        if (MQ_DRAWER.matches) return;
        try {
            var saved = parseInt(localStorage.getItem(STORAGE_WIDTH), 10);
            if (saved && !isNaN(saved)) applySidebarWidth(saved);
            else applySidebarWidth(WIDTH_DEFAULT);
        } catch (e) {
            applySidebarWidth(WIDTH_DEFAULT);
        }
    }

    var drawerAnimTimer = null;
    var drawerFocusOrigin = null;

    function focusableIn(container) {
        if (!container) return [];
        return Array.prototype.slice.call(container.querySelectorAll(
            'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
        )).filter(function (el) { return el.offsetParent !== null; });
    }

    function syncDrawerAccessibility(open) {
        var sidebar = document.getElementById('ux35-sidebar');
        if (!sidebar) return;
        var drawerMode = MQ_DRAWER.matches;
        sidebar.setAttribute('aria-hidden', drawerMode && !open ? 'true' : 'false');
        if ('inert' in sidebar) sidebar.inert = drawerMode && !open;
    }

    function clearDrawerAnimating(shell) {
        if (drawerAnimTimer) {
            clearTimeout(drawerAnimTimer);
            drawerAnimTimer = null;
        }
        if (shell) shell.classList.remove('ux35-drawer-animating');
    }

    function setDrawerOpen(open) {
        var shell = document.getElementById('app');
        var overlay = document.getElementById('ux35-sidebar-overlay');
        var btn = document.getElementById('ux35-menu-btn');
        if (!shell) return;
        var wasOpen = shell.classList.contains('ux35-drawer-open');
        if (wasOpen === !!open) return;

        clearDrawerAnimating(shell);
        if (open) drawerFocusOrigin = document.activeElement;
        shell.classList.add('ux35-drawer-animating');
        shell.classList.toggle('ux35-drawer-open', open);
        syncDrawerAccessibility(open);

        if (overlay) {
            overlay.hidden = false;
            // Force layout so opacity transition runs after display/visibility restore
            void overlay.offsetWidth;
            overlay.classList.toggle('visible', open);
            overlay.setAttribute('aria-hidden', open ? 'false' : 'true');
            if (!open) {
                var hideMs = 160;
                try {
                    var rootStyles = getComputedStyle(document.documentElement);
                    var motion = rootStyles.getPropertyValue('--ux35-motion').trim();
                    if (motion === '0ms' || motion === '0') hideMs = 0;
                } catch (e) { /* ignore */ }
                setTimeout(function () {
                    if (!shell.classList.contains('ux35-drawer-open')) {
                        overlay.hidden = true;
                    }
                }, hideMs);
            }
        }
        if (btn) btn.setAttribute('aria-expanded', open ? 'true' : 'false');
        document.body.style.overflow = open && MQ_DRAWER.matches ? 'hidden' : '';
        if (open) {
            window.requestAnimationFrame(function () {
                var first = focusableIn(document.getElementById('ux35-sidebar'))[0];
                if (first) first.focus({ preventScroll: true });
            });
        } else if (drawerFocusOrigin && document.contains(drawerFocusOrigin)
            && document.getElementById('ux35-sidebar').contains(document.activeElement)) {
            drawerFocusOrigin.focus({ preventScroll: true });
            drawerFocusOrigin = null;
        }

        drawerAnimTimer = setTimeout(function () {
            shell.classList.remove('ux35-drawer-animating');
            drawerAnimTimer = null;
        }, 200);
    }

    function syncThemeIcon() {
        var icon = document.getElementById('ux35-theme-icon');
        var btn = document.getElementById('ux35-theme-btn');
        if (!icon) return;
        var mode = document.documentElement.getAttribute('data-theme-mode') || 'dark';
        var theme = document.documentElement.getAttribute('data-theme') || 'dark';
        var label;
        if (mode === 'custom') {
            icon.textContent = 'palette';
            label = t('theme.custom', 'Custom theme — open Appearance');
        } else if (theme === 'light') {
            // Icon = target mode (click to switch to dark)
            icon.textContent = 'dark_mode';
            label = t('theme.switch_to_dark', 'Switch to dark theme');
        } else {
            icon.textContent = 'light_mode';
            label = t('theme.switch_to_light', 'Switch to light theme');
        }
        if (btn) {
            btn.setAttribute('title', label);
            btn.setAttribute('aria-label', label);
        }
    }

    var THEME_PALETTES = (window.BetterDesk && window.BetterDesk.themePalettes) || {};

    var THEME_INLINE_KEYS = [
        '--bg-primary', '--bg-secondary', '--bg-tertiary', '--bg-elevated',
        '--bg-hover',
        '--text-primary', '--text-secondary',
        '--accent-blue', '--accent-blue-hover', '--accent-blue-muted',
        '--accent-green', '--accent-green-hover', '--accent-green-muted',
        '--accent-red', '--accent-red-hover', '--accent-red-muted',
        '--accent-yellow', '--accent-yellow-hover', '--accent-yellow-muted',
        '--accent-purple', '--accent-purple-hover', '--accent-purple-muted',
        '--border-primary', '--border-secondary',
        '--surface-glass-blur', '--surface-glass-saturate',
        '--surface-glass-bg-secondary', '--surface-glass-bg-tertiary',
        '--surface-glass-bg-elevated', '--surface-glass-border',
        '--card-bg',
        '--ux35-bg', '--ux35-sidebar-bg', '--ux35-card-bg', '--ux35-border',
        '--ux35-border-light', '--ux35-text', '--ux35-muted', '--ux35-hover',
        '--ux35-primary', '--ux35-active-bg', '--ux35-glass-blur', '--ux35-glass-saturate',
        '--ux35-topbar-bg', '--ux35-topbar-fg', '--ux35-topbar-fg-muted', '--ux35-topbar-border',
        '--ux35-topbar-hover'
    ];

    function clearThemeInlineOverrides() {
        var root = document.documentElement.style;
        THEME_INLINE_KEYS.forEach(function (key) {
            root.removeProperty(key);
        });
    }

    /** Match brandingService.hexToMutedRgba — solid hex → translucent muted for theme preview. */
    function hexToMutedRgba(hex, alpha) {
        if (hex == null) return null;
        var raw = String(hex).trim().replace(/^#/, '');
        if (!/^[0-9a-fA-F]{6}$/.test(raw)) return null;
        var r = parseInt(raw.substring(0, 2), 16);
        var g = parseInt(raw.substring(2, 4), 16);
        var b = parseInt(raw.substring(4, 6), 16);
        var a = (typeof alpha === 'number' && isFinite(alpha)) ? alpha : 0.15;
        return 'rgba(' + r + ', ' + g + ', ' + b + ', ' + a + ')';
    }

    function applyThemeLocally(next) {
        document.documentElement.setAttribute('data-theme', next);
        document.documentElement.setAttribute('data-theme-mode', next);
        document.documentElement.style.colorScheme = next === 'light' ? 'light' : 'dark';
        var a11yContrast = document.documentElement.getAttribute('data-a11y-contrast');
        if (a11yContrast && a11yContrast !== 'normal') {
            /* High-contrast preferences deliberately own the palette. Do not
               add inline theme variables that would override those settings. */
            clearThemeInlineOverrides();
            syncThemeIcon();
            return;
        }
        // UX 3.6 ships its own palette (css/ux36/palette.css) for both themes.
        // Inline overrides from the UX 3.5 palette would beat those rules, so
        // the beta shell only switches data-theme and lets its sheet repaint.
        if (document.documentElement.getAttribute('data-ui-shell') === 'ux36') {
            clearThemeInlineOverrides();
            syncThemeIcon();
            return;
        }
        var palette = THEME_PALETTES[next] || THEME_PALETTES.dark;
        var root = document.documentElement.style;
        var map = {
            bgPrimary: '--bg-primary', bgSecondary: '--bg-secondary', bgTertiary: '--bg-tertiary',
            bgElevated: '--bg-elevated', textPrimary: '--text-primary', textSecondary: '--text-secondary',
            accentBlue: '--accent-blue', accentBlueHover: '--accent-blue-hover', accentBlueMuted: '--accent-blue-muted',
            accentGreen: '--accent-green', accentGreenHover: '--accent-green-hover', accentGreenMuted: '--accent-green-muted',
            accentRed: '--accent-red', accentRedHover: '--accent-red-hover', accentRedMuted: '--accent-red-muted',
            accentYellow: '--accent-yellow', accentYellowHover: '--accent-yellow-hover', accentYellowMuted: '--accent-yellow-muted',
            accentPurple: '--accent-purple', accentPurpleHover: '--accent-purple-hover', accentPurpleMuted: '--accent-purple-muted',
            borderPrimary: '--border-primary', borderSecondary: '--border-secondary'
        };
        Object.keys(palette).forEach(function (key) {
            if (!map[key]) return;
            var value = palette[key];
            // Muted accents must be translucent (same as branding.css) or filters/nav/avatar flash solid blue
            if (/Muted$/.test(key) && typeof value === 'string' && value.charAt(0) === '#') {
                value = hexToMutedRgba(value, 0.15) || value;
            }
            root.setProperty(map[key], value);
        });

        var accentBlueMutedCss = hexToMutedRgba(palette.accentBlueMuted, 0.15) || palette.accentBlueMuted;

        // Solid surfaces — opaque tokens so UX 3.5 repaints immediately (no glass compositor lag)
        root.setProperty('--bg-hover', next === 'light' ? 'rgba(0, 0, 0, 0.04)' : 'rgba(255, 255, 255, 0.06)');
        root.setProperty('--surface-glass-blur', '0px');
        root.setProperty('--surface-glass-saturate', '1');
        root.setProperty('--surface-glass-bg-secondary', palette.bgSecondary);
        root.setProperty('--surface-glass-bg-tertiary', palette.bgTertiary);
        root.setProperty('--surface-glass-bg-elevated', palette.bgElevated);
        root.setProperty('--surface-glass-border', palette.borderPrimary);
        root.setProperty('--card-bg', palette.bgSecondary);

        root.setProperty('--ux35-bg', palette.bgPrimary);
        // Dark chrome matches the near-black topbar; light keeps secondary surface.
        root.setProperty('--ux35-sidebar-bg', next === 'light' ? palette.bgSecondary : '#05070a');
        root.setProperty('--ux35-card-bg', palette.bgSecondary);
        root.setProperty('--ux35-border', palette.borderPrimary);
        root.setProperty('--ux35-border-light', palette.borderSecondary);
        root.setProperty('--ux35-text', palette.textPrimary);
        root.setProperty('--ux35-muted', palette.textSecondary);
        root.setProperty('--ux35-hover', next === 'light' ? 'rgba(0, 0, 0, 0.04)' : 'rgba(255, 255, 255, 0.06)');
        root.setProperty('--ux35-primary', palette.accentBlue);
        root.setProperty('--ux35-active-bg', accentBlueMutedCss);
        root.setProperty('--ux35-glass-blur', '0px');
        root.setProperty('--ux35-glass-saturate', '1');

        // Topbar: light uses secondary surface; dark uses near-black chrome
        if (next === 'light') {
            root.setProperty('--ux35-topbar-bg', palette.bgSecondary);
            root.setProperty('--ux35-topbar-fg', palette.textPrimary);
            root.setProperty('--ux35-topbar-fg-muted', palette.textSecondary);
            root.setProperty('--ux35-topbar-border', palette.borderPrimary);
            root.setProperty('--ux35-topbar-hover', 'rgba(0, 0, 0, 0.06)');
        } else {
            root.setProperty('--ux35-topbar-bg', '#05070a');
            root.setProperty('--ux35-topbar-fg', palette.textPrimary);
            root.setProperty('--ux35-topbar-fg-muted', palette.textSecondary);
            root.setProperty('--ux35-topbar-border', '#1c2128');
            root.setProperty('--ux35-topbar-hover', 'rgba(255, 255, 255, 0.12)');
        }

        // Force a synchronous style flush so paint does not wait for the next click
        void document.documentElement.offsetHeight;
        syncThemeIcon();
    }

    function reloadBrandingStylesheet(expectedTheme, onReady) {
        var link = document.querySelector('link[href*="branding.css"]');
        if (typeof expectedTheme === 'function') {
            onReady = expectedTheme;
            expectedTheme = null;
        }
        if (!link) {
            if (onReady) onReady();
            return;
        }
        var url = new URL(link.href, window.location.origin);
        url.searchParams.set('v', String(Date.now()));
        var done = false;
        function finish() {
            if (done) return;
            done = true;
            var current = document.documentElement.getAttribute('data-theme');
            // Only clear optimistic overrides when still on the theme we persisted
            if (!expectedTheme || current === expectedTheme) {
                clearThemeInlineOverrides();
            }
            void document.documentElement.offsetHeight;
            syncThemeIcon();
            if (onReady) onReady();
        }
        link.addEventListener('load', finish, { once: true });
        link.addEventListener('error', finish, { once: true });
        link.href = url.pathname + url.search;
        // Fallback if load already cached / does not fire
        setTimeout(finish, 400);
    }

    /**
     * Cycle visual theme: dark ↔ light.
     * Applies full solid token set immediately, then persists + reconciles branding.css.
     */
    function cycleThemePreview() {
        var mode = document.documentElement.getAttribute('data-theme-mode') || 'dark';
        if (mode === 'custom') {
            window.location.href = '/settings#branding';
            return;
        }
        var prev = document.documentElement.getAttribute('data-theme') === 'light' ? 'light' : 'dark';
        var next = prev === 'light' ? 'dark' : 'light';
        applyThemeLocally(next);

        if (window.BetterDesk && window.BetterDesk.csrfToken) {
            fetch('/api/settings/branding', {
                method: 'POST',
                headers: {
                    'Content-Type': 'application/json',
                    'X-CSRF-Token': window.BetterDesk.csrfToken
                },
                credentials: 'same-origin',
                body: JSON.stringify({
                    themeMode: next,
                    colors: THEME_PALETTES[next],
                    glassColor: next === 'light' ? '#ffffff' : '#161b22'
                })
            }).then(function (res) {
                if (res.ok) {
                    if (window.BetterDesk.branding) {
                        window.BetterDesk.branding.themeMode = next;
                    }
                    reloadBrandingStylesheet(next);
                } else {
                    applyThemeLocally(prev);
                }
            }).catch(function () {
                applyThemeLocally(prev);
            });
        }
    }

    function currentSidebarWidth() {
        var raw = getComputedStyle(document.documentElement)
            .getPropertyValue('--ux35-sidebar-width').trim();
        var n = parseInt(raw, 10);
        return (n && !isNaN(n)) ? n : WIDTH_DEFAULT;
    }

    function initResize() {
        var handle = document.getElementById('ux35-sidebar-resize');
        if (!handle) return;

        var dragging = false;
        var startX = 0;
        var startWidth = WIDTH_DEFAULT;
        var pendingWidth = null;
        var rafId = 0;
        var lastApplied = 0;
        var activePointerId = null;

        function shellEl() {
            return document.getElementById('app');
        }

        function setResizing(on) {
            var shell = shellEl();
            if (shell) shell.classList.toggle('ux35-is-resizing', on);
            document.body.classList.toggle('ux35-is-resizing', on);
            handle.classList.toggle('active', on);
        }

        function flushWidth() {
            rafId = 0;
            if (pendingWidth == null) return;
            lastApplied = applySidebarWidth(pendingWidth);
            pendingWidth = null;
        }

        function scheduleWidth(px) {
            pendingWidth = px;
            if (!rafId) rafId = requestAnimationFrame(flushWidth);
        }

        function endDrag(persist) {
            if (!dragging) return;
            dragging = false;
            if (rafId) {
                cancelAnimationFrame(rafId);
                rafId = 0;
            }
            if (pendingWidth != null) {
                lastApplied = applySidebarWidth(pendingWidth);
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
            if (persist && lastApplied) {
                try { localStorage.setItem(STORAGE_WIDTH, String(lastApplied)); } catch (err) { /* ignore */ }
            }
        }

        handle.addEventListener('pointerdown', function (e) {
            if (MQ_DRAWER.matches) return;
            if (e.button != null && e.button !== 0) return;
            dragging = true;
            startX = e.clientX;
            startWidth = currentSidebarWidth();
            lastApplied = startWidth;
            pendingWidth = null;
            activePointerId = e.pointerId;
            setResizing(true);
            try { handle.setPointerCapture(e.pointerId); } catch (err) { /* ignore */ }
            e.preventDefault();
        });

        handle.addEventListener('pointermove', function (e) {
            if (!dragging) return;
            scheduleWidth(startWidth + (e.clientX - startX));
        });

        handle.addEventListener('pointerup', function () { endDrag(true); });
        handle.addEventListener('pointercancel', function () { endDrag(true); });
        handle.addEventListener('keydown', function (e) {
            if (MQ_DRAWER.matches) return;
            var current = currentSidebarWidth();
            var next = null;
            if (e.key === 'ArrowLeft') next = current - 10;
            else if (e.key === 'ArrowRight') next = current + 10;
            else if (e.key === 'Home') next = WIDTH_MIN;
            else if (e.key === 'End') next = WIDTH_MAX;
            if (next == null) return;
            e.preventDefault();
            lastApplied = applySidebarWidth(next);
            try { localStorage.setItem(STORAGE_WIDTH, String(lastApplied)); } catch (err) { /* ignore */ }
        });

        window.addEventListener('keydown', function (e) {
            if (!dragging) return;
            if (e.key === 'Escape') {
                if (rafId) {
                    cancelAnimationFrame(rafId);
                    rafId = 0;
                }
                pendingWidth = null;
                applySidebarWidth(startWidth);
                lastApplied = startWidth;
                endDrag(false);
            }
        });
    }

    function initDrawer() {
        var menuBtn = document.getElementById('ux35-menu-btn');
        var overlay = document.getElementById('ux35-sidebar-overlay');
        var sidebar = document.getElementById('ux35-sidebar');

        if (menuBtn) {
            menuBtn.addEventListener('click', function () {
                var shell = document.getElementById('app');
                var open = !(shell && shell.classList.contains('ux35-drawer-open'));
                setDrawerOpen(open);
            });
        }
        if (overlay) {
            overlay.addEventListener('click', function () { setDrawerOpen(false); });
        }
        if (sidebar) {
            sidebar.querySelectorAll('a.ux35-sidebar-item').forEach(function (link) {
                link.addEventListener('click', function () {
                    if (MQ_DRAWER.matches) setDrawerOpen(false);
                });
            });
            sidebar.addEventListener('transitionend', function (e) {
                if (e.propertyName !== 'transform') return;
                var shell = document.getElementById('app');
                clearDrawerAnimating(shell);
            });
        }

        window.addEventListener('keydown', function (e) {
            var shell = document.getElementById('app');
            if (!shell || !shell.classList.contains('ux35-drawer-open') || !MQ_DRAWER.matches) return;
            if (e.key === 'Escape') {
                e.preventDefault();
                setDrawerOpen(false);
                return;
            }
            if (e.key !== 'Tab') return;
            var focusable = focusableIn(sidebar);
            if (!focusable.length) return;
            var first = focusable[0];
            var last = focusable[focusable.length - 1];
            if (e.shiftKey && document.activeElement === first) {
                e.preventDefault();
                last.focus();
            } else if (!e.shiftKey && document.activeElement === last) {
                e.preventDefault();
                first.focus();
            }
        });

        function onMqChange() {
            if (!MQ_DRAWER.matches) {
                setDrawerOpen(false);
                restoreSidebarWidth();
            }
            syncDrawerAccessibility(false);
        }
        if (MQ_DRAWER.addEventListener) MQ_DRAWER.addEventListener('change', onMqChange);
        else if (MQ_DRAWER.addListener) MQ_DRAWER.addListener(onMqChange);
        syncDrawerAccessibility(false);
    }

    function initThemeBtn() {
        var btn = document.getElementById('ux35-theme-btn');
        if (btn) btn.addEventListener('click', cycleThemePreview);
        syncThemeIcon();
    }

    function initCompactActions() {
        var button = document.getElementById('ux35-actions-menu-btn');
        var list = document.getElementById('ux35-topbar-action-list');
        if (!button || !list) return;

        function setOpen(open) {
            list.classList.toggle('is-open', open);
            button.setAttribute('aria-expanded', open ? 'true' : 'false');
            if (!open && document.activeElement && list.contains(document.activeElement)) {
                button.focus({ preventScroll: true });
            }
        }

        button.addEventListener('click', function () {
            setOpen(!list.classList.contains('is-open'));
        });
        document.addEventListener('click', function (event) {
            if (!list.classList.contains('is-open')) return;
            if (event.target !== button && !button.contains(event.target) && !list.contains(event.target)) {
                setOpen(false);
            }
        });
        document.addEventListener('keydown', function (event) {
            if (event.key === 'Escape' && list.classList.contains('is-open')) {
                event.preventDefault();
                setOpen(false);
            }
        });
        window.addEventListener('resize', function () {
            if (!window.matchMedia('(max-width: 767px)').matches) setOpen(false);
        });
    }

    function initScrollPreserve() {
        var nav = document.getElementById('ux35-sidebar-nav');
        if (!nav) return;
        var KEY = 'bd_ux35_sidebar_scroll';
        try {
            var saved = sessionStorage.getItem(KEY);
            if (saved) nav.scrollTop = parseInt(saved, 10) || 0;
        } catch (e) { /* ignore */ }
        var active = nav.querySelector('.ux35-sidebar-item.active');
        if (active) {
            var rect = active.getBoundingClientRect();
            var navRect = nav.getBoundingClientRect();
            if (rect.top < navRect.top || rect.bottom > navRect.bottom) {
                active.scrollIntoView({ block: 'center' });
            }
        }
        window.addEventListener('beforeunload', function () {
            try { sessionStorage.setItem(KEY, String(nav.scrollTop)); } catch (e) { /* ignore */ }
        });
    }

    function initMoreRows() {
        var nav = document.getElementById('ux35-sidebar-nav');
        if (!nav) return;
        var MORE_KEY = 'bd_ux36_nav_more_open';
        var state = {};
        try { state = JSON.parse(localStorage.getItem(MORE_KEY) || '{}') || {}; } catch (e) { state = {}; }
        var moreLabel = nav.getAttribute('data-more-label') || '';
        var fewerLabel = nav.getAttribute('data-fewer-label') || '';
        nav.querySelectorAll('.nav-more').forEach(function (row) {
            var id = row.getAttribute('data-more') || '';
            var button = row.querySelector('.nav-more-toggle');
            var list = row.querySelector('.nav-more-list');
            if (!button || !list) return;
            function setOpen(open) {
                list.hidden = !open;
                button.setAttribute('aria-expanded', open ? 'true' : 'false');
                var label = button.querySelector('.nav-label');
                if (label) label.textContent = open ? fewerLabel : moreLabel;
                var chevron = button.querySelector('.nav-more-chevron');
                if (chevron) chevron.textContent = open ? 'expand_less' : 'expand_more';
            }
            var open = button.getAttribute('aria-expanded') === 'true';
            if (id && Object.prototype.hasOwnProperty.call(state, id)) open = !!state[id];
            setOpen(open);
            button.addEventListener('click', function () {
                var next = button.getAttribute('aria-expanded') !== 'true';
                setOpen(next);
                if (!id) return;
                if (next) state[id] = true;
                else delete state[id];
                try { localStorage.setItem(MORE_KEY, JSON.stringify(state)); } catch (e) { /* ignore */ }
            });
        });
    }

    function initSidebarNavExtras() {
        var nav = document.getElementById('ux35-sidebar-nav');
        if (!nav) return;
        var COLLAPSE_KEY = 'bd_ux35_sidebar_collapsed';
        var collapsed = {};
        try {
            collapsed = JSON.parse(sessionStorage.getItem(COLLAPSE_KEY) || '{}') || {};
        } catch (e) { collapsed = {}; }

        nav.querySelectorAll('.ux35-sidebar-section').forEach(function (section) {
            var panel = section.getAttribute('data-panel') || '';
            var toggle = section.querySelector('.ux35-sidebar-heading-toggle');
            if (!toggle) return;
            var defaultCollapsed = section.getAttribute('data-default-collapsed') === 'true';
            var hasStored = Object.prototype.hasOwnProperty.call(collapsed, panel);
            var chevron = toggle.querySelector('.ux35-section-chevron');
            function setCollapsed(isCollapsed) {
                section.classList.toggle('is-collapsed', isCollapsed);
                toggle.setAttribute('aria-expanded', isCollapsed ? 'false' : 'true');
                if (chevron) chevron.textContent = isCollapsed ? 'expand_more' : 'expand_less';
            }
            if (hasStored) {
                setCollapsed(!!collapsed[panel]);
            } else if (defaultCollapsed) {
                setCollapsed(true);
            }
            toggle.addEventListener('click', function () {
                var open = section.classList.toggle('is-collapsed') === false;
                toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
                var icon = toggle.querySelector('.ux35-section-chevron');
                if (icon) icon.textContent = open ? 'expand_less' : 'expand_more';
                if (panel) {
                    if (!open) collapsed[panel] = true;
                    else if (defaultCollapsed) collapsed[panel] = false;
                    else delete collapsed[panel];
                    try { sessionStorage.setItem(COLLAPSE_KEY, JSON.stringify(collapsed)); } catch (e) { /* ignore */ }
                }
            });
        });

        initMoreRows();

        var filterInput = document.getElementById('ux35-sidebar-filter-input');
        if (!filterInput) return;
        var jumpBox = document.getElementById('ux35-sidebar-search-results');
        var jumpActive = -1;
        var jumpResults = [];

        function normSearch(s) {
            return String(s == null ? '' : s).toLowerCase()
                .normalize('NFD').replace(/[\u0300-\u036f]/g, '');
        }

        function searchPagesIndex() {
            return (window.BetterDesk && window.BetterDesk.searchPages) || [];
        }

        function pageMatches(page, words) {
            var hay = normSearch([page.text, page.section, page.group, page.keywords].join(' '));
            return words.every(function (w) { return hay.indexOf(w) !== -1; });
        }

        function hrefPath(href) {
            if (!href) return '';
            try {
                return new URL(href, window.location.origin).pathname.replace(/\/$/, '') || '/';
            } catch (e) {
                return String(href).split('?')[0].replace(/\/$/, '') || '/';
            }
        }

        function navItemMatches(item, words, matchedHrefs) {
            if (!words.length) return true;
            var label = normSearch(item.textContent || '');
            if (words.every(function (w) { return label.indexOf(w) !== -1; })) return true;
            var href = item.getAttribute('href');
            if (!href || href === '#') return false;
            var path = hrefPath(href);
            return matchedHrefs.some(function (h) {
                return hrefPath(h) === path || String(h).indexOf(href) === 0 || href.indexOf(h) === 0;
            });
        }

        function renderJumpResults(words) {
            if (!jumpBox) return;
            jumpBox.textContent = '';
            jumpActive = -1;
            jumpResults = [];
            if (!words.length) {
                jumpBox.hidden = true;
                filterInput.removeAttribute('aria-activedescendant');
                return;
            }
            var pages = searchPagesIndex().filter(function (p) { return pageMatches(p, words); });
            pages.sort(function (a, b) {
                var aStarts = normSearch(a.text).indexOf(words[0]) === 0 ? 1 : 0;
                var bStarts = normSearch(b.text).indexOf(words[0]) === 0 ? 1 : 0;
                return bStarts - aStarts;
            });
            jumpResults = pages.slice(0, 8);
            if (!jumpResults.length) {
                jumpBox.hidden = true;
                filterInput.removeAttribute('aria-activedescendant');
                return;
            }
            jumpResults.forEach(function (page, i) {
                var btn = document.createElement('button');
                btn.type = 'button';
                btn.className = 'ux35-sidebar-search-hit';
                btn.id = 'ux35-sidebar-hit-' + i;
                btn.setAttribute('role', 'option');
                btn.setAttribute('aria-selected', 'false');
                var icon = document.createElement('span');
                icon.className = 'material-icons';
                icon.setAttribute('aria-hidden', 'true');
                icon.textContent = page.icon || 'arrow_forward';
                var main = document.createElement('span');
                main.className = 'ux35-sidebar-search-hit-main';
                var title = document.createElement('span');
                title.className = 'ux35-sidebar-search-hit-title';
                title.textContent = page.text;
                main.appendChild(title);
                var subBits = [page.section, page.group].filter(Boolean);
                if (subBits.length) {
                    var sub = document.createElement('span');
                    sub.className = 'ux35-sidebar-search-hit-sub';
                    sub.textContent = subBits.join(' › ');
                    main.appendChild(sub);
                }
                btn.appendChild(icon);
                btn.appendChild(main);
                btn.addEventListener('mousedown', function (e) {
                    e.preventDefault();
                    openJump(i);
                });
                jumpBox.appendChild(btn);
            });
            jumpBox.hidden = false;
            setJumpActive(0);
        }

        function setJumpActive(i) {
            if (!jumpBox || i < 0 || i >= jumpResults.length) return;
            var prev = jumpBox.querySelector('[aria-selected="true"]');
            if (prev) prev.setAttribute('aria-selected', 'false');
            jumpActive = i;
            var cur = document.getElementById('ux35-sidebar-hit-' + i);
            if (cur) {
                cur.setAttribute('aria-selected', 'true');
                if (typeof cur.scrollIntoView === 'function') cur.scrollIntoView({ block: 'nearest' });
            }
            filterInput.setAttribute('aria-activedescendant', 'ux35-sidebar-hit-' + i);
        }

        function openJump(i) {
            var page = jumpResults[i];
            if (!page || !page.href) return;
            if (page.external) window.open(page.href, '_blank', 'noopener');
            else window.location.href = page.href;
        }

        function applyFilter() {
            var q = (filterInput.value || '').trim();
            var words = normSearch(q).split(/\s+/).filter(Boolean);
            var matchedPages = words.length
                ? searchPagesIndex().filter(function (p) { return pageMatches(p, words); })
                : [];
            var matchedHrefs = matchedPages.map(function (p) { return p.href; });

            nav.querySelectorAll('.ux35-sidebar-section').forEach(function (section) {
                var items = section.querySelectorAll('.ux35-sidebar-item');
                var visible = 0;
                items.forEach(function (item) {
                    // The "More" toggle is not a destination: it counts only when
                    // one of the links it reveals matched (handled below).
                    var isMoreToggle = item.classList.contains('nav-more-toggle');
                    var match = navItemMatches(item, words, matchedHrefs);
                    item.classList.toggle('is-filter-hidden', match ? false : true);
                    if (match && !isMoreToggle) visible++;
                });
                // A "More" row stays only while it still holds a match, and it
                // opens so nothing found can hide behind it.
                section.querySelectorAll('.nav-more').forEach(function (row) {
                    var matches = row.querySelectorAll('.ux35-sidebar-item:not(.nav-more-toggle):not(.is-filter-hidden)').length;
                    var keep = !words.length || matches > 0;
                    row.classList.toggle('is-filter-hidden', !keep);
                    if (words.length && keep) {
                        var list = row.querySelector('.nav-more-list');
                        var button = row.querySelector('.nav-more-toggle');
                        if (list) list.hidden = false;
                        if (button) button.setAttribute('aria-expanded', 'true');
                        visible += matches;
                    }
                });
                section.classList.toggle('is-filter-empty', words.length > 0 && visible === 0);
                if (words.length) section.classList.remove('is-collapsed');
            });
            renderJumpResults(words);
        }

        filterInput.addEventListener('input', applyFilter);
        filterInput.addEventListener('keydown', function (e) {
            if (jumpBox && !jumpBox.hidden && jumpResults.length) {
                if (e.key === 'ArrowDown') {
                    e.preventDefault();
                    setJumpActive(Math.min(jumpResults.length - 1, jumpActive + 1));
                    return;
                }
                if (e.key === 'ArrowUp') {
                    e.preventDefault();
                    setJumpActive(Math.max(0, jumpActive - 1));
                    return;
                }
                if (e.key === 'Enter' && jumpActive >= 0) {
                    e.preventDefault();
                    openJump(jumpActive);
                    return;
                }
            }
            if (e.key === 'Escape' && (filterInput.value || (jumpBox && !jumpBox.hidden))) {
                e.preventDefault();
                filterInput.value = '';
                applyFilter();
            }
        });
        filterInput.addEventListener('blur', function () {
            window.setTimeout(function () {
                if (jumpBox && !jumpBox.contains(document.activeElement)) {
                    jumpBox.hidden = true;
                }
            }, 120);
        });
        filterInput.addEventListener('focus', function () {
            if ((filterInput.value || '').trim()) applyFilter();
        });
    }

    function init() {
        if (window.BetterDesk && window.BetterDesk.embed) return;
        restoreSidebarWidth();
        initDrawer();
        initResize();
        initThemeBtn();
        initCompactActions();
        initScrollPreserve();
        initSidebarNavExtras();
    }

    window.Ux35Shell = {
        openDrawer: function () { setDrawerOpen(true); },
        closeDrawer: function () { setDrawerOpen(false); },
        syncThemeIcon: syncThemeIcon
    };

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
