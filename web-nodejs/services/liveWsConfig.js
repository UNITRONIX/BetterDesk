/**
 * BetterDesk Console — live channel configuration
 *
 * The device-status and panel-events streams are served by the Go server
 * (api/ws_live.go). A browser may reach Go directly, in which case an event
 * goes Go → browser instead of Go → Node → browser.
 *
 * That direct path is only possible when Go's API port is reachable from the
 * browser. In a split deployment it usually is bound to loopback, so the
 * default stays "proxy": Node keeps relaying, exactly as before. An operator
 * who exposes the API port declares the browser-reachable origin and switches
 * LIVE_WS_MODE to `direct` (or `auto`, which uses the declared origin when it
 * is set).
 *
 * GET /api/betterdesk/live-ws
 */

'use strict';

const config = require('../config/config');

const MODE_PROXY = 'proxy';
const MODE_DIRECT = 'direct';

/**
 * The browser-facing Go origin, or null when it is unknown.
 *
 * BETTERDESK_LIVE_WS_URL is the explicit declaration ("wss://panel.example:21114").
 * Without it we refuse to guess: a wrong guess sends the browser to a port that
 * is not exposed and the live status silently stops working.
 */
function publicApiOrigin() {
    const raw = String(process.env.BETTERDESK_LIVE_WS_URL || '').trim();
    if (!raw) return null;
    try {
        const parsed = new URL(raw);
        if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:'
            && parsed.protocol !== 'ws:' && parsed.protocol !== 'wss:') {
            return null;
        }
        return parsed;
    } catch (_) {
        return null;
    }
}

function resolveMode() {
    const raw = String(process.env.LIVE_WS_MODE || 'proxy').trim().toLowerCase();
    if (raw === MODE_DIRECT) return publicApiOrigin() ? MODE_DIRECT : MODE_PROXY;
    if (raw === 'auto') return publicApiOrigin() ? MODE_DIRECT : MODE_PROXY;
    return MODE_PROXY;
}

/** WebSocket base URL for the resolved mode, or null in proxy mode. */
function directSocketBase() {
    const origin = publicApiOrigin();
    if (!origin) return null;
    const proto = origin.protocol === 'https:' || origin.protocol === 'wss:' ? 'wss:' : 'ws:';
    const host = origin.port ? `${origin.hostname}:${origin.port}` : origin.hostname;
    return `${proto}//${host}`;
}

function liveWsConfig(req) {
    const mode = resolveMode();
    const base = mode === MODE_DIRECT ? directSocketBase() : null;
    return {
        // Where the browser should connect for live status.
        mode: base ? MODE_DIRECT : MODE_PROXY,
        // Direct base URL (empty in proxy mode).
        ws_base: base || '',
        // Channel paths, identical on both targets.
        channels: {
            device_status: '/ws/device-status',
            panel_events: '/ws/panel-events'
        },
        // Present so the page can show which path is in use.
        panel_origin: req ? `${req.protocol || 'http'}://${req.get ? req.get('host') : ''}` : '',
        note: base
            ? 'Browser subscribes to the Go server directly (one hop).'
            : 'Browser subscribes through this console, which relays from Go.',
    };
}

/** True when the console still has to relay live channels itself. */
function proxyModeActive() {
    return resolveMode() !== MODE_DIRECT;
}

module.exports = {
    MODE_PROXY,
    MODE_DIRECT,
    liveWsConfig,
    proxyModeActive,
    publicApiOrigin,
};
