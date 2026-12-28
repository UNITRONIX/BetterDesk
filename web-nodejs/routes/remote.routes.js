/**
 * BetterDesk Console - Remote Desktop Routes
 * Serves the web-based remote desktop viewer page (RustDesk compat + BetterDesk native)
 */

const express = require('express');
const router = express.Router();
const config = require('../config/config');
const db = require('../services/database');
const logger = require('../lib/logger').child('REMOTE');
const {
    requireRdClientAuth,
    rdClientGuestOnly,
    normalizeRdClientReturnUrl,
    requestHasPermission,
} = require('../middleware/auth');
const { rdClientPageLimiter } = require('../middleware/rateLimiter');
const betterdeskApi = require('../services/betterdeskApi');
const keyService = require('../services/keyService');
const serverConnectionConfig = require('../services/serverConnectionConfigService');
const deviceGroupService = require('../services/deviceGroupService');
const {
    getGuestToken,
    getGuestTokenFromQuery,
    setGuestCookie,
    clearGuestCookie,
    attachGuestGrant,
    peerAllowedByGrant,
} = require('../middleware/guestAccess');

/**
 * Panel operators must pass device-scope before opening a viewer.
 * Guest / mesh-share grants already validated their allowlist.
 */
async function assertPanelRemoteDeviceScope(req, deviceId) {
    if (req.guestGrant || req.meshShareGrant) return { allowed: true };
    if (!req.session || !req.session.user) {
        return { allowed: false, statusCode: 401 };
    }
    const isRemoteTarget = String(deviceId || '').startsWith('rt_');
    return deviceGroupService.authorizeUserDeviceAccess(db, req.session.user, deviceId, {
        resolveDevice: async (id) => {
            if (isRemoteTarget) {
                try {
                    return await betterdeskApi.getRemoteTarget(id);
                } catch (_) {
                    return null;
                }
            }
            return db.getDevice(id);
        }
    });
}

const DEFAULT_CONNECTION_SNAPSHOT = {
    p2p_first: true,
    always_use_relay: false,
    p2p_fallback_ms: 2000,
    same_nat_relay: true,
    allow_shared_nat_initiator: false,
    relay_servers: ''
};

/**
 * Snapshot of Go connection policy for RdClient web (timeouts / diagnostics).
 * Prefer live /api/health.connection; fall back to local Settings env read.
 */
async function resolveConnectionSnapshot() {
    try {
        const health = await betterdeskApi.getHealth();
        if (health && health.connection && typeof health.connection === 'object') {
            return {
                ...DEFAULT_CONNECTION_SNAPSHOT,
                ...health.connection
            };
        }
    } catch (err) {
        logger.debug('Connection snapshot from health failed:', err.message || err);
    }
    try {
        const mode = await serverConnectionConfig.getConnectionMode();
        return {
            ...DEFAULT_CONNECTION_SNAPSHOT,
            p2p_first: mode.mode !== 'relay_only',
            always_use_relay: mode.mode === 'relay_only',
            p2p_fallback_ms: Number(mode.p2p_fallback_ms) >= 0
                ? Number(mode.p2p_fallback_ms)
                : DEFAULT_CONNECTION_SNAPSHOT.p2p_fallback_ms,
            same_nat_relay: mode.same_nat_relay !== false,
            allow_shared_nat_initiator: mode.allow_shared_nat_initiator === true
        };
    } catch (err) {
        logger.debug('Connection snapshot from settings failed:', err.message || err);
    }
    return { ...DEFAULT_CONNECTION_SNAPSHOT };
}

async function requireRemoteAccess(req, res, next) {
    const deviceId = req.params.deviceId;
    const isRemoteTarget = String(deviceId || '').startsWith('rt_');

    // Panel session with device.connect wins over a stale guest cookie (avoids hijack 403).
    const connectPermission = isRemoteTarget ? 'remote_target.connect' : 'device.connect';
    if (req.session && req.session.userId && requestHasPermission(req, connectPermission)) {
        return requireRdClientAuth(connectPermission)(req, res, next);
    }
    if (isRemoteTarget) return requireRdClientAuth(connectPermission)(req, res, next);

    const queryToken = getGuestTokenFromQuery(req);
    const guestToken = getGuestToken(req);

    // Guest Access Link — hard deny only for an explicit ?guest= / ?t= without a valid grant.
    // Cookie-only failures fall through to panel auth / login.
    if (guestToken && deviceId) {
        try {
            const grant = await attachGuestGrant(req, betterdeskApi, deviceId);
            if (grant && peerAllowedByGrant(grant, deviceId)) {
                setGuestCookie(res, guestToken, grant.expires_at);
                return next();
            }
        } catch (err) {
            logger.warn('Guest grant validate failed:', err.message || err);
        }
        if (queryToken) {
            logger.info('Guest remote deny (explicit query, invalid/expired/not allowed):', deviceId);
            return res.status(403).render('errors/403', {
                title: req.t('guest_access.invalid_title', 'Invalid guest link'),
                message: req.t('guest_access.device_denied', 'This guest link is invalid, expired, or does not allow this device.'),
            });
        }
        logger.debug('Stale guest cookie ignored; falling through to panel auth');
    }

    // Legacy mesh single-device share
    const share = String(req.query.mesh_share || '').trim();
    if (share && deviceId) {
        try {
            const result = await betterdeskApi.apiClient.get('/mesh/share/validate', {
                params: { token: share, peer_id: deviceId },
            });
            const data = result.data || {};
            if (data.valid) {
                req.meshShareGrant = data;
                return next();
            }
        } catch {
            // fall through to standard auth
        }
    }
    return requireRdClientAuth('device.connect')(req, res, next);
}

// Lazy-loaded relay helper — avoid circular require at module load time
function getRemoteRelay() {
    try { return require('../services/remoteRelay'); } catch { return null; }
}

// Resolve server public key on each viewer render (file may be stale/wrong;
// fall back to live Go /api/server-key — issue #340).
async function resolveServerPubKey() {
    try {
        return (await keyService.resolvePublicKey()) || '';
    } catch (err) {
        console.warn('Warning: Could not resolve server public key:', err.message);
        return '';
    }
}

/**
 * GET /remote/login - RdClient operator login (when panel session expired)
 */
router.get('/remote/login', rdClientPageLimiter, rdClientGuestOnly, (req, res) => {
    const returnUrl = normalizeRdClientReturnUrl(req.query.return) || '/remote';
    const sessionExpired = req.query.expired === '1' || req.query.expired === 'true';
    res.render('rdclient-login', {
        title: req.t('rdclient_login.title'),
        activePage: 'remote',
        returnUrl,
        sessionExpired,
    });
});

/**
 * GET /remote/guest - Guest Access Link entry (allowlist mini RdClient, no Console).
 */
router.get('/remote/guest', rdClientPageLimiter, async (req, res) => {
    const token = getGuestToken(req);
    if (!token) {
        return res.status(400).render('errors/403', {
            title: req.t('guest_access.invalid_title', 'Invalid guest link'),
            message: req.t('guest_access.missing_token', 'This guest link is missing a token.'),
        });
    }
    try {
        const result = await betterdeskApi.apiClient.get('/guest/access-links/peers', {
            params: { token },
        });
        const data = result.data || {};
        if (!data.valid) {
            logger.info('Guest peers invalid/expired');
            return res.status(403).render('errors/403', {
                title: req.t('guest_access.invalid_title', 'Invalid guest link'),
                message: data.error || req.t('guest_access.expired', 'This guest link is invalid or expired.'),
            });
        }
        setGuestCookie(res, token, data.expires_at);
        const guestMeta = {
            view_only: !!data.view_only,
            expires_at: data.expires_at || '',
            label: data.label || '',
            devices: data.devices || [],
        };
        try {
            res.render('remote-guest', {
                title: req.t('guest_access.title', 'Guest Remote'),
                activePage: 'remote',
                guestToken: token,
                guestMeta,
            });
        } catch (renderErr) {
            logger.error('Guest remote-guest render failed:', renderErr);
            if (!res.headersSent) {
                res.status(500).type('text/plain').send(
                    'Guest Remote page failed to render. Check console logs (LOG_LEVEL=info) and try again after updating.'
                );
            }
        }
    } catch (err) {
        logger.warn('Guest /remote/guest peers/API error:', err.response?.data?.error || err.message);
        if (!res.headersSent) {
            return res.status(403).render('errors/403', {
                title: req.t('guest_access.invalid_title', 'Invalid guest link'),
                message: err.response?.data?.error || err.message,
            });
        }
    }
});

/**
 * GET /remote - RdClient operator dashboard (device list + connect)
 */
router.get('/remote', rdClientPageLimiter, requireRdClientAuth('device.connect'), (req, res) => {
    clearGuestCookie(res);
    res.render('remote-dashboard', {
        title: req.t('remote_dashboard.title'),
        activePage: 'remote',
    });
});

/** Legacy bottom-nav / bookmarks used this path; keep a permanent redirect. */
router.get('/remote-dashboard', (_req, res) => {
    res.redirect(301, '/remote');
});

/**
 * GET /remote/:deviceId - Unified remote desktop viewer (single entry point).
 */
router.get('/remote/:deviceId', rdClientPageLimiter, requireRemoteAccess, async (req, res) => {
    const deviceId = req.params.deviceId;

    if (!deviceId || deviceId === 'login' || !/^[A-Za-z0-9_-]{3,64}$/.test(deviceId)) {
        return res.redirect('/devices');
    }

    const scope = await assertPanelRemoteDeviceScope(req, deviceId);
    if (!scope.allowed) {
        const status = scope.statusCode || 404;
        if (status === 401) {
            return res.redirect('/remote/login?expired=1&return=' + encodeURIComponent(req.originalUrl || '/remote'));
        }
        return res.status(404).render('errors/404', {
            title: req.t('errors.not_found', 'Not found'),
            message: req.t('errors.device_not_found', 'Device not found'),
        });
    }

    const isRemoteTarget = deviceId.startsWith('rt_');
    const betterRdpEnabled = !!config.betterrdpEnabled;
    let device = scope.device || null;
    if (!device) {
        try {
            device = isRemoteTarget
                ? await betterdeskApi.getRemoteTarget(deviceId)
                : await db.getDevice(deviceId);
        } catch {
            // Database lookup failure is non-blocking - viewer can still work
        }
    }

    let isOsAgent = false;
    let isCdapConnected = false;
    let isMeshAgent = false;
    let isBrowserAgent = false;
    let isBetterRdp = false;
    let betterRdpInfo = null;
    let meshConnected = false;
    let goPeer = null;
    try {
        const api = require('../services/betterdeskApi');
        goPeer = isRemoteTarget
            ? device
            : await api.getPeer(deviceId);
        if (goPeer) {
            const peerType = String(goPeer.device_type || '').toLowerCase();
            isOsAgent = !isRemoteTarget && peerType === 'os_agent';
            isCdapConnected = !!goPeer.cdap_connected;
            isMeshAgent = !isRemoteTarget && peerType === 'mesh_agent';
            isBrowserAgent = !isRemoteTarget && peerType === 'browser_agent';
            isBetterRdp = betterRdpEnabled && !isRemoteTarget && peerType === 'betterrdp';
            meshConnected = !!goPeer.mesh_connected;
            if (isBetterRdp) {
                try {
                    betterRdpInfo = (await api.apiClient.get(
                        `/betterrdp/devices/${encodeURIComponent(deviceId)}/info`
                    )).data;
                } catch (_) { /* viewer still renders; adapter reports host state */ }
            }
        }
    } catch { /* non-fatal: degrade to standard viewer */ }
    if (!isBrowserAgent && device && String(device.device_type || '').toLowerCase() === 'browser_agent') {
        isBrowserAgent = true;
    }
    if (!isBetterRdp && betterRdpEnabled && device && String(device.device_type || '').toLowerCase() === 'betterrdp') {
        isBetterRdp = true;
    }

    const forced = String(req.query.transport || '').toLowerCase();
    let transport;
    if (isRemoteTarget) {
        transport = String(device.remote_protocol || device.protocol || '').toLowerCase();
    } else if (forced === 'mesh' || forced === 'cdap' || forced === 'rd') {
        transport = forced;
    } else if (isBetterRdp) {
        transport = 'betterrdp';
    } else if (isMeshAgent && meshConnected) {
        transport = 'mesh';
    } else if (isOsAgent || isCdapConnected || isBrowserAgent) {
        transport = 'cdap';
    } else {
        transport = 'rd';
    }
    // Browser support agents only exist on the CDAP transport, even while offline.
    if (isBrowserAgent) transport = 'cdap';

    const effectiveViewOnly = isBrowserAgent
        || !!(req.guestGrant && req.guestGrant.view_only)
        || !!(req.meshShareGrant && req.meshShareGrant.view_only);

    // Terminal (CMD/shell) exists only on BetterDesk/RustDesk desktop peers.
    // BetterRDP, remote targets, CDAP agents and read-only/guest shares stay
    // remote-desktop only.
    const panelOperator = !!(req.session && req.session.user)
        && !req.guestGrant && !req.meshShareGrant;
    const canTerminal = transport === 'rd'
        && !isBetterRdp
        && !isRemoteTarget
        && !effectiveViewOnly
        && panelOperator;
    const requestedMode = String(req.query.mode || req.query.connection || req.query.conn_type || '').toLowerCase();
    const wantsTerminal = requestedMode === 'terminal' || requestedMode === 'cmd' || requestedMode === 'console';

    const capabilities = {
        transport,
        terminal: canTerminal,
        os_agent: isOsAgent,
        cdap_connected: isCdapConnected,
        mesh_connected: meshConnected,
        browser_agent: isBrowserAgent,
        betterrdp: isBetterRdp,
        betterrdp_connected: !!(betterRdpInfo && betterRdpInfo.connected),
        credential_mode: isBetterRdp ? 'windows' : '',
        host_fingerprint: isBetterRdp && betterRdpInfo ? String(betterRdpInfo.fingerprint || '') : '',
        view_only: effectiveViewOnly,
        device_type: goPeer && goPeer.device_type ? String(goPeer.device_type) : '',
        mesh_share: req.meshShareGrant ? true : false,
        mesh_view_only: req.meshShareGrant && req.meshShareGrant.view_only ? true : false,
        remote_target: isRemoteTarget,
        remote_protocol: isRemoteTarget ? transport : '',
        remote_target_config: isRemoteTarget ? {
            id: device.id,
            name: device.name || device.display_name || '',
            username: device.username || '',
            credential_mode: device.credential_mode || 'prompt',
            tls_mode: device.tls_mode || 'preferred',
            cert_fingerprint: device.cert_fingerprint || ''
        } : null,
        guest_access: !!req.guestGrant,
        guest_view_only: !!(req.guestGrant && req.guestGrant.view_only),
        guest_peer_ids: req.guestGrant && Array.isArray(req.guestGrant.peer_ids) ? req.guestGrant.peer_ids : [],
    };

    if (wantsTerminal) {
        if (!canTerminal) {
            return res.status(403).render('errors/403', {
                title: req.t('remote.terminal_unavailable_title', 'Terminal unavailable'),
                message: req.t('remote.terminal_unavailable_message', 'Terminal mode is only available for BetterDesk/RustDesk desktop devices with write access.'),
            });
        }
        return res.render('remote-terminal', {
            title: `${req.t('remote.terminal_title', 'Terminal')} - ${deviceId}`,
            activePage: 'remote',
            deviceId: deviceId,
            device: device || { id: deviceId, hostname: '', platform: '', note: '' },
            serverPubKey: await resolveServerPubKey(),
            connection: await resolveConnectionSnapshot(),
            capabilities,
            pageStyles: ['remote-terminal'],
            layout: 'viewer'
        });
    }

    res.render('remote', {
        title: `${req.t('remote.title')} - ${deviceId}`,
        activePage: 'remote',
        deviceId: deviceId,
        device: device || { id: deviceId, hostname: '', platform: '', note: '' },
        serverPubKey: await resolveServerPubKey(),
        connection: await resolveConnectionSnapshot(),
        capabilities,
        guestToken: req.guestToken || getGuestTokenFromQuery(req) || '',
        layout: 'viewer'
    });
});

/**
 * GET /remote-cdap/:deviceId - Legacy alias, redirects to unified entry.
 */
router.get('/remote-cdap/:deviceId', rdClientPageLimiter, requireRdClientAuth('device.connect'), (req, res) => {
    const deviceId = req.params.deviceId;
    if (deviceId && /^[A-Za-z0-9_-]{3,64}$/.test(deviceId)) {
        return res.redirect(`/remote/${encodeURIComponent(deviceId)}?transport=cdap`);
    }
    return res.redirect('/devices');
});

/**
 * GET /remote-desktop/:deviceId - Legacy route, redirects to unified /remote/:deviceId
 */
router.get('/remote-desktop/:deviceId', rdClientPageLimiter, requireRdClientAuth('device.connect'), (req, res) => {
    const deviceId = req.params.deviceId;
    if (deviceId && /^[A-Za-z0-9_-]{3,64}$/.test(deviceId)) {
        return res.redirect(`/remote/${encodeURIComponent(deviceId)}`);
    }
    return res.redirect('/devices');
});

/**
 * GET /api/remote/sessions - List active native remote sessions
 */
router.get('/api/remote/sessions', requireRdClientAuth('device.connect'), async (req, res) => {
    const relay = getRemoteRelay();
    if (!relay) return res.json({ sessions: [] });
    const sessions = relay.getActiveSessions() || [];
    if (!req.session || !req.session.user) return res.json({ sessions: [] });

    const visible = [];
    for (const deviceId of sessions) {
        const scope = await deviceGroupService.authorizeUserDeviceAccess(db, req.session.user, deviceId);
        if (scope.allowed) visible.push(deviceId);
    }
    res.json({ sessions: visible });
});

/**
 * GET /api/remote/session/:deviceId - Get state of a single native remote session
 */
router.get('/api/remote/session/:deviceId', requireRdClientAuth('device.connect'), async (req, res) => {
    const relay = getRemoteRelay();
    if (!relay) return res.status(404).json({ error: 'Remote relay not available' });
    const deviceId = req.params.deviceId;
    const scope = await assertPanelRemoteDeviceScope(req, deviceId);
    if (!scope.allowed) return res.status(404).json({ error: 'Session not found' });
    const state = relay.getSessionState(deviceId);
    if (!state) return res.status(404).json({ error: 'Session not found' });
    res.json(state);
});

module.exports = router;
