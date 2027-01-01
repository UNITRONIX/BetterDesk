'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');

describe('UX 3.5 mobile and accessibility contracts', () => {
    const mobileCss = read('public', 'css', 'mobile-shell.css');
    const pagesCss = read('public', 'css', 'pages.css');
    const ux35Css = read('public', 'css', 'ux35.css');
    const shellJs = read('public', 'js', 'ux35-shell.js');
    const settingsJs = read('public', 'js', 'settings.js');
    const mobileJs = read('public', 'js', 'mobile-nav.js');
    const topbar = read('views', 'partials', 'ux35-topbar.ejs');
    const bottomNav = read('views', 'partials', 'mobile-bottom-nav.ejs');
    const sidebar = read('views', 'partials', 'ux35-sidebar.ejs');
    const layout = read('views', 'layouts', 'main.ejs');
    const automation = read('public', 'js', 'automation.js');
    const appJs = read('public', 'js', 'app.js');
    const devicesJs = read('public', 'js', 'devices.js');
    const devicesCss = read('public', 'css', 'devices.css');
    const devicesView = read('views', 'devices.ejs');
    const registrationRoutes = read('routes', 'registration.routes.js');
    const notifCenter = read('public', 'js', 'notif-center.js');
    const uiShell = read('public', 'js', 'ui-shell.js');
    const classicNavbar = read('views', 'partials', 'navbar.ejs');
    const settingsView = read('views', 'settings.ejs');
    const loginJs = read('public', 'js', 'login.js');
    const loginView = read('views', 'login.ejs');
    const loginCss = read('public', 'css', 'login.css');
    const desktopLoginJs = read('public', 'js', 'desktop-login.js');
    const desktopLoginView = read('views', 'desktop-login.ejs');

    it('keeps classic mobile height rules out of the UX 3.5 scroll region', () => {
        assert.match(mobileCss, /\.app-layout \.main-content/);
        assert.match(mobileCss, /\.ux35-content\.main-content/);
        assert.match(mobileCss, /--ux35-topbar-height/);
    });

    it('uses a single UX 3.5 drawer from the mobile More control', () => {
        assert.match(mobileJs, /function isUx35Drawer/);
        assert.match(mobileJs, /setAttribute\('aria-controls', 'ux35-sidebar'\)/);
        assert.doesNotMatch(mobileJs, /\/\* UX 3\.5: full-list sidebar sections \*\//);
    });

    it('provides responsive action overflow and visible keyboard focus', () => {
        assert.match(topbar, /ux35-actions-menu-btn/);
        assert.match(topbar, /aria-controls="ux35-topbar-action-list"/);
        assert.match(ux35Css, /\.ux35-topbar-btn:focus-visible/);
        assert.match(ux35Css, /\.ux35-topbar-action-list\.is-open/);
    });

    it('makes drawer and sidebar resize interactions keyboard accessible', () => {
        assert.match(sidebar, /role="separator"/);
        assert.match(sidebar, /aria-valuemin="200"/);
        assert.match(shellJs, /focusableIn/);
        assert.match(shellJs, /e\.key === 'ArrowLeft'/);
        assert.match(shellJs, /sidebar\.inert/);
    });

    it('expands every lab tool under the Lab section without a duplicate landing row', () => {
        const { SECTIONS, buildNav } = require('../lib/consoleNav');
        const lab = SECTIONS.find((section) => section.id === 'lab');
        assert.ok(lab, 'lab section missing from the navigation model');
        assert.deepStrictEqual(lab.pages.filter((page) => page.core).map((page) => page.href), []);
        assert.ok(lab.pages.some((page) => page.href === '/lab' && page.sidebarHidden));
        const visible = buildNav({
            t: (key) => key, allows: () => true, can: () => true, role: 'admin', currentPage: 'dashboard',
        }).sections.find((section) => section.id === 'lab');
        assert.ok(visible, 'lab section hidden from the sidebar');
        assert.deepStrictEqual(visible.pages.filter((page) => !page.sidebarHidden).map((page) => page.href), [
            '/cdap-studio', '/chat', '/fleet', '/scaling', '/cross-platform',
            '/toolkit', '/attestation', '/resource-control',
        ]);

        assert.match(sidebar, /nav\.lab/);
        assert.match(sidebar, /ux35-sidebar-heading-icon/);
        assert.match(sidebar, /nav-more-toggle/);
        assert.match(shellJs, /function initMoreRows/);
        assert.match(ux35Css, /\.ux35-sidebar-heading-icon/);
        assert.match(ux35Css, /\.nav-more-list\[hidden\]/);
        ['/scaling', '/network', '/activity', '/fleet', '/chat', '/cdap-studio', '/resource-control',
            '/server-management?tab=overview', '/server-management?tab=terminal'].forEach((href) => {
            assert.doesNotMatch(sidebar, new RegExp(`href="${href.replace(/[.?]/g, '\\$&')}"`));
        });
    });

    it('only renders aria-current for the active bottom navigation item', () => {
        assert.doesNotMatch(bottomNav, /aria-current="<%= .*: 'false' %>"/);
        assert.match(bottomNav, /aria-current="page"/);
    });

    it('points mobile bottom-nav Remote at the live /remote route', () => {
        assert.match(bottomNav, /href="\/remote"/);
        assert.match(bottomNav, /data-nav="remote"/);
        assert.doesNotMatch(bottomNav, /href="\/remote-dashboard"/);
    });

    it('escapes dynamic automation values before inserting rule rows', () => {
        assert.match(automation, /<td>\$\{escapeHtml\(r\.condition_value\)\}<\/td>/);
        assert.match(automation, /function safeSeverity/);
        assert.match(automation, /function safeStatus/);
    });

    it('defers console scripts without changing their document order', () => {
        assert.match(layout, /<script defer src="\/js\/utils\.js/);
        assert.match(layout, /<script defer src="\/js\/ux35-shell\.js/);
        assert.match(layout, /<script defer src="\/js\/ui-search\.js/);
        assert.doesNotMatch(layout, /<script defer src="\/js\/ux36-shell\.js/);
        assert.match(layout, /<script defer src="\/js\/<%= script %>\.js/);
    });

    it('keeps registration notifications visible without opening the registrations page', () => {
        assert.match(appJs, /\/ws\/panel-events/);
        assert.match(appJs, /registrations:pending-changed/);
        assert.match(appJs, /setInterval\(updateBadge, 15000\)/);
        assert.match(notifCenter, /data\.unread_count/);
        assert.match(notifCenter, /registration_pending/);
        assert.match(topbar, /id="notif-badge"/);
        assert.match(topbar, /href="\/registrations"/);
        assert.match(sidebar, /id="reg-sidebar-badge"/);
    });

    it('keeps the notification badge hidden when unread count is zero', () => {
        assert.match(notifCenter, /if \(count > 0\)/);
        assert.match(notifCenter, /dom\.badge\.hidden = true/);
        assert.match(notifCenter, /dom\.badge\.setAttribute\('aria-hidden', 'true'\)/);
        assert.match(topbar, /id="notif-badge" hidden aria-hidden="true"/);
    });

    it('refreshes the Devices list after managed or LAN approval', () => {
        assert.match(appJs, /data\.type === 'registration_changed'/);
        assert.match(appJs, /new CustomEvent\('app:refresh'/);
        assert.match(devicesJs, /window\.addEventListener\('app:refresh'/);
        assert.match(registrationRoutes, /publishPanelEvent\(\{/);
        assert.match(registrationRoutes, /type: 'registration_changed'/);
    });

    it('keeps Devices folders and groups in a left rail beside the table', () => {
        assert.match(devicesView, /class="devices-page devices-layout"/);
        assert.match(devicesView, /class="devices-chip-bars"/);
        assert.match(devicesView, /class="devices-main"/);
        assert.match(devicesCss, /\.devices-page\.devices-layout\s*\{[\s\S]*?grid-template-columns:\s*210px/);
        assert.match(devicesCss, /\.devices-tile-bars\s*\{[\s\S]*?display:\s*contents/);
        assert.match(devicesCss, /\.devices-chip-bars\s*\{[\s\S]*?position:\s*sticky/);
        assert.match(devicesCss, /\.folders-chips,\s*\n\.groups-chips\s*\{[\s\S]*?flex-direction:\s*column/);
        assert.doesNotMatch(devicesCss, /minmax\(176px/);
        assert.match(devicesCss, /@media \(max-width: 899px\)[\s\S]*?\.devices-page\.devices-layout\s*\{[\s\S]*?grid-template-columns:\s*minmax\(0,\s*1fr\)/);
    });

    it('keeps the Devices sticky toolbar flush under the top bar', () => {
        assert.match(
            ux35Css,
            /\.ux35-page \.ux35-content:has\(\.devices-page\)\s*\{[^}]*padding-top:\s*0/
        );
        assert.match(
            ux35Css,
            /\.ux35-page \.ux35-content:has\(\.devices-page\) > \.devices-page\s*\{[^}]*padding-top:\s*var\(--ux35-content-padding-lg\)/
        );
        assert.match(
            ux35Css,
            /\.ux35-page \.devices-page \.devices-toolbar\s*\{[\s\S]*?position:\s*sticky[\s\S]*?top:\s*0/
        );
    });

    it('keeps the console on UX 3.5 only (UX 3.6 beta disconnected)', () => {
        const uiShellLib = read('lib', 'uiShell.js');
        const server = read('server.js');
        assert.match(layout, /const shell = 'ux35'/);
        assert.doesNotMatch(layout, /uiShell === 'ux36'/);
        assert.match(server, /res\.locals\.uiShell = resolveShell\(req\)/);
        assert.match(uiShellLib, /const DEFAULT_SHELL = SHELL_UX35/);
        assert.match(uiShellLib, /SUPPORTED_SHELLS = Object\.freeze\(\[SHELL_UX35\]\)/);
        assert.match(uiShell, /var SUPPORTED = \['ux35'\]/);
        assert.doesNotMatch(topbar, /ui-shell-toggle|ux36-beta-chip|data-ui-shell-switch/);
        assert.doesNotMatch(classicNavbar, /navbar-btn--shell-beta|ui-shell-beta-badge|data-ui-shell-switch/);
        assert.doesNotMatch(settingsView, /id="ux36-shell-panel"|name="ui-shell"/);
    });

    it('keeps Settings navigation sticky, horizontally scrollable, and compact on mobile shell widths', () => {
        assert.match(settingsView, /<nav class="settings-shell-nav" role="tablist"/);
        assert.match(settingsView, /class="settings-shell-nav-track mobile-tabs-scroll[^"]*"/);
        assert.match(pagesCss, /\.settings-shell-nav\s*\{[\s\S]*?position:\s*sticky/);
        assert.match(pagesCss, /\.settings-shell-nav-track\.mobile-tabs-scroll\s*\{[\s\S]*?padding-bottom:\s*0/);
        assert.match(
            pagesCss,
            /\.settings-shell-nav-track\s*\{[\s\S]*?overflow-x:\s*auto[\s\S]*?overflow-y:\s*hidden[\s\S]*?touch-action:\s*pan-x/
        );
        assert.match(
            ux35Css,
            /\.ux35-page \.ux35-content:has\(\.settings-shell\)\s*\{[\s\S]*?padding-top:\s*0[\s\S]*?padding-inline:\s*0/
        );
        assert.match(
            ux35Css,
            /\.ux35-page \.settings-shell-nav\s*\{[\s\S]*?top:\s*0[\s\S]*?width:\s*100%/
        );
        assert.match(
            ux35Css,
            /\.ux35-page \.settings-shell-nav-track\s*\{[\s\S]*?overflow-y:\s*hidden[\s\S]*?scrollbar-width:\s*none/
        );
        assert.match(
            ux35Css,
            /\.ux35-page \.settings-shell-nav \.settings-shell-tab[\s\S]*?justify-content:\s*center[\s\S]*?line-height:\s*1\.2/
        );
        assert.match(ux35Css, /@media \(min-width: 768px\) and \(max-width: 1024px\)/);
        assert.match(
            ux35Css,
            /@media \(min-width: 768px\) and \(max-width: 1024px\)[\s\S]*?\.ux35-page \.settings-shell-nav \.settings-shell-tab[\s\S]*?min-height:\s*36px/
        );
        assert.match(
            ux35Css,
            /@media \(max-width: 767px\)[\s\S]*?\.ux35-page \.ux35-content:has\(\.settings-shell\)\s*\{[\s\S]*?padding-top:\s*0/
        );
        assert.doesNotMatch(mobileCss, /\.settings-shell-nav\s*\{[\s\S]*?position:\s*static/);
        assert.match(settingsJs, /tab\.scrollIntoView\(\{ inline: 'nearest', block: 'nearest' \}\)/);
    });

    it('keeps OIDC password recovery explicit on the login page', () => {
        assert.match(loginJs, /params\.get\('autoLaunch'\) === '0'/);
        assert.match(loginJs, /data\.prefer_sso && !passwordBypass && !oidc2fa && !data\.local_bypass && !hasOidcError/);
        assert.match(loginJs, /window\.location\.replace\('\/api\/auth\/oidc\/authorize'\)/);
    });

    it('shows session-expired as a toast instead of stretching the login card', () => {
        assert.match(loginView, /\/js\/notifications\.js/);
        assert.match(loginJs, /function showSessionExpiredNotice/);
        assert.match(loginJs, /Notifications\.error\(message\)/);
        assert.match(loginJs, /params\.get\('expired'\) !== '1'/);
        assert.match(desktopLoginView, /\/js\/notifications\.js/);
        assert.match(desktopLoginJs, /params\.get\('expired'\) === '1'/);
        assert.match(desktopLoginJs, /Notifications\.error\(message\)/);
    });

    it('supports split login promo modes and editable slides in branding', () => {
        assert.match(loginView, /login-layout-<%= promoMode %>/);
        assert.match(loginView, /login-promo-slide/);
        assert.match(loginJs, /function initLoginPromoCarousel/);
        assert.match(settingsView, /name="login-promo-mode"/);
        assert.match(settingsView, /id="login-slides-panel"/);
        assert.match(settingsJs, /MAX_LOGIN_SLIDES = 10/);
        assert.match(settingsJs, /function renderLoginSlidesEditor/);
        assert.match(settingsJs, /loginPromoMode/);
        assert.match(settingsJs, /loginSlides/);
        // Modal card: centered split layout with the version on the brand panel.
        assert.match(loginView, /login-brand-panel/);
        assert.match(loginView, /login-brand-panel-version/);
        assert.match(loginCss, /\.login-page\.login-layout-modal \.login-container/);
        assert.match(loginCss, /--login-brand-panel-bg/);
        assert.match(settingsView, /value="modal"/);
    });

    it('fits split login form to short ultrawide viewports without scroll (#571)', () => {
        assert.match(loginCss, /Fit short ultrawide viewports \(#571\)/);
        assert.match(
            loginCss,
            /\.login-page\.login-layout-slides \.login-form \.form-group[\s\S]*?margin-bottom:\s*clamp\(/
        );
        assert.match(loginCss, /@media \(min-width:\s*901px\) and \(max-height:\s*760px\)/);
        assert.match(loginCss, /@media \(min-width:\s*901px\) and \(max-height:\s*640px\)/);
        assert.doesNotMatch(
            loginCss,
            /\.login-page\.login-layout-slides \.login-main\s*\{[^}]*overflow-y:\s*auto/
        );
    });

    it('keeps personal TOTP in Authentication while gating admin panels', () => {
        assert.match(settingsView, /id="settings-tab-auth"[^>]*data-tab="auth"/);
        assert.match(settingsView, /data-auth-panel="totp"/);
        assert.match(settingsView, /id="auth-panel-totp"/);
        assert.match(settingsView, /canServerConfig \? `/);
        assert.match(settingsJs, /initTotpSection\(\)/);
    });
});
