'use strict';

const request = require('supertest');
jest.mock('../services/betterdeskApi', () => ({
    listAccountPeerPasswords: jest.fn(),
    getAccountPeerPassword: jest.fn(),
    setAccountPeerPassword: jest.fn(),
    clearAccountPeerPassword: jest.fn(),
    getAccountBetterRdpCredential: jest.fn(),
    setAccountBetterRdpCredential: jest.fn(),
    clearAccountBetterRdpCredential: jest.fn(),
}));
const goApi = require('../services/betterdeskApi');
const { createTestApp, withAuth } = require('./helpers');
const routes = require('../routes/account-passwords.routes');

describe('BetterRDP vault credential proxy routes', () => {
    beforeEach(() => jest.clearAllMocks());

    test('requires authentication and device.connect', async () => {
        const anonymous = createTestApp();
        anonymous.use(routes);
        expect((await request(anonymous).get('/api/account/betterrdp-credentials/BRDP-01')).status).toBe(401);
        expect(goApi.getAccountBetterRdpCredential).not.toHaveBeenCalled();

        const viewer = createTestApp();
        withAuth(viewer, { role: 'viewer' });
        viewer.use(routes);
        expect((await request(viewer).get('/api/account/betterrdp-credentials/BRDP-01')).status).toBe(403);
        expect(goApi.getAccountBetterRdpCredential).not.toHaveBeenCalled();
    });

    test('forwards GET, PUT and DELETE to the dedicated Go vault calls', async () => {
        const app = createTestApp();
        withAuth(app);
        app.use(routes);

        goApi.getAccountBetterRdpCredential.mockResolvedValueOnce({
            success: true,
            data: { saved: true, username: 'alice', password: 'secret' },
        });
        const getRes = await request(app).get('/api/account/betterrdp-credentials/BRDP-LAB01');
        expect(getRes.status).toBe(200);
        expect(getRes.body).toEqual({ success: true, data: { saved: true, username: 'alice', password: 'secret' } });
        expect(goApi.getAccountBetterRdpCredential).toHaveBeenCalledWith('BRDP-LAB01', expect.anything());

        goApi.setAccountBetterRdpCredential.mockResolvedValueOnce({ success: true, data: { status: 'ok' } });
        const putRes = await request(app).put('/api/account/betterrdp-credentials/BRDP-LAB01')
            .send({ username: 'alice', password: 'secret' });
        expect(putRes.status).toBe(200);
        expect(goApi.setAccountBetterRdpCredential).toHaveBeenCalledWith('BRDP-LAB01', 'alice', 'secret', expect.anything());

        goApi.clearAccountBetterRdpCredential.mockResolvedValueOnce({ success: true, data: { status: 'ok' } });
        const delRes = await request(app).delete('/api/account/betterrdp-credentials/BRDP-LAB01');
        expect(delRes.status).toBe(200);
        expect(goApi.clearAccountBetterRdpCredential).toHaveBeenCalledWith('BRDP-LAB01', expect.anything());
    });

    test('propagates upstream failures and missing saved credentials', async () => {
        const app = createTestApp();
        withAuth(app);
        app.use(routes);

        goApi.getAccountBetterRdpCredential.mockResolvedValueOnce({ success: true, data: { saved: false } });
        const missing = await request(app).get('/api/account/betterrdp-credentials/BRDP-NONE');
        expect(missing.status).toBe(200);
        expect(missing.body).toEqual({ success: true, data: { saved: false } });

        goApi.setAccountBetterRdpCredential.mockResolvedValueOnce({ success: false, error: 'forbidden', status: 403 });
        const denied = await request(app).put('/api/account/betterrdp-credentials/BRDP-LAB01')
            .send({ username: 'alice', password: 'secret' });
        expect(denied.status).toBe(403);
        expect(denied.body.success).toBe(false);
    });

    test('coerces missing or non-string body fields to empty strings without throwing', async () => {
        const app = createTestApp();
        withAuth(app);
        app.use(routes);
        goApi.setAccountBetterRdpCredential.mockResolvedValueOnce({ success: false, error: 'username and password required', status: 400 });
        const res = await request(app).put('/api/account/betterrdp-credentials/BRDP-LAB01')
            .send({ username: null, password: 123 });
        expect(res.status).toBe(400);
        expect(goApi.setAccountBetterRdpCredential).toHaveBeenCalledWith('BRDP-LAB01', '', '', expect.anything());
    });
});
