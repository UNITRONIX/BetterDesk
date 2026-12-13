/**
 * BetterDesk Console — live WebSocket channel handoff
 *
 * The device-status and panel-events streams live in the Go server
 * (api/ws_live.go). Two things are needed to hand a browser off to them:
 *
 *   1. an authenticated WebSocket URL, because the browser cannot send the
 *      console cookie to the API port;
 *   2. knowledge of whether the browser can reach that port at all.
 *
 * GET /api/betterdesk/live-ws?channel=device-status|panel-events returns both:
 * a single-use ticket minted by Go over the trusted panel hop, and the target
 * origin. In the default `proxy` mode there is no ticket and no origin — the
 * console keeps relaying, which is exactly the behaviour before this change.
 *
 * Nothing here is required for the console to work; it is an optimization for
 * deployments that expose the API port.
 */

'use strict';

const express = require('express');
const router = express.Router();

const { requireAuth, roleHasEffectivePermission } = require('../middleware/auth');
const { apiClient, panelTrustConfigOrError } = require('../services/betterdeskApi');
const liveWsConfig = require('../services/liveWsConfig');
const log = require('../lib/logger');

const CHANNEL_PERMISSIONS = {
    'device-status': 'device.view',
    'panel-events': 'enrollment.approve',
};

/**
 * GET /api/betterdesk/live-ws
 */
router.get('/api/betterdesk/live-ws', requireAuth, async (req, res) => {
    const channel = String(req.query.channel || 'device-status');
    const permission = CHANNEL_PERMISSIONS[channel];
    if (!permission) {
        return res.status(400).json({ success: false, error: 'unsupported_channel' });
    }
    // The same permission the relay enforces during its own upgrade, so a role
    // cannot obtain a ticket for a stream it may not read.
    if (!(await roleHasEffectivePermission(req.session?.user?.role, permission))) {
        return res.status(403).json({ success: false, error: 'forbidden' });
    }

    const config = liveWsConfig.liveWsConfig(req);
    const payload = {
        success: true,
        data: {
            channel,
            mode: config.mode,
            ws_base: config.ws_base,
            path: config.channels[channel === 'panel-events' ? 'panel_events' : 'device_status'],
            ticket: '',
            expires_at: '',
            note: config.note,
        },
    };

    // Proxy mode: the console relays, so no ticket is needed.
    if (config.mode !== liveWsConfig.MODE_DIRECT) {
        return res.json(payload);
    }

    // Direct mode: ask Go for a single-use ticket on behalf of this operator.
    const trust = panelCallConfigOrReason('POST', '/api/panel/ws-ticket', req);
    if (trust.error) {
        // The bridge is off or the operator identity is missing. Fall back to
        // the proxy path rather than breaking live status.
        log.warn('[live-ws] falling back to proxy mode:', trust.error);
        payload.data.mode = liveWsConfig.MODE_PROXY;
        payload.data.ws_base = '';
        payload.data.note = 'Console relays live status (panel trust unavailable).';
        return res.json(payload);
    }

    try {
        const { data } = await apiClient.post('/panel/ws-ticket', { channel }, trust.config);
        payload.data.ticket = String(data?.ticket || '');
        payload.data.expires_at = String(data?.expires_at || '');
        return res.json(payload);
    } catch (err) {
        const status = err.response?.status;
        // A 404/501 means the Go binary predates the endpoint: keep relaying.
        if (!status || status === 404 || status === 501 || status === 503) {
            log.warn('[live-ws] Go ticket endpoint unavailable, using proxy mode:', err.message);
            payload.data.mode = liveWsConfig.MODE_PROXY;
            payload.data.ws_base = '';
            payload.data.note = 'Console relays live status (older server binary).';
            return res.json(payload);
        }
        log.error('[live-ws] ticket request failed:', err.message);
        return res.status(502).json({ success: false, error: 'ticket_request_failed' });
    }
});

/**
 * GET /api/betterdesk/live-ws/mode — cheap probe for the console UI.
 */
router.get('/api/betterdesk/live-ws/mode', requireAuth, (req, res) => {
    const config = liveWsConfig.liveWsConfig(req);
    res.json({
        success: true,
        data: { mode: config.mode, ws_base: config.ws_base, note: config.note },
    });
});

module.exports = router;
