/**
 * GHSA-452p-g8mh-rmvm hardening: a viewer whose session is flagged view-only
 * must not be able to drive the remote desktop. The guard lives in
 * handleViewerConnection, server-side, so a modified client cannot bypass it.
 *
 * This drives the real upgrade path: an agent pairs with a single-use token,
 * one interactive viewer proves frames flow both ways, then a view-only viewer
 * sends input that must never reach the agent — only a one-time error notice.
 */

const http = require('http');
const WebSocket = require('ws');

jest.mock('../services/database', () => ({
    getPeerById: jest.fn(),
}));

jest.mock('../services/deviceGroupService', () => ({
    authorizeUserDeviceAccess: jest.fn(),
}));

const deviceGroupService = require('../services/deviceGroupService');
const remoteRelay = require('../services/remoteRelay');

function waitUntil(what, cond, timeoutMs = 5000) {
    return new Promise((resolve, reject) => {
        const deadline = Date.now() + timeoutMs;
        const tick = () => {
            if (cond()) return resolve();
            if (Date.now() > deadline) return reject(new Error(`timed out waiting for ${what}`));
            setTimeout(tick, 10);
        };
        tick();
    });
}

const delay = (ms) => new Promise((r) => setTimeout(r, ms));

function once(ws, event) {
    return new Promise((resolve, reject) => {
        ws.once(event, resolve);
        ws.once('error', reject);
    });
}

describe('remoteRelay view-only viewer (GHSA-452p-g8mh-rmvm)', () => {
    const deviceId = 'VWONLY01';
    const policy = { viewOnly: false };
    let server;
    let base;
    let origin;

    beforeAll(async () => {
        deviceGroupService.authorizeUserDeviceAccess.mockResolvedValue({ allowed: true });
        server = http.createServer((req, res) => res.writeHead(404).end());
        await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
        const host = `127.0.0.1:${server.address().port}`;
        base = `ws://${host}`;
        origin = `http://${host}`;
        // Session middleware stand-in: every viewer is an admin, the policy
        // flag decides whether the relay treats the connection as view-only.
        const sessionMiddleware = (req, _res, next) => {
            req.session = {
                userId: 1,
                username: 'olga',
                viewOnly: policy.viewOnly,
                user: { id: 1, username: 'olga', role: 'admin' },
            };
            next();
        };
        remoteRelay.initRemoteRelay(server, sessionMiddleware);
    });

    afterAll(async () => {
        await new Promise((resolve) => server.close(resolve));
    });

    test('input from a view-only viewer never reaches the agent', async () => {
        const { token } = remoteRelay.issueRemoteAgentToken(deviceId);
        const agent = new WebSocket(`${base}/ws/remote-agent/${deviceId}?token=${token}`, { origin });
        const agentMsgs = [];
        agent.on('message', (data, isBinary) => {
            if (!isBinary) agentMsgs.push(JSON.parse(data.toString()));
        });
        await once(agent, 'open');
        await waitUntil('the agent to register', () =>
            remoteRelay.getSessionState(deviceId)?.agentConnected === true);

        // Interactive viewer: the relay must forward its input, otherwise the
        // negative half of this test would prove nothing.
        const viewer = new WebSocket(`${base}/ws/remote-viewer/${deviceId}`, { origin });
        await once(viewer, 'open');
        await waitUntil('the agent to receive START', () =>
            agentMsgs.some((m) => m.type === 'start'));

        viewer.send(JSON.stringify({ type: 'input', event_type: 'mouse_move', x: 1, y: 2 }));
        await waitUntil('the interactive input to be relayed', () =>
            agentMsgs.some((m) => m.type === 'mouse_move' && m.x === 1 && m.y === 2));

        // View-only viewer on the same session.
        agentMsgs.length = 0;
        policy.viewOnly = true;
        const readonly = new WebSocket(`${base}/ws/remote-viewer/${deviceId}`, { origin });
        const notices = [];
        readonly.on('message', (data, isBinary) => {
            if (!isBinary) notices.push(JSON.parse(data.toString()));
        });
        await once(readonly, 'open');
        await waitUntil('both viewers in the session', () =>
            remoteRelay.getSessionState(deviceId)?.viewerCount === 2);

        readonly.send(JSON.stringify({ type: 'input', event_type: 'mouse_move', x: 9, y: 9 }));
        await waitUntil('the view-only error notice', () =>
            notices.some((m) => m.type === 'error' && m.code === 'view_only'));

        // Nothing may cross to the agent: no input, and no second START either.
        await delay(300);
        expect(agentMsgs).toEqual([]);
        expect(remoteRelay.getSessionState(deviceId).streaming).toBe(true);

        const closed = (ws) => new Promise((resolve) => ws.once('close', resolve));
        const done = [closed(viewer), closed(readonly), closed(agent)];
        viewer.close();
        readonly.close();
        agent.close();
        await Promise.all(done);
    });
});
