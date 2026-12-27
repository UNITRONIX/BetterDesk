'use strict';

/**
 * BetterDesk Console — Scaling & Relay-Node Management Routes
 *
 * The relay inventory, assignment rules, capacity figures and cluster instance
 * management are owned by the Go server (shared database; issue #597). The
 * console keeps the screens and response shapes and proxies to Go by default.
 * `BACKEND_PANEL_SCALING=node` restores the legacy JSON-in-settings writer for
 * rollback; the one-time migration imports any legacy entries into Go first.
 */

const express = require('express');
const router = express.Router();
const crypto = require('crypto');
const { requireAuth, requirePermission } = require('../middleware/auth');
const db = require('../services/database');
const { apiClient } = require('../services/betterdeskApi');
const panelTrust = require('../services/panelTrust');

const OWNER_GO = 'go';
const OWNER_NODE = 'node';

function scalingOwner() {
    const raw = String(process.env.BACKEND_PANEL_SCALING || '')
        .trim()
        .toLowerCase();
    return raw === OWNER_NODE ? OWNER_NODE : OWNER_GO;
}

function writesGoToGo() {
    return scalingOwner() === OWNER_GO;
}

const KEY_RELAYS = 'scaling_relay_nodes';
const KEY_RULES = 'scaling_assignment_rules';
const KEY_MIGRATED = 'scaling_migrated_to_go';

// ---------------------------------------------------------------------------
// Legacy Node storage helpers (rollback path + one-time migration source)
// ---------------------------------------------------------------------------
async function loadJsonArray(key) {
    try {
        const raw = await db.getSetting(key);
        if (!raw) return [];
        const parsed = JSON.parse(raw);
        return Array.isArray(parsed) ? parsed : [];
    } catch (err) {
        console.error(`[Scaling] Failed to parse ${key}:`, err.message);
        return [];
    }
}

async function saveJsonArray(key, arr) {
    await db.setSetting(key, JSON.stringify(arr));
}

function newId() {
    return 'r-' + crypto.randomBytes(8).toString('hex');
}

const ADDRESS_RE = /^[A-Za-z0-9._\-:[\]]+:[0-9]{1,5}$/;
const SAFE_TEXT_RE = /^[\p{L}\p{N}\s._\-#/()]{1,80}$/u;

function validateRelay(body) {
    if (!body || typeof body !== 'object') return 'invalid body';
    const name = String(body.name || '').trim();
    const address = String(body.address || '').trim();
    if (name.length < 1 || name.length > 80) return 'name must be 1-80 characters';
    if (!SAFE_TEXT_RE.test(name)) return 'name contains invalid characters';
    if (!ADDRESS_RE.test(address)) return 'address must be host:port (e.g. relay.example.com:21117)';
    const port = parseInt(address.split(':').pop(), 10);
    if (!port || port < 1 || port > 65535) return 'invalid port';
    const location = String(body.location || '').trim();
    if (location && location.length > 80) return 'location too long';
    const maxSessions = parseInt(body.max_sessions, 10);
    const maxBw = parseInt(body.max_bandwidth_mbps, 10);
    if (Number.isFinite(maxSessions) && (maxSessions < 1 || maxSessions > 100000)) return 'max_sessions out of range';
    if (Number.isFinite(maxBw) && (maxBw < 1 || maxBw > 1000000)) return 'max_bandwidth_mbps out of range';
    return null;
}

function sanitizeRelay(body, existing) {
    const out = existing ? { ...existing } : { id: newId(), created_at: new Date().toISOString() };
    out.name = String(body.name || '').trim();
    out.address = String(body.address || '').trim();
    out.location = String(body.location || '').trim();
    const ms = parseInt(body.max_sessions, 10);
    const mb = parseInt(body.max_bandwidth_mbps, 10);
    out.max_sessions = Number.isFinite(ms) ? ms : 50;
    out.max_bandwidth_mbps = Number.isFinite(mb) ? mb : 100;
    out.updated_at = new Date().toISOString();
    out.connected_devices = 0;
    out.active_sessions = 0;
    out.bandwidth_mbps = 0;
    out.cpu = 0;
    out.memory = 0;
    out.status = 'unknown';
    return out;
}

function validateRule(body) {
    if (!body || typeof body !== 'object') return 'invalid body';
    const name = String(body.name || '').trim();
    const matchType = String(body.match_type || '').trim();
    const matchValue = String(body.match_value || '').trim();
    if (name.length < 1 || name.length > 80) return 'name must be 1-80 characters';
    if (!['subnet', 'group', 'tag', 'country', 'device_id'].includes(matchType)) return 'invalid match_type';
    if (matchValue.length < 1 || matchValue.length > 200) return 'match_value required';
    const priority = parseInt(body.priority, 10);
    if (Number.isFinite(priority) && (priority < 0 || priority > 1000)) return 'priority out of range';
    return null;
}

function sanitizeRule(body, existing) {
    const out = existing ? { ...existing } : { id: newId(), created_at: new Date().toISOString() };
    out.name = String(body.name || '').trim();
    out.match_type = String(body.match_type || '').trim();
    out.match_value = String(body.match_value || '').trim();
    out.target_relay = String(body.target_relay || '').trim();
    out.fallback = String(body.fallback || 'master').trim();
    const priority = parseInt(body.priority, 10);
    out.priority = Number.isFinite(priority) ? priority : 10;
    out.enabled = body.enabled !== false;
    out.updated_at = new Date().toISOString();
    return out;
}

// ---------------------------------------------------------------------------
// Go proxy and one-time migration
// ---------------------------------------------------------------------------
function trustHeaders(req, method, goPath) {
    if (!req || !panelTrust.panelTrustEnabled()) return {};
    const identity = panelTrust.identityFromRequest(req);
    if (!identity) return {};
    return panelTrust.panelTrustHeaders(identity, method, `/api${goPath}`);
}

async function proxyGo(req, res, method, goPath, body) {
    try {
        const opts = { method, url: goPath, headers: trustHeaders(req, method, goPath) };
        if (body !== undefined) opts.data = body;
        const resp = await apiClient(opts);
        res.status(resp.status).json(resp.data);
    } catch (err) {
        if (err.message && /^Invalid /.test(err.message)) {
            return res.status(400).json({ error: err.message });
        }
        const status = err.response?.status || 502;
        res.status(status).json(err.response?.data || { error: 'Go server unreachable' });
    }
}

let migrationPromise = null;

async function migrateLegacyToGo() {
    const marker = await db.getSetting(KEY_MIGRATED);
    if (String(marker || '') === '1') return;
    const legacyRelays = await loadJsonArray(KEY_RELAYS);
    const legacyRules = await loadJsonArray(KEY_RULES);
    if (!legacyRelays.length && !legacyRules.length) {
        await db.setSetting(KEY_MIGRATED, '1');
        return;
    }

    let existingRelays = (await apiClient.get('/panel/scaling/relays')).data?.data || [];
    const relayMap = new Map();
    for (const relay of legacyRelays) {
        const address = String(relay.address || '').trim();
        if (!address) continue;
        let match = existingRelays.find((item) => item.address === address);
        if (!match) {
            try {
                const body = {
                    name: relay.name || address,
                    address,
                    location: relay.location || '',
                    max_sessions: relay.max_sessions || 50,
                    max_bandwidth_mbps: relay.max_bandwidth_mbps || 100,
                };
                const resp = await apiClient.post('/panel/scaling/relays', body);
                match = resp.data?.data || resp.data;
                if (match) existingRelays.push(match);
            } catch (err) {
                if (err.response?.status === 409) {
                    existingRelays = (await apiClient.get('/panel/scaling/relays')).data?.data || [];
                    match = existingRelays.find((item) => item.address === address);
                } else {
                    throw err;
                }
            }
        }
        if (match && relay.id) relayMap.set(relay.id, match.id);
    }

    if (legacyRules.length) {
        const existingRules = (await apiClient.get('/panel/scaling/rules')).data?.data || [];
        for (const rule of legacyRules) {
            const name = String(rule.name || '').trim();
            const matchType = String(rule.match_type || '').trim();
            const matchValue = String(rule.match_value || '').trim();
            if (!name || !matchType || !matchValue) continue;
            const duplicate = existingRules.some((item) =>
                item.name === name && item.match_type === matchType && item.match_value === matchValue);
            if (duplicate) continue;
            const body = {
                name,
                match_type: matchType,
                match_value: matchValue,
                target_relay: relayMap.get(rule.target_relay) || rule.target_relay || '',
                fallback: rule.fallback || 'master',
                priority: rule.priority,
                enabled: rule.enabled !== false,
            };
            try {
                const resp = await apiClient.post('/panel/scaling/rules', body);
                const created = resp.data?.data || resp.data;
                if (created) existingRules.push(created);
            } catch (err) {
                if (err.response?.status !== 409 && err.response?.status !== 400) throw err;
            }
        }
    }
    await db.setSetting(KEY_MIGRATED, '1');
    console.log('[Scaling] migrated legacy relay/rule settings into the Go server');
}

async function ensureMigratedToGo() {
    if (!writesGoToGo()) return;
    if (!migrationPromise) {
        migrationPromise = migrateLegacyToGo().catch((err) => {
            console.warn('[Scaling] legacy migration deferred:', err.message);
            migrationPromise = null;
        });
    }
    await migrationPromise;
}

// ---------------------------------------------------------------------------
// Page route
// ---------------------------------------------------------------------------
router.get('/scaling', requireAuth, requirePermission('server.config'), (req, res) => {
    const tabs = ['overview', 'instances', 'relays', 'rules', 'capacity'];
    const requested = String(req.query.tab || 'overview');
    const tab = tabs.includes(requested) ? requested : 'overview';
    res.render('scaling', {
        title: req.t('scaling.title'),
        pageStyles: ['scaling'],
        pageScripts: ['scaling'],
        currentPage: 'scaling',
        breadcrumb: [{ label: req.t('scaling.title') }],
        activeTab: tab,
        req,
    });
});

// ---------------------------------------------------------------------------
// Overview and capacity
// ---------------------------------------------------------------------------
router.get('/api/panel/scaling/overview', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        return proxyGo(req, res, 'GET', '/panel/scaling/overview');
    }
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        const rules = await loadJsonArray(KEY_RULES);
        let devicesTotal = 0;
        let devicesOnline = 0;
        try {
            const stats = await apiClient.get('/server/stats');
            const s = stats.data || {};
            devicesTotal = Number(s.peers_total || s.total_peers || 0);
            devicesOnline = Number(s.peers_online || s.online_peers || 0);
        } catch (_) { /* optional */ }
        res.json({
            data: {
                cluster_enabled: false,
                relay_count: relays.length,
                rules_count: rules.length,
                devices_total: devicesTotal,
                devices_online: devicesOnline,
            }
        });
    } catch (err) {
        res.status(500).json({ error: 'failed to load scaling overview' });
    }
});

router.get('/api/panel/scaling/capacity', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        return proxyGo(req, res, 'GET', '/panel/scaling/capacity');
    }
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        const totals = relays.reduce((acc, r) => {
            acc.max_sessions += (r.max_sessions || 0);
            acc.max_bandwidth_mbps += (r.max_bandwidth_mbps || 0);
            return acc;
        }, { max_sessions: 0, max_bandwidth_mbps: 0 });
        res.json({
            data: {
                relay_count: relays.length,
                max_devices: 500 + relays.length * 200,
                max_sessions: totals.max_sessions || 50,
                max_bandwidth_mbps: totals.max_bandwidth_mbps || 100
            }
        });
    } catch (err) {
        res.status(500).json({ error: 'failed to compute capacity' });
    }
});

// ---------------------------------------------------------------------------
// Cluster instances (Go-only; no Node fallback)
// ---------------------------------------------------------------------------
router.get('/api/panel/scaling/instances', requireAuth, requirePermission('server.config'), (req, res) => {
    proxyGo(req, res, 'GET', '/panel/scaling/instances');
});

router.get('/api/panel/scaling/instances/:id', requireAuth, requirePermission('server.config'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'GET', `/panel/scaling/instances/${id}`);
});

router.patch('/api/panel/scaling/instances/:id', requireAuth, requirePermission('server.config'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'PATCH', `/panel/scaling/instances/${id}`, req.body);
});

router.post('/api/panel/scaling/instances/:id/approve', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'POST', `/panel/scaling/instances/${id}/approve`);
});

router.post('/api/panel/scaling/instances/:id/reject', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'POST', `/panel/scaling/instances/${id}/reject`);
});

router.post('/api/panel/scaling/instances/:id/promote', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'POST', `/panel/scaling/instances/${id}/promote`);
});

router.post('/api/panel/scaling/instances/:id/role', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'POST', `/panel/scaling/instances/${id}/role`, req.body);
});

router.post('/api/panel/scaling/instances/:id/capability', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'POST', `/panel/scaling/instances/${id}/capability`, req.body);
});

router.post('/api/panel/scaling/instances/:id/revoke', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    const id = encodeURIComponent(req.params.id);
    proxyGo(req, res, 'POST', `/panel/scaling/instances/${id}/revoke`, req.body);
});

router.post('/api/panel/scaling/join-token', requireAuth, requirePermission('cluster.manage'), (req, res) => {
    proxyGo(req, res, 'POST', '/panel/scaling/join-token', req.body);
});

router.get('/api/panel/scaling/audit', requireAuth, requirePermission('audit.view'), (req, res) => {
    const limit = parseInt(req.query.limit, 10);
    const q = Number.isFinite(limit) && limit > 0 ? `?limit=${Math.min(limit, 500)}` : '';
    proxyGo(req, res, 'GET', `/panel/scaling/audit${q}`);
});

// ---------------------------------------------------------------------------
// Relay Nodes
// ---------------------------------------------------------------------------
router.get('/api/panel/scaling/relays', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        return proxyGo(req, res, 'GET', '/panel/scaling/relays');
    }
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        res.json({ data: relays });
    } catch (err) {
        console.error('[Scaling] list relays:', err.message);
        res.status(500).json({ error: 'failed to load relay nodes' });
    }
});

router.get('/api/panel/scaling/relays/:nodeId', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        const id = encodeURIComponent(req.params.nodeId);
        return proxyGo(req, res, 'GET', `/panel/scaling/relays/${id}`);
    }
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        const r = relays.find(x => x.id === req.params.nodeId);
        if (!r) return res.status(404).json({ error: 'not found' });
        res.json({ data: r });
    } catch (err) {
        res.status(500).json({ error: 'failed to load relay node' });
    }
});

router.post('/api/panel/scaling/relays', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        return proxyGo(req, res, 'POST', '/panel/scaling/relays', req.body);
    }
    const validationError = validateRelay(req.body);
    if (validationError) return res.status(400).json({ error: validationError });
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        if (relays.some(r => r.address === String(req.body.address || '').trim())) {
            return res.status(409).json({ error: 'a relay with this address already exists' });
        }
        if (relays.length >= 100) {
            return res.status(400).json({ error: 'too many relay entries (max 100)' });
        }
        const fresh = sanitizeRelay(req.body, null);
        relays.push(fresh);
        await saveJsonArray(KEY_RELAYS, relays);
        res.status(201).json({ data: fresh });
    } catch (err) {
        console.error('[Scaling] create relay:', err.message);
        res.status(500).json({ error: 'failed to save relay node' });
    }
});

router.put('/api/panel/scaling/relays/:nodeId', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        const id = encodeURIComponent(req.params.nodeId);
        return proxyGo(req, res, 'PUT', `/panel/scaling/relays/${id}`, req.body);
    }
    const validationError = validateRelay(req.body);
    if (validationError) return res.status(400).json({ error: validationError });
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        const idx = relays.findIndex(x => x.id === req.params.nodeId);
        if (idx < 0) return res.status(404).json({ error: 'not found' });
        const newAddr = String(req.body.address || '').trim();
        if (relays.some((r, i) => i !== idx && r.address === newAddr)) {
            return res.status(409).json({ error: 'another relay already uses this address' });
        }
        relays[idx] = sanitizeRelay(req.body, relays[idx]);
        await saveJsonArray(KEY_RELAYS, relays);
        res.json({ data: relays[idx] });
    } catch (err) {
        console.error('[Scaling] update relay:', err.message);
        res.status(500).json({ error: 'failed to update relay node' });
    }
});

router.delete('/api/panel/scaling/relays/:nodeId', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        const id = encodeURIComponent(req.params.nodeId);
        return proxyGo(req, res, 'DELETE', `/panel/scaling/relays/${id}`);
    }
    try {
        const relays = await loadJsonArray(KEY_RELAYS);
        const next = relays.filter(x => x.id !== req.params.nodeId);
        if (next.length === relays.length) return res.status(404).json({ error: 'not found' });
        await saveJsonArray(KEY_RELAYS, next);
        res.json({ ok: true });
    } catch (err) {
        console.error('[Scaling] delete relay:', err.message);
        res.status(500).json({ error: 'failed to delete relay node' });
    }
});

router.get('/api/panel/scaling/relays/:nodeId/health', requireAuth, requirePermission('server.config'), (req, res) => {
    if (writesGoToGo()) {
        const id = encodeURIComponent(req.params.nodeId);
        return proxyGo(req, res, 'GET', `/panel/scaling/relays/${id}/health`);
    }
    res.json({ data: null, note: 'live relay telemetry not yet available' });
});

router.get('/api/panel/scaling/relays/:nodeId/metrics', requireAuth, requirePermission('server.config'), (req, res) => {
    if (writesGoToGo()) {
        const id = encodeURIComponent(req.params.nodeId);
        return proxyGo(req, res, 'GET', `/panel/scaling/relays/${id}/metrics`);
    }
    res.json({ data: [], note: 'live relay telemetry not yet available' });
});

// ---------------------------------------------------------------------------
// Assignment Rules
// ---------------------------------------------------------------------------
router.get('/api/panel/scaling/rules', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        return proxyGo(req, res, 'GET', '/panel/scaling/rules');
    }
    try {
        const rules = await loadJsonArray(KEY_RULES);
        res.json({ data: rules });
    } catch (err) {
        res.status(500).json({ error: 'failed to load rules' });
    }
});

router.post('/api/panel/scaling/rules', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        return proxyGo(req, res, 'POST', '/panel/scaling/rules', req.body);
    }
    const validationError = validateRule(req.body);
    if (validationError) return res.status(400).json({ error: validationError });
    try {
        const rules = await loadJsonArray(KEY_RULES);
        if (rules.length >= 200) return res.status(400).json({ error: 'too many rules (max 200)' });
        const fresh = sanitizeRule(req.body, null);
        rules.push(fresh);
        await saveJsonArray(KEY_RULES, rules);
        res.status(201).json({ data: fresh });
    } catch (err) {
        res.status(500).json({ error: 'failed to save rule' });
    }
});

router.put('/api/panel/scaling/rules/:ruleId', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        const id = encodeURIComponent(req.params.ruleId);
        return proxyGo(req, res, 'PUT', `/panel/scaling/rules/${id}`, req.body);
    }
    const validationError = validateRule(req.body);
    if (validationError) return res.status(400).json({ error: validationError });
    try {
        const rules = await loadJsonArray(KEY_RULES);
        const idx = rules.findIndex(x => x.id === req.params.ruleId);
        if (idx < 0) return res.status(404).json({ error: 'not found' });
        rules[idx] = sanitizeRule(req.body, rules[idx]);
        await saveJsonArray(KEY_RULES, rules);
        res.json({ data: rules[idx] });
    } catch (err) {
        res.status(500).json({ error: 'failed to update rule' });
    }
});

router.delete('/api/panel/scaling/rules/:ruleId', requireAuth, requirePermission('server.config'), async (req, res) => {
    if (writesGoToGo()) {
        await ensureMigratedToGo();
        const id = encodeURIComponent(req.params.ruleId);
        return proxyGo(req, res, 'DELETE', `/panel/scaling/rules/${id}`);
    }
    try {
        const rules = await loadJsonArray(KEY_RULES);
        const next = rules.filter(x => x.id !== req.params.ruleId);
        if (next.length === rules.length) return res.status(404).json({ error: 'not found' });
        await saveJsonArray(KEY_RULES, next);
        res.json({ ok: true });
    } catch (err) {
        res.status(500).json({ error: 'failed to delete rule' });
    }
});

// ---------------------------------------------------------------------------
// Device-facing relay heartbeat — no-op compatibility route.
// ---------------------------------------------------------------------------
router.post('/api/bd/scaling/relay-heartbeat', (req, res) => {
    res.status(202).json({ ok: true, note: 'relay heartbeat acknowledged but not stored' });
});

module.exports = router;
