'use strict';

/**
 * Chat relay — panel handoff on the WebSocket upgrade.
 *
 * The Go console owns the panel session and proxies /ws/chat-operator/* to this
 * Node console. Express middleware cannot reach a WebSocket upgrade, so the
 * signed statement Go attaches has to be verified inside the upgrade handler.
 * These tests pin that path: a valid statement mints a session, an invalid one
 * does not, and the helper is inert when the bridge is off.
 */

const crypto = require('crypto');

const SECRET = '0123456789abcdef0123456789abcdef';

jest.mock('../services/database', () => ({
    getUserByUsername: jest.fn(),
}));

const db = require('../services/database');
const { establishSessionFromHandoff } = require('../services/chatRelay');
const { resetNonceCache } = require('../middleware/panelHandoff');

/** Mint a statement the way betterdesk-server/panelauth does. */
function mintStatement(method, path, subject, role, nonce) {
    const now = Math.floor(Date.now() / 1000);
    const statement = [
        'v1', method, path, subject, role, '',
        String(now), String(now + 120), nonce,
    ].join('\n');
    const mac = crypto.createHmac('sha256', SECRET).update(statement, 'utf8').digest('hex');
    return `${Buffer.from(statement, 'utf8').toString('base64url')}.${mac}`;
}

function upgradeRequest(header, url = '/ws/chat-operator/panel') {
    return {
        method: 'GET',
        url,
        headers: header ? { 'x-betterdesk-panel': header } : {},
        socket: { remoteAddress: '127.0.0.1' },
    };
}

describe('Chat relay panel handoff', () => {
    const originalSecret = process.env.PANEL_TRUST_SECRET;

    beforeEach(() => {
        resetNonceCache();
        db.getUserByUsername.mockReset();
    });

    afterEach(() => {
        if (originalSecret === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = originalSecret;
    });

    it('is inert when the bridge is not configured', async () => {
        delete process.env.PANEL_TRUST_SECRET;
        const req = upgradeRequest(mintStatement('GET', '/ws/chat-operator/panel', 'operator1', 'operator', 'n1'));
        await expect(establishSessionFromHandoff(req)).resolves.toBe(false);
        expect(db.getUserByUsername).not.toHaveBeenCalled();
    });

    it('mints a session from a valid statement', async () => {
        process.env.PANEL_TRUST_SECRET = SECRET;
        db.getUserByUsername.mockResolvedValue({ id: 7, username: 'operator1', role: 'operator' });

        const req = upgradeRequest(mintStatement('GET', '/ws/chat-operator/panel', 'operator1', 'operator', 'n2'));
        const established = jest.fn().mockResolvedValue(undefined);
        // The session service is injected by initChatRelay; the helper reads it
        // through the module, so a direct call needs the same seam.
        const relay = require('../services/chatRelay');
        relay.__setPanelSessionServiceForTest({ establishAuthenticatedSession: established });

        await expect(establishSessionFromHandoff(req)).resolves.toBe(true);
        expect(db.getUserByUsername).toHaveBeenCalledWith('operator1');
        expect(established).toHaveBeenCalledWith(req, expect.objectContaining({ username: 'operator1' }), expect.any(Object));
    });

    it('rejects a statement minted for another path', async () => {
        process.env.PANEL_TRUST_SECRET = SECRET;
        db.getUserByUsername.mockResolvedValue({ id: 7, username: 'operator1', role: 'operator' });
        const relay = require('../services/chatRelay');
        relay.__setPanelSessionServiceForTest({ establishAuthenticatedSession: jest.fn() });

        const req = upgradeRequest(mintStatement('GET', '/ws/chat-operator/other', 'operator1', 'operator', 'n3'));
        await expect(establishSessionFromHandoff(req)).resolves.toBe(false);
        expect(db.getUserByUsername).not.toHaveBeenCalled();
    });

    it('rejects a replayed statement', async () => {
        process.env.PANEL_TRUST_SECRET = SECRET;
        db.getUserByUsername.mockResolvedValue({ id: 7, username: 'operator1', role: 'operator' });
        const relay = require('../services/chatRelay');
        relay.__setPanelSessionServiceForTest({ establishAuthenticatedSession: jest.fn().mockResolvedValue(undefined) });

        const header = mintStatement('GET', '/ws/chat-operator/panel', 'operator1', 'operator', 'n4');
        await expect(establishSessionFromHandoff(upgradeRequest(header))).resolves.toBe(true);
        await expect(establishSessionFromHandoff(upgradeRequest(header))).resolves.toBe(false);
    });

    it('rejects a statement for an unknown account', async () => {
        process.env.PANEL_TRUST_SECRET = SECRET;
        db.getUserByUsername.mockResolvedValue(null);
        const relay = require('../services/chatRelay');
        relay.__setPanelSessionServiceForTest({ establishAuthenticatedSession: jest.fn() });

        const req = upgradeRequest(mintStatement('GET', '/ws/chat-operator/panel', 'ghost', 'operator', 'n5'));
        await expect(establishSessionFromHandoff(req)).resolves.toBe(false);
    });

    it('ignores a request with no statement', async () => {
        process.env.PANEL_TRUST_SECRET = SECRET;
        const relay = require('../services/chatRelay');
        relay.__setPanelSessionServiceForTest({ establishAuthenticatedSession: jest.fn() });
        await expect(establishSessionFromHandoff(upgradeRequest(''))).resolves.toBe(false);
    });
});
