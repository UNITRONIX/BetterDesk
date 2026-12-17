'use strict';

const request = require('supertest');
const express = require('express');
const path = require('path');

jest.mock('../middleware/auth', () => ({
    requireAuth: (req, res, next) => {
        if (req.headers['x-test-auth'] === 'no') {
            return res.status(401).json({ success: false, error: 'unauthorized' });
        }
        return next();
    },
    requirePermission: () => (req, res, next) => next(),
}));
jest.mock('../middleware/rateLimiter', () => ({
    rdClientPageLimiter: (req, res, next) => next(),
}));
jest.mock('../services/betterdeskApi', () => ({
    apiClient: jest.fn(),
}));

const betterdeskApi = require('../services/betterdeskApi');
const browserAgentRoutes = require('../routes/browserAgent.routes');

function buildApp() {
    const app = express();
    app.use(express.json());
    app.set('views', path.join(__dirname, '..', 'views'));
    app.set('view engine', 'ejs');
    app.locals.appName = 'BetterDesk';
    app.locals.lang = 'en';
    app.locals.branding = null;
    app.use((req, res, next) => {
        req.t = (key) => key;
        next();
    });
    app.use(browserAgentRoutes);
    return app;
}

describe('browserAgent routes', () => {
    beforeEach(() => {
        betterdeskApi.apiClient.mockReset();
        betterdeskApi.apiClient.mockResolvedValue({ status: 200, data: { ok: true } });
    });

    test('serves the standalone public support page with noindex', async () => {
        const app = buildApp();
        const res = await request(app).get('/browser-agent').expect(200);
        expect(res.headers['x-robots-tag']).toBe('noindex, nofollow, noarchive');
        expect(res.text).toContain('/js/browser-agent.js');
        expect(res.text).toContain('id="ba-credential-section"');
        expect(res.text).not.toContain('sidebar');
    });

    test('forwards public enrollment without a panel session', async () => {
        const app = buildApp();
        betterdeskApi.apiClient.mockResolvedValue({
            status: 201,
            data: { device_id: 'BRW-1', device_token: 'tok', view_only: true },
        });
        const res = await request(app)
            .post('/api/browser-agents/enroll')
            .send({ token: 'enroll-token', label: 'Desk', extra: 'ignored' })
            .expect(201);

        expect(res.body.device_id).toBe('BRW-1');
        const opts = betterdeskApi.apiClient.mock.calls[0][0];
        expect(opts.method).toBe('POST');
        expect(opts.url).toBe('/browser-agents/enroll');
        expect(opts.data).toEqual({ token: 'enroll-token', label: 'Desk' });
    });

    test('forwards public push and pending endpoints with only allowlisted fields', async () => {
        const app = buildApp();
        await request(app)
            .post('/api/browser-agents/push/subscribe')
            .send({
                device_id: 'BRW-1',
                device_token: 'tok',
                subscription: { endpoint: 'https://push.example/x' },
                junk: true,
            })
            .expect(200);
        let opts = betterdeskApi.apiClient.mock.calls[0][0];
        expect(opts.url).toBe('/browser-agents/push/subscribe');
        expect(opts.data).toEqual({
            device_id: 'BRW-1',
            device_token: 'tok',
            subscription: { endpoint: 'https://push.example/x' },
        });

        await request(app).get('/api/browser-agents/push/key').expect(200);
        opts = betterdeskApi.apiClient.mock.calls[1][0];
        expect(opts.method).toBe('GET');
        expect(opts.url).toBe('/browser-agents/push/key');

        await request(app)
            .post('/api/browser-agents/pending/ack')
            .send({ device_id: 'BRW-1', device_token: 'tok', request_id: 'req-1' })
            .expect(200);
        opts = betterdeskApi.apiClient.mock.calls[2][0];
        expect(opts.url).toBe('/browser-agents/pending/ack');
        expect(opts.data).toEqual({ device_id: 'BRW-1', device_token: 'tok', request_id: 'req-1' });
    });

    test('operator endpoints require a panel session', async () => {
        const app = buildApp();
        await request(app)
            .get('/api/browser-agents/enrollments')
            .set('x-test-auth', 'no')
            .expect(401);
        await request(app)
            .post('/api/browser-agents/devices/BRW-1/notify')
            .set('x-test-auth', 'no')
            .send({ message: 'hi' })
            .expect(401);
        expect(betterdeskApi.apiClient).not.toHaveBeenCalled();
    });

    test('operator enrollment, notify and revoke proxy to Go', async () => {
        const app = buildApp();
        betterdeskApi.apiClient.mockResolvedValue({
            status: 201,
            data: { id: 'e1', token: 't1', path: '/browser-agent?enroll=t1' },
        });
        await request(app)
            .post('/api/browser-agents/enrollments')
            .send({ label: 'Reception', ttl_minutes: '30', ignored: 'x' })
            .expect(201);
        let opts = betterdeskApi.apiClient.mock.calls[0][0];
        expect(opts.url).toBe('/browser-agents/enrollments');
        expect(opts.data).toEqual({ label: 'Reception', ttl_minutes: 30 });

        betterdeskApi.apiClient.mockResolvedValue({ status: 200, data: { revoked: true } });
        await request(app)
            .post('/api/browser-agents/devices/BRW-1/revoke')
            .send({})
            .expect(200);
        opts = betterdeskApi.apiClient.mock.calls[1][0];
        expect(opts.url).toBe('/browser-agents/devices/BRW-1/revoke');

        betterdeskApi.apiClient.mockResolvedValue({ status: 200, data: { queued: true } });
        await request(app)
            .post('/api/browser-agents/devices/BRW-1/notify')
            .send({ message: 'Share screen' })
            .expect(200);
        opts = betterdeskApi.apiClient.mock.calls[2][0];
        expect(opts.url).toBe('/browser-agents/devices/BRW-1/notify');
        expect(opts.data).toEqual({ message: 'Share screen' });

        betterdeskApi.apiClient.mockResolvedValue({ status: 200, data: { revoked: true } });
        await request(app)
            .delete('/api/browser-agents/enrollments/enr-1')
            .expect(200);
        opts = betterdeskApi.apiClient.mock.calls[3][0];
        expect(opts.method).toBe('DELETE');
        expect(opts.url).toBe('/browser-agents/enrollments/enr-1');
    });
});
