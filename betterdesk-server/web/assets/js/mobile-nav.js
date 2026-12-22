/* BetterDesk Go console — mobile navigation behaviours.
   Ported from web-nodejs/public/js/mobile-nav.js. The drawer open/close, the
   Escape key and the body scroll lock already live in console.js; this island
   adds what console.js does not cover: edge-swipe gestures, a focus trap while
   the drawer is open, and closing the drawer when the viewport leaves the
   mobile shell. */
(function () {
    'use strict';

    if (window.BetterDesk && window.BetterDesk.embed) return;

    var MOBILE_SHELL = 1024;

    function isMobileShell() {
        return window.matchMedia('(max-width: ' + MOBILE_SHELL + 'px)').matches;
    }

    function shell() {
        return document.getElementById('app');
    }

    function drawerOpen() {
        var root = shell();
        return !!root && root.classList.contains('ux35-drawer-open');
    }

    function setDrawer(open) {
        var root = shell();
        if (!root) return;
        if ((root.classList.contains('ux35-drawer-open')) === open) return;
        root.classList.add('ux35-drawer-animating');
        root.classList.toggle('ux35-drawer-open', open);
        var overlay = document.getElementById('ux35-sidebar-overlay');
        if (overlay) {
            overlay.hidden = !open;
            overlay.classList.toggle('visible', open);
        }
        ['ux35-menu-btn', 'mobile-more-btn'].forEach(function (id) {
            var button = document.getElementById(id);
            if (button) button.setAttribute('aria-expanded', open ? 'true' : 'false');
        });
        document.body.style.overflow = open && isMobileShell() ? 'hidden' : '';
        window.setTimeout(function () {
            root.classList.remove('ux35-drawer-animating');
        }, 220);
    }

    var focusOrigin = null;

    function focusables() {
        var sidebar = document.getElementById('ux35-sidebar');
        if (!sidebar) return [];
        return Array.prototype.filter.call(
            sidebar.querySelectorAll('a[href], button:not([disabled]), [tabindex]:not([tabindex="-1"])'),
            function (el) { return el.offsetParent !== null; }
        );
    }

    function handleKeydown(event) {
        if (event.key !== 'Tab' || !drawerOpen() || !isMobileShell()) return;
        var items = focusables();
        if (!items.length) return;
        var first = items[0];
        var last = items[items.length - 1];
        var sidebar = document.getElementById('ux35-sidebar');
        if (event.shiftKey && (document.activeElement === first || !sidebar.contains(document.activeElement))) {
            event.preventDefault();
            last.focus();
        } else if (!event.shiftKey && (document.activeElement === last || !sidebar.contains(document.activeElement))) {
            event.preventDefault();
            first.focus();
        }
    }

    function openDrawer() {
        focusOrigin = document.activeElement;
        setDrawer(true);
        var items = focusables();
        if (items.length) items[0].focus();
    }

    function closeDrawer() {
        setDrawer(false);
        if (focusOrigin && typeof focusOrigin.focus === 'function') focusOrigin.focus();
        focusOrigin = null;
    }

    /* Edge-swipe gestures (mobile shell only): open from the left edge,
       close with a left swipe inside the open drawer. */
    var touchStartX = 0;
    var touchStartY = 0;

    function handleTouchStart(event) {
        if (!isMobileShell() || !event.touches || !event.touches.length) return;
        touchStartX = event.touches[0].clientX;
        touchStartY = event.touches[0].clientY;
    }

    function handleTouchEnd(event) {
        if (!isMobileShell() || !event.changedTouches || !event.changedTouches.length) return;
        var dx = event.changedTouches[0].clientX - touchStartX;
        var dy = Math.abs(event.changedTouches[0].clientY - touchStartY);
        if (dy > Math.abs(dx)) return;
        if (!drawerOpen() && dx > 80 && touchStartX < 40) {
            openDrawer();
        } else if (drawerOpen() && dx < -80) {
            closeDrawer();
        }
    }

    function init() {
        document.addEventListener('keydown', handleKeydown);
        document.addEventListener('touchstart', handleTouchStart, { passive: true });
        document.addEventListener('touchend', handleTouchEnd, { passive: true });
        window.addEventListener('resize', function () {
            if (!isMobileShell() && drawerOpen()) closeDrawer();
        });
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }

    window.MobileNav = {
        openDrawer: openDrawer,
        closeDrawer: closeDrawer
    };
})();
