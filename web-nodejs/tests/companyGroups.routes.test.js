'use strict';

const request = require('supertest');

jest.mock('../services/betterdeskApi', () => ({
    apiClient: jest.fn(),
}));

const { apiClient } = require('../services/betterdeskApi');
const { createTestApp, withAuth } = require('./helpers');
const companyGroupsRoutes = require('../routes/company-groups.routes');

describe('Company Groups Routes', () => {
    beforeEach(() => {
        jest.clearAllMocks();
    });

    it('returns 401 for unauthenticated requests', async () => {
        const app = createTestApp();
        app.use(companyGroupsRoutes);

        const res = await request(app).get('/api/panel/company-groups');

        expect(res.status).toBe(401);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('requires device.edit for company group writes', async () => {
        const app = createTestApp();
        withAuth(app, { id: 3, username: 'viewer1', role: 'viewer' });
        app.use(companyGroupsRoutes);

        const res = await request(app)
            .post('/api/panel/company-groups/group-1/rotate-token')
            .send({});

        expect(res.status).toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('proxies list and create requests and filters body fields', async () => {
        apiClient.mockResolvedValueOnce({
            status: 200,
            data: { success: true, groups: [{ guid: 'group-1', slug: 'acme' }], total: 1 },
        });
        apiClient.mockResolvedValueOnce({
            status: 201,
            data: {
                success: true,
                group: { guid: 'group-2', slug: 'acme', token_active: true },
                download_token: 'one-time-token',
            },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(companyGroupsRoutes);

        const list = await request(app).get('/api/panel/company-groups');
        expect(list.status).toBe(200);
        expect(list.body.total).toBe(1);
        expect(apiClient).toHaveBeenCalledWith({ method: 'get', url: '/panel/company-groups' });

        const created = await request(app)
            .post('/api/panel/company-groups')
            .send({
                name: 'Acme',
                slug: 'acme',
                seat_limit: 3,
                organization_id: 'org-1',
                token_hash: 'must-not-be-forwarded',
                source_type: 'company',
            });

        expect(created.status).toBe(201);
        expect(created.body.download_token).toBe('one-time-token');
        expect(apiClient).toHaveBeenLastCalledWith({
            method: 'post',
            url: '/panel/company-groups',
            data: {
                name: 'Acme',
                slug: 'acme',
                seat_limit: 3,
                organization_id: 'org-1',
            },
        });
    });

    it('rejects path-smuggling group ids before proxying', async () => {
        const app = createTestApp();
        withAuth(app);
        app.use(companyGroupsRoutes);

        const res = await request(app).delete('/api/panel/company-groups/foo%2Fbar');

        expect(res.status).toBe(400);
        expect(res.body.error).toMatch(/Invalid guid/i);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('proxies token rotation and revocation with safe ids', async () => {
        apiClient
            .mockResolvedValueOnce({ status: 200, data: { success: true, download_token: 'new-token' } })
            .mockResolvedValueOnce({ status: 200, data: { success: true, group: { token_active: false } } });

        const app = createTestApp();
        withAuth(app);
        app.use(companyGroupsRoutes);

        const rotated = await request(app)
            .post('/api/panel/company-groups/group-1/rotate-token')
            .send({});
        expect(rotated.status).toBe(200);
        expect(rotated.body.download_token).toBe('new-token');
        expect(apiClient).toHaveBeenLastCalledWith({
            method: 'post',
            url: '/panel/company-groups/group-1/rotate-token',
            data: {},
        });

        const revoked = await request(app)
            .post('/api/panel/company-groups/group-1/revoke-token')
            .send({});
        expect(revoked.status).toBe(200);
        expect(apiClient).toHaveBeenLastCalledWith({
            method: 'post',
            url: '/panel/company-groups/group-1/revoke-token',
            data: {},
        });
    });

    it('forwards upstream status codes and errors', async () => {
        apiClient.mockRejectedValueOnce({
            response: { status: 409, data: { success: false, error: 'seat limit' } },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(companyGroupsRoutes);

        const res = await request(app)
            .put('/api/panel/company-groups/group-1')
            .send({ seat_limit: 1 });

        expect(res.status).toBe(409);
        expect(res.body.error).toBe('seat limit');
    });
});
