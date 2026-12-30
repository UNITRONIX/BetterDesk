'use strict';

const request = require('supertest');

jest.mock('../services/keyService', () => ({
    getApiKey: jest.fn(() => '0123456789abcdef0123456789abcdef'),
    resolvePublicKey: jest.fn(async () => 'public-key'),
    getServerConfigQR: jest.fn(async () => null),
}));

const keyService = require('../services/keyService');
const { createTestApp, withAuth } = require('./helpers');
const keysRoutes = require('../routes/keys.routes');

describe('Keys API authorization', () => {
    beforeEach(() => {
        jest.clearAllMocks();
    });

    it.each(['viewer', 'operator', 'user', 'global_admin'])(
        'denies the raw server API key to %s',
        async (role) => {
            const app = createTestApp();
            withAuth(app, { username: `${role}1`, role });
            app.use(keysRoutes);

            const res = await request(app).get('/api/keys/api?show=true');

            expect(res.status).toBe(403);
            expect(keyService.getApiKey).not.toHaveBeenCalled();
        }
    );

    it.each(['super_admin', 'admin', 'server_admin'])(
        'allows %s to read the server API key without caching',
        async (role) => {
            const app = createTestApp();
            withAuth(app, { username: `${role}1`, role });
            app.use(keysRoutes);

            const res = await request(app).get('/api/keys/api?show=true');

            expect(res.status).toBe(200);
            expect(res.headers['cache-control']).toBe('no-store');
            expect(res.body.data).toEqual({
                key: '0123456789abcdef0123456789abcdef',
                masked: false,
            });
        }
    );

    it('protects the masked server-info endpoint as well', async () => {
        const app = createTestApp();
        withAuth(app, { username: 'viewer1', role: 'viewer' });
        app.use(keysRoutes);

        const res = await request(app).get('/api/keys/server-info');

        expect(res.status).toBe(403);
        expect(keyService.getApiKey).not.toHaveBeenCalled();
    });
});
