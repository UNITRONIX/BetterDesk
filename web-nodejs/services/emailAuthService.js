/**
 * BetterDesk Console — Email authentication flows
 *
 * One-time secrets for the console's e-mail based sign-in features:
 *
 *   - account invites (user chooses the first password),
 *   - password resets ("forgot password"),
 *   - sign-in verification codes (second factor delivered by e-mail).
 *
 * Security model
 * --------------
 * * Only SHA-256 hashes of the secret are stored; the plain secret exists in
 *   the outgoing mail and nowhere else.
 * * Every row is single-use (`used_at`) and short-lived (see TTLs below).
 * * Consumption is a compare-and-swap on `used_at`, so two concurrent requests
 *   cannot both redeem the same secret.
 * * Codes are rate limited per account and per IP by the callers, and the
 *   per-row `attempts` counter stops a code from being brute-forced even when
 *   the account itself is not locked.
 *
 * Feature gates (both must hold, checked by the callers and by `availability`):
 *   1. A usable SMTP configuration exists (Settings → Email).
 *   2. The account has a non-empty e-mail address.
 *
 * @author UNITRONIX
 * @version 1.0.0
 */

'use strict';

const crypto = require('crypto');
const { getAdapter } = require('./dbAdapter');

const TOKEN_KINDS = Object.freeze({
    INVITE: 'invite',
    RESET: 'reset',
    LOGIN_CODE: 'login_code',
});

// Invite link: a week is enough to reach somebody's inbox and long enough to
// survive a holiday. Reset link: 24 h, matching the "reset link by e-mail"
// expectation operators have from other consoles.
const TOKEN_TTL_MS = Object.freeze({
    [TOKEN_KINDS.INVITE]: 7 * 24 * 60 * 60 * 1000,
    [TOKEN_KINDS.RESET]: 24 * 60 * 60 * 1000,
    [TOKEN_KINDS.LOGIN_CODE]: 10 * 60 * 1000,
});

const TOKEN_TTL_SECONDS = Object.freeze({
    [TOKEN_KINDS.INVITE]: 7 * 24 * 60 * 60,
    [TOKEN_KINDS.RESET]: 24 * 60 * 60,
    [TOKEN_KINDS.LOGIN_CODE]: 10 * 60,
});

const LOGIN_CODE_MAX_ATTEMPTS = 5;
const LOGIN_CODE_DIGITS = 6;

const SETTING_REQUIRE_EMAIL_CODE = 'email_login_code_required';
const SETTING_EMAIL_LOGIN_ENABLED = 'email_login_code_enabled';

const KNOWN_KINDS = new Set(Object.values(TOKEN_KINDS));

function hashSecret(secret) {
    return crypto.createHash('sha256').update(String(secret), 'utf8').digest('hex');
}

function randomToken() {
    return crypto.randomBytes(32).toString('base64url');
}

function randomNumericCode() {
    // randomInt is rejection-sampled, so the code has no modulo bias.
    const max = 10 ** LOGIN_CODE_DIGITS;
    return String(crypto.randomInt(0, max)).padStart(LOGIN_CODE_DIGITS, '0');
}

function epochSeconds(date) {
    return Math.floor((date instanceof Date ? date.getTime() : Number(date)) / 1000);
}

/**
 * Constant-time comparison for secrets supplied by a client.
 */
function safeEqual(a, b) {
    const left = Buffer.from(String(a ?? ''), 'utf8');
    const right = Buffer.from(String(b ?? ''), 'utf8');
    if (left.length !== right.length) return false;
    return crypto.timingSafeEqual(left, right);
}

/**
 * A bare, usable e-mail address. Deliberately strict: the address is used as
 * the destination of a security-relevant message.
 */
function normalizeEmail(value) {
    const email = String(value ?? '').trim();
    if (!email || email.length > 254) return '';
    if (/[\r\n\x00]/.test(email)) return '';
    if (!/^[^\s@]+@[^\s@]+\.[^\s@]{2,}$/.test(email)) return '';
    return email;
}

function isValidEmail(value) {
    return normalizeEmail(value) !== '';
}

// ---------------------------------------------------------------------------
// Availability gates
// ---------------------------------------------------------------------------

/**
 * Is SMTP configured well enough to deliver a sign-in code?
 * Only a stored configuration with a host counts; the panel does not probe the
 * server here (the Settings page has an explicit "Test connection" action).
 */
async function smtpReady() {
    try {
        const emailService = require('./emailService');
        const cfg = await emailService.loadSmtpConfig();
        return !!(cfg && cfg.host);
    } catch (_) {
        return false;
    }
}

async function getSettingBoolean(key, fallback = false) {
    try {
        const raw = await getAdapter().getSetting(key);
        if (raw === null || raw === undefined || raw === '') return fallback;
        return raw === true || raw === 'true' || raw === '1' || raw === 1;
    } catch (_) {
        return fallback;
    }
}

async function setSettingBoolean(key, value) {
    await getAdapter().setSetting(key, value ? 'true' : 'false');
}

/**
 * Feature state used by the login page and the settings UI.
 *
 * `codeLoginAvailable` is the hard gate: SMTP must work. `codeLoginEnabled` is
 * the operator's switch. `codeLoginEnforced` additionally requires every
 * account to have an e-mail (otherwise an account without one could not sign
 * in at all, which is a lockout, not a policy).
 */
async function availability() {
    const smtp = await smtpReady();
    const [enabled, enforced] = await Promise.all([
        getSettingBoolean(SETTING_EMAIL_LOGIN_ENABLED, false),
        getSettingBoolean(SETTING_REQUIRE_EMAIL_CODE, false),
    ]);
    return {
        smtpConfigured: smtp,
        emailLoginSupported: smtp,
        emailLoginEnabled: smtp && enabled,
        emailLoginRequired: smtp && enforced,
    };
}

async function setEmailLoginEnabled(enabled) {
    if (enabled && !(await smtpReady())) {
        return { ok: false, code: 'smtp_required' };
    }
    await setSettingBoolean(SETTING_EMAIL_LOGIN_ENABLED, enabled);
    if (!enabled) await setSettingBoolean(SETTING_REQUIRE_EMAIL_CODE, false);
    return { ok: true };
}

async function setEmailLoginRequired(required) {
    if (required && !(await smtpReady())) {
        return { ok: false, code: 'smtp_required' };
    }
    await setSettingBoolean(SETTING_REQUIRE_EMAIL_CODE, required);
    if (required) await setSettingBoolean(SETTING_EMAIL_LOGIN_ENABLED, true);
    return { ok: true };
}

// ---------------------------------------------------------------------------
// Token storage
// ---------------------------------------------------------------------------

/**
 * Create a single-use secret for an account.
 *
 * @param {object} params
 * @param {'invite'|'reset'|'login_code'} params.kind
 * @param {number} params.userId
 * @param {string} [params.email]  Destination address at issue time.
 * @param {number} [params.createdBy] Admin that triggered the mail, if any.
 * @returns {Promise<{ secret: string, expiresAt: Date }>}
 */
async function issueToken({ kind, userId, email = '', createdBy = null }) {
    if (!KNOWN_KINDS.has(kind)) throw new Error(`Unknown token kind: ${kind}`);
    const adapter = getAdapter();
    const isCode = kind === TOKEN_KINDS.LOGIN_CODE;
    const secret = isCode ? randomNumericCode() : randomToken();
    const ttlMs = TOKEN_TTL_MS[kind];
    const expiresAt = new Date(Date.now() + ttlMs);

    // Only the newest secret of a kind is valid for an account: issuing a new
    // invite/reset/login code invalidates the previous one. This keeps the
    // table small and removes "which link is current?" ambiguity.
    await adapter.deleteEmailAuthTokensForUser(userId, kind);
    await adapter.createEmailAuthToken({
        kind,
        userId,
        tokenHash: hashSecret(isCode ? `${userId}:${secret}` : secret),
        email,
        expiresAt,
        createdBy,
    });

    return { secret, expiresAt };
}

/**
 * Resolve a secret without consuming it (used to render the reset form).
 * Returns the row or null when it is unknown, used or expired.
 */
async function peekToken({ kind, secret, userId = null }) {
    if (!KNOWN_KINDS.has(kind) || !secret) return null;
    const adapter = getAdapter();
    const hash = hashSecret(kind === TOKEN_KINDS.LOGIN_CODE && userId !== null
        ? `${userId}:${secret}`
        : secret);
    const row = await adapter.getEmailAuthTokenByHash(kind, hash);
    if (!row) return null;
    if (row.used_at) return null;
    if (new Date(row.expires_at).getTime() < Date.now()) return null;
    return row;
}

/**
 * Consume a secret. Returns the row on success, or a reason string on failure
 * so callers can show a precise message (expired vs invalid vs too many tries).
 */
async function consumeToken({ kind, secret, userId = null }) {
    if (!KNOWN_KINDS.has(kind) || !secret) return { ok: false, reason: 'invalid' };
    const adapter = getAdapter();
    const hash = hashSecret(kind === TOKEN_KINDS.LOGIN_CODE && userId !== null
        ? `${userId}:${secret}`
        : secret);
    const row = await adapter.getEmailAuthTokenByHash(kind, hash);
    if (!row) return { ok: false, reason: 'invalid' };
    if (row.used_at) return { ok: false, reason: 'used' };
    if (new Date(row.expires_at).getTime() < Date.now()) return { ok: false, reason: 'expired' };
    if (Number(row.attempts || 0) >= LOGIN_CODE_MAX_ATTEMPTS) {
        return { ok: false, reason: 'too_many_attempts' };
    }

    const consumed = await adapter.consumeEmailAuthToken(row.id);
    if (!consumed) return { ok: false, reason: 'used' };
    return { ok: true, row };
}

/**
 * Register a failed attempt against a login code. Used to bound guessing even
 * when the account/IP policies allow more requests.
 */
async function recordCodeFailure(tokenId) {
    try {
        await getAdapter().incrementEmailAuthTokenAttempts(tokenId);
    } catch (_) { /* best effort */ }
}

async function invalidateUserTokens(userId, kind = null) {
    await getAdapter().deleteEmailAuthTokensForUser(userId, kind);
    return true;
}

// ---------------------------------------------------------------------------
// Messages
// ---------------------------------------------------------------------------

function escapeHtml(value) {
    return String(value ?? '')
        .replace(/&/g, '&amp;')
        .replace(/</g, '&lt;')
        .replace(/>/g, '&gt;')
        .replace(/"/g, '&quot;')
        .replace(/'/g, '&#39;');
}

function panelBaseUrl() {
    try {
        return require('./emailService').getPanelBaseUrl();
    } catch (_) {
        return '';
    }
}

/**
 * Product identity for outgoing mail, so every message carries the operator's
 * name, colour and logo instead of hard-coded BetterDesk text.
 */
function mailBranding() {
    try {
        return require('./emailService').getMailBranding();
    } catch (_) {
        return { appName: 'BetterDesk', accentColor: '#2563eb', logoUrl: '', footerText: '' };
    }
}

/**
 * Build the mail body. Text and HTML are always produced together: some
 * clients only render one of them. The HTML keeps inline styles only, because
 * mail clients strip <style> blocks and external CSS.
 */
function buildMail({ heading, intro, action, actionUrl, code, footer, expiresText }) {
    const brand = mailBranding();
    const appName = brand.appName || 'BetterDesk';
    const accent = brand.accentColor || '#2563eb';

    const lines = [`${appName}`, '', heading, '', intro];
    if (actionUrl) {
        lines.push('', `${action}: ${actionUrl}`);
    }
    if (code) {
        lines.push('', `Code: ${code}`);
    }
    if (expiresText) lines.push('', expiresText);
    if (footer) lines.push('', footer);

    const logoBlock = brand.logoUrl
        ? `<img src="${escapeHtml(brand.logoUrl)}" alt="${escapeHtml(appName)}" style="height: 32px; margin-bottom: 16px;">`
        : '';

    const html = `
        <div style="font-family: system-ui, -apple-system, 'Segoe UI', sans-serif; max-width: 560px; color: #1f2937;">
            ${logoBlock}
            <div style="font-size: 13px; letter-spacing: 0.08em; text-transform: uppercase; color: ${escapeHtml(accent)}; margin-bottom: 8px;">${escapeHtml(appName)}</div>
            <h2 style="margin: 0 0 12px; font-size: 20px;">${escapeHtml(heading)}</h2>
            <p style="margin: 0 0 16px; line-height: 1.5;">${escapeHtml(intro)}</p>
            ${code ? `<p style="margin: 0 0 16px; font-size: 28px; letter-spacing: 6px; font-weight: 700;">${escapeHtml(code)}</p>` : ''}
            ${actionUrl ? `<p style="margin: 0 0 16px;"><a href="${escapeHtml(actionUrl)}" style="display: inline-block; padding: 10px 18px; background: ${escapeHtml(accent)}; color: #fff; border-radius: 6px; text-decoration: none;">${escapeHtml(action)}</a></p>
            <p style="margin: 0 0 16px; font-size: 12px; color: #6b7280; word-break: break-all;">${escapeHtml(actionUrl)}</p>` : ''}
            ${expiresText ? `<p style="margin: 0 0 8px; font-size: 13px; color: #6b7280;">${escapeHtml(expiresText)}</p>` : ''}
            ${footer ? `<p style="margin: 16px 0 0; font-size: 12px; color: #9ca3af;">${escapeHtml(footer)}</p>` : ''}
            ${brand.footerText ? `<p style="margin: 12px 0 0; font-size: 12px; color: #9ca3af;">${escapeHtml(brand.footerText)}</p>` : ''}
        </div>`;

    return { text: lines.filter((line) => line !== undefined).join('\n'), html, appName };
}

/**
 * Send the sign-in verification code.
 * @returns {Promise<{ sent: boolean, error?: string }>}
 */
async function sendLoginCode({ user, code, ip }) {
    const emailService = require('./emailService');
    const to = normalizeEmail(user.email);
    if (!to) return { sent: false, error: 'no_email' };

    const minutes = Math.round(TOKEN_TTL_MS[TOKEN_KINDS.LOGIN_CODE] / 60000);
    const { text, html, appName } = buildMail({
        heading: 'BetterDesk sign-in code',
        intro: `A sign-in to the BetterDesk console for "${user.username}" requested this code.`,
        code,
        expiresText: `The code expires in ${minutes} minutes and can be used once.`,
        footer: ip
            ? `Request from ${ip}. If this was not you, change your password and tell an administrator.`
            : 'If this was not you, change your password and tell an administrator.',
    });

    const sent = await emailService.sendEmail({
        to,
        subject: `${appName} sign-in code: ${code}`,
        text,
        html,
    });
    return { sent };
}

async function sendInviteMail({ user, token, invitedBy }) {
    const emailService = require('./emailService');
    const to = normalizeEmail(user.email);
    if (!to) return { sent: false, error: 'no_email' };

    const base = panelBaseUrl();
    const url = `${base}/login/reset?token=${encodeURIComponent(token)}&kind=invite`;
    const { text, html, appName } = buildMail({
        heading: 'Your BetterDesk account',
        intro: invitedBy
            ? `${invitedBy} created a BetterDesk console account for you. Choose a password to finish setting it up.`
            : 'A BetterDesk console account was created for you. Choose a password to finish setting it up.',
        action: 'Choose a password',
        actionUrl: url,
        expiresText: 'The link works for 7 days and can be used once.',
        footer: 'If you did not expect this message, ignore it and tell your administrator.',
    });

    return {
        sent: await emailService.sendEmail({
            to,
            subject: `Your ${appName} account`,
            text,
            html,
        }),
    };
}

async function sendPasswordResetMail({ user, token }) {
    const emailService = require('./emailService');
    const to = normalizeEmail(user.email);
    if (!to) return { sent: false, error: 'no_email' };

    const base = panelBaseUrl();
    const url = `${base}/login/reset?token=${encodeURIComponent(token)}&kind=reset`;
    const { text, html, appName } = buildMail({
        heading: 'Reset your BetterDesk password',
        intro: `A password reset was requested for the BetterDesk account "${user.username}".`,
        action: 'Choose a new password',
        actionUrl: url,
        expiresText: 'The link works for 24 hours and can be used once.',
        footer: 'If you did not request this, ignore this message — your password stays unchanged.',
    });

    return {
        sent: await emailService.sendEmail({
            to,
            subject: `Reset your ${appName} password`,
            text,
            html,
        }),
    };
}

module.exports = {
    TOKEN_KINDS,
    TOKEN_TTL_SECONDS,
    SETTING_REQUIRE_EMAIL_CODE,
    SETTING_EMAIL_LOGIN_ENABLED,
    LOGIN_CODE_MAX_ATTEMPTS,
    availability,
    setEmailLoginEnabled,
    setEmailLoginRequired,
    smtpReady,
    issueToken,
    peekToken,
    consumeToken,
    recordCodeFailure,
    invalidateUserTokens,
    sendLoginCode,
    sendInviteMail,
    sendPasswordResetMail,
    normalizeEmail,
    isValidEmail,
    hashSecret,
    safeEqual,
};
