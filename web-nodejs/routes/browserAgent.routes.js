/**
 * BetterDesk Console — Browser Support Agents
 *
 * Public surface (no panel session):
 *   GET  /browser-agent                        support page shared by end users
 *   POST /api/browser-agents/enroll            redeem a one-time enrollment link
 *   GET  /api/browser-agents/push/key          VAPID public key
 *   POST /api/browser-agents/push/subscribe    register a Web Push subscription
 *   POST /api/browser-agents/push/unsubscribe  remove a Web Push subscription
 *   POST /api/browser-agents/pending           poll for an operator request
 *   POST /api/browser-agents/pending/ack       acknowledge an operator request
 *
 * Operator surface (panel session + granular permission):
 *   GET    /api/browser-agents/enrollments
 *   POST   /api/browser-agents/enrollments
 *   DELETE /api/browser-agents/enrollments/:id
 *   GET    /api/browser-agents/devices/:id
 *   POST   /api/browser-agents/devices/:id/notify
 *   POST   /api/browser-agents/devices/:id/revoke
 *
 * The Go server owns enrollment, credentials, push storage and revocation;
 * this router authenticates the operator and forwards to it.
 */

'use strict';

const express = require('express');
const router = express.Router();
const { requireAuth, requirePermission } = require('../middleware/auth');
const { rdClientPageLimiter } = require('../middleware/rateLimiter');
const { proxyToGo, safeSegment } = require('../lib/goApiProxy');
const betterdeskApi = require('../services/betterdeskApi');

function noIndex(res) {
    res.setHeader('X-Robots-Tag', 'noindex, nofollow, noarchive');
}

// --- Public support page (standalone, no Console shell) ---

router.get('/browser-agent', rdClientPageLimiter, (req, res) => {
    noIndex(res);
    res.render('browser-agent', {
        title: 'Browser Support Agent',
        layout: false,
    });
});

// --- Public token-gated APIs ---

router.post('/api/browser-agents/enroll', (req, res) => {
    const body = req.body || {};
    return proxyToGo(betterdeskApi.apiClient, req, res, 'POST', '/browser-agents/enroll', {
        token: typeof body.token === 'string' ? body.token : '',
        label: typeof body.label === 'string' ? body.label : '',
    });
});

router.get('/api/browser-agents/push/key', (req, res) => {
    return proxyToGo(betterdeskApi.apiClient, req, res, 'GET', '/browser-agents/push/key');
});

router.post('/api/browser-agents/push/subscribe', (req, res) => {
    const body = req.body || {};
    return proxyToGo(betterdeskApi.apiClient, req, res, 'POST', '/browser-agents/push/subscribe', {
        device_id: String(body.device_id || ''),
        device_token: String(body.device_token || ''),
        subscription: body.subscription || {},
    });
});

router.post('/api/browser-agents/push/unsubscribe', (req, res) => {
    const body = req.body || {};
    return proxyToGo(betterdeskApi.apiClient, req, res, 'POST', '/browser-agents/push/unsubscribe', {
        device_id: String(body.device_id || ''),
        device_token: String(body.device_token || ''),
    });
});

router.post('/api/browser-agents/pending', (req, res) => {
    const body = req.body || {};
    return proxyToGo(betterdeskApi.apiClient, req, res, 'POST', '/browser-agents/pending', {
        device_id: String(body.device_id || ''),
        device_token: String(body.device_token || ''),
    });
});

router.post('/api/browser-agents/pending/ack', (req, res) => {
    const body = req.body || {};
    return proxyToGo(betterdeskApi.apiClient, req, res, 'POST', '/browser-agents/pending/ack', {
        device_id: String(body.device_id || ''),
        device_token: String(body.device_token || ''),
        request_id: String(body.request_id || ''),
    });
});

// --- Operator APIs ---

router.get(
    '/api/browser-agents/enrollments',
    requireAuth,
    requirePermission('device.view'),
    (req, res) => proxyToGo(betterdeskApi.apiClient, req, res, 'GET', '/browser-agents/enrollments')
);

router.post(
    '/api/browser-agents/enrollments',
    requireAuth,
    requirePermission('device.edit'),
    (req, res) => {
        const body = req.body || {};
        return proxyToGo(betterdeskApi.apiClient, req, res, 'POST', '/browser-agents/enrollments', {
            label: typeof body.label === 'string' ? body.label : '',
            ttl_minutes: Number(body.ttl_minutes) || 0,
        });
    }
);

router.delete(
    '/api/browser-agents/enrollments/:id',
    requireAuth,
    requirePermission('device.edit'),
    (req, res) => {
        try {
            const id = safeSegment(req.params.id);
            return proxyToGo(betterdeskApi.apiClient, req, res, 'DELETE', `/browser-agents/enrollments/${id}`);
        } catch (err) {
            return res.status(400).json({ error: err.message });
        }
    }
);

router.get(
    '/api/browser-agents/devices/:id',
    requireAuth,
    requirePermission('device.view'),
    (req, res) => {
        try {
            const id = safeSegment(req.params.id);
            return proxyToGo(betterdeskApi.apiClient, req, res, 'GET', `/browser-agents/devices/${id}`);
        } catch (err) {
            return res.status(400).json({ error: err.message });
        }
    }
);

router.post(
    '/api/browser-agents/devices/:id/notify',
    requireAuth,
    requirePermission('device.connect'),
    (req, res) => {
        try {
            const id = safeSegment(req.params.id);
            const body = req.body || {};
            return proxyToGo(betterdeskApi.apiClient, req, res, 'POST',
                `/browser-agents/devices/${id}/notify`, {
                    message: typeof body.message === 'string' ? body.message : '',
                });
        } catch (err) {
            return res.status(400).json({ error: err.message });
        }
    }
);

router.post(
    '/api/browser-agents/devices/:id/revoke',
    requireAuth,
    requirePermission('device.edit'),
    (req, res) => {
        try {
            const id = safeSegment(req.params.id);
            return proxyToGo(betterdeskApi.apiClient, req, res, 'POST',
                `/browser-agents/devices/${id}/revoke`, {});
        } catch (err) {
            return res.status(400).json({ error: err.message });
        }
    }
);

module.exports = router;
