'use strict';

/**
 * Panel handoff (verifying side) — the statement Go mints when it proxies the
 * browser client to this console. The format must stay byte-identical to
 * betterdesk-server/panelauth, so these tests pin the wire shape as well as the
 * security properties (method/path binding, expiry, single use).
 */

const crypto = require('crypto');

const SECRET = '0123456789abcdef0123456789abcdef';

function sign(statement, secret = SECRET) {
    const mac = crypto.createHmac('sha256', secret).update(statement, 'utf8').digest('hex');
    return `${Buffer.from(statement, 'utf8').toString('base64url')}.${mac}`;
}

function statement({ method = 'GET', path = '/remote', subject = 'operator1', role = 'operator', org = '', issued, expires, nonce = 'nonce-1' }) {
    const now = Math.floor(Date.now() / 1000);
    return [
        'v1',
        method.toUpperCase(),
        path,
        subject,
        role,
        org,
        String(issued ?? now),
        String(expires ?? now + 60),
        nonce
    ].join('\n');
}

describe('panelHandoff', () => {
    let handoff;

    beforeEach(() => {
        jest.resetModules();
        process.env.PANEL_TRUST_SECRET = SECRET;
        handoff = require('../middleware/panelHandoff');
        handoff.resetNonceCache();
    });

    afterEach(() => {
        delete process.env.PANEL_TRUST_SECRET;
    });

    test('accepts a statement minted for the same method and path', () => {
        const header = sign(statement({ method: 'GET', path: '/remote' }));
        const claim = handoff.verifyPanelHandoff(header, 'GET', '/remote');
        expect(claim).not.toBeNull();
        expect(claim.subject).toBe('operator1');
        expect(claim.role).toBe('operator');
    });

    test('rejects a statement replayed against another path', () => {
        const header = sign(statement({ method: 'GET', path: '/remote' }));
        expect(handoff.verifyPanelHandoff(header, 'GET', '/remote/abc')).toBeNull();
    });

    test('rejects a statement replayed against another method', () => {
        const header = sign(statement({ method: 'GET', path: '/remote' }));
        expect(handoff.verifyPanelHandoff(header, 'POST', '/remote')).toBeNull();
    });

    test('rejects a statement signed with a different secret', () => {
        const header = sign(statement({}), 'ffffffffffffffffffffffffffffffff');
        expect(handoff.verifyPanelHandoff(header, 'GET', '/remote')).toBeNull();
    });

    test('rejects an expired statement', () => {
        const now = Math.floor(Date.now() / 1000);
        const header = sign(statement({ issued: now - 600, expires: now - 540 }));
        expect(handoff.verifyPanelHandoff(header, 'GET', '/remote')).toBeNull();
    });

    test('rejects a statement from the future', () => {
        const now = Math.floor(Date.now() / 1000);
        const header = sign(statement({ issued: now + 600, expires: now + 660 }));
        expect(handoff.verifyPanelHandoff(header, 'GET', '/remote')).toBeNull();
    });

    test('rejects an overlong TTL', () => {
        const now = Math.floor(Date.now() / 1000);
        const header = sign(statement({ issued: now, expires: now + 1800 }));
        expect(handoff.verifyPanelHandoff(header, 'GET', '/remote')).toBeNull();
    });

    test('rejects malformed headers', () => {
        for (const value of ['', 'no-dot', '.', 'abc.', '.abc', '!!!.zz']) {
            expect(handoff.verifyPanelHandoff(value, 'GET', '/remote')).toBeNull();
        }
    });

    test('is inert without a secret', () => {
        delete process.env.PANEL_TRUST_SECRET;
        jest.resetModules();
        const inert = require('../middleware/panelHandoff');
        expect(inert.panelHandoffEnabled()).toBe(false);
        const header = sign(statement({}));
        expect(inert.verifyPanelHandoff(header, 'GET', '/remote')).toBeNull();
    });

    test('consumes a nonce once', () => {
        expect(handoff.consumeNonce('nonce-a')).toBe(true);
        expect(handoff.consumeNonce('nonce-a')).toBe(false);
        expect(handoff.consumeNonce('nonce-b')).toBe(true);
    });

    test('establishes a session from a valid statement', async () => {
        const user = { id: 7, username: 'operator1', role: 'operator' };
        const establishAuthenticatedSession = jest.fn().mockResolvedValue({ replaced: [] });
        const middleware = handoff.createPanelHandoffMiddleware({
            db: { getUserByUsername: jest.fn().mockResolvedValue(user) },
            panelSessionService: { establishAuthenticatedSession }
        });

        const header = sign(statement({ method: 'GET', path: '/remote' }));
        const req = {
            method: 'GET',
            path: '/remote',
            session: {},
            ip: '127.0.0.1',
            get: (name) => (name.toLowerCase() === 'x-betterdesk-panel' ? header : 'jest')
        };
        const next = jest.fn();

        await middleware(req, {}, next);

        expect(establishAuthenticatedSession).toHaveBeenCalledTimes(1);
        expect(establishAuthenticatedSession.mock.calls[0][1]).toBe(user);
        expect(next).toHaveBeenCalledTimes(1);
    });

    test('leaves an existing session untouched', async () => {
        const establishAuthenticatedSession = jest.fn();
        const middleware = handoff.createPanelHandoffMiddleware({
            db: { getUserByUsername: jest.fn() },
            panelSessionService: { establishAuthenticatedSession }
        });

        const req = {
            method: 'GET',
            path: '/remote',
            session: { userId: 1 },
            get: () => sign(statement({}))
        };
        const next = jest.fn();

        await middleware(req, {}, next);

        expect(establishAuthenticatedSession).not.toHaveBeenCalled();
        expect(next).toHaveBeenCalledTimes(1);
    });

    test('falls through when the account no longer exists', async () => {
        const establishAuthenticatedSession = jest.fn();
        const middleware = handoff.createPanelHandoffMiddleware({
            db: { getUserByUsername: jest.fn().mockResolvedValue(null) },
            panelSessionService: { establishAuthenticatedSession }
        });

        const req = {
            method: 'GET',
            path: '/remote',
            session: {},
            get: () => sign(statement({}))
        };
        const next = jest.fn();

        await middleware(req, {}, next);

        expect(establishAuthenticatedSession).not.toHaveBeenCalled();
        expect(next).toHaveBeenCalledTimes(1);
    });
});
