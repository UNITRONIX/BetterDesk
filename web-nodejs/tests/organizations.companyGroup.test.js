'use strict';

const request = require('supertest');

jest.mock('../services/betterdeskApi', () => ({
    apiClient: jest.fn(),
}));

jest.mock('../services/userSync', () => ({
    resolveGoUserId: jest.fn(),
}));

jest.mock('../services/database', () => ({
    getAllDeviceGroups: jest.fn(),
    getAllUserGroups: jest.fn(),
    getDeviceGroupMembers: jest.fn(),
    createDeviceGroup: jest.fn(),
}));

jest.mock('../services/serverBackend', () => ({
    getAllDevices: jest.fn(),
}));

const { apiClient } = require('../services/betterdeskApi');
const db = require('../services/database');
const { createTestApp, withAuth } = require('./helpers');
const organizationsRoutes = require('../routes/organizations.routes');

describe('Organizations company group integration', () => {
    beforeEach(() => {
        jest.clearAllMocks();
        db.createDeviceGroup.mockResolvedValue({ guid: 'group-1' });
    });

    it('does not create a duplicate default device group when Go created the company group', async () => {
        apiClient.mockResolvedValueOnce({
            status: 201,
            data: {
                id: 'org-1',
                name: 'Acme',
                slug: 'acme',
                company_group_guid: 'company-group-1',
                company_group_slug: 'acme',
                company_download_token: 'token-value',
                company_download_path: '/company/acme/download/token-value',
            },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app)
            .post('/api/panel/org')
            .send({ name: 'Acme', slug: 'acme' });

        expect(res.status).toBe(201);
        expect(res.body.company_group_guid).toBe('company-group-1');
        expect(res.body.company_download_path).toBe('/company/acme/download/token-value');
        expect(db.createDeviceGroup).not.toHaveBeenCalled();
    });

    it('keeps creating the default group when talking to an older Go server', async () => {
        apiClient.mockResolvedValueOnce({
            status: 201,
            data: { id: 'org-2', name: 'Legacy Org', slug: 'legacy-org' },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app)
            .post('/api/panel/org')
            .send({ name: 'Legacy Org', slug: 'legacy-org' });

        expect(res.status).toBe(201);
        expect(db.createDeviceGroup).toHaveBeenCalledWith(expect.objectContaining({
            name: 'Legacy Org',
            team_id: 'org-2',
            source_type: 'manual',
        }));
    });
});
