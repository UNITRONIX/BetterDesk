'use strict';

const request = require('supertest');

jest.mock('../services/betterdeskApi', () => ({
    apiClient: jest.fn(),
}));

const { apiClient } = require('../services/betterdeskApi');
const { createTestApp, withAuth } = require('./helpers');
const clientBuildsRoutes = require('../routes/client-builds.routes');

describe('Client Builds Routes', () => {
    beforeEach(() => {
        jest.clearAllMocks();
    });

    it('returns 401 for unauthenticated requests', async () => {
        const app = createTestApp();
        app.use(clientBuildsRoutes);

        const res = await request(app).get('/api/panel/client-builds');

        expect(res.status).toBe(401);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('requires device.edit for build actions', async () => {
        const app = createTestApp();
        withAuth(app, { id: 3, username: 'viewer1', role: 'viewer' });
        app.use(clientBuildsRoutes);

        const res = await request(app)
            .post('/api/panel/client-builds/sync')
            .send({});

        expect(res.status).toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('proxies the list request', async () => {
        apiClient.mockResolvedValueOnce({
            status: 200,
            data: {
                base_releases: [],
                packages: [],
                token_epoch: { epoch: 2, refreshed_by: 'peer_ban:BD-1' },
                toolchain: { wixl: true },
                sync: { syncing: false, current_tag: '' },
                published_update: null,
            },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(clientBuildsRoutes);

        const res = await request(app).get('/api/panel/client-builds');
        expect(res.status).toBe(200);
        expect(res.body.token_epoch.epoch).toBe(2);
        expect(apiClient).toHaveBeenCalledWith({ method: 'get', url: '/panel/client-builds' });
    });

    it('filters sync body fields before proxying', async () => {
        apiClient.mockResolvedValueOnce({ status: 200, data: { success: true, tag: 'v1.2.3' } });

        const app = createTestApp();
        withAuth(app);
        app.use(clientBuildsRoutes);

        const res = await request(app)
            .post('/api/panel/client-builds/sync')
            .send({ tag: 'v1.2.3', force: true, secret: 'must-not-be-forwarded' });

        expect(res.status).toBe(200);
        expect(apiClient).toHaveBeenCalledWith({
            method: 'post',
            url: '/panel/client-builds/sync',
            data: { tag: 'v1.2.3', force: true },
        });
    });

    it('filters packages body fields including the config whitelist', async () => {
        apiClient.mockResolvedValueOnce({ status: 200, data: { version: '1.2.3', artifacts: [] } });

        const app = createTestApp();
        withAuth(app);
        app.use(clientBuildsRoutes);

        const res = await request(app)
            .post('/api/panel/client-builds/packages')
            .send({
                version: '1.2.3',
                tag: 'v1.2.3',
                targets: [
                    { os: 'windows', arch: 'x86_64', format: 'msi' },
                    { os: 'windows', arch: 'x86_64', extra: 'dropped' },
                    'not-an-object',
                ],
                config: {
                    server_url: 'https://desk.example',
                    api_url: 'https://desk.example/api',
                    incoming_only: true,
                    private_key: 'must-not-be-forwarded',
                },
                force: 'must-not-be-forwarded',
            });

        expect(res.status).toBe(200);
        expect(apiClient).toHaveBeenCalledWith({
            method: 'post',
            url: '/panel/client-builds/packages',
            data: {
                version: '1.2.3',
                tag: 'v1.2.3',
                targets: [{ os: 'windows', arch: 'x86_64', format: 'msi' }],
                config: {
                    server_url: 'https://desk.example',
                    api_url: 'https://desk.example/api',
                    incoming_only: true,
                },
            },
        });
    });

    it('publishes a version and refreshes tokens with a reason', async () => {
        apiClient
            .mockResolvedValueOnce({ status: 200, data: { version: '1.2.3' } })
            .mockResolvedValueOnce({ status: 200, data: { epoch: 3, revoked: true } });

        const app = createTestApp();
        withAuth(app);
        app.use(clientBuildsRoutes);

        const published = await request(app)
            .post('/api/panel/client-builds/publish')
            .send({ version: '1.2.3', note: 'must-not-be-forwarded' });
        expect(published.status).toBe(200);
        expect(apiClient).toHaveBeenLastCalledWith({
            method: 'post',
            url: '/panel/client-builds/publish',
            data: { version: '1.2.3' },
        });

        const refreshed = await request(app)
            .post('/api/panel/client-builds/refresh-tokens')
            .send({ reason: 'leaked token' });
        expect(refreshed.status).toBe(200);
        expect(refreshed.body.epoch).toBe(3);
        expect(apiClient).toHaveBeenLastCalledWith({
            method: 'post',
            url: '/panel/client-builds/refresh-tokens',
            data: { reason: 'leaked token' },
        });
    });

    it('forwards upstream status codes and errors', async () => {
        apiClient.mockRejectedValueOnce({
            response: { status: 503, data: { error: 'client build manager unavailable' } },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(clientBuildsRoutes);

        const res = await request(app)
            .post('/api/panel/client-builds/publish')
            .send({ version: '1.2.3' });

        expect(res.status).toBe(503);
        expect(res.body.error).toBe('client build manager unavailable');
    });
});