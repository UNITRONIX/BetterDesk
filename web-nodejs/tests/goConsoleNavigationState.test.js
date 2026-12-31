'use strict';

const fs = require('fs');
const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const D = require(path.join(goWeb, 'assets', 'js', 'deployment.js'));

const navPages = [
    { path: '/automation', label_key: 'nav.automation', fallback: 'Automation', configured: false, hidden: false },
    { path: '/network', label_key: 'nav.network', fallback: 'Network', configured: false, hidden: false },
    { path: '/fleet', label_key: 'nav.fleet', fallback: 'Fleet', configured: true, hidden: false },
    { path: '/chat', label_key: 'nav.chat', fallback: 'Chat', configured: true, hidden: false }
];

describe('Go console navigation state — pure helpers', () => {
    test('nextHiddenPages hides, restores, dedupes and sorts pages', () => {
        expect(D.nextHiddenPages([], '/automation', true)).toEqual(['/automation']);
        expect(D.nextHiddenPages(['/automation'], '/network', true)).toEqual(['/automation', '/network']);
        expect(D.nextHiddenPages(['/network', '/automation', '/automation'], '/network', false)).toEqual(['/automation']);
        expect(D.nextHiddenPages(['/automation'], '/automation', true)).toEqual(['/automation']);
        expect(D.nextHiddenPages(['/automation'], '/network', false)).toEqual(['/automation']);
        expect(D.nextHiddenPages(null, '/automation', true)).toEqual(['/automation']);
        expect(D.nextHiddenPages(['/automation'], '', true)).toEqual(['/automation']);
    });

    test('unconfiguredSuggestions lists solid-unconfigured pages that are not hidden', () => {
        const suggestions = D.unconfiguredSuggestions(navPages, ['/network']);
        expect(suggestions.map((p) => p.path)).toEqual(['/automation']);
        expect(D.unconfiguredSuggestions(navPages, ['/automation', '/network'])).toEqual([]);
        expect(D.unconfiguredSuggestions(null, [])).toEqual([]);
        // Pages with configured=true (or unknown default) are never suggested.
        expect(D.unconfiguredSuggestions(navPages, []).some((p) => p.path === '/fleet')).toBe(false);
    });

    test('navPageLabel resolves the localized label with a safe fallback', () => {
        expect(D.navPageLabel(navPages, '/automation')).toBe('Automation');
        expect(D.navPageLabel(navPages, '/unknown')).toBe('/unknown');
        expect(D.navPageLabel(null, '/network')).toBe('/network');
    });

    test('renderHiddenTabs lists hidden pages with restore and unconfigured suggestions with hide', () => {
        const html = D.renderHiddenTabs(['/network'], navPages);
        expect(html).toContain('data-deployment-section="hidden_tabs"');
        expect(html).toContain('data-hidden-page="/network"');
        expect(html).toContain('data-deployment-action="show-tab"');
        expect(html).toContain('data-page="/network"');
        expect(html).toContain('Show again');
        expect(html).toContain('data-suggestion-page="/automation"');
        expect(html).toContain('data-deployment-action="hide-tab"');
        expect(html).toContain('Not configured pages');
        expect(html).not.toContain('data-suggestion-page="/network"');
        expect(html).not.toContain('data-suggestion-page="/fleet"');

        const empty = D.renderHiddenTabs([], navPages);
        expect(empty).toContain('No hidden tabs.');
        expect(empty).toContain('data-deployment-action="hide-tab"');
    });
});

describe('Go console navigation state — markup contracts', () => {
    const js = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'deployment.js'), 'utf8');
    const consoleJs = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'console.js'), 'utf8');
    const sidebar = fs.readFileSync(path.join(goWeb, 'templates', 'partials', 'sidebar.html'), 'utf8');
    const notice = fs.readFileSync(path.join(goWeb, 'templates', 'partials', 'deployment_notice.html'), 'utf8');
    const layout = fs.readFileSync(path.join(goWeb, 'templates', 'layouts', 'app.html'), 'utf8');
    const css = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'ux35.css'), 'utf8');

    test('hub writes hidden tabs through the nav prefs endpoint and re-renders', () => {
        expect(js).toContain('/api/panel/nav/prefs');
        expect(js).toContain('hidden_pages: next');
        expect(js).toContain('data-deployment-action="show-tab"');
        expect(js).toContain('data-deployment-action="hide-tab"');
        expect(js).toContain('deployment.hidden_tabs_show');
        expect(js).toContain('deployment.hidden_tabs_hide');
        expect(js).toContain('deployment.suggestions_title');
        expect(js).toContain('deployment.suggestions_hint');
        expect(js).toContain('deployment.nav_prefs_failed');
        expect(js).toContain('nav_pages');
        expect(js).toContain('location.reload');
    });

    test('sidebar renders the subtle localized marker and page hooks', () => {
        expect(sidebar).toContain('data-nav-page="{{.Page}}"');
        expect(sidebar).toContain('ux35-nav-unconfigured');
        expect(sidebar).toContain('deployment.status_not_configured');
        expect(sidebar).toContain('sr-only');
        expect(css).toContain('.ux35-nav-unconfigured');
        expect(css).toContain('.deployment-upgrade-notice');
    });

    test('upgrade notice banner links to the hub and acknowledges through the API', () => {
        expect(layout).toContain('{{template "deployment_notice" .}}');
        expect(notice).toContain('deployment-upgrade-notice');
        expect(notice).toContain('data-notice-ack="{{.Viewer.Notice.Key}}"');
        expect(notice).toContain('href="{{.Viewer.Notice.Href}}"');
        expect(notice).toContain('{{.T .Viewer.Notice.TitleKey}}');
        expect(notice).toContain('{{.T .Viewer.Notice.BodyKey}}');
        expect(notice).toContain('{{.T .Viewer.Notice.ActionKey}}');
        expect(consoleJs).toContain('/api/panel/notices/');
        expect(consoleJs).toContain('data-notice-ack');
        expect(consoleJs).toContain('X-CSRF-Token');
    });

    test('locales ship the new navigation-state keys', () => {
        const i18nDir = path.join(goWeb, 'i18n');
        const locales = fs.readdirSync(i18nDir).filter((f) => f.endsWith('.json'));
        expect(locales.length).toBeGreaterThanOrEqual(27);
        for (const file of locales) {
            const data = JSON.parse(fs.readFileSync(path.join(i18nDir, file), 'utf8'));
            const dep = data.deployment || {};
            const noticeEntry = (dep.notices && dep.notices.deployment_center_v1) || {};
            for (const [key, value] of [
                ['deployment.hidden_tabs_show', dep.hidden_tabs_show],
                ['deployment.hidden_tabs_hide', dep.hidden_tabs_hide],
                ['deployment.suggestions_title', dep.suggestions_title],
                ['deployment.suggestions_hint', dep.suggestions_hint],
                ['deployment.nav_prefs_failed', dep.nav_prefs_failed],
                ['deployment.notices.deployment_center_v1.body', noticeEntry.body],
                ['deployment.notices.deployment_center_v1.action', noticeEntry.action]
            ]) {
                expect(typeof value).toBe('string');
                expect(value.trim().length).toBeGreaterThan(0);
                if (file !== 'en.json') {
                    expect(value).not.toBe(key);
                }
            }
        }
    });
});
