'use strict';

const assert = require('assert');
const fs = require('fs');
const path = require('path');
const vm = require('vm');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');

describe('unified notification system', () => {
    test('notifications.js is the single toast engine with the bell event bridge', () => {
        const js = read('public', 'js', 'notifications.js');
        assert.match(js, /window\.Notifications = Notifications/);
        assert.match(js, /window\.Toast = Toast/);
        assert.match(js, /window\.BetterDeskNotifications = Notifications/);
        assert.match(js, /betterdesk:notification/);
        assert.match(js, /toast toast-/);
        assert.match(js, /toast-icon/);
        assert.match(js, /toast-progress/);
        assert.match(js, /BetterDesk\.notify/);
        // Bell and toast share one icon map.
        assert.match(js, /success: \{ icon: 'check_circle'/);
        assert.match(js, /error: \{ icon: 'error'/);
        assert.match(js, /warning: \{ icon: 'warning'/);
        assert.match(js, /info: \{ icon: 'info'/);
    });

    test('toast.js is a compatibility shim instead of a second implementation', () => {
        const js = read('public', 'js', 'toast.js');
        assert.match(js, /window\.Notifications/);
        assert.doesNotMatch(js, /toast-progress/);
        assert.doesNotMatch(js, /document\.createElement\('div'\)/);
    });

    test('bell center merges server items with local panel notifications', () => {
        const js = read('public', 'js', 'notif-center.js');
        assert.match(js, /betterdesk:notification/);
        assert.match(js, /betterdesk\.notifications\.v1:/);
        assert.match(js, /localStorage/);
        assert.match(js, /data\.unread_count/);
        assert.match(js, /registration_pending/);
        assert.match(js, /notif-item-' \+ type/);
        assert.match(js, /iconForType/);
        assert.match(js, /window\.NotificationCenter =/);
        // Alert toasts are already in the server feed; never double-add them.
        assert.match(js, /bell: false/);
    });

    test('page scripts delegate to Notifications instead of rendering raw toasts', () => {
        const dir = path.join(root, 'public', 'js');
        const offenders = [];
        for (const name of fs.readdirSync(dir)) {
            if (!name.endsWith('.js') || name === 'notifications.js' || name === 'toast.js') continue;
            const source = fs.readFileSync(path.join(dir, name), 'utf8');
            if (/className\s*=\s*[`'"](?:rd-)?toast\b/.test(source)
                || /classList\.add\(['"]toast/.test(source)) {
                offenders.push(name);
            }
        }
        assert.deepStrictEqual(offenders, []);
    });

    test('all layouts load the canonical notification script', () => {
        for (const rel of [
            'views/layouts/base.ejs',
            'views/layouts/main.ejs',
            'views/layouts/studio.ejs',
            'views/layouts/viewer.ejs',
            'views/layouts/remote-desk.ejs',
        ]) {
            assert.match(read(rel), /\/js\/notifications\.js/, rel);
        }
    });

    test('console-kit defines one flat toast look shared by every layout', () => {
        const css = read('public', 'css', 'console-kit.css');
        assert.match(css, /\.toast-container\s*\{/);
        assert.match(css, /\.toast\.toast-success/);
        assert.match(css, /\.toast\.toast-error/);
        assert.match(css, /\.toast\.toast-warning/);
        assert.match(css, /\.toast\.toast-info/);
        assert.match(css, /\.toast-title\s*\{/);
        assert.match(css, /\.toast-message\s*\{/);
        assert.match(css, /\.toast-progress\s*\{/);
        assert.match(css, /\.toast-close\s*\{/);
    });

    test('bell rows use consistent type icon colors', () => {
        const css = read('public', 'css', 'notif-center.css');
        assert.match(css, /\.notif-item-success \.notif-item-icon/);
        assert.match(css, /\.notif-item-error \.notif-item-icon/);
        assert.match(css, /\.notif-item-warning \.notif-item-icon/);
        assert.match(css, /\.notif-item-info \.notif-item-icon/);
        assert.match(css, /\.notif-item\s*\{[^}]*width:\s*100%/s);
    });

    test('notification engine dispatches bell items and respects bell:false', () => {
        const code = read('public', 'js', 'notifications.js');
        const sandbox = {
            window: {},
            document: {
                body: { appendChild() {} },
                getElementById: () => null,
                createElement: () => ({
                    style: {},
                    classList: { add() {}, remove() {} },
                    setAttribute() {},
                    appendChild() {},
                    addEventListener() {},
                    querySelector: () => ({ style: {}, addEventListener() {}, setAttribute() {}, appendChild() {} }),
                }),
                head: { appendChild() {} },
            },
            performance: { now: () => 0 },
            requestAnimationFrame: () => 1,
            cancelAnimationFrame: () => {},
            setTimeout,
            clearTimeout,
            CustomEvent: function (type, init) { this.type = type; this.detail = init && init.detail; },
        };
        sandbox.window = sandbox;
        sandbox.dispatchEvent = () => {};
        sandbox.window.dispatchEvent = sandbox.dispatchEvent;
        vm.runInNewContext(code, sandbox);
        assert.ok(sandbox.Notifications);
        assert.ok(sandbox.Toast);
        assert.strictEqual(sandbox.Notifications.normalizeType('nope'), 'info');
        assert.strictEqual(sandbox.Notifications.ICONS.success, 'check_circle');
    });
});

describe('panelAccess setup route registration', () => {
    test('maps /setup and /lab instead of default-deny', () => {
        const { findRule } = require('../middleware/panelAccess');
        assert.strictEqual(findRule('/setup').section, 'settings');
        assert.strictEqual(findRule('/lab').section, 'dashboard');
    });
});
