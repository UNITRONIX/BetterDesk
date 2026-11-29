/**
 * BetterDesk Console — e-mail sign-in routes
 *
 * Covers the behaviour operators depend on:
 *   - the forgot-password endpoint must not reveal whether an account exists,
 *   - a reset link resets the password once and invalidates its siblings,
 *   - the sign-in code path rejects bad codes and hands control to TOTP,
 *   - the "no SMTP" case fails closed.
 */

const request = require('supertest');
const { createTestApp } = require('./helpers');

jest.mock('../services/database', () => ({
    logAction: jest.fn().mockResolvedValue(undefined),
    getUserById: jest.fn(),
    getUserByUsername: jest.fn(),
    getUserByEmail: jest.fn(),
    updateUserPassword: jest.fn().mockResolvedValue(undefined),
    updateLastLogin: jest.fn().mockResolvedValue(undefined),
}));

jest.mock('../services/authService', () => ({
    authenticate: jest.fn(),
    isAuthFailure: jest.fn((r) => !!(r && r.__authFailure)),
    hashPassword: jest.fn().mockResolvedValue('new-hash'),
    validatePasswordStrength: jest.fn(() => ({ strength: 'strong', feedback: [] })),
    recordAttempt: jest.fn(),
    checkBruteForce: jest.fn().mockResolvedValue({ blocked: false, retryAfter: 0 }),
    verifyTotpViaGo: jest.fn(),
    verifyRecoveryCode: jest.fn(),
    verifyTotpCode: jest.fn(),
    isTotpEnabled: jest.fn().mockResolvedValue(false),
    generateTotpSetup: jest.fn(),
}));

jest.mock('../services/userSync', () => ({
    mirrorUpdate: jest.fn().mockResolvedValue(undefined),
    mirrorTotpEnable: jest.fn(),
    mirrorTotpDisable: jest.fn(),
}));

jest.mock('../middleware/rateLimiter', () => ({
    loginLimiter: (_req, _res, next) => next(),
    passwordChangeLimiter: (_req, _res, next) => next(),
    emailAuthLimiter: (_req, _res, next) => next(),
    emailVerifyLimiter: (_req, _res, next) => next(),
    apiLimiter: (_req, _res, next) => next(),
}));

jest.mock('../services/betterdeskApi', () => ({
    exchangeOIDCCode: jest.fn(),
    getOIDCStatus: jest.fn().mockResolvedValue({ success: true, data: { enabled: false } }),
    startOIDCAuthorize: jest.fn(),
    proxyOIDCCallback: jest.fn(),
}));

jest.mock('../services/emailAuthService', () => {
    const actual = jest.requireActual('../services/emailAuthService');
    return {
        ...actual,
        availability: jest.fn(),
        issueToken: jest.fn(),
        peekToken: jest.fn(),
        consumeToken: jest.fn(),
        sendLoginCode: jest.fn(),
        sendInviteMail: jest.fn(),
        sendPasswordResetMail: jest.fn(),
        invalidateUserTokens: jest.fn().mockResolvedValue(true),
        recordCodeFailure: jest.fn().mockResolvedValue(undefined),
    };
});

const authService = require('../services/authService');
const db = require('../services/database');
const emailAuthService = require('../services/emailAuthService');
const authRoutes = require('../routes/auth.routes');

const SMTP_OK = {
    smtpConfigured: true,
    emailLoginSupported: true,
    emailLoginEnabled: true,
    emailLoginRequired: false,
};
const SMTP_OFF = {
    smtpConfigured: false,
    emailLoginSupported: false,
    emailLoginEnabled: false,
    emailLoginRequired: false,
};

function app() {
    const instance = createTestApp();
    instance.use('/', authRoutes);
    return instance;
}

beforeEach(() => {
    jest.clearAllMocks();
    emailAuthService.availability.mockResolvedValue(SMTP_OK);
});

describe('POST /api/auth/forgot-password', () => {
    test('answers generically for an unknown address', async () => {
        db.getUserByEmail.mockResolvedValue(null);
        const res = await request(app())
            .post('/api/auth/forgot-password')
            .send({ email: 'nobody@example.test' });
        expect(res.status).toBe(200);
        expect(res.body.success).toBe(true);
        expect(emailAuthService.sendPasswordResetMail).not.toHaveBeenCalled();
    });

    test('answers identically for a known address and sends the mail', async () => {
        db.getUserByEmail.mockResolvedValue({ id: 2, username: 'alice', email: 'alice@example.test', role: 'operator' });
        emailAuthService.issueToken.mockResolvedValue({ secret: 'tok' });
        emailAuthService.sendPasswordResetMail.mockResolvedValue({ sent: true });

        const res = await request(app())
            .post('/api/auth/forgot-password')
            .send({ email: 'alice@example.test' });
        expect(res.status).toBe(200);
        expect(res.body.success).toBe(true);
        expect(emailAuthService.sendPasswordResetMail).toHaveBeenCalledTimes(1);
    });

    test('refuses when no mail server is configured', async () => {
        emailAuthService.availability.mockResolvedValue(SMTP_OFF);
        const res = await request(app())
            .post('/api/auth/forgot-password')
            .send({ email: 'alice@example.test' });
        expect(res.status).toBe(503);
        expect(res.body.code).toBe('smtp_not_configured');
    });
});

describe('POST /api/auth/reset-password', () => {
    test('sets the password once and invalidates the token', async () => {
        emailAuthService.peekToken.mockResolvedValue({ id: 1, user_id: 2 });
        emailAuthService.consumeToken.mockResolvedValue({ ok: true, row: { id: 1, user_id: 2 } });
        db.getUserById.mockResolvedValue({ id: 2, username: 'alice' });

        const res = await request(app())
            .post('/api/auth/reset-password')
            .send({ token: 'tok', kind: 'reset', password: 'a-strong-password' });

        expect(res.status).toBe(200);
        expect(res.body.success).toBe(true);
        expect(db.updateUserPassword).toHaveBeenCalledWith(2, 'new-hash');
        expect(emailAuthService.invalidateUserTokens).toHaveBeenCalledWith(2);
    });

    test('rejects a stale token', async () => {
        emailAuthService.peekToken.mockResolvedValue(null);
        const res = await request(app())
            .post('/api/auth/reset-password')
            .send({ token: 'old', kind: 'reset', password: 'a-strong-password' });
        expect(res.status).toBe(400);
        expect(db.updateUserPassword).not.toHaveBeenCalled();
    });

    test('rejects mismatched confirmation', async () => {
        const res = await request(app())
            .post('/api/auth/reset-password')
            .send({ token: 'tok', kind: 'reset', password: 'a-strong-password', confirmPassword: 'other' });
        expect(res.status).toBe(400);
        expect(emailAuthService.consumeToken).not.toHaveBeenCalled();
    });

    test('rejects a weak password before touching the token', async () => {
        authService.validatePasswordStrength.mockReturnValueOnce({ strength: 'weak', feedback: ['length'] });
        const res = await request(app())
            .post('/api/auth/reset-password')
            .send({ token: 'tok', kind: 'reset', password: 'x' });
        expect(res.status).toBe(400);
        expect(emailAuthService.peekToken).not.toHaveBeenCalled();
    });
});

describe('login e-mail code', () => {
    function loginWithEmailUser(extra = {}) {
        authService.authenticate.mockResolvedValue({
            id: 5,
            username: 'bob',
            role: 'operator',
            email: 'bob@example.test',
            totpRequired: false,
            ...extra,
        });
    }

    test('sending the code short-circuits the session', async () => {
        loginWithEmailUser();
        emailAuthService.issueToken.mockResolvedValue({ secret: '123456' });
        emailAuthService.sendLoginCode.mockResolvedValue({ sent: true });

        const res = await request(app())
            .post('/api/auth/login')
            .send({ username: 'bob', password: 'secret' });

        expect(res.status).toBe(200);
        expect(res.body.emailCodeRequired).toBe(true);
        expect(res.body.emailHint).toContain('@example.test');
        // The masked hint must not leak the local part.
        expect(res.body.emailHint).not.toContain('bob@');
    });

    test('fails closed when the mail cannot be sent', async () => {
        loginWithEmailUser();
        emailAuthService.issueToken.mockResolvedValue({ secret: '123456' });
        emailAuthService.sendLoginCode.mockResolvedValue({ sent: false });

        const res = await request(app())
            .post('/api/auth/login')
            .send({ username: 'bob', password: 'secret' });

        expect(res.status).toBe(503);
        expect(res.body.code).toBe('email_delivery_failed');
    });

    test('accounts without an address skip the step when not enforced', async () => {
        loginWithEmailUser({ email: '' });
        const res = await request(app())
            .post('/api/auth/login')
            .send({ username: 'bob', password: 'secret' });
        expect(res.status).toBe(200);
        expect(res.body.emailCodeRequired).toBeUndefined();
        expect(emailAuthService.sendLoginCode).not.toHaveBeenCalled();
    });

    test('accounts without an address are refused when the policy requires it', async () => {
        emailAuthService.availability.mockResolvedValue({ ...SMTP_OK, emailLoginRequired: true });
        loginWithEmailUser({ email: '' });
        const res = await request(app())
            .post('/api/auth/login')
            .send({ username: 'bob', password: 'secret' });
        expect(res.status).toBe(403);
        expect(res.body.code).toBe('email_address_missing');
    });

    test('a wrong code registers a failure', async () => {
        loginWithEmailUser();
        emailAuthService.issueToken.mockResolvedValue({ secret: '123456' });
        emailAuthService.sendLoginCode.mockResolvedValue({ sent: true });
        emailAuthService.consumeToken.mockResolvedValue({
            ok: false,
            reason: 'invalid',
            row: { id: 77 },
        });

        const agent = request.agent(app());
        await agent.post('/api/auth/login').send({ username: 'bob', password: 'secret' });
        const res = await agent.post('/api/auth/email/verify').send({ code: '000000' });

        expect(res.status).toBe(401);
        expect(emailAuthService.recordCodeFailure).toHaveBeenCalledWith(77);
    });

    test('a correct code hands control to TOTP when enrolled', async () => {
        loginWithEmailUser({ totpRequired: true });
        emailAuthService.issueToken.mockResolvedValue({ secret: '123456' });
        emailAuthService.sendLoginCode.mockResolvedValue({ sent: true });
        emailAuthService.consumeToken.mockResolvedValue({ ok: true, row: { id: 78 } });

        const agent = request.agent(app());
        await agent.post('/api/auth/login').send({ username: 'bob', password: 'secret' });
        const res = await agent.post('/api/auth/email/verify').send({ code: '123456' });

        expect(res.status).toBe(200);
        expect(res.body.totpRequired).toBe(true);
    });
});

describe('GET /api/auth/email-policy', () => {
    test('hides the feature when SMTP is missing', async () => {
        emailAuthService.availability.mockResolvedValue(SMTP_OFF);
        const res = await request(app()).get('/api/auth/email-policy');
        expect(res.body.data).toEqual({ forgotPassword: false, emailLoginEnabled: false });
    });

    test('reports the feature without naming accounts', async () => {
        const res = await request(app()).get('/api/auth/email-policy');
        expect(res.body.data).toEqual({ forgotPassword: true, emailLoginEnabled: true });
    });
});
