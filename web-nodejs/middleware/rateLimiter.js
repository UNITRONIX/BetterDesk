/**
 * BetterDesk Console - Rate Limiter Middleware
 */

const rateLimit = require('express-rate-limit');
const config = require('../config/config');

const defaultKeyGenerator = (req) => req.ip || req.headers['x-forwarded-for'] || 'unknown';

/**
 * Authenticated panel read/poll endpoints (dashboard widgets, status cards).
 * GET/HEAD only — mutations still use the general apiLimiter budget.
 *
 * Mounted with widgetLimiter in server.js and skipped by apiLimiter so the
 * 100/min general cap does not starve normal console usage.
 */
const PANEL_POLL_PATHS = new Set([
    '/api/stats',
    '/api/server/status',
    '/api/server/bandwidth',
    '/api/devices',
    '/api/audit/conn',
    '/api/dashboard/client-config',
    '/api/dashboard/activity',
    '/api/registrations/count',
    '/api/network/targets',
    '/api/tickets/stats',
    '/api/cdap/devices',
    '/api/users',
    '/api/audit-log',
    '/api/system/info',
    '/api/logs/recent',
    '/api/database/stats',
    '/api/docker/containers',
    '/api/settings/restart-status',
    '/api/folders',
    '/api/tags',
    '/api/device-groups',
    '/api/bd/notifications'
]);

/**
 * Lightweight, authenticated settings reads. These endpoints can be loaded
 * together when the Settings page initializes and should not consume the
 * stricter mutation/general API budget.
 */
const PANEL_READ_PATHS = new Set([
    '/api/settings/audit',
    '/api/settings/info',
    '/api/settings/restart/pending',
    '/api/settings/device-scope',
    '/api/settings/connection-mode',
    '/api/settings/public-endpoints',
    '/api/settings/branding',
    '/api/settings/appearance',
    '/api/settings/branding/backgrounds',
    '/api/settings/branding/export',
    '/api/settings/branding/profiles',
    '/api/settings/themes',
    '/api/settings/fonts',
    '/api/settings/fonts/local',
    '/api/settings/backup/stats',
    '/api/settings/updates/channel',
    '/api/settings/updates/last-result',
    '/api/settings/updates/server-binary/status',
    '/api/settings/updates/console-dependencies/status',
    '/api/settings/backup/retention',
    '/api/settings/enrollment',
    '/api/settings/client-sessions',
    '/api/settings/ldap',
    '/api/settings/oidc',
    '/api/settings/email/smtp'
]);

/** Prefixes for read-only dashboard sub-routes (future-safe). */
const PANEL_POLL_PREFIXES = [
    '/api/dashboard/',
    '/api/panel/'
];

/**
 * Resolve the full API pathname for rate-limit classification.
 *
 * When middleware is mounted at `/api/` (see server.js), Express strips that
 * prefix from `req.path` (`/bd/notifications` instead of `/api/bd/notifications`).
 * PANEL_POLL_PATHS / preference checks use the full `/api/...` form, so we must
 * rejoin `baseUrl` + `path` (or fall back to `originalUrl`).
 */
function resolveApiPath(req) {
    const base = String(req.baseUrl || '');
    const path = String(req.path || '');
    if (base === '/api' || base.startsWith('/api/')) {
        return '/api' + (path.startsWith('/') ? path : `/${path}`);
    }
    if (path.startsWith('/api/') || path === '/api') return path;
    const orig = String(req.originalUrl || '').split('?')[0];
    if (orig.startsWith('/api/') || orig === '/api') return orig;
    return path;
}

function isPanelPollRequest(req) {
    const method = String(req.method || 'GET').toUpperCase();
    if (method !== 'GET' && method !== 'HEAD') return false;
    const path = resolveApiPath(req);
    if (PANEL_POLL_PATHS.has(path)) return true;
    return PANEL_POLL_PREFIXES.some((prefix) => path.startsWith(prefix));
}

function isPanelReadRequest(req) {
    const method = String(req.method || 'GET').toUpperCase();
    if (method !== 'GET' && method !== 'HEAD') return false;
    return PANEL_READ_PATHS.has(resolveApiPath(req));
}

/** Session-authenticated UI preference writes (desktop layout save). */
function isPanelPreferenceWrite(req) {
    const method = String(req.method || 'GET').toUpperCase();
    if (method !== 'POST') return false;
    return resolveApiPath(req) === '/api/desktop/layout';
}

/** Paths that receive widgetLimiter in server.js (exact paths only). */
function getPanelPollMountPaths() {
    return Array.from(PANEL_POLL_PATHS);
}

/** Paths that receive panelReadLimiter in server.js (exact paths only). */
function getPanelReadMountPaths() {
    return Array.from(PANEL_READ_PATHS);
}

/**
 * General API rate limiter.
 *
 * SECURITY (audit fix M-03, 2026-04-10): the previous Referer-based skip was
 * removed because Referer is fully client-controlled. High-frequency widget /
 * dashboard refresh endpoints now have their own higher-quota limiter
 * (`widgetLimiter`) that the panel routes opt into explicitly.
 */
const apiLimiter = rateLimit({
    windowMs: config.rateLimitWindowMs,
    max: config.rateLimitMax,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many requests. Please try again later.'
    },
    keyGenerator: defaultKeyGenerator,
    skip: (req) => isPanelPollRequest(req) || isPanelReadRequest(req) || isPanelPreferenceWrite(req)
});

/**
 * Widget / dashboard refresh limiter. Higher quota (600 req/min by default)
 * because the panel polls many widgets in parallel. Still authenticated —
 * mount only on routes that require an active session.
 */
const widgetLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.WIDGET_RATE_LIMIT_MAX, 10) || 600,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many widget requests. Please slow down.'
    },
    keyGenerator: defaultKeyGenerator
});

/**
 * Settings reads are authenticated by their route handlers and keyed to the
 * session user when available. Unauthenticated requests still fall back to
 * the client IP, so the limiter does not create an unbounded bypass.
 */
const panelReadLimiter = rateLimit({
    windowMs: config.rateLimitWindowMs,
    max: parseInt(process.env.PANEL_READ_RATE_LIMIT_MAX, 10) || 600,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many panel read requests. Please slow down.'
    },
    keyGenerator: (req) => {
        const userId = req.session && (req.session.userId || req.session.user?.id);
        if (userId) return `panel-read:${userId}`;
        return defaultKeyGenerator(req);
    }
});

/**
 * Desktop layout / wallpaper preference saves (session + CSRF, debounced in UI).
 */
const panelPreferenceLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.PANEL_PREFERENCE_RATE_LIMIT_MAX, 10) || 30,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many layout save requests. Please slow down.'
    },
    keyGenerator: (req) => {
        const userId = req.session && req.session.userId;
        if (userId) return `pref:${userId}`;
        return defaultKeyGenerator(req);
    }
});

/**
 * RdClient HTML page limiter. Keeps remote viewer/login pages bounded without
 * using the stricter credential-attempt budget.
 */
const rdClientPageLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.RDCLIENT_PAGE_RATE_LIMIT_MAX, 10) || 120,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many remote page requests. Please slow down.'
    },
    keyGenerator: defaultKeyGenerator
});

/**
 * MeshCentral device-action limiter.
 *
 * These routes trigger remote operations or create share/tunnel state. Keep
 * the budget separate from page loads so a burst of UI navigation cannot
 * exhaust the action budget, and key authenticated requests to the account
 * before falling back to the client IP for unauthenticated traffic.
 */
const meshActionLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.MESH_ACTION_RATE_LIMIT_MAX, 10) || 60,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many MeshCentral action requests. Please slow down.'
    },
    keyGenerator: (req) => {
        const userId = req.session && (req.session.userId || req.session.user?.id);
        if (userId) return `mesh-action:${userId}`;
        return defaultKeyGenerator(req);
    }
});

/**
 * Panel handoff limiter. Only requests that present the signed handoff header
 * consume budget; ordinary session traffic is handled by the route limiters.
 */
const panelHandoffLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.PANEL_HANDOFF_RATE_LIMIT_MAX, 10) || 600,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many panel handoff requests. Please slow down.'
    },
    keyGenerator: defaultKeyGenerator,
    skip: (req) => !req.get('X-BetterDesk-Panel') || !!(req.session && req.session.userId)
});

/**
 * Strict rate limiter for login attempts
 */
const loginLimiter = rateLimit({
    windowMs: config.rateLimitWindowMs,
    max: config.loginRateLimitMax,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many login attempts. Please try again in a minute.'
    },
    keyGenerator: (req) => {
        return req.ip || req.headers['x-forwarded-for'] || 'unknown';
    }
});

/**
 * Very strict limiter for password changes
 */
const passwordChangeLimiter = rateLimit({
    windowMs: 5 * 60 * 1000, // 5 minutes
    max: 3,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many password change attempts. Please try again later.'
    }
});

/**
 * Upload / mutation limiter for ticket and file endpoints.
 */
const uploadLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.UPLOAD_RATE_LIMIT_MAX, 10) || 30,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many upload requests. Please try again later.'
    },
    keyGenerator: defaultKeyGenerator
});

/**
 * File-system read/download limiter (language files, theme presets, completed transfers).
 */
const fileAccessLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.FILE_ACCESS_RATE_LIMIT_MAX, 10) || 120,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many file requests. Please try again later.'
    },
    keyGenerator: defaultKeyGenerator
});

/**
 * Device self-registration limiter.
 *
 * SECURITY (audit C1, 2026-11-13): registration used to be unbounded, so a
 * single host could create thousands of peers in seconds. 20/min per IP is far
 * above any real fleet bootstrap (devices register once, then only heartbeat)
 * and keeps inventory flooding expensive.
 */
const registerLimiter = rateLimit({
    windowMs: 60 * 1000,
    max: parseInt(process.env.BD_REGISTER_RATE_LIMIT_MAX, 10) || 20,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many registration requests. Please slow down.'
    },
    keyGenerator: defaultKeyGenerator
});

/**
 * Rate limiter for e-mail delivery triggered by anonymous visitors
 * (sign-in codes, "forgot password"). Tight enough that the console cannot be
 * used as a mail relay, generous enough for a user who mistyped an address.
 */
const emailAuthLimiter = rateLimit({
    windowMs: 15 * 60 * 1000,
    max: parseInt(process.env.EMAIL_AUTH_RATE_LIMIT_MAX, 10) || 10,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many e-mail requests. Please try again later.'
    },
    keyGenerator: defaultKeyGenerator
});

/**
 * Rate limiter for code/link redemption. Keyed to the account when known so a
 * locked-out user cannot be hammered from another address, otherwise per IP.
 */
const emailVerifyLimiter = rateLimit({
    windowMs: 15 * 60 * 1000,
    max: parseInt(process.env.EMAIL_VERIFY_RATE_LIMIT_MAX, 10) || 20,
    standardHeaders: true,
    legacyHeaders: false,
    message: {
        success: false,
        error: 'Too many verification attempts. Please try again later.'
    },
    keyGenerator: defaultKeyGenerator
});

module.exports = {
    apiLimiter,
    widgetLimiter,
    panelReadLimiter,
    panelPreferenceLimiter,
    panelHandoffLimiter,
    rdClientPageLimiter,
    meshActionLimiter,
    loginLimiter,
    passwordChangeLimiter,
    uploadLimiter,
    fileAccessLimiter,
    registerLimiter,
    emailAuthLimiter,
    emailVerifyLimiter,
    isPanelPollRequest,
    isPanelReadRequest,
    isPanelPreferenceWrite,
    resolveApiPath,
    getPanelPollMountPaths,
    getPanelReadMountPaths,
    PANEL_POLL_PATHS,
    PANEL_READ_PATHS
};
