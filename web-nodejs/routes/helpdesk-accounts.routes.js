'use strict';

const express = require('express');
const router = express.Router();
const { apiClient } = require('../services/betterdeskApi');
const { assertSafeApiId } = require('../lib/goApiPath');
const { requireAuth, requirePermission } = require('../middleware/auth');
const panelTrust = require('../services/panelTrust');

async function proxy(req, res, method, suffix = '') {
    try {
        let url = '/panel/helpdesk-accounts';
        if (req.params.id) url += `/${encodeURIComponent(assertSafeApiId(req.params.id, 'id'))}${suffix}`;
        if (!panelTrust.panelTrustEnabled()) return res.status(503).json({ success: false, error: 'Panel trust bridge is not configured' });
        const identity = panelTrust.identityFromRequest(req);
        if (!identity) return res.status(401).json({ success: false, error: 'Panel operator identity is unavailable' });
        const options = { method, url, headers: panelTrust.panelTrustHeaders(identity, method, `/api${url}`) };
        if (method === 'get') options.params = { company_guid: req.query.company_guid };
        else options.data = req.body;
        const response = await apiClient(options);
        return res.status(response.status).json(response.data);
    } catch (error) {
        if (/^Invalid /.test(error.message || '')) return res.status(400).json({ success: false, error: 'Invalid account id' });
        return res.status(error.response?.status || 502).json(error.response?.data || { success: false, error: 'Go server unavailable' });
    }
}

router.get('/api/panel/helpdesk-accounts', requireAuth, requirePermission('user.view'), (req, res) => proxy(req, res, 'get'));
router.post('/api/panel/helpdesk-accounts', requireAuth, requirePermission('user.create'), (req, res) => proxy(req, res, 'post'));
router.put('/api/panel/helpdesk-accounts/:id', requireAuth, requirePermission('user.edit'), (req, res) => proxy(req, res, 'put'));
router.post('/api/panel/helpdesk-accounts/:id/reset-password', requireAuth, requirePermission('user.edit'), (req, res) => proxy(req, res, 'post', '/reset-password'));
router.post('/api/panel/helpdesk-accounts/:id/disable', requireAuth, requirePermission('user.delete'), (req, res) => proxy(req, res, 'post', '/disable'));

module.exports = router;
