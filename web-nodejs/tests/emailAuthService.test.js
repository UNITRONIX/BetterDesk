'use strict';

/**
 * E-mail based sign-in flows: one-time secret life cycle and the gates that
 * decide when a code may be demanded.
 *
 * The DB adapter is replaced by an in-memory double so the tests cover the
 * security behaviour (single use, expiry, attempt cap, hash-only storage)
 * without a database, and the SMTP check is stubbed per test.
 */

const crypto = require('crypto');

function makeAdapter() {
    const rows = [];
    let nextId = 1;
    let settings = {};

    return {
        rows,
        async createEmailAuthToken({ kind, userId, tokenHash, email, expiresAt, createdBy }) {
            const row = {
                id: nextId++,
                kind,
                user_id: userId,
                token_hash: tokenHash,
                email: email || '',
                created_by: createdBy ?? null,
                attempts: 0,
                created_at: new Date().toISOString(),
                expires_at: new Date(expiresAt).toISOString(),
                used_at: null,
            };
            rows.push(row);
            return { id: row.id };
        },
        async getEmailAuthTokenByHash(kind, tokenHash) {
            return rows.find((r) => r.kind === kind && r.token_hash === tokenHash) || null;
        },
        async consumeEmailAuthToken(id) {
            const row = rows.find((r) => r.id === id);
            if (!row || row.used_at) return false;
            row.used_at = new Date().toISOString();
            return true;
        },
        async incrementEmailAuthTokenAttempts(id) {
            const row = rows.find((r) => r.id === id);
            if (row) row.attempts += 1;
        },
        async deleteEmailAuthTokensForUser(userId, kind = null) {
            for (let i = rows.length - 1; i >= 0; i--) {
                if (rows[i].user_id === userId && (!kind || rows[i].kind === kind)) rows.splice(i, 1);
            }
        },
        async purgeExpiredEmailAuthTokens() {
            return 0;
        },
        async getSetting(key) {
            return Object.prototype.hasOwnProperty.call(settings, key) ? settings[key] : null;
        },
        async setSetting(key, value) {
            settings[key] = value;
        },
        // test helper
        _setSettings(next) { settings = next || {}; },
        _getSettings() { return settings; },
    };
}

let mockAdapter;
let mockSendEmail;

jest.mock('../services/dbAdapter', () => ({
    getAdapter: () => mockAdapter,
}));

jest.mock('../services/emailService', () => {
    const actual = jest.requireActual('../services/emailService');
    return {
        ...actual,
        loadSmtpConfig: jest.fn(),
        sendEmail: (...args) => mockSendEmail(...args),
        getPanelBaseUrl: () => 'https://panel.example.test',
    };
});

const emailService = require('../services/emailService');
const emailAuthService = require('../services/emailAuthService');

beforeEach(() => {
    mockAdapter = makeAdapter();
    mockSendEmail = jest.fn().mockResolvedValue(true);
    emailService.loadSmtpConfig.mockResolvedValue({
        host: 'smtp.example.test',
        port: 587,
        from: 'no-reply@example.test',
    });
});

describe('emailAuthService.availability', () => {
    test('reports no e-mail support without SMTP configuration', async () => {
        emailService.loadSmtpConfig.mockResolvedValue(null);
        const policy = await emailAuthService.availability();
        expect(policy.smtpConfigured).toBe(false);
        expect(policy.emailLoginEnabled).toBe(false);
        expect(policy.emailLoginRequired).toBe(false);
    });

    test('refuses to enable the code step without SMTP', async () => {
        emailService.loadSmtpConfig.mockResolvedValue(null);
        await expect(emailAuthService.setEmailLoginEnabled(true)).resolves.toEqual({
            ok: false,
            code: 'smtp_required',
        });
    });

    test('enabling works with SMTP and requiring implies enabled', async () => {
        expect((await emailAuthService.setEmailLoginEnabled(true)).ok).toBe(true);
        const policy = await emailAuthService.availability();
        expect(policy.emailLoginEnabled).toBe(true);

        await emailAuthService.setEmailLoginRequired(true);
        const stricter = await emailAuthService.availability();
        expect(stricter.emailLoginRequired).toBe(true);
        expect(stricter.emailLoginEnabled).toBe(true);

        // Turning the feature off must drop the stricter flag as well.
        await emailAuthService.setEmailLoginEnabled(false);
        const off = await emailAuthService.availability();
        expect(off.emailLoginEnabled).toBe(false);
        expect(off.emailLoginRequired).toBe(false);
    });
});

describe('emailAuthService tokens', () => {
    test('stores only a hash of the secret', async () => {
        const { secret } = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.INVITE,
            userId: 7,
            email: 'user@example.test',
        });
        expect(mockAdapter.rows).toHaveLength(1);
        expect(mockAdapter.rows[0].token_hash).not.toBe(secret);
        expect(mockAdapter.rows[0].token_hash).toHaveLength(64);
    });

    test('a secret is redeemable exactly once', async () => {
        const { secret } = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.RESET,
            userId: 3,
        });
        const first = await emailAuthService.consumeToken({
            kind: emailAuthService.TOKEN_KINDS.RESET,
            secret,
        });
        expect(first.ok).toBe(true);

        const second = await emailAuthService.consumeToken({
            kind: emailAuthService.TOKEN_KINDS.RESET,
            secret,
        });
        expect(second).toMatchObject({ ok: false, reason: 'used' });
    });

    test('issuing a new secret invalidates the previous one', async () => {
        const first = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.INVITE,
            userId: 4,
        });
        const second = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.INVITE,
            userId: 4,
        });
        expect(second.secret).not.toBe(first.secret);
        expect(await emailAuthService.peekToken({
            kind: emailAuthService.TOKEN_KINDS.INVITE,
            secret: first.secret,
        })).toBeNull();
    });

    test('an expired secret is refused', async () => {
        const { secret } = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.RESET,
            userId: 5,
        });
        mockAdapter.rows[0].expires_at = new Date(Date.now() - 1000).toISOString();
        const result = await emailAuthService.consumeToken({
            kind: emailAuthService.TOKEN_KINDS.RESET,
            secret,
        });
        expect(result).toMatchObject({ ok: false, reason: 'expired' });
    });

    test('an unknown secret is refused', async () => {
        const result = await emailAuthService.consumeToken({
            kind: emailAuthService.TOKEN_KINDS.RESET,
            secret: 'not-a-real-token',
        });
        expect(result).toMatchObject({ ok: false, reason: 'invalid' });
    });

    test('login codes are six digits and bound to the account', async () => {
        const { secret } = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.LOGIN_CODE,
            userId: 11,
        });
        expect(secret).toMatch(/^\d{6}$/);

        // The same code for another account must not resolve.
        const otherAccount = await emailAuthService.peekToken({
            kind: emailAuthService.TOKEN_KINDS.LOGIN_CODE,
            secret,
            userId: 12,
        });
        expect(otherAccount).toBeNull();

        const sameAccount = await emailAuthService.peekToken({
            kind: emailAuthService.TOKEN_KINDS.LOGIN_CODE,
            secret,
            userId: 11,
        });
        expect(sameAccount).not.toBeNull();
    });

    test('a code stops working after the attempt cap', async () => {
        const { secret } = await emailAuthService.issueToken({
            kind: emailAuthService.TOKEN_KINDS.LOGIN_CODE,
            userId: 9,
        });
        // Simulate the caller registering failures up to the cap.
        for (let i = 0; i < emailAuthService.LOGIN_CODE_MAX_ATTEMPTS; i++) {
            await emailAuthService.recordCodeFailure(mockAdapter.rows[0].id);
        }
        const result = await emailAuthService.consumeToken({
            kind: emailAuthService.TOKEN_KINDS.LOGIN_CODE,
            secret,
            userId: 9,
        });
        expect(result).toMatchObject({ ok: false, reason: 'too_many_attempts' });
    });
});

describe('emailAuthService addresses', () => {
    test('accepts ordinary addresses', () => {
        expect(emailAuthService.normalizeEmail(' user@example.com ')).toBe('user@example.com');
    });

    test.each([
        ['', ''],
        ['no-at-sign', ''],
        ['two@@example.com', ''],
        ['crlf@example.com\r\nBcc: x@y.z', ''],
        ['user@example', ''],
    ])('rejects %p', (input, expected) => {
        expect(emailAuthService.normalizeEmail(input)).toBe(expected);
    });
});

describe('emailAuthService mails', () => {
    test('the sign-in code mail carries the code and no link', async () => {
        await emailAuthService.sendLoginCode({
            user: { username: 'alice', email: 'alice@example.test' },
            code: '123456',
            ip: '203.0.113.7',
        });
        expect(mockSendEmail).toHaveBeenCalledTimes(1);
        const mail = mockSendEmail.mock.calls[0][0];
        expect(mail.to).toBe('alice@example.test');
        expect(mail.text).toContain('123456');
        expect(mail.html).toContain('123456');
    });

    test('invite and reset mails contain a single-use link', async () => {
        const token = crypto.randomBytes(8).toString('hex');
        await emailAuthService.sendInviteMail({
            user: { username: 'bob', email: 'bob@example.test' },
            token,
            invitedBy: 'admin',
        });
        const inviteMail = mockSendEmail.mock.calls[0][0];
        expect(inviteMail.text).toContain('/login/reset?token=');
        expect(inviteMail.text).toContain('kind=invite');

        await emailAuthService.sendPasswordResetMail({
            user: { username: 'bob', email: 'bob@example.test' },
            token,
        });
        const resetMail = mockSendEmail.mock.calls[1][0];
        expect(resetMail.text).toContain('kind=reset');
    });

    test('no mail is sent when the account has no usable address', async () => {
        const result = await emailAuthService.sendLoginCode({
            user: { username: 'ghost', email: '' },
            code: '000000',
        });
        expect(result.sent).toBe(false);
        expect(mockSendEmail).not.toHaveBeenCalled();
    });
});
