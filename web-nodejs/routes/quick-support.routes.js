'use strict';

/**
 * BetterDesk Console — Quick Support agents.
 *
 * One operator surface for creating and maintaining Quick Support agents, plus
 * the public endpoints an agent and its download page need:
 *
 *   GET  /quick-support                     wizard (operator)
 *   GET  /api/quick-support/agents          list (operator)
 *   POST /api/quick-support/agents          create (operator)
 *   GET  /api/quick-support/agents/:id      read (operator)
 *   PUT  /api/quick-support/agents/:id      update (operator)
 *   DELETE /api/quick-support/agents/:id    delete (operator)
 *   GET  /api/quick-support/signing         signing readiness (operator)
 *   GET  /qs/:agentId/download              public download page
 *   GET  /qs/:agentId/profile               signed custom.txt (public, agent)
 *   GET  /qs/:agentId/manifest              available packages (public)
 *   GET  /qs/:agentId/download/:p/:a/:f     package bytes (public)
 */

const express = require('express');
const router = express.Router();

const { requireAuth, requirePermission } = require('../middleware/auth');
const { fileAccessLimiter } = require('../middleware/rateLimiter');
const agentService = require('../services/quickSupportAgentService');
const packages = require('../services/quickSupportPackageService');
const signing = require('../lib/agentSigning');
const db = require('../services/database');
const connectionLib = require('../lib/agentConnection');

const largeJson = express.json({ limit: '2mb' });
const OPERATOR_PERMISSION = 'enrollment.manage';

/** Never let a browser or search engine index a customer's download page. */
function noIndex(res) {
    res.setHeader('X-Robots-Tag', 'noindex, nofollow, noarchive');
}

/**
 * Translate a service error code into a localized message without crashing when
 * the key is missing (i18n parity lag must not turn a 400 into a 500).
 */
function localizedError(req, code) {
    try {
        const message = req.t(`quick_support.errors.${code}`);
        return message && message !== `quick_support.errors.${code}` ? message : code;
    } catch (_) {
        return code;
    }
}

// =========================================================================
//  Operator surface
// =========================================================================

function hostnameFromHost(raw) {
    const value = String(raw || '').split(',')[0].trim().replace(/^https?:\/\//i, '').split('/')[0];
    if (!value) return '';
    if (value.startsWith('[')) {
        const end = value.indexOf(']');
        return end > 0 ? value.slice(1, end) : value;
    }
    return value.split(':')[0];
}

function connectionDefaults(req) {
    return connectionLib.requestConnectionDefaults(req);
}

function validateConnectionHost(req, body) {
    const raw = body && body.connection && body.connection.server_host;
    if (raw === undefined) return null;
    const host = hostnameFromHost(raw);
    if (!connectionLib.isLoopbackOrInternalHost(host)) return null;
    const requestHost = hostnameFromHost(req.headers['x-forwarded-host'] || req.headers.host || '');
    if (!requestHost || connectionLib.isLoopbackOrInternalHost(requestHost)) return null;
    return 'internal_server_host';
}

router.get('/quick-support', requireAuth, requirePermission(OPERATOR_PERMISSION), (req, res) => {
    res.render('quick-support', {
        title: req.t('quick_support.title'),
        activePage: 'quick-support',
        connectionDefaults: connectionDefaults(req),
    });
});

router.get(
    '/api/quick-support/signing',
    requireAuth,
    requirePermission(OPERATOR_PERMISSION),
    async (req, res) => {
        try {
            const status = await signing.getSigningStatus();
            // The public key is public; the seed and its path are not.
            res.json({
                success: true,
                data: {
                    ready: status.ready,
                    error: status.error,
                    public_key: status.publicKey,
                    expected_public_key: status.expectedPublicKey,
                    matches_expected: status.matchesExpected,
                },
            });
        } catch (err) {
            console.error('[quick-support] signing status error:', err.message);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

router.get(
    '/api/quick-support/agents',
    requireAuth,
    requirePermission(OPERATOR_PERMISSION),
    async (req, res) => {
        try {
            const includeRevoked = req.query.includeRevoked === '1';
            const agents = await agentService.listAgents({ includeRevoked });
            res.json({ success: true, data: { agents } });
        } catch (err) {
            console.error('[quick-support] list error:', err.message);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

router.get(
    '/api/quick-support/agents/:agentId',
    requireAuth,
    requirePermission(OPERATOR_PERMISSION),
    async (req, res) => {
        try {
            const agent = await agentService.getAgent(req.params.agentId);
            if (!agent) return res.status(404).json({ success: false, error: req.t('errors.not_found') });
            res.json({ success: true, data: { agent } });
        } catch (err) {
            console.error('[quick-support] read error:', err.message);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

router.post(
    '/api/quick-support/agents',
    requireAuth,
    requirePermission(OPERATOR_PERMISSION),
    largeJson,
    async (req, res) => {
        try {
            const hostError = validateConnectionHost(req, req.body);
            if (hostError) {
                return res.status(400).json({
                    success: false,
                    error: localizedError(req, hostError),
                    code: hostError,
                    details: [],
                });
            }
            const result = await agentService.createAgent({
                ...req.body,
                createdBy: req.session?.userId || null,
            });
            if (!result.ok) {
                const status = result.error === 'agent_id_taken' ? 409 : 400;
                return res.status(status).json({
                    success: false,
                    error: localizedError(req, result.error),
                    code: result.error,
                    details: result.errors || [],
                });
            }
            await db.logAction(
                req.session?.userId || null,
                'quick_support_agent_created',
                `Created Quick Support agent ${result.agent.agent_id} (client ${result.agent.client_version})`,
                req.ip
            );
            res.status(201).json({ success: true, data: { agent: result.agent } });
        } catch (err) {
            console.error('[quick-support] create error:', err.message);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

router.put(
    '/api/quick-support/agents/:agentId',
    requireAuth,
    requirePermission(OPERATOR_PERMISSION),
    largeJson,
    async (req, res) => {
        try {
            const hostError = validateConnectionHost(req, req.body);
            if (hostError) {
                return res.status(400).json({
                    success: false,
                    error: localizedError(req, hostError),
                    code: hostError,
                    details: [],
                });
            }
            const result = await agentService.updateAgent(req.params.agentId, req.body || {});
            if (!result.ok) {
                const status = result.error === 'not_found' ? 404 : 400;
                return res.status(status).json({
                    success: false,
                    error: localizedError(req, result.error),
                    code: result.error,
                    details: result.errors || [],
                });
            }
            await db.logAction(
                req.session?.userId || null,
                'quick_support_agent_updated',
                `Updated Quick Support agent ${req.params.agentId}`,
                req.ip
            );
            res.json({ success: true, data: { agent: result.agent } });
        } catch (err) {
            console.error('[quick-support] update error:', err.message);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

router.delete(
    '/api/quick-support/agents/:agentId',
    requireAuth,
    requirePermission(OPERATOR_PERMISSION),
    async (req, res) => {
        try {
            const result = await agentService.deleteAgent(req.params.agentId);
            if (!result.ok) {
                return res.status(404).json({ success: false, error: req.t('errors.not_found') });
            }
            await db.logAction(
                req.session?.userId || null,
                'quick_support_agent_deleted',
                `Deleted Quick Support agent ${req.params.agentId}`,
                req.ip
            );
            res.json({ success: true });
        } catch (err) {
            console.error('[quick-support] delete error:', err.message);
            res.status(500).json({ success: false, error: req.t('errors.server_error') });
        }
    }
);

// =========================================================================
//  Public surface — the end user and the agent itself
// =========================================================================

router.get('/qs/:agentId/download', fileAccessLimiter, async (req, res) => {
    noIndex(res);
    try {
        const agent = await agentService.getAgent(req.params.agentId);
        if (!agent || agent.revoked) {
            return res.status(404).render('errors/404', { title: 'Not found', layout: false });
        }
        const branding = await agentService.buildDownloadBranding(req.params.agentId);
        if (!branding) {
            return res.status(404).render('errors/404', { title: 'Not found', layout: false });
        }
        res.render('quick-support-download', {
            branding,
            agent,
            builds: agent.builds || [],
            platforms: agentService.PLATFORMS,
            layout: false,
        });
    } catch (err) {
        console.error('[quick-support] download page error:', err.message);
        res.status(500).render('errors/500', { title: 'Error', layout: false });
    }
});

router.get('/qs/:agentId/manifest', fileAccessLimiter, async (req, res) => {
    noIndex(res);
    try {
        const agent = await agentService.getAgent(req.params.agentId);
        if (!agent || agent.revoked) return res.status(404).json({ success: false });
        res.json({
            success: true,
            data: {
                agent_id: agent.agent_id,
                name: agent.name,
                client_version: agent.client_version,
                profile_revision: agent.profile_revision,
                builds: agent.builds,
            },
        });
    } catch (err) {
        console.error('[quick-support] manifest error:', err.message);
        res.status(500).json({ success: false });
    }
});

router.get('/qs/:agentId/profile', fileAccessLimiter, async (req, res) => {
    noIndex(res);
    try {
        const result = await agentService.readSignedProfile(req.params.agentId);
        if (!result.ok) {
            const status = result.error === 'not_found' ? 404 : 403;
            return res.status(status).json({ success: false, error: result.error });
        }
        res.setHeader('Content-Type', 'text/plain; charset=utf-8');
        res.setHeader('Cache-Control', 'no-store');
        res.send(result.content);
    } catch (err) {
        console.error('[quick-support] profile error:', err.message);
        res.status(500).json({ success: false });
    }
});

router.get('/qs/:agentId/download/:platform/:arch/:format', fileAccessLimiter, async (req, res) => {
    noIndex(res);
    try {
        const { agentId, platform, arch, format } = req.params;

        // Read only. Assembling here would turn every download into a rebuild,
        // which is exactly the behaviour the cache exists to prevent. Packages
        // are assembled once, when the agent is created or its profile changes.
        const agent = await agentService.getAgentRow(agentId);
        if (!agent || agent.revoked) {
            return res.status(404).json({ success: false, error: 'not_found' });
        }

        const artifact = await packages.read(
            agent.agent_id,
            { platform, arch, format },
            {
                profileFingerprint: agent.profile_fingerprint,
                clientVersion: agent.client_version,
            }
        );
        if (!artifact) {
            // Not assembled yet (a build is still pending) or the target was
            // never requested. Either way there is nothing valid to send.
            return res.status(404).json({ success: false, error: 'build_not_ready' });
        }

        await db.incrementQuickSupportAgentDownload(agentId);
        return res.download(artifact.path);
    } catch (err) {
        console.error('[quick-support] download error:', err.message);
        res.status(500).json({ success: false });
    }
});

module.exports = router;
