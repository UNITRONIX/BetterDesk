'use strict';

const express = require('express');
const request = require('supertest');

jest.mock('../middleware/auth', () => ({
    requireAuth: (_req, _res, next) => next(),
    requirePermission: () => (_req, _res, next) => next(),
}));

jest.mock('../services/betterdeskApi', () => ({
    apiClient: {
        get: jest.fn(),
    },
}));

const { apiClient } = require('../services/betterdeskApi');
const securityAuditRoutes = require('../routes/security-audit.routes');

function buildApp() {
    const app = express();
    app.use('/', securityAuditRoutes);
    return app;
}

describe('security audit overview API', () => {
    beforeEach(() => jest.clearAllMocks());

    test('loads real health, key, audit, and blocklist data', async () => {
        const oldKeyDate = new Date(Date.now() - 100 * 24 * 60 * 60 * 1000).toISOString();
        apiClient.get.mockImplementation((path) => {
            if (path === '/health') return Promise.resolve({ data: { tls: true } });
            if (path === '/keys') return Promise.resolve({ data: { keys: [{ created_at: oldKeyDate }] } });
            if (path.startsWith('/audit/events')) {
                return Promise.resolve({
                    data: {
                        events: [{
                            action: 'auth_login_failed',
                            timestamp: new Date().toISOString(),
                        }],
                    },
                });
            }
            if (path === '/blocklist') return Promise.resolve({ data: { count: 2, entries: [] } });
            return Promise.reject(new Error(`unexpected path: ${path}`));
        });

        const response = await request(buildApp()).get('/api/panel/security-audit/overview');

        expect(response.status).toBe(200);
        expect(response.body.stats).toEqual(expect.objectContaining({
            failed_logins: 1,
            bans: 2,
            api_keys: 1,
            old_keys: 1,
        }));
        expect(response.body.tls).toEqual(expect.objectContaining({
            api: true,
            signal: null,
            relay: null,
        }));
        expect(response.body.checks).toEqual(expect.arrayContaining([
            expect.objectContaining({
                id: 'tls_api',
                pass: true,
                measured: expect.objectContaining({ enabled: true }),
            }),
            expect.objectContaining({
                id: 'api_key_age',
                pass: false,
                measured: expect.objectContaining({ old_keys: 1, total_keys: 1, threshold_days: 90 }),
            }),
            expect.objectContaining({
                id: 'no_bans',
                pass: false,
                measured: expect.objectContaining({ count: 2 }),
            }),
        ]));
    });

    test('trusted reverse proxy HTTPS passes TLS check without a local certificate', async () => {
        apiClient.get.mockImplementation((path) => {
            if (path === '/health/detail' || path === '/health') {
                return Promise.resolve({ data: { tls: false } });
            }
            if (path === '/keys') return Promise.resolve({ data: { keys: [] } });
            if (path.startsWith('/audit/events')) return Promise.resolve({ data: { events: [] } });
            if (path === '/blocklist') return Promise.resolve({ data: { count: 0, entries: [] } });
            return Promise.reject(new Error(`unexpected path: ${path}`));
        });

        const response = await request(buildApp())
            .get('/api/panel/security-audit/overview')
            .set('X-Forwarded-Proto', 'https, http');

        expect(response.status).toBe(200);
        expect(response.body.tls).toEqual(expect.objectContaining({
            api: true,
            proxy: true,
            local: false,
        }));
        expect(response.body.checks).toEqual(expect.arrayContaining([
            expect.objectContaining({
                id: 'tls_api',
                pass: true,
                measured: expect.objectContaining({ enabled: true, proxy: true }),
            }),
        ]));
    });

    test('plain HTTP without proxy or PUBLIC_API_URL fails TLS check', async () => {
        apiClient.get.mockImplementation((path) => {
            if (path === '/health/detail' || path === '/health') {
                return Promise.resolve({ data: { tls: false } });
            }
            if (path === '/keys') return Promise.resolve({ data: { keys: [] } });
            if (path.startsWith('/audit/events')) return Promise.resolve({ data: { events: [] } });
            if (path === '/blocklist') return Promise.resolve({ data: { count: 0, entries: [] } });
            return Promise.reject(new Error(`unexpected path: ${path}`));
        });

        const response = await request(buildApp()).get('/api/panel/security-audit/overview');
        expect(response.status).toBe(200);
        expect(response.body.tls.api).toBe(false);
        expect(response.body.checks).toEqual(expect.arrayContaining([
            expect.objectContaining({
                id: 'tls_api',
                pass: false,
                measured: expect.objectContaining({ enabled: false }),
            }),
        ]));
    });

    test('PUBLIC_API_URL https counts as TLS even when health reports none', async () => {
        const previous = process.env.PUBLIC_API_URL;
        process.env.PUBLIC_API_URL = 'https://desk.example.com';
        try {
            apiClient.get.mockImplementation((path) => {
                if (path === '/health/detail' || path === '/health') {
                    return Promise.resolve({ data: { tls: false } });
                }
                if (path === '/keys') return Promise.resolve({ data: { keys: [] } });
                if (path.startsWith('/audit/events')) return Promise.resolve({ data: { events: [] } });
                if (path === '/blocklist') return Promise.resolve({ data: { count: 0, entries: [] } });
                return Promise.reject(new Error(`unexpected path: ${path}`));
            });

            const response = await request(buildApp()).get('/api/panel/security-audit/overview');
            expect(response.status).toBe(200);
            expect(response.body.tls).toEqual(expect.objectContaining({ api: true, public: true }));
            expect(response.body.checks).toEqual(expect.arrayContaining([
                expect.objectContaining({
                    id: 'tls_api',
                    pass: true,
                    measured: expect.objectContaining({ enabled: true, public: true }),
                }),
            ]));
        } finally {
            if (previous === undefined) delete process.env.PUBLIC_API_URL;
            else process.env.PUBLIC_API_URL = previous;
        }
    });
});
