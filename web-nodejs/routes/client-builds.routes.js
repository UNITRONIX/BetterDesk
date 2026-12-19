'use strict';

/**
 * BetterDesk Console — Hybrid Client Builds (Next 4.0 package 5).
 *
 * Proxies the client build management surface to the Go server. The Go
 * server pulls base binaries from the client repository releases, packages
 * per-target installers with the connection config baked in, publishes the
 * signed update manifest served on /api/software*, and rotates the device
 * token epoch. Only metadata crosses this proxy; no private key material or
 * token plaintext ever leaves the Go server.
 *
 * Routes:
 *   GET  /api/panel/client-builds                list releases, packages, epoch, toolchains
 *   POST /api/panel/client-builds/sync           sync base releases from GitHub
 *   POST /api/panel/client-builds/packages       build installer packages for targets
 *   POST /api/panel/client-builds/publish        publish a version as the current update
 *   POST /api/panel/client-builds/refresh-tokens bump the client token epoch (ban/leak response)
 */

const express = require('express');
const router = express.Router();
const { apiClient } = require('../services/betterdeskApi');
const { requireAuth, requirePermission } = require('../middleware/auth');

function pickSyncBody(body) {
    const source = body && typeof body === 'object' ? body : {};
    const payload = {};
    if (typeof source.tag === 'string') payload.tag = source.tag;
    if (typeof source.force === 'boolean') payload.force = source.force;
    return payload;
}

function pickConfigBody(config) {
    if (!config || typeof config !== 'object') return undefined;
    const payload = {};
    for (const key of ['server_url', 'api_url', 'relay_url', 'rendezvous_server', 'client_release']) {
        if (typeof config[key] === 'string') payload[key] = config[key];
    }
    if (typeof config.incoming_only === 'boolean') payload.incoming_only = config.incoming_only;
    return payload;
}

function pickPackagesBody(body) {
    const source = body && typeof body === 'object' ? body : {};
    const payload = {};
    if (typeof source.version === 'string') payload.version = source.version;
    if (typeof source.tag === 'string') payload.tag = source.tag;
    if (Array.isArray(source.targets)) {
        payload.targets = source.targets
            .filter((t) => t && typeof t === 'object')
            .map((t) => ({ os: t.os, arch: t.arch, format: t.format }))
            .filter((t) => typeof t.os === 'string' && typeof t.arch === 'string' && typeof t.format === 'string');
    }
    const config = pickConfigBody(source.config);
    if (config !== undefined) payload.config = config;
    return payload;
}

function pickPublishBody(body) {
    const source = body && typeof body === 'object' ? body : {};
    const payload = {};
    if (typeof source.version === 'string') payload.version = source.version;
    return payload;
}

function pickRefreshBody(body) {
    const source = body && typeof body === 'object' ? body : {};
    const payload = {};
    if (typeof source.reason === 'string') payload.reason = source.reason;
    return payload;
}

async function proxyToGo(req, res, method, pathBuilder, body) {
    try {
        const url = typeof pathBuilder === 'function' ? pathBuilder() : pathBuilder;
        const opts = { method, url };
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

router.get('/api/panel/client-builds', requireAuth, requirePermission('device.view'), (req, res) =>
    proxyToGo(req, res, 'get', '/panel/client-builds'));

router.post('/api/panel/client-builds/sync', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', '/panel/client-builds/sync', pickSyncBody(req.body)));

router.post('/api/panel/client-builds/packages', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', '/panel/client-builds/packages', pickPackagesBody(req.body)));

router.post('/api/panel/client-builds/publish', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', '/panel/client-builds/publish', pickPublishBody(req.body)));

router.post('/api/panel/client-builds/refresh-tokens', requireAuth, requirePermission('device.edit'), (req, res) =>
    proxyToGo(req, res, 'post', '/panel/client-builds/refresh-tokens', pickRefreshBody(req.body)));

module.exports = router;