'use strict';

/**
 * Browser support agent security contracts.
 *
 * Stage 2/3 touches a public page and public POST endpoints. These checks pin
 * the pieces that are easy to regress: CSRF exemption stays limited to the
 * token-authenticated public endpoints, CSP/Permissions-Policy allow the
 * screen share while keeping scripts strict, and the browser client never
 * claims input control.
 */

const assert = require('assert');
const fs = require('fs');
const path = require('path');

const root = path.join(__dirname, '..');
const read = (...parts) => fs.readFileSync(path.join(root, ...parts), 'utf8');

describe('browser support agent security contracts', () => {
    it('exempts only the public browser-agent POST endpoints from CSRF', () => {
        const source = read('server.js');
        const block = source.match(/const BROWSER_AGENT_PUBLIC_POST_PATHS = new Set\(\[([\s\S]*?)\]\);/);
        assert.ok(block, 'BROWSER_AGENT_PUBLIC_POST_PATHS not found');
        const paths = [...block[1].matchAll(/'([^']+)'/g)].map((m) => m[1]);
        assert.deepStrictEqual(paths.sort(), [
            '/api/browser-agents/enroll',
            '/api/browser-agents/pending',
            '/api/browser-agents/pending/ack',
            '/api/browser-agents/push/subscribe',
            '/api/browser-agents/push/unsubscribe',
        ]);
        for (const path of paths) {
            assert.ok(path.startsWith('/api/browser-agents/'));
            assert.ok(!path.includes('/enrollments'));
            assert.ok(!path.includes('/devices/'));
        }
    });

    it('allows display capture and self-hosted WebRTC media in CSP/Permissions-Policy', () => {
        const security = read('middleware', 'security.js');
        assert.match(security, /display-capture=\(self\)/);
        const mediaLine = security.match(/mediaSrc:\s*\[[^\]]+\]/);
        assert.ok(mediaLine, 'mediaSrc directive missing');
        assert.match(mediaLine[0], /'self'/);
        assert.match(mediaLine[0], /blob:/);
        assert.match(mediaLine[0], /mediastream:/);
    });

    it('loads the public page script from self and has no inline handlers', () => {
        const view = read('views', 'browser-agent.ejs');
        assert.match(view, /<script defer src="\/js\/browser-agent\.js"><\/script>/);
        assert.ok(!/<script(?![^>]*\bsrc\s*=)[^>]*>/i.test(view), 'inline script in public support page');
        assert.ok(!/\son\w+\s*=\s*"/i.test(view), 'inline event handler in public support page');
    });

    it('keeps the browser client view-only and consent-gated', () => {
        const client = read('public', 'js', 'browser-agent.js');
        assert.match(client, /\/ws\/browser-agent/);
        assert.match(client, /getDisplayMedia/);
        assert.match(client, /desktop_consent_denied/);
        assert.match(client, /'webrtc_answer'/);
        assert.match(client, /type:\s*'browser_agent'/);
        assert.match(client, /capabilities:\s*\['remote_desktop',\s*'webrtc_media'\]/);
        // No device-control messages originate from the support page.
        assert.ok(!/sendEnvelope\('desktop_(input|control|clipboard)'/.test(client));
        assert.ok(!/sendEnvelope\('desktop_clipboard'/.test(client));
        // Bridge metadata keeps OS/version stable when Go upserts the peer.
        assert.match(client, /protocol:\s*'browser'/);
    });

    it('service worker handles push without dynamic code', () => {
        const sw = read('public', 'browser-agent-sw.js');
        assert.match(sw, /addEventListener\('push'/);
        assert.match(sw, /showNotification/);
        assert.match(sw, /notificationclick/);
        assert.match(sw, /\/browser-agent\?pending=1/);
        assert.ok(!/\beval\s*\(/.test(sw));
        assert.ok(!/\bnew Function\b/.test(sw));
    });

    it('device list exposes browser agent enrollment, notify and revoke actions', () => {
        const devices = read('public', 'js', 'devices.js');
        assert.match(devices, /browser_agent/);
        assert.match(devices, /\/api\/browser-agents\/enrollments/);
        assert.match(devices, /browser-agent-notify/);
        assert.match(devices, /browser-agent-revoke/);
        assert.match(read('views', 'devices.ejs'), /browser-agent-enroll-btn/);
    });

    it('remote viewer forces view-only and CDAP transport for browser agents', () => {
        const remoteRoutes = read('routes', 'remote.routes.js');
        assert.match(remoteRoutes, /isBrowserAgent/);
        assert.match(remoteRoutes, /if \(isBrowserAgent\) transport = 'cdap'/);
        assert.match(remoteRoutes, /const effectiveViewOnly = isBrowserAgent/);
        const remoteJs = read('public', 'js', 'remote.js');
        assert.match(remoteJs, /isBrowserAgentMode/);
        assert.match(remoteJs, /applyForcedViewOnlyLockdown/);
    });
});
