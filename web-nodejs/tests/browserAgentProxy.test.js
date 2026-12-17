'use strict';

/**
 * Node relay for the public /browser-agent page: forwards frames to the Go CDAP
 * gateway and leaves device authentication to Go.
 */

const EventEmitter = require('events');
const WebSocket = require('ws');

jest.mock('../config/config', () => ({
    cdapUrl: 'ws://127.0.0.1:21122/cdap',
    allowSelfSignedCerts: false,
}));

const { initBrowserAgentProxy, BROWSER_AGENT_WS_PATH } = require('../services/browserAgentProxy');
const { registerUpgradeHandler, registeredRouteCount } = require('../services/wsUpgradeRouter');

describe('browserAgentProxy', () => {
    test('registers one /ws/browser-agent upgrade route on the shared listener', () => {
        const server = new EventEmitter();
        const wss = initBrowserAgentProxy(server);
        expect(BROWSER_AGENT_WS_PATH).toBe('/ws/browser-agent');
        expect(server.listenerCount('upgrade')).toBe(1);
        expect(registeredRouteCount(server)).toBe(1);
        wss.close();
    });

    test('rejects cross-origin upgrades before touching the CDAP gateway', () => {
        const server = new EventEmitter();
        const wss = initBrowserAgentProxy(server);
        const socket = { write: jest.fn(), destroy: jest.fn() };
        const warn = jest.spyOn(console, 'warn').mockImplementation(() => {});
        server.emit('upgrade', {
            url: '/ws/browser-agent',
            headers: { host: 'desk.example.test', origin: 'https://evil.example' },
            socket: { remoteAddress: '203.0.113.5' },
        }, socket, Buffer.alloc(0));
        warn.mockRestore();
        expect(socket.write).toHaveBeenCalledWith('HTTP/1.1 403 Forbidden\r\n\r\n');
        expect(socket.destroy).toHaveBeenCalled();
        wss.close();
    });
});
