'use strict';

/**
 * Regression checks for the Stage 1 "quick wins": visible raw translation
 * keys, broken downloads, stale activity fields and disabled/dead controls.
 */

const fs = require('fs');
const path = require('path');
const ejs = require('ejs');

const CONSOLE_ROOT = path.join(__dirname, '..');
const en = JSON.parse(fs.readFileSync(path.join(CONSOLE_ROOT, 'lang', 'en.json'), 'utf8'));

function translate(key) {
    const value = key.split('.').reduce((cur, part) => (
        cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
    ), en);
    return typeof value === 'string' ? value : key;
}

function renderDevices() {
    const file = path.join(CONSOLE_ROOT, 'views', 'devices.ejs');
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
        themePalettes: {},
        embed: false,
        isSuperAdmin: true,
        hasPermission: () => true,
        hasSectionAccess: () => true,
        currentPage: 'devices',
        currentTab: 'overview',
        breadcrumb: [],
        pageStyles: [],
        pageScripts: [],
        buildConsoleNav: () => ({ sections: [], activeSection: null, activePage: null }),
    }, { filename: file, root: path.join(CONSOLE_ROOT, 'views') });
}

function read(rel) {
    return fs.readFileSync(path.join(CONSOLE_ROOT, rel), 'utf8');
}

describe('raw translation key regressions', () => {
    test('devices header renders a translated browser support link button', () => {
        const html = renderDevices();
        expect(html).toContain('id="browser-agent-enroll-btn"');
        expect(html).toContain(en.browser_agent.enroll_button);
        expect(html).not.toContain('browser_agent.enroll_button');
    });

    test('every locale defines the browser support link key', () => {
        const langDir = path.join(CONSOLE_ROOT, 'lang');
        const files = fs.readdirSync(langDir).filter((f) => f.endsWith('.json'));
        expect(files.length).toBe(27);
        for (const file of files) {
            const locale = JSON.parse(fs.readFileSync(path.join(langDir, file), 'utf8'));
            const value = locale.browser_agent && locale.browser_agent.enroll_button;
            expect(typeof value).toBe('string');
            expect(value.trim().length).toBeGreaterThan(0);
        }
    });

    test('login and desktop login no longer render the attestation medal', () => {
        for (const rel of ['views/login.ejs', 'views/desktop-login.ejs']) {
            const source = read(rel);
            expect(source).not.toContain('server-attestation-badge');
            expect(source).not.toContain('server-attestation.css');
        }
    });
});

describe('Stage 1 functional fixes', () => {
    test('public key download uses the real route and rejects error responses', () => {
        const keysJs = read('public/js/keys.js');
        expect(keysJs).toContain('/api/keys/public/download');
        expect(keysJs).not.toContain("fetch('/api/keys/download')");
        expect(keysJs).toContain('response.ok');
    });

    test('activity detail modal uses the actual API fields with legacy fallbacks', () => {
        const activityJs = read('public/js/activity.js');
        expect(activityJs).toContain('s.started_at');
        expect(activityJs).toContain('s.duration_secs');
        expect(activityJs).toContain('a.total_secs');
        expect(activityJs).toContain('a.app_name');
    });

    test('organization update shows the saved message', () => {
        const orgJs = read('public/js/organizationDetail.js');
        expect(orgJs).toContain("toast(t('org_updated'), 'success')");
        expect(orgJs).not.toContain("toast(t('edit'), 'success')");
    });

    test('network page registers create/save listeners exactly once', () => {
        const networkJs = read('public/js/network.js');
        expect((networkJs.match(/createBtn\??\.addEventListener\('click'/g) || []).length).toBe(1);
        expect((networkJs.match(/saveBtn\??\.addEventListener\('click'/g) || []).length).toBe(1);
    });

    test('enrollment rejection sends the operator reason to the API', () => {
        expect(read('public/js/registrations.js')).toContain('reason: (rejectReasonInput?.value || \'\').trim()');
        expect(read('routes/registration.routes.js')).toContain('betterdeskApi.rejectEnrollment(deviceId, ban, reason)');
        expect(read('services/betterdeskApi.js')).toContain('if (reason) body.reason = String(reason)');
        const goHandler = fs.readFileSync(
            path.join(CONSOLE_ROOT, '..', 'betterdesk-server', 'api', 'branding_handlers.go'), 'utf8');
        expect(goHandler).toContain('Reason string `json:"reason"`');
        expect(goHandler).toContain('Reason:           reason,');
    });

    test('connection mode save-and-restart confirms the pending restart immediately', () => {
        const settingsJs = read('public/js/settings.js');
        expect(settingsJs).toContain('async function saveConnectionMode(restartAfterSave = false)');
        expect(settingsJs).toContain('_restartPending = result.restartRequired;');
        expect(settingsJs).toContain('await confirmPendingRestart();');
    });

    test('dashboard does not render fictional client endpoints', () => {
        const dashboardJs = read('public/js/dashboard.js');
        expect(dashboardJs).not.toContain('FAKE_CLIENT_CONFIG');
        expect(dashboardJs).not.toContain('203.0.113.10');
        expect(dashboardJs).not.toContain('api.example.com');
    });

    test('chat page no longer advertises dead E2E controls', () => {
        const chatView = read('views/chat.ejs');
        expect(chatView).not.toContain('chat-encrypt-btn');
        expect(chatView).not.toContain('chat-e2e-banner');
        expect(chatView).not.toContain('chat-conv-info-btn');
        expect(read('public/js/chat.js')).not.toContain('initE2E(convId);');
    });

    test('user form validates the same username rules as the API', () => {
        expect(read('views/users.ejs')).toContain('pattern="[A-Za-z0-9_.@-]{3,64}"');
        expect(read('public/js/users.js')).toContain('/^[A-Za-z0-9_.@-]{3,64}$/');
    });
});
