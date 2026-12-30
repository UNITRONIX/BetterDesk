'use strict';

const { apiClient } = require('../services/betterdeskApi');
const { runWithRequest } = require('../services/requestContext');

const requestInterceptor = apiClient.interceptors.request.handlers[0].fulfilled;

function runIntercepted(req, config) {
    return runWithRequest(req, () => requestInterceptor({
        baseURL: 'http://127.0.0.1:21114/api',
        method: 'get',
        headers: {},
        ...config,
    }));
}

describe('betterdeskApi panel trust identity attachment', () => {
    const originalSecret = process.env.PANEL_TRUST_SECRET;

    afterEach(() => {
        if (originalSecret === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = originalSecret;
    });

    it('signs operator requests for the exact Go API path', () => {
        process.env.PANEL_TRUST_SECRET = 'test-panel-trust-secret';
        const req = { session: { user: { username: 'alice', role: 'operator' } } };

        const config = runIntercepted(req, {
            url: '/peers/123/exec',
            method: 'post',
        });

        const header = config.headers['X-BetterDesk-Panel'];
        expect(typeof header).toBe('string');
        const payload = Buffer.from(header.split('.')[0], 'base64url').toString('utf8');
        const parts = payload.split('\n');
        expect(parts[1]).toBe('POST');
        expect(parts[2]).toBe('/api/peers/123/exec');
        expect(parts[3]).toBe('alice');
        expect(parts[4]).toBe('operator');
    });

    it('fails closed for a non-super-admin user when the bridge secret is missing', () => {
        delete process.env.PANEL_TRUST_SECRET;
        const req = { session: { user: { username: 'viewer1', role: 'viewer' } } };

        expect(() => runIntercepted(req, { url: '/peers/123', method: 'get' }))
            .toThrow(/Panel trust bridge is not configured/);
    });

    it('fails closed for an organization admin even if the role says admin', () => {
        delete process.env.PANEL_TRUST_SECRET;
        const req = { session: { user: { username: 'orgadmin', role: 'admin', orgId: 'tenant-a' } } };

        expect(() => runIntercepted(req, { url: '/peers/123', method: 'get' }))
            .toThrow(/Panel trust bridge is not configured/);
    });

    it('keeps service calls without a session on the shared API key', () => {
        process.env.PANEL_TRUST_SECRET = 'test-panel-trust-secret';
        const config = runIntercepted(null, { url: '/health', method: 'get' });
        expect(config.headers['X-BetterDesk-Panel']).toBeUndefined();
    });
});
