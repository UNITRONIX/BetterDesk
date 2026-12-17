'use strict';

/**
 * BetterDesk Console — panel handoff (verifying side).
 *
 * The Go console owns the panel pages and the browser session. The browser
 * client (/remote) and every WebSocket path stay on this Node console, so a
 * request that Go proxies here arrives with a Go session cookie that Node
 * cannot read. This middleware turns the signed statement Go attaches into a
 * real Node session, so the operator is not asked to sign in twice.
 *
 * Format — must stay byte-identical to betterdesk-server/panelauth:
 *
 *   statement = v1 \n METHOD \n path \n subject \n role \n org \n issued \n expires \n nonce
 *   header    = base64url(statement) "." hex(hmac_sha256(secret, statement))
 *
 * The statement covers the method and path, so a header captured for one
 * request cannot be replayed against another. It lives at most two minutes and
 * is single-use. The claimed role is a hint, never authority: the account is
 * re-read from the database and its real role is what the session gets.
 *
 * With no PANEL_TRUST_SECRET configured the middleware is inert and Node
 * behaves exactly as it did before.
 */

const crypto = require('crypto');
const logger = require('../lib/logger');

const HEADER = 'X-BetterDesk-Panel';
const VERSION = 'v1';
const MAX_TTL_MS = 120 * 1000;
const CLOCK_SKEW_MS = 30 * 1000;
const NONCE_TTL_MS = 150 * 1000;

/** Used nonces, so a captured header cannot be replayed inside its window. */
const seenNonces = new Map();
let lastSweep = 0;

/** The shared secret, or '' when the bridge is not configured. */
function panelHandoffSecret() {
    return String(process.env.PANEL_TRUST_SECRET || '').trim();
}

/** True when this console can verify statements. */
function panelHandoffEnabled() {
    return panelHandoffSecret().length > 0;
}

function parseIntStrict(value) {
    if (typeof value !== 'string' || value === '' || value.length > 20) return null;
    if (!/^[0-9]+$/.test(value)) return null;
    return Number(value);
}

/**
 * Decode and verify a statement for one request.
 *
 * @param {string} headerValue  the X-BetterDesk-Panel header
 * @param {string} method       HTTP method
 * @param {string} path         request path as the signer saw it
 * @param {number} [now]        current time in ms (for tests)
 * @returns {{subject: string, role: string, orgId: string, nonce: string}|null}
 */
function verifyPanelHandoff(headerValue, method, path, now = Date.now()) {
    const secret = panelHandoffSecret();
    if (!secret) return null;
    const value = String(headerValue || '').trim();
    if (!value) return null;

    const dot = value.lastIndexOf('.');
    if (dot <= 0 || dot === value.length - 1) return null;

    let statement;
    try {
        statement = Buffer.from(value.slice(0, dot), 'base64url').toString('utf8');
    } catch {
        return null;
    }
    const provided = Buffer.from(value.slice(dot + 1), 'hex');
    if (provided.length !== 32) return null;

    const expected = crypto.createHmac('sha256', secret).update(statement, 'utf8').digest();
    if (provided.length !== expected.length || !crypto.timingSafeEqual(provided, expected)) {
        return null;
    }

    const parts = statement.split('\n');
    if (parts.length !== 9 || parts[0] !== VERSION) return null;
    if (parts[1].toUpperCase() !== String(method || 'GET').toUpperCase()) return null;
    if (parts[2] !== path) return null;

    const subject = parts[3];
    const role = parts[4];
    const orgId = parts[5];
    if (!subject || !role) return null;

    const issued = parseIntStrict(parts[6]);
    const expires = parseIntStrict(parts[7]);
    const nonce = parts[8];
    if (issued === null || expires === null || !nonce) return null;

    const issuedMs = issued * 1000;
    const expiresMs = expires * 1000;
    if (expiresMs - issuedMs > MAX_TTL_MS) return null;
    if (now + CLOCK_SKEW_MS < issuedMs) return null;
    if (now > expiresMs) return null;

    return { subject, role, orgId, nonce };
}

/** Record a nonce; false means the statement was already consumed. */
function consumeNonce(nonce, now = Date.now()) {
    if (now - lastSweep > NONCE_TTL_MS) {
        for (const [key, at] of seenNonces) {
            if (now - at > NONCE_TTL_MS) seenNonces.delete(key);
        }
        lastSweep = now;
    }
    if (seenNonces.has(nonce)) return false;
    seenNonces.set(nonce, now);
    return true;
}

/** Test seam: forget every consumed nonce. */
function resetNonceCache() {
    seenNonces.clear();
    lastSweep = 0;
}

/**
 * Express middleware. Mounted after the session middleware and before the
 * routes, so a handoff request reaches the route already authenticated.
 *
 * @param {object} deps
 * @param {object} deps.db                    database facade (getUserByUsername)
 * @param {object} deps.panelSessionService   session lifecycle helpers
 */
function createPanelHandoffMiddleware({ db, panelSessionService }) {
    return async function panelHandoff(req, res, next) {
        try {
            if (!panelHandoffEnabled()) return next();
            // An existing session always wins: the handoff only fills a gap.
            if (req.session && req.session.userId) return next();

            const header = req.get(HEADER);
            if (!header) return next();

            const claim = verifyPanelHandoff(header, req.method, req.path);
            if (!claim) {
                logger.warn(`[panel-handoff] rejected statement for ${req.method} ${req.path}`);
                return next();
            }
            if (!consumeNonce(claim.nonce)) {
                logger.warn(`[panel-handoff] replayed statement for ${req.method} ${req.path}`);
                return next();
            }

            const user = await db.getUserByUsername(claim.subject);
            if (!user) {
                logger.warn(`[panel-handoff] unknown account ${claim.subject}`);
                return next();
            }

            await panelSessionService.establishAuthenticatedSession(req, user, {
                meta: {
                    ip: req.ip || req.socket?.remoteAddress || '',
                    userAgent: req.get('user-agent') || '',
                    clientFingerprint: ''
                }
            });
            logger.info(`[panel-handoff] established session for ${user.username} on ${req.path}`);
            return next();
        } catch (err) {
            // A handoff failure must never break the request: fall through to
            // the route's own authentication, which will redirect to login.
            logger.warn(`[panel-handoff] error: ${err.message}`);
            return next();
        }
    };
}

module.exports = {
    HEADER,
    panelHandoffSecret,
    panelHandoffEnabled,
    verifyPanelHandoff,
    consumeNonce,
    resetNonceCache,
    createPanelHandoffMiddleware
};
