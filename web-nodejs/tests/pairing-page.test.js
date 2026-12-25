'use strict';

/**
 * The pairing page is for the operator, not for the device.
 *
 * It used to look like a client setup form: a "Server address" field the operator
 * was expected to fill in, and a code only after pressing a button. That reads as
 * "pair this panel with a server", which is not what the page does — the panel IS
 * the server. The operator's only job is to hand a code to somebody installing the
 * client, so the page now mints one on arrival and shows the address to type.
 *
 * The client already supports this (BetterDesk-Client, "Connect with a code":
 * address + 6 characters), and the Go endpoint accepts exactly that.
 */

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const ejs = require('ejs');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');
const en = JSON.parse(read('lang', 'en.json'));
const { buildNav } = require('../lib/consoleNav');

const translate = (key) => key.split('.').reduce((cur, part) => (
    cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
), en) || key;

function renderPage(extra = {}) {
    const nav = buildNav({ t: translate, allows: () => true, can: () => true, role: 'admin', currentPage: 'pairing' });
    const file = path.join(root, 'views', 'pairing.ejs');
    return ejs.render(fs.readFileSync(file, 'utf8'), {
        _: translate,
        t: translate,
        lang: 'en',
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
        currentPage: 'pairing',
        activePage: 'pairing',
        consoleTab: '',
        breadcrumb: [],
        suggested_host: 'desk.example.com',
        betterrdp_enabled: false,
        betterrdp_state: 'disabled',
        betterrdp_api_url: '',
        ...extra,
    }, { filename: file, root: path.join(root, 'views'), _with: true });
}

describe('pairing page hands out a code', () => {
    const html = renderPage();
    const script = read('public', 'js', 'pairing.js');

    it('shows the code before the operator touches anything', () => {
        assert.match(html, /id="pairing-code"/, 'the code block is missing');
        // Minted on load, not on click: the page exists to give out a code.
        assert.match(script, /if \(\$\('pairing-code'\)\) generate\(\)/,
            'the page must mint a code on arrival');
    });

    it('no longer asks the operator for a server address', () => {
        // The old form had a host input; the panel already knows its own address.
        assert.doesNotMatch(html, /id="pairing-host"/, 'the server-address input is back');
        assert.doesNotMatch(html, /id="pairing-label"/, 'the operator should not have to label a pairing');
        // The address is still shown — it is what the user types.
        assert.match(html, /id="pairing-code-host"/);
        assert.match(html, new RegExp(en.pairing.client_address.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
    });

    it('groups the code so it can be read aloud', () => {
        // 6 characters shown as ABC-DEF; the client strips separators.
        assert.match(script, /match\(\/\.\{1,3\}\/g\)/, 'the code should be grouped in threes');
        assert.match(script, /pairing-code-group/);
    });

    it('keeps the copy and regenerate controls', () => {
        assert.match(html, /id="pairing-copy"/);
        assert.match(html, /id="pairing-generate"/);
        assert.match(script, /navigator\.clipboard\.writeText/);
    });

    it('keeps the address the panel rendered, not the loopback one Go may report', () => {
        // Behind a reverse proxy the Go server answers with the address the panel
        // used to reach it (127.0.0.1), which would tell the user to connect to
        // their own machine. The page already renders the resolved public address.
        assert.match(script, /function isLoopbackHost/);
        assert.match(script, /const rendered = String\(el\.textContent \|\| ''\)\.trim\(\)/);
        assert.match(script, /if \(rendered && !isLoopbackHost\(rendered\)\) return;/);
    });

    it('resolves the address the panel knows, not a function that does not exist', () => {
        // The route used to call getPublicEndpoints(), which the service does not
        // export, so the field was always empty and Go's loopback answer leaked in.
        const routes = read('routes', 'pairing.routes.js');
        assert.match(routes, /clientConfigHost'?\)?\.resolveClientFacingHost\(req\)|resolveClientFacingHost\(req\)/);
        assert.doesNotMatch(routes, /getPublicEndpoints/,
            'getPublicEndpoints does not exist on that service');
    });

    it('lists active codes so the operator can revoke one', () => {
        assert.match(html, /id="pairing-tbody"/);
        assert.match(script, /\/api\/panel\/pairing\/codes/);
        assert.match(html, new RegExp(en.common.refresh), 'the refresh label must resolve, not show a key');
    });

    it('shows BetterRDP guidance and the API address only when enabled', () => {
        assert.match(html, /id="pairing-betterrdp-info"/, 'BetterRDP guidance must stay visible when disabled');
        assert.match(html, /data-betterrdp-state="disabled"/);
        assert.doesNotMatch(html, /id="pairing-betterrdp-url"/, 'disabled BetterRDP must not show an API address');
        assert.match(html, new RegExp(en.pairing.betterrdp_status_disabled.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
        const enabled = renderPage({
            betterrdp_state: 'enabled',
            betterrdp_enabled: true,
            betterrdp_api_url: 'http://78.31.94.73:21114',
        });
        assert.match(enabled, /id="pairing-betterrdp-url">http:\/\/78\.31\.94\.73:21114</);
        assert.match(enabled, /data-betterrdp-state="enabled"/);
        assert.match(enabled, new RegExp(en.pairing.betterrdp_address.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
        assert.match(enabled, new RegExp(en.pairing.betterrdp_hint.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
        assert.match(enabled, new RegExp(en.pairing.betterrdp_status_enabled.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
        const misconfigured = renderPage({ betterrdp_state: 'misconfigured', betterrdp_enabled: false });
        assert.match(misconfigured, /data-betterrdp-state="misconfigured"/);
        assert.match(misconfigured, new RegExp(en.pairing.betterrdp_status_misconfigured.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')));
        assert.doesNotMatch(misconfigured, /id="pairing-betterrdp-url"/);
        const escaped = renderPage({
            betterrdp_state: 'enabled',
            betterrdp_enabled: true,
            betterrdp_api_url: 'http://x.test/"><script>alert(1)</script>',
        });
        assert.ok(escaped.includes('&lt;script&gt;alert(1)&lt;/script&gt;'));
        assert.ok(!escaped.includes('<script>alert(1)</script>'));
    });

    it('has every string it renders in all locales', () => {
        const locales = fs.readdirSync(path.join(root, 'lang')).filter((f) => f.endsWith('.json'));
        const required = ['title', 'subtitle', 'code_hint', 'expires_in', 'copy', 'new_code',
            'client_address', 'betterrdp_address', 'betterrdp_hint', 'betterrdp_info_title',
            'betterrdp_info_intro', 'betterrdp_status_enabled', 'betterrdp_status_disabled',
            'betterrdp_status_misconfigured', 'betterrdp_requirements_title', 'betterrdp_requirements',
            'betterrdp_steps_title', 'betterrdp_step1', 'betterrdp_step2', 'betterrdp_step3',
            'betterrdp_step4', 'betterrdp_step5', 'betterrdp_docs_link',
            'active_title', 'active_hint', 'col_label', 'revoke'];
        const remoteRequired = ['host_fingerprint', 'username_placeholder', 'password_placeholder',
            'credentials_required', 'remember_label', 'remember_hint', 'loading_saved', 'saved_loaded',
            'load_error', 'saving', 'saved_ok', 'save_error', 'cleared_ok', 'clear_error'];
        const errorsRequired = ['invalid_credentials', 'account_unavailable', 'engine_not_ready',
            'session_limit', 'rdp_unavailable', 'rate_limited', 'session_failed'];
        const missing = [];
        for (const file of locales) {
            const json = JSON.parse(read('lang', file));
            for (const key of required) {
                if (!json.pairing || !json.pairing[key]) missing.push(`${file}:pairing.${key}`);
            }
            for (const key of remoteRequired) {
                if (!json.remote || !json.remote.betterrdp || !json.remote.betterrdp[key]) {
                    missing.push(`${file}:remote.betterrdp.${key}`);
                }
            }
            for (const key of errorsRequired) {
                if (!json.remote || !json.remote.betterrdp || !json.remote.betterrdp.errors
                    || !json.remote.betterrdp.errors[key]) {
                    missing.push(`${file}:remote.betterrdp.errors.${key}`);
                }
            }
            if (!json.common || !json.common.refresh) missing.push(`${file}:common.refresh`);
        }
        assert.deepStrictEqual(missing, []);
    });

    it('translates the Windows credential fields in Polish', () => {
        const pl = JSON.parse(read('lang', 'pl.json'));
        const rb = pl.remote.betterrdp;
        assert.notStrictEqual(rb.username_placeholder, en.remote.betterrdp.username_placeholder);
        assert.notStrictEqual(rb.password_placeholder, en.remote.betterrdp.password_placeholder);
        assert.notStrictEqual(rb.remember_label, en.remote.betterrdp.remember_label);
        assert.notStrictEqual(rb.credentials_required, en.remote.betterrdp.credentials_required);
    });
});
