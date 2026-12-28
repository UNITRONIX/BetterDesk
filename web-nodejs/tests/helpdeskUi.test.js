'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const ejs = require('ejs');

const root = path.join(__dirname, '..');
const views = path.join(root, 'views');
const en = JSON.parse(fs.readFileSync(path.join(root, 'lang', 'en.json'), 'utf8'));
const { buildNav } = require('../lib/consoleNav');
const helpdeskCss = fs.readFileSync(path.join(root, 'public', 'css', 'helpdesk.css'), 'utf8');

function translate(key) {
    const value = key.split('.').reduce((cur, part) => (
        cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
    ), en);
    return typeof value === 'string' && value.length ? value : key;
}

function makeLocals(page, { canWrite = true, pageLocals = {} } = {}) {
    const nav = buildNav({
        t: translate,
        allows: () => true,
        can: (perm) => (perm === 'helpdesk.write' ? canWrite : true),
        role: canWrite ? 'admin' : 'viewer',
        currentPage: page,
    });
    const base = {
        _: translate,
        t: translate,
        req: { t: translate },
        lang: 'en',
        title: 'test',
        appName: 'BetterDesk',
        appDescription: 'test',
        cacheVersion: 'test',
        cspNonce: 'nonce',
        csrfToken: 'csrf',
        user: { username: 'admin', role: canWrite ? 'admin' : 'viewer' },
        branding: {},
        translations: {},
        availableLanguageList: [],
        availableLanguages: {},
        themePalettes: {},
        embed: false,
        isSuperAdmin: canWrite,
        hasPermission: (perm) => (perm === 'helpdesk.write' ? canWrite : true),
        hasSectionAccess: () => true,
        buildConsoleNav: () => nav,
        uiShell: 'ux35',
        uiShellBeta: false,
        currentPage: page,
        activePage: page,
        consoleTab: '',
        breadcrumb: [],
        canServerConfig: canWrite,
        canBrandingEdit: canWrite,
        sessionPolicy: null,
        appVersion: '3.6.0-test',
        consoleSearchPages: [],
        pageStyles: [],
        pageScripts: [],
        escapeHtml: (value) => String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;'),
        safeJsonScript: (value) => JSON.stringify(value === undefined ? null : value)
            .replace(/</g, '\\u003c')
            .replace(/>/g, '\\u003e')
            .replace(/&/g, '\\u0026'),
        ...pageLocals,
    };
    return new Proxy(base, {
        has: () => true,
        get: (target, prop) => (prop in target ? target[prop] : undefined),
    });
}

function renderView(file, localsOptions) {
    const full = path.join(views, file);
    return ejs.render(fs.readFileSync(full, 'utf8'), makeLocals(file.replace(/\.ejs$/, ''), localsOptions), {
        filename: full,
        root: views,
        _with: true,
    });
}

describe('helpdesk operator views', () => {
    test('hidden overlays cannot display or intercept clicks', () => {
        assert.match(helpdeskCss, /\[hidden\]\s*\{\s*display:\s*none\s*!important\s*;/);
        for (const selector of ['.hd-modal-overlay', '.hd-drawer', '.hd-drawer-overlay']) {
            const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
            assert.match(helpdeskCss, new RegExp(`${escaped}\\[hidden\\]\\s*\\{\\s*display:\\s*none\\s*;`));
        }
        const html = renderView('tickets.ejs', { pageLocals: { helpdeskTab: 'tickets', helpdeskView: 'all' } });
        for (const id of ['hd-create-modal', 'hd-drawer', 'hd-drawer-overlay']) {
            assert.match(html, new RegExp(`id="${id}"[^>]*\\bhidden(?:\\s|>)`));
        }
    });

    test('helpdesk headings and action icons use the console type scale', () => {
        assert.match(helpdeskCss, /\.hd-page \.page-title h1\s*\{[^}]*font-size:\s*1\.5rem\s*;/);
        assert.match(helpdeskCss, /\.hd-page \.page-subtitle\s*\{[^}]*font-size:\s*0\.875rem\s*;/);
        assert.match(helpdeskCss, /\.hd-page \.tab-btn \.material-icons[^{}]*\{[^}]*font-size:\s*18px\s*;/);
    });

    test('every helpdesk icon is included in both shipped font subsets', () => {
        const html = renderView('tickets.ejs', { pageLocals: { helpdeskTab: 'tickets', helpdeskView: 'all' } })
            + renderView('helpdesk-overview.ejs', { pageLocals: { helpdeskTab: 'overview' } });
        const icons = Array.from(html.matchAll(/class="[^"]*\bmaterial-icons\b[^"]*"[^>]*>\s*([a-z][a-z0-9_]+)\s*</g), (match) => match[1]);
        assert.ok(icons.includes('support_agent'), 'helpdesk navigation icon must be checked');
        for (const directory of ['public/fonts', '../betterdesk-server/web/assets/fonts']) {
            const version = fs.readFileSync(path.join(root, directory, 'MATERIAL_SYMBOLS_VERSION.txt'), 'utf8');
            const shipped = new Set(version.split('Icons (alphabetical):')[1].trim().split(','));
            for (const icon of icons) assert.ok(shipped.has(icon), `${icon} missing from ${directory}`);
        }
    });

    test('tickets page renders module tabs, view tabs, table, drawer and create modal', () => {
        const html = renderView('tickets.ejs', { pageLocals: { helpdeskTab: 'tickets', helpdeskView: 'escalated' } });
        assert.match(html, /id="helpdesk-tickets-page"/);
        assert.match(html, /data-view="escalated"/);
        assert.match(html, /data-can-write="true"/);
        assert.match(html, /href="\/helpdesk"/);
        assert.match(html, /href="\/tickets\?tab=help-requests"/);
        assert.match(html, /href="\/tickets\?tab=escalated"[^>]*class="hd-view-tab is-active"/);
        assert.match(html, /href="\/tickets\?tab=unassigned"/);
        assert.match(html, /id="hd-search"/);
        assert.match(html, /id="hd-tickets-body"/);
        assert.match(html, /id="hd-drawer"/);
        assert.match(html, /id="hd-create-modal"/);
        assert.match(html, /id="hd-new-ticket"/);
        assert.match(html, /\/css\/helpdesk\.css/);
        assert.match(html, /\/js\/tickets\.js/);
    });

    test('viewer (no helpdesk.write) gets a read-only tickets page', () => {
        const html = renderView('tickets.ejs', { canWrite: false, pageLocals: { helpdeskTab: 'tickets', helpdeskView: 'all' } });
        assert.match(html, /data-can-write="false"/);
        assert.ok(!html.includes('id="hd-new-ticket"'), 'viewer must not get the create button');
        assert.ok(!html.includes('id="hd-create-modal"'), 'viewer must not get the create modal');
        assert.match(html, /id="hd-drawer"/);
    });

    test('overview page renders KPIs and helpdesk widgets with active Overview tab', () => {
        const html = renderView('helpdesk-overview.ejs', { pageLocals: { helpdeskTab: 'overview' } });
        assert.match(html, /id="helpdesk-overview-page"/);
        assert.match(html, /id="hd-kpi-open"/);
        assert.match(html, /id="hd-kpi-overdue"/);
        assert.match(html, /id="hd-sla-percent"/);
        assert.match(html, /id="hd-resolved-bars"/);
        assert.match(html, /id="hd-team-body"/);
        assert.match(html, /href="\/helpdesk"[^>]*class="ui-tab is-active"/);
        assert.match(html, /\/js\/helpdesk-overview\.js/);
        assert.match(html, /\/css\/helpdesk\.css/);
    });

    test('helpdesk navigation entry is the Support hub of Operations', () => {
        const nav = buildNav({
            t: translate,
            allows: () => true,
            can: () => true,
            role: 'admin',
            currentPage: 'helpdesk',
        });
        const operations = nav.sections.find((section) => section.id === 'operations');
        assert.ok(operations, 'operations section must exist');
        const helpdesk = operations.pages.find((entry) => entry.href === '/helpdesk');
        assert.ok(helpdesk, 'helpdesk nav entry must exist');
        assert.strictEqual(helpdesk.label, 'Support');
        for (const page of ['tickets', 'help-requests']) {
            const scoped = buildNav({
                t: translate,
                allows: () => true,
                can: () => true,
                role: 'admin',
                currentPage: page,
            });
            assert.strictEqual(scoped.activePage.href, '/helpdesk', page);
        }
    });
});
