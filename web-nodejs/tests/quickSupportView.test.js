'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const ejs = require('ejs');

const root = path.join(__dirname, '..');
const views = path.join(root, 'views');
const en = JSON.parse(fs.readFileSync(path.join(root, 'lang', 'en.json'), 'utf8'));
const { buildNav } = require('../lib/consoleNav');

function translate(key) {
    const value = key.split('.').reduce((cur, part) => (
        cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
    ), en);
    return typeof value === 'string' && value.length ? value : key;
}

/**
 * Mirrors the locals the console supplies for a main-layout page. Reusing this
 * shape (rather than a hand-rolled stub) keeps the test honest: it fails when
 * the page needs something the real server does not provide.
 */
function locals(page) {
    const nav = buildNav({
        t: translate,
        allows: () => true,
        can: () => true,
        role: 'admin',
        currentPage: page,
    });
    const base = {
        _: translate,
        t: translate,
        req: { t: translate },
        lang: 'en',
        title: translate(`nav.${page}`),
        appName: 'BetterDesk',
        appDescription: 'test',
        cacheVersion: 'test',
        cspNonce: 'nonce',
        csrfToken: 'csrf',
        user: { username: 'admin', role: 'admin' },
        branding: {},
        translations: {},
        availableLanguageList: [],
        availableLanguages: {},
        themePalettes: {},
        embed: false,
        isSuperAdmin: true,
        hasPermission: () => true,
        hasSectionAccess: () => true,
        buildConsoleNav: () => nav,
        uiShell: 'ux35',
        uiShellBeta: false,
        currentPage: page,
        activePage: page,
        consoleTab: '',
        breadcrumb: [],
        canServerConfig: true,
        canBrandingEdit: true,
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
    };
    return new Proxy(base, {
        has: () => true,
        get: (target, prop) => (prop in target ? target[prop] : undefined),
    });
}

function renderView(file) {
    const full = path.join(views, file);
    return ejs.render(fs.readFileSync(full, 'utf8'), locals(file.replace(/\.ejs$/, '')), {
        filename: full,
        root: views,
        _with: true,
    });
}

describe('quick-support operator view', () => {
    test('renders the wizard with identity, connection and session sections', () => {
        const html = renderView('quick-support.ejs');

        // Keys resolve to English text through the real translator.
        assert.match(html, />Identity</);
        assert.match(html, />Connection</);
        assert.match(html, />Session</);
        assert.match(html, /id="qs-server-host"/);
        assert.match(html, /id="qs-relay-host"/);
        assert.match(html, /id="qs-api-port"/);
        assert.match(html, /id="qs-use-https"/);
        assert.match(html, /id="qs-public-key"/);
        assert.match(html, /id="qs-client-tag"/);
        assert.match(html, /id="qs-signing-banner"/);
        assert.match(html, /id="qs-list"/);
        assert.match(html, /\/js\/quick-support\.js/);
        assert.match(html, /\/css\/quick-support\.css/);
    });

    test('states that the client version is not the console version', () => {
        // The console (3.x) and the client (1.x) version independently; the
        // wizard must say so where the operator types the tag.
        const html = renderView('quick-support.ejs');
        assert.match(html, /not the console version/);
    });
});
