'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const ejs = require('ejs');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');

const uiShell = require('../lib/uiShell');
const { buildNav, pageKey, SECTIONS } = require('../lib/consoleNav');
const { PANEL_ACCESS_CATALOG } = require('../lib/panelAccessCatalog');

describe('UX 3.6 beta shell contract', () => {
    describe('shell resolver', () => {
        it('always resolves to UX 3.5 (retired beta is ignored)', () => {
            assert.strictEqual(uiShell.resolveShell({}), 'ux35');
            assert.strictEqual(uiShell.resolveShell({ query: {}, cookies: {} }), 'ux35');
            assert.strictEqual(uiShell.resolveShell({ query: { ui: 'ux36' } }), 'ux35');
            assert.strictEqual(uiShell.resolveShell({ query: {}, cookies: { bd_ui_shell: 'ux36' } }), 'ux35');
            assert.deepStrictEqual(uiShell.SUPPORTED_SHELLS, ['ux35']);
            assert.strictEqual(uiShell.isBetaShell('ux36'), false);
        });

        it('ignores removed and malformed values instead of failing', () => {
            ['classic', 'ux34', 'ux36', '', 'constructor', '__proto__', 'UX36<script>'].forEach((value) => {
                assert.strictEqual(uiShell.normalizeShell(value), null, value);
            });
            assert.strictEqual(uiShell.resolveShell({ query: { ui: 'classic' } }), 'ux35');
            assert.strictEqual(uiShell.resolveShell({ cookies: { bd_ui_shell: '  UX36  ' } }), 'ux35');
        });

        it('serves the shell cookie without marking it httpOnly', () => {
            const opts = uiShell.shellCookieOptions(true);
            assert.strictEqual(opts.httpOnly, false);
            assert.strictEqual(opts.secure, true);
            assert.strictEqual(opts.sameSite, 'lax');
        });
    });

    describe('navigation model', () => {
        const translate = (key) => key;
        const full = () => ({
            t: translate,
            allows: () => true,
            can: () => true,
            role: 'admin',
            currentPage: 'devices',
            currentTab: '',
            activateAgentNav: false,
        });

        it('groups every entry into the six simplified sections', () => {
            const nav = buildNav(full());
            assert.deepStrictEqual(nav.sections.map((s) => s.id), [
                'operations', 'people', 'deploy', 'monitor', 'system', 'lab',
            ]);
        });

        it('keeps enrollment approvals visible in the operations sidebar', () => {
            const nav = buildNav(full());
            const operations = nav.sections.find((s) => s.id === 'operations');
            const registrations = operations.pages.find((p) => p.page === 'registrations');
            assert.ok(registrations, 'registrations entry missing from operations');
            assert.strictEqual(registrations.href, '/registrations');
            assert.strictEqual(registrations.core, true);
            assert.strictEqual(registrations.sidebarHidden, false);
            assert.strictEqual(registrations.badgeId, 'reg-sidebar-badge');
        });

        it('never widens access: an empty panel policy hides everything', () => {
            const nav = buildNav({ ...full(), allows: () => false });
            assert.strictEqual(nav.sections.length, 0);
            assert.strictEqual(nav.activePage, null);
        });

        it('drops pages the role cannot use', () => {
            const limited = buildNav({ ...full(), can: () => false, allows: (p) => p.section === 'devices' });
            const pages = limited.sections.flatMap((s) => s.pages.map((p) => p.page));
            assert.ok(pages.includes('devices'));
            // pages behind other panel sections stay out
            assert.ok(!pages.includes('settings'));
            assert.ok(!pages.includes('setup'));
        });

        it('marks the active page for tab-scoped entries', () => {
            const nav = buildNav({ ...full(), currentPage: 'settings', currentTab: 'branding' });
            assert.strictEqual(nav.activeSection.id, 'system');
            assert.strictEqual(nav.activePage.page, 'settings');
            assert.strictEqual(nav.activePage.href, '/settings');
            assert.strictEqual(pageKey('settings', 'branding', false), 'settings:branding');

            const server = buildNav({ ...full(), currentPage: 'server-management', currentTab: 'files' });
            assert.strictEqual(server.activeSection.id, 'system');
            assert.strictEqual(server.activePage.page, 'server-management');
            assert.strictEqual(pageKey('server-management', 'files', false), 'server-management:files');
        });

        it('treats the pairing and client pages as tabs of the Client hub', () => {
            assert.strictEqual(pageKey('pairing', '', false), 'pairing');
            for (const page of ['pairing', 'client-branding', 'keys', 'agents', 'quick-support']) {
                const nav = buildNav({ ...full(), currentPage: page });
                assert.strictEqual(nav.activeSection.id, 'deploy', page);
                assert.strictEqual(nav.activePage.page, 'client-builds', page);
                assert.strictEqual(nav.activePage.href, '/client-builds', page);
            }
            const nav = buildNav(full());
            const pages = nav.sections.flatMap((s) => s.pages.map((p) => p.page));
            assert.ok(pages.includes('pairing'));
            assert.ok(pages.includes('client-builds'));
            assert.ok(pages.includes('quick-support'));
            // The legacy generator and agents pages collapse into Agent Generator.
            assert.ok(!pages.includes('generator'));
            assert.ok(!pages.includes('agents'));
        });

        it('only points at translation keys that exist in English', () => {
            const en = JSON.parse(fs.readFileSync(path.join(root, 'lang', 'en.json'), 'utf8'));
            const has = (key) => {
                const value = key.split('.').reduce((cur, part) => (
                    cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
                ), en);
                return typeof value === 'string' && value.trim().length > 0;
            };
            const missing = new Set();
            SECTIONS.forEach((section) => {
                if (!has(section.label)) missing.add(section.label);
                section.pages.forEach((page) => {
                    if (!has(page.label)) missing.add(page.label);
                    if (page.group && !has(page.group)) missing.add(page.group);
                });
            });
            assert.deepStrictEqual([...missing], []);
        });

        it('exposes a search index limited to what the role may open', () => {
            const { buildSearchPages } = require('../lib/consoleNav');
            const ctx = {
                t: translate,
                allows: () => true,
                can: () => true,
                role: 'admin',
            };
            const all = buildSearchPages(ctx);
            assert.ok(all.length > 30, 'index should cover every visible page');
            assert.ok(all.every((p) => typeof p.href === 'string' && p.href.length > 0));
            // Keywords make old page names findable after the regrouping.
            const keys = all.find((p) => p.href === '/keys');
            assert.match(keys.keywords, /rustdesk|keys/i);

            const restricted = buildSearchPages({ ...ctx, can: () => false, allows: () => true });
            const hrefs = restricted.map((p) => p.href);
            assert.ok(!hrefs.includes('/setup'));
            assert.ok(!hrefs.includes('/client-builds'));
            // Panel access still gates the index: nothing passes when it denies.
            assert.strictEqual(buildSearchPages({ ...ctx, allows: () => false }).length, 0);
        });

        it('keeps the search index and the sidebar on the same page list', () => {
            const { buildSearchPages } = require('../lib/consoleNav');
            const ctx = {
                t: translate,
                allows: () => true,
                can: () => true,
                role: 'admin',
                currentPage: 'devices',
            };
            const navHrefs = buildNav(ctx).sections
                .flatMap((s) => s.pages.map((p) => p.href)).sort();
            const searchHrefs = buildSearchPages(ctx).map((p) => p.href).sort();
            assert.deepStrictEqual(searchHrefs, navHrefs);
        });

        it('only points at panel access sections that exist in the catalog', () => {
            const known = new Set(PANEL_ACCESS_CATALOG.map((entry) => entry.key));
            SECTIONS.forEach((section) => {
                section.pages.forEach((page) => {
                    assert.ok(known.has(page.section), `${page.page} -> unknown section ${page.section}`);
                });
            });
        });
    });

    describe('layout and assets', () => {
        it('loads only the UX 3.5 console shell (UX 3.6 beta disconnected)', () => {
            const layout = read('views', 'layouts', 'main.ejs');
            assert.match(layout, /include\('\.\.\/partials\/ux35-topbar'\)/);
            assert.match(layout, /include\('\.\.\/partials\/ux35-sidebar'\)/);
            assert.doesNotMatch(layout, /ux36-topbar|ux36-sidebar/);
            assert.doesNotMatch(layout, /\/css\/ux36\//);
            assert.doesNotMatch(layout, /\/js\/ux36-shell\.js/);
            assert.match(layout, /\/js\/ui-search\.js/);
            assert.match(layout, /\/css\/ux35-tokens\.css/);
            assert.match(layout, /\/js\/ux35-shell\.js/);
            assert.match(layout, /const shell = 'ux35'/);
        });

        it('keeps the sidebar partial accessible and permission-driven', () => {
            const sidebar = read('views', 'partials', 'ux35-sidebar.ejs');
            assert.match(sidebar, /buildConsoleNav\(_navPage, _navTab, _navActivate\)/);
            assert.match(sidebar, /aria-expanded=/);
            assert.match(sidebar, /aria-current="page"/);
            assert.match(sidebar, /role="separator"/);
            assert.match(sidebar, /ux35-sidebar-heading-icon/);
            // Visibility is decided server-side in the nav model, not in the view.
            assert.doesNotMatch(sidebar, /hasSectionAccess\(/);
        });

        it('renders the menu filter and the More row from the navigation model', () => {
            const sidebar = read('views', 'partials', 'ux35-sidebar.ejs');
            const shellJs = read('public', 'js', 'ux35-shell.js');
            assert.match(sidebar, /id="ux35-sidebar-filter-input"/);
            assert.match(sidebar, /id="ux35-sidebar-search-results"/);
            assert.match(sidebar, /nav-more-toggle/);
            assert.match(sidebar, /nav-more-list/);
            assert.match(sidebar, /ux35-more-<%= section.id %>/);
            assert.match(sidebar, /data-more-label=/);
            assert.doesNotMatch(sidebar, /ux35-sidebar-item-badge"><%= more\.length %>/);
            assert.match(sidebar, /id="<%= page\.badgeId %>" style="display: none;"/);
            assert.match(shellJs, /function initMoreRows/);
            assert.match(shellJs, /nav-more-list/);
            assert.match(shellJs, /bd_ux36_nav_more_open/);
        });

        it('loads global search on UX 3.5 and keeps retired UX 3.6 search chrome on disk', () => {
            const topbar = read('views', 'partials', 'ux36-topbar.ejs');
            assert.match(topbar, /data-global-search/);
            assert.match(topbar, /id="ux36-search-trigger"/);
            assert.match(topbar, /aria-keyshortcuts="Control\+K/);

            const layout = read('views', 'layouts', 'main.ejs');
            assert.match(layout, /\/js\/ui-search\.js/);
            assert.match(layout, /searchPages:/);
            assert.match(layout, /searchCaps:/);

            const client = read('public', 'js', 'ui-search.js');
            assert.ok(client.includes('window.BetterDesk.searchPages'));
            assert.ok(client.includes('window.BetterDesk.searchPages) || []'));
            assert.ok(client.includes('e.ctrlKey || e.metaKey'));
        });

        it('does not offer a shell switch in the UX 3.5 topbar', () => {
            const topbar = read('views', 'partials', 'ux35-topbar.ejs');
            assert.doesNotMatch(topbar, /id="ui-shell-toggle"/);
            assert.doesNotMatch(topbar, /ux36-shell-toggle|ux36-beta-chip|data-target-shell/);
            assert.doesNotMatch(topbar, /data-ui-shell-switch/);

            const html = ejs.render(topbar, {
                _: (key) => key,
                appName: 'BetterDesk',
                branding: {},
                user: { username: 'admin' },
                availableLanguageList: [],
                lang: 'en',
                currentPage: 'dashboard',
                uiShellBeta: false,
            }, { filename: path.join(root, 'views', 'partials', 'ux35-topbar.ejs') });
            assert.doesNotMatch(html, /science|BETA|ui-shell-toggle/);
            assert.doesNotMatch(html, /id="refresh-btn"/);
        });

        it('keeps the preference API CSRF-protected and UX 3.5-only', () => {
            const routes = read('routes', 'ui-shell.routes.js');
            assert.match(routes, /router\.post\('\/api\/ui-shell', requireAuth/);
            assert.match(routes, /SUPPORTED_SHELLS\.join/);
            assert.match(routes, /writeUx35Cookie|SHELL_UX35/);

            const client = read('public', 'js', 'ui-shell.js');
            assert.match(client, /X-CSRF-Token/);
            assert.match(client, /var SUPPORTED = \['ux35'\]/);
            assert.doesNotMatch(client, /initTopbarToggle|initSidebarSwitch|initSettingsChoice/);
        });

        it('removes the console interface switcher from Settings', () => {
            const settingsView = read('views', 'settings.ejs');
            assert.doesNotMatch(settingsView, /id="ux36-shell-panel"/);
            assert.doesNotMatch(settingsView, /name="ui-shell"/);
            assert.doesNotMatch(settingsView, /ux36\.credits/);
        });
    });

    describe('sidebar partial renders', () => {
        const renderSidebar = (currentPage = 'devices') => {
            const nav = buildNav({
                t: (key) => key,
                allows: () => true,
                can: () => true,
                role: 'admin',
                currentPage,
            });
            return ejs.render(read('views', 'partials', 'ux35-sidebar.ejs'), {
                _: (key) => key,
                currentPage,
                consoleTab: '',
                buildConsoleNav: () => nav,
                user: { username: 'admin', role: 'admin' },
                branding: {},
                cspNonce: 'nonce',
            }, { filename: path.join(root, 'views', 'partials', 'ux35-sidebar.ejs') });
        };

        it('renders grouped sections from the navigation model', () => {
            const html = renderSidebar();

            assert.match(html, /data-panel="operations"/);
            assert.match(html, /data-panel="system"/);
            assert.match(html, /href="\/devices"/);
            assert.match(html, /id="reg-sidebar-badge"/);
            // The active item is the only one flagged for assistive tech.
            const current = html.match(/aria-current="page"/g) || [];
            assert.strictEqual(current.length, 1);
        });

        it('hides secondary links behind each section More row', () => {
            const html = renderSidebar('devices');
            assert.match(html, /data-more="operations"/);
            assert.match(html, /id="ux35-more-operations"/);
            assert.match(html, /data-more="people"/);
            assert.match(html, /data-more="monitor"/);
        });

        it('renders every Lab tool under the Lab section with no duplicate Lab link', () => {
            const html = renderSidebar('devices');
            const lab = html.slice(html.indexOf('data-panel="lab"'), html.indexOf('data-panel="help"') > 0 ? html.indexOf('data-panel="help"') : html.length);
            for (const href of ['/scaling', '/chat', '/toolkit', '/fleet', '/cross-platform', '/resource-control']) {
                assert.match(lab, new RegExp(`href="${href.replace(/[.?]/g, '\\$&')}"`));
            }
            assert.doesNotMatch(lab, /href="\/lab"/);
            assert.ok((lab.match(/>lab<|>nav\.lab</g) || []).length <= 1);
        });
    });
});
