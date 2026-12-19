'use strict';

const request = require('supertest');
jest.mock('../services/betterdeskApi', () => ({ apiClient: jest.fn() }));
const { apiClient } = require('../services/betterdeskApi');
const { createTestApp, withAuth } = require('./helpers');
const routes = require('../routes/helpdesk-accounts.routes');

describe('company account proxy routes', () => {
    const previousSecret = process.env.PANEL_TRUST_SECRET;
    beforeAll(() => { process.env.PANEL_TRUST_SECRET = 'company-account-test-secret'; });
    afterAll(() => { if (previousSecret === undefined) delete process.env.PANEL_TRUST_SECRET; else process.env.PANEL_TRUST_SECRET = previousSecret; });
    beforeEach(() => jest.clearAllMocks());
    test('requires authentication', async () => {
        const app = createTestApp(); app.use(routes);
        expect((await request(app).get('/api/panel/helpdesk-accounts')).status).toBe(401);
        expect(apiClient).not.toHaveBeenCalled();
    });
    test.each(['pro', 'helpdesk'])('rejects %s principals', async role => {
        const app = createTestApp(); withAuth(app, { role }); app.use(routes);
        expect((await request(app).post('/api/panel/helpdesk-accounts').send({})).status).toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });
    test('preserves company filter, body and server rejection', async () => {
        const app = createTestApp(); withAuth(app); app.use(routes);
        apiClient.mockResolvedValueOnce({ status: 200, data: { success: true, accounts: [] } });
        expect((await request(app).get('/api/panel/helpdesk-accounts?company_guid=acme')).status).toBe(200);
        expect(apiClient).toHaveBeenLastCalledWith({ method: 'get', url: '/panel/helpdesk-accounts', params: { company_guid: 'acme' }, headers: { 'X-BetterDesk-Panel': expect.any(String) } });
        const signed = apiClient.mock.calls.at(-1)[0].headers['X-BetterDesk-Panel'];
        const statement = Buffer.from(signed.split('.')[0], 'base64url').toString('utf8').split('\n');
        expect(statement.slice(1, 5)).toEqual(['GET', '/api/panel/helpdesk-accounts', 'admin', 'admin']);
        apiClient.mockRejectedValueOnce({ response: { status: 409, data: { success: false, code: 'seat_limit_exceeded' } } });
        const result = await request(app).post('/api/panel/helpdesk-accounts').send({ company_guid: 'acme', company_role: 'manager', allow_over_limit: false });
        expect(result.status).toBe(409); expect(result.body.code).toBe('seat_limit_exceeded');
    });
    test('refuses to fall back to the shared administrator key', async () => {
        delete process.env.PANEL_TRUST_SECRET;
        const app = createTestApp(); withAuth(app); app.use(routes);
        expect((await request(app).post('/api/panel/helpdesk-accounts').send({})).status).toBe(503);
        expect(apiClient).not.toHaveBeenCalled();
        process.env.PANEL_TRUST_SECRET = 'company-account-test-secret';
    });
    test('rejects path injection before proxying', async () => {
        const app = createTestApp(); withAuth(app); app.use(routes);
        expect((await request(app).put('/api/panel/helpdesk-accounts/one%2Ftwo').send({})).status).toBe(400);
        expect(apiClient).not.toHaveBeenCalled();
    });
});
