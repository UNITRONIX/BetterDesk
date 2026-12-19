'use strict';

/**
 * BetterDesk Console — Company Groups (Next 4.0 tenant groups).
 *
 * Proxies company group management to the Go server. A company group owns one
 * unique client download link (token stored hashed server-side), a seat limit
 * and an optional organization binding. The download token is only returned
 * by create/rotate responses and is never logged.
 *
 * Routes:
 *   GET    /api/panel/company-groups                      list groups
 *   POST   /api/panel/company-groups                      create group + token
 *   PUT    /api/panel/company-groups/:guid                update group
 *   DELETE /api/panel/company-groups/:guid                delete group
 *   POST   /api/panel/company-groups/:guid/rotate-token   rotate download token
 *   POST   /api/panel/company-groups/:guid/revoke-token   revoke download token
 */

const express = require('express');
const router = express.Router();
const { apiClient } = require('../services/betterdeskApi');
const { assertSafeApiId } = require('../lib/goApiPath');
const { requireAuth, requirePermission } = require('../middleware/auth');
const panelTrust = require('../services/panelTrust');

function groupPath(guid, suffix = '') {
    const id = assertSafeApiId(guid, 'guid');
    return `/panel/company-groups/${encodeURIComponent(id)}${suffix}`;
}

function pickGroupBody(body) {
    const source = body && typeof body === 'object' ? body : {};
    const payload = {};
    for (const key of ['name', 'slug', 'note', 'seat_limit', 'account_seat_limit', 'organization_id']) {
        if (Object.prototype.hasOwnProperty.call(source, key)) payload[key] = source[key];
    }
    return payload;
}

async function proxyToGo(req, res, method, pathBuilder, body) {
    try {
        const url = typeof pathBuilder === 'function' ? pathBuilder() : pathBuilder;
        const opts = { method, url };
        const identity = panelTrust.identityFromRequest(req);
        if (Object.prototype.hasOwnProperty.call(body || {}, 'account_seat_limit') && (!panelTrust.panelTrustEnabled() || !identity)) return res.status(503).json({ success: false, error: 'Panel trust bridge is not configured' });
        if (panelTrust.panelTrustEnabled() && identity) opts.headers = panelTrust.panelTrustHeaders(identity, method, `/api${url}`);
        if (body !== undefined) opts.data = body;
        const resp = await apiClient(opts);
        return res.status(resp.status).json(resp.data);
    } catch (err) {
        if (err && err.message && /^Invalid /.test(err.message)) {
            return res.status(400).json({ success: false, error: err.message });
        }
        const status = err.response?.status || 500;
        const data = err.response?.data || { success: false, error: 'Go server unreachable' };
        return res.status(status).json(data);
    }
}

router.get('/api/panel/company-groups', requireAuth, requirePermission('device.view'), (req, res) =>
    proxyToGo(req, res, 'get', '/panel/company-groups'));

router.post('/api/panel/company-groups', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', '/panel/company-groups', pickGroupBody(req.body)));

router.put('/api/panel/company-groups/:guid', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'put', () => groupPath(req.params.guid), pickGroupBody(req.body)));

router.delete('/api/panel/company-groups/:guid', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'delete', () => groupPath(req.params.guid)));

router.post('/api/panel/company-groups/:guid/rotate-token', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', () => groupPath(req.params.guid, '/rotate-token'), {}));

router.post('/api/panel/company-groups/:guid/revoke-token', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', () => groupPath(req.params.guid, '/revoke-token'), {}));

module.exports = router;
