'use strict';

const express = require('express');
const router = express.Router();
const { requireAuth, requirePermission } = require('../middleware/auth');
const goApi = require('../services/betterdeskApi');

router.get('/account/passwords', requireAuth, requirePermission('device.connect'), (req, res) => {
    res.render('account-passwords', {
        title: 'Saved passwords',
        user: req.session.user,
        currentPage: 'account-passwords',
    });
});

function sendVaultResult(res, result) {
    if (!result || result.success === false) {
        const status = result && result.status ? result.status : 500;
        return res.status(status).json({ success: false, error: (result && result.error) || 'failed' });
    }
    return res.json({ success: true, data: result.data });
}

router.get('/api/account/peer-passwords', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        sendVaultResult(res, await goApi.listAccountPeerPasswords(req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

router.get('/api/account/peer-passwords/:peerId', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        sendVaultResult(res, await goApi.getAccountPeerPassword(req.params.peerId, req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

router.put('/api/account/peer-passwords/:peerId', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        const password = req.body && typeof req.body.password === 'string' ? req.body.password : '';
        sendVaultResult(res, await goApi.setAccountPeerPassword(req.params.peerId, password, req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

router.delete('/api/account/peer-passwords/:peerId', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        sendVaultResult(res, await goApi.clearAccountPeerPassword(req.params.peerId, req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

router.get('/api/account/betterrdp-credentials/:deviceId', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        sendVaultResult(res, await goApi.getAccountBetterRdpCredential(req.params.deviceId, req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

router.put('/api/account/betterrdp-credentials/:deviceId', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        const username = req.body && typeof req.body.username === 'string' ? req.body.username : '';
        const password = req.body && typeof req.body.password === 'string' ? req.body.password : '';
        sendVaultResult(res, await goApi.setAccountBetterRdpCredential(req.params.deviceId, username, password, req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

router.delete('/api/account/betterrdp-credentials/:deviceId', requireAuth, requirePermission('device.connect'), async (req, res) => {
    try {
        sendVaultResult(res, await goApi.clearAccountBetterRdpCredential(req.params.deviceId, req));
    } catch (err) {
        res.status(400).json({ success: false, error: err.message || 'invalid request' });
    }
});

module.exports = router;
