'use strict';

/**
 * Ticket chat realtime relay (Node console).
 *
 * The Go event bus emits ticket_chat / ticket_chat_internal frames; the Node
 * console relays them to /ws/ticket-chat with session + role authorization and
 * hides internal notes from read-only viewers.
 */

const http = require('http');
const crypto = require('crypto');
const WebSocket = require('ws');

jest.mock('../services/database', () => ({
    getUserByUsername: jest.fn(),
    cascadePeerIdChange: jest.fn(),
}));

jest.mock('../services/betterdeskApi', () => ({
    getRolePermissions: jest.fn(async (role) => ({
        success: true,
        data: {
            permissions: role === 'viewer'
                ? ['helpdesk.read']
                : ['helpdesk.read', 'enrollment.approve'],
        },
    })),
}));

const db = require('../services/database');
const {
    initDeviceStatusPush,
    buildTicketChatFrame,
    roleMayReceiveTicketChatFrame,
    __setTicketChatSessionServiceForTest,
} = require('../services/deviceStatusPush');
const { resetNonceCache } = require('../middleware/panelHandoff');

const SECRET = '0123456789abcdef0123456789abcdef';

function mintStatement(method, path, subject, role, nonce) {
    const now = Math.floor(Date.now() / 1000);
    const statement = [
        'v1', method, path, subject, role, '',
        String(now), String(now + 120), nonce,
    ].join('\n');
    const mac = crypto.createHmac('sha256', SECRET).update(statement, 'utf8').digest('hex');
    return `${Buffer.from(statement, 'utf8').toString('base64url')}.${mac}`;
}

function busEvent(type, overrides = {}) {
    return {
        type,
        timestamp: '2026-12-19T10:00:00.000Z',
        data: Object.assign({
            ticket_id: '42',
            company_guid: 'company-1',
            created_by: 'customer-1',
            lead: 'operator-1',
            helpers: JSON.stringify(['helper-2']),
            message_id: '7',
            public_id: 'pub-42',
            author_kind: 'agent',
            author: 'operator-1',
            body: 'Hello there',
            created_at: '2026-12-19T10:00:00Z',
        }, overrides),
    };
}

function waitFor(predicate, timeoutMs = 3000) {
    return new Promise((resolve, reject) => {
        const started = Date.now();
        const tick = () => {
            if (predicate()) return resolve();
            if (Date.now() - started > timeoutMs) return reject(new Error('waitFor timed out'));
            setTimeout(tick, 15);
        };
        tick();
    });
}

function listen(server) {
    return new Promise((resolve) => server.listen(0, '127.0.0.1', () => resolve(server.address().port)));
}

describe('ticket chat frame helpers', () => {
    test('maps public and internal bus events to browser frames', () => {
        const pub = buildTicketChatFrame(busEvent('ticket_chat'));
        expect(pub).toMatchObject({
            type: 'ticket_chat',
            ticket_id: 42,
            company_guid: 'company-1',
            created_by: 'customer-1',
            helpers: ['helper-2'],
            message: {
                id: 7,
                public_id: 'pub-42',
                author_kind: 'agent',
                author: 'operator-1',
                body: 'Hello there',
                is_internal: false,
            },
        });
        expect(pub.timestamp).toBe(Date.parse('2026-12-19T10:00:00.000Z'));

        // A public event never becomes internal even if the payload claims so.
        const spoofed = buildTicketChatFrame(busEvent('ticket_chat', { is_internal: 'true' }));
        expect(spoofed.message.is_internal).toBe(false);

        const internal = buildTicketChatFrame(busEvent('ticket_chat_internal', { body: 'secret' }));
        expect(internal.message.is_internal).toBe(true);
        expect(internal.message.body).toBe('secret');
    });

    test('rejects malformed chat events', () => {
        expect(buildTicketChatFrame({ type: 'peer_online' })).toBeNull();
        expect(buildTicketChatFrame({ type: 'ticket_chat', data: { ticket_id: '0', public_id: 'p', author: 'a' } })).toBeNull();
        expect(buildTicketChatFrame({ type: 'ticket_chat', data: { ticket_id: '3', author: 'a' } })).toBeNull();
    });

    test('viewers never receive internal-note frames', () => {
        const internal = buildTicketChatFrame(busEvent('ticket_chat_internal'));
        const publicFrame = buildTicketChatFrame(busEvent('ticket_chat'));
        expect(roleMayReceiveTicketChatFrame('viewer', internal)).toBe(false);
        expect(roleMayReceiveTicketChatFrame('operator', internal)).toBe(true);
        expect(roleMayReceiveTicketChatFrame('viewer', publicFrame)).toBe(true);
    });
});

describe('ticket chat WebSocket relay and handoff', () => {
    const originalSecret = process.env.PANEL_TRUST_SECRET;
    let goServer;
    let mainServer;
    let goSocket;
    const sockets = [];

    function connectBrowser(url, headers = {}) {
        return new Promise((resolve, reject) => {
            const ws = new WebSocket(url, { headers });
            sockets.push(ws);
            const timer = setTimeout(() => reject(new Error('browser connect timeout')), 3000);
            ws.on('open', () => { clearTimeout(timer); resolve(ws); });
            ws.on('unexpected-response', (_req, res) => { clearTimeout(timer); reject(new Error(`HTTP ${res.statusCode}`)); });
            ws.on('error', (err) => { clearTimeout(timer); reject(err); });
        });
    }

    function nextMessage(ws) {
        return new Promise((resolve, reject) => {
            const timer = setTimeout(() => reject(new Error('message timeout')), 3000);
            ws.once('message', (data) => { clearTimeout(timer); resolve(JSON.parse(data.toString())); });
            ws.once('error', (err) => { clearTimeout(timer); reject(err); });
        });
    }

    beforeEach(async () => {
        resetNonceCache();
        db.getUserByUsername.mockReset();
        __setTicketChatSessionServiceForTest({
            establishAuthenticatedSession: jest.fn(async (req, user) => {
                req.session = {
                    userId: user.id,
                    user: { id: user.id, username: user.username, role: user.role },
                };
            }),
        });

        goSocket = null;
        const goWss = new WebSocket.Server({ noServer: true });
        goServer = http.createServer((_req, res) => {
            res.statusCode = 404;
            res.end();
        });
        goServer.on('upgrade', (req, socket, head) => {
            goWss.handleUpgrade(req, socket, head, (ws) => goWss.emit('connection', ws));
        });
        goWss.on('connection', (ws) => { goSocket = ws; });
        const goPort = await listen(goServer);

        mainServer = http.createServer((_req, res) => {
            res.statusCode = 404;
            res.end();
        });
        const sessionStub = (req, _res, next) => {
            const url = new URL(req.url, 'http://localhost');
            const role = url.searchParams.get('role');
            if (role) {
                req.session = { userId: 1, user: { id: 1, username: 'operator-1', role } };
            } else if (!req.session) {
                req.session = {};
            }
            next();
        };
        initDeviceStatusPush(mainServer, sessionStub, `http://127.0.0.1:${goPort}`, 'test-key', null);
        await listen(mainServer);
        await waitFor(() => goSocket && goSocket.readyState === WebSocket.OPEN);
    });

    afterEach(async () => {
        for (const ws of sockets.splice(0)) {
            try { ws.terminate(); } catch (_) { /* ignore */ }
        }
        if (goSocket) {
            try { goSocket.terminate(); } catch (_) { /* ignore */ }
        }
        await new Promise((resolve) => mainServer ? mainServer.close(resolve) : resolve());
        await new Promise((resolve) => goServer ? goServer.close(resolve) : resolve());
        __setTicketChatSessionServiceForTest(null);
        if (originalSecret === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = originalSecret;
    });

    test('relays public frames to operators and hides internal notes from viewers', async () => {
        const base = `ws://127.0.0.1:${mainServer.address().port}/ws/ticket-chat`;
        const operator = await connectBrowser(`${base}?role=operator`);
        const viewer = await connectBrowser(`${base}?role=viewer`);
        await waitFor(() => operator.readyState === WebSocket.OPEN && viewer.readyState === WebSocket.OPEN);

        const operatorNext = nextMessage(operator);
        const viewerNext = nextMessage(viewer);
        goSocket.send(JSON.stringify(busEvent('ticket_chat_internal', { body: 'internal only', public_id: 'internal-1' })));
        goSocket.send(JSON.stringify(busEvent('ticket_chat', { body: 'public reply', public_id: 'public-1' })));

        const operatorFrame = await operatorNext;
        expect(operatorFrame.message.is_internal).toBe(true);
        expect(operatorFrame.message.body).toBe('internal only');

        const viewerFrame = await viewerNext;
        expect(viewerFrame.message.is_internal).toBe(false);
        expect(viewerFrame.message.public_id).toBe('public-1');
        expect(viewerFrame.message.body).toBe('public reply');
    });

    test('accepts a Go console handoff statement on the upgrade', async () => {
        process.env.PANEL_TRUST_SECRET = SECRET;
        resetNonceCache();
        db.getUserByUsername.mockResolvedValue({ id: 7, username: 'operator-1', role: 'operator' });
        const header = mintStatement('GET', '/ws/ticket-chat', 'operator-1', 'operator', 'tc-nonce-1');
        const base = `ws://127.0.0.1:${mainServer.address().port}/ws/ticket-chat`;
        const ws = await connectBrowser(base, { 'x-betterdesk-panel': header });
        expect(db.getUserByUsername).toHaveBeenCalledWith('operator-1');

        const incoming = nextMessage(ws);
        goSocket.send(JSON.stringify(busEvent('ticket_chat', { body: 'after handoff', public_id: 'handoff-1' })));
        const frame = await incoming;
        expect(frame.message.public_id).toBe('handoff-1');
    });

    test('rejects anonymous upgrades with 401', async () => {
        process.env.PANEL_TRUST_SECRET = '';
        resetNonceCache();
        const base = `ws://127.0.0.1:${mainServer.address().port}/ws/ticket-chat`;
        await expect(connectBrowser(base)).rejects.toThrow(/HTTP 401/);
    });
});
