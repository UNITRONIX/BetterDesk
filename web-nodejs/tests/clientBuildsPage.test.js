'use strict';

/**
 * Render smoke test for the client-builds page view.
 *
 * The page carries its whole script inline (the console asset drift check owns
 * the shared public/js tree), so a template error would only surface when a
 * real server renders it. This test renders the EJS with the same locals the
 * layouts need and asserts the controls and the nonced script made it out.
 */

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const ejs = require('ejs');

const root = path.join(__dirname, '..');
const views = path.join(root, 'views');
const en = JSON.parse(fs.readFileSync(path.join(root, 'lang', 'en.json'), 'utf8'));

const translate = (key) => key.split('.').reduce((cur, part) => (
    cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
), en) || key;

const locals = {
    _: translate,
    t: translate,
    req: { t: translate },
    title: translate('client_builds.title'),
    pageStyles: [],
    pageScripts: [],
    lang: 'en',
    appName: 'BetterDesk',
    appDescription: 'test',
    cacheVersion: 'test',
    cspNonce: 'test-nonce',
    csrfToken: 'csrf',
    user: { username: 'admin', role: 'admin' },
    branding: {},
    translations: en,
    availableLanguageList: [],
    availableLanguages: {},
    themePalettes: {},
    embed: false,
    isSuperAdmin: true,
    hasPermission: () => true,
    hasSectionAccess: () => true,
    buildConsoleNav: () => [],
    uiShell: 'ux35',
    uiShellBeta: false,
    currentPage: 'client-builds',
    activePage: 'client-builds',
    consoleTab: '',
    breadcrumb: [{ label: translate('client_builds.title') }],
    canServerConfig: true,
    canBrandingEdit: true,
    sessionPolicy: null,
};

describe('Client builds page view', () => {
    it('renders the unified Agent Generator page controls', () => {
        const file = path.join(views, 'client-builds.ejs');
        const html = ejs.render(fs.readFileSync(file, 'utf8'), locals, { filename: file, root: views, _with: true });

        assert.match(html, /id="generator-agents-page"/, 'generator page wrapper missing');
        assert.match(html, /id="ga-open-wizard"/, 'configuration wizard button missing');
        assert.match(html, /id="ga-config-summary"/, 'configuration summary missing');
        assert.match(html, /id="agents-sync-card"/, 'imported releases tile missing');
        assert.match(html, /id="agents-release-list"/, 'imported release list missing');
        assert.match(html, /id="agents-sync-release"/, 'release sync button missing');
        assert.match(html, /id="cb-sync-btn"/, 'sync button missing');
        assert.match(html, /id="cb-build-btn"/, 'build button missing');
        assert.match(html, /id="cb-refresh-btn"/, 'refresh-tokens button missing');
        assert.match(html, /id="cb-published"/, 'published update panel missing');
        assert.match(html, /id="cb-epoch"/, 'token epoch panel missing');
        assert.match(html, /id="cb-toolchain"/, 'toolchain panel missing');
        assert.match(html, /id="cb-base-releases"/, 'base releases table missing');
        assert.match(html, /id="cb-packages"/, 'packages table missing');
        assert.doesNotMatch(html, /onclick=/, 'CSP forbids inline event handlers');
        assert.doesNotMatch(html, /Public portal provides generic signed builds/i, 'outdated distribution block must be gone');

        const script = fs.readFileSync(path.join(root, 'public', 'js', 'agents.js'), 'utf8');
        assert.match(script, /api\/panel\/client-builds/, 'the page must call the build proxy routes');
        assert.match(script, /api\/generator\/settings/, 'the wizard must load and save generator settings');
        assert.match(script, /api\/agent-releases\/sync/, 'the page must sync GitHub agent releases');
        assert.doesNotMatch(script, /(^|[^.\w])(alert|confirm|prompt)\s*\(/, 'native browser dialogs are forbidden');
        assert.ok(script.length > 1000, 'page script missing');
    });

    it('keeps the client_builds and generator_agents namespaces complete in the EN baseline', () => {
        const ns = en.client_builds;
        assert.ok(ns && typeof ns === 'object', 'client_builds namespace missing');
        ['title', 'hint', 'sync', 'build', 'publish', 'refresh_tokens', 'token_epoch', 'toolchain']
            .forEach((key) => assert.ok(typeof ns[key] === 'string' && ns[key], `client_builds.${key} missing`));
        const gen = en.generator_agents;
        assert.ok(gen && typeof gen === 'object', 'generator_agents namespace missing');
        ['title', 'subtitle', 'configure', 'edit', 'imported_title', 'imported_hint', 'build_title']
            .forEach((key) => assert.ok(typeof gen[key] === 'string' && gen[key], `generator_agents.${key} missing`));
        assert.strictEqual(en.nav.generator_agents, 'Agent Generator');
    });
});