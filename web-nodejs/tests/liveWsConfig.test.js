/**
 * Live WS channel configuration.
 *
 * The default must stay "proxy": in a split deployment the Go API port is bound
 * to loopback, so sending a browser there would silently break live device
 * status. These tests pin that default and the explicit opt-in.
 */

'use strict';

const path = require('path');

const liveWsConfig = require('../services/liveWsConfig');

const ENV_KEYS = ['LIVE_WS_MODE', 'BETTERDESK_LIVE_WS_URL'];

describe('liveWsConfig', () => {
    const saved = {};

    beforeEach(() => {
        for (const key of ENV_KEYS) {
            saved[key] = process.env[key];
            delete process.env[key];
        }
    });

    afterEach(() => {
        for (const key of ENV_KEYS) {
            if (saved[key] === undefined) delete process.env[key];
            else process.env[key] = saved[key];
        }
    });

    test('defaults to proxy mode', () => {
        const config = liveWsConfig.liveWsConfig(null);
        expect(config.mode).toBe(liveWsConfig.MODE_PROXY);
        expect(config.ws_base).toBe('');
        expect(config.note).toMatch(/relays/i);
    });

    test('direct mode without a declared origin falls back to proxy', () => {
        process.env.LIVE_WS_MODE = 'direct';
        const config = liveWsConfig.liveWsConfig(null);
        expect(config.mode).toBe(liveWsConfig.MODE_PROXY);
    });

    test('direct mode with a declared origin uses it', () => {
        process.env.LIVE_WS_MODE = 'direct';
        process.env.BETTERDESK_LIVE_WS_URL = 'https://panel.example.test:21114';
        const config = liveWsConfig.liveWsConfig(null);
        expect(config.mode).toBe(liveWsConfig.MODE_DIRECT);
        expect(config.ws_base).toBe('wss://panel.example.test:21114');
    });

    test('auto mode follows the declared origin', () => {
        process.env.LIVE_WS_MODE = 'auto';
        process.env.BETTERDESK_LIVE_WS_URL = 'http://10.0.0.5:21114';
        expect(liveWsConfig.liveWsConfig(null).mode).toBe(liveWsConfig.MODE_DIRECT);
    });

    test('plain http origin maps to ws, not wss', () => {
        process.env.LIVE_WS_MODE = 'direct';
        process.env.BETTERDESK_LIVE_WS_URL = 'http://10.0.0.5:21114';
        expect(liveWsConfig.liveWsConfig(null).ws_base).toBe('ws://10.0.0.5:21114');
    });

    test('an unusable origin is ignored', () => {
        process.env.LIVE_WS_MODE = 'direct';
        process.env.BETTERDESK_LIVE_WS_URL = 'not a url';
        expect(liveWsConfig.liveWsConfig(null).mode).toBe(liveWsConfig.MODE_PROXY);
        expect(liveWsConfig.publicApiOrigin()).toBeNull();
    });

    test('channel paths are identical on both targets', () => {
        const config = liveWsConfig.liveWsConfig(null);
        expect(config.channels.device_status).toBe('/ws/device-status');
        expect(config.channels.panel_events).toBe('/ws/panel-events');
    });

    test('proxyModeActive mirrors the resolved mode', () => {
        expect(liveWsConfig.proxyModeActive()).toBe(true);
        process.env.LIVE_WS_MODE = 'direct';
        process.env.BETTERDESK_LIVE_WS_URL = 'https://go.example.test';
        expect(liveWsConfig.proxyModeActive()).toBe(false);
    });
});
