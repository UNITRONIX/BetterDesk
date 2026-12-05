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
}));

jest.mock('../services/serverBackend', () => ({
    getAllDevices: jest.fn(),
}));

const { apiClient } = require('../services/betterdeskApi');
const db = require('../services/database');
const serverBackend = require('../services/serverBackend');
const { createTestApp, withAuth } = require('./helpers');
const organizationsRoutes = require('../routes/organizations.routes');

describe('Organizations Routes', () => {
    beforeEach(() => {
        jest.clearAllMocks();
    });

    it('returns 401 for unauthenticated organization API requests', async () => {
        const app = createTestApp();
        app.use(organizationsRoutes);

        const res = await request(app).get('/api/panel/org');

        expect(res.status).toBe(401);
        expect(res.body.error).toBe('Unauthorized. Please log in.');
    });

    it('returns 403 for non-admin organization writes', async () => {
        const app = createTestApp();
        withAuth(app, { id: 2, username: 'operator1', role: 'operator' });
        app.use(organizationsRoutes);

        const res = await request(app)
            .post('/api/panel/org')
            .send({ name: 'Ops', slug: 'ops' });

        expect(res.status).toBe(403);
        expect(res.body.error).toBe('Permission denied: org.create');
    });

    it('requires user.view before returning an organization user roster', async () => {
        const app = createTestApp();
        withAuth(app, { id: 2, username: 'operator1', role: 'operator' });
        app.use((req, _res, next) => {
            req.permissionContextLoaded = true;
            req.effectivePermissions = new Set(['device.view']);
            next();
        });
        app.use(organizationsRoutes);

        const res = await request(app).get('/api/panel/org/org-1/users');

        expect(res.status).toBe(403);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('proxies organization list requests to the Go API', async () => {
        apiClient.mockResolvedValue({
            status: 200,
            data: { organizations: [{ id: 'org-1', name: 'Acme' }] },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app).get('/api/panel/org');

        expect(res.status).toBe(200);
        expect(res.body.organizations).toHaveLength(1);
        expect(apiClient).toHaveBeenCalledWith({ method: 'get', url: '/org' });
    });

    it('forwards Go API failures for organization detail requests', async () => {
        apiClient.mockRejectedValue({
            response: {
                status: 502,
                data: { error: 'Upstream failure' },
            },
        });

        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app).get('/api/panel/org/org-42');

        expect(res.status).toBe(502);
        expect(res.body.error).toBe('Upstream failure');
        expect(apiClient).toHaveBeenCalledWith({ method: 'get', url: '/org/org-42' });
    });

    it('rejects path-smuggling org ids before proxying', async () => {
        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app).get('/api/panel/org/foo%2Fbar');

        expect(res.status).toBe(400);
        expect(res.body.error).toMatch(/Invalid orgId/i);
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('rejects invalid org id on organization detail page', async () => {
        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app).get('/organizations/foo%3Cbar%3E');

        expect(res.status).toBe(400);
        expect(res.text).not.toMatch(/foo&lt;bar&gt;/);
    });

    it('includes linked device-group peers, including tag members, for address book import', async () => {
        serverBackend.getAllDevices.mockResolvedValue([
            { id: '100000001', hostname: 'PC-01', tags: ['example-tag'] },
            { id: '100000002', hostname: 'PC-02', tags: 'example-tag' },
            { id: '100000003', hostname: '-', username: 'PC-03', tags: [] },
            { id: '999', hostname: 'Other', tags: ['example-tag'] },
        ]);
        db.getAllDeviceGroups.mockResolvedValue([
            { guid: 'g-tag', name: 'Example Org devices', team_id: 'org-1', source_type: 'tag', tag_filter: 'example-tag', allowed_users: [] },
            { guid: 'g-manual', name: 'Manual', team_id: 'org-1', source_type: 'manual', tag_filter: '', allowed_users: [] },
            { guid: 'g-other', name: 'Other org', team_id: 'org-2', source_type: 'tag', tag_filter: 'example-tag', allowed_users: [] },
            { guid: 'folder_4', name: 'Folder', team_id: 'org-1', source_type: 'manual', allowed_users: [] },
        ]);
        db.getDeviceGroupMembers.mockImplementation(async (guid) => (
            guid === 'g-manual' ? ['100000003'] : []
        ));
        db.getAllUserGroups.mockResolvedValue([]);

        const app = createTestApp();
        withAuth(app);
        app.use(organizationsRoutes);

        const res = await request(app).get('/api/panel/org/org-1/device-groups');

        expect(res.status).toBe(200);
        const names = res.body.device_groups.map(group => group.name).sort();
        expect(names).toEqual(['Example Org devices', 'Manual']);
        const tagGroup = res.body.device_groups.find(group => group.guid === 'g-tag');
        expect(tagGroup.peer_ids.sort()).toEqual(['100000001', '100000002', '999']);
        const manualGroup = res.body.device_groups.find(group => group.guid === 'g-manual');
        expect(manualGroup.peer_ids).toEqual(['100000003']);
        expect(res.body.peer_aliases).toEqual({
            '100000001': 'PC-01',
            '100000002': 'PC-02',
            '100000003': 'PC-03',
            '999': 'Other',
        });
    });
});