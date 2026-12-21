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

function grantPermissions(permissions) {
    return (req, _res, next) => {
        req.permissionContextLoaded = true;
        req.effectivePermissions = new Set(permissions);
        next();
    };
}

async function withPanelTrustEnv(value, fn) {
    const previous = process.env.PANEL_TRUST_SECRET;
    if (value === undefined) delete process.env.PANEL_TRUST_SECRET;
    else process.env.PANEL_TRUST_SECRET = value;
    try {
        return await fn();
    } finally {
        if (previous === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = previous;
    }
}

function signedStatement(call) {
    const header = call.headers && call.headers['X-BetterDesk-Panel'];
    expect(typeof header).toBe('string');
    return Buffer.from(header.split('.')[0], 'base64url').toString('utf8').split('\n');
}

const OPERATOR_PERMISSIONS = [
    'device.view', 'device.connect', 'device.edit',
    'user.view', 'org.manage_devices', 'audit.view', 'metrics.view',
];
const VIEWER_PERMISSIONS = [
    'device.view', 'remote_target.view', 'audit.view', 'metrics.view', 'cdap.view', 'chat.access',
];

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

    it('denies organization reads for roles without user.view', async () => {
        const app = createTestApp();
        withAuth(app, { id: 9, username: 'viewer1', role: 'viewer' });
        app.use(grantPermissions(VIEWER_PERMISSIONS));
        app.use(organizationsRoutes);

        for (const path of [
            '/api/panel/org',
            '/api/panel/org/org-1',
            '/api/panel/org/org-1/devices',
            '/api/panel/org/org-1/settings',
            '/api/panel/org/org-1/address-book',
            '/api/panel/org/org-1/peer-credentials',
            '/api/panel/org/org-1/device-groups',
        ]) {
            const res = await request(app).get(path);
            expect(res.status).toBe(403);
        }
        expect(apiClient).not.toHaveBeenCalled();
    });

    it('signs operator organization requests with the panel identity', async () => {
        await withPanelTrustEnv('organizations-routes-test-secret', async () => {
            apiClient.mockResolvedValue({ status: 200, data: { organizations: [] } });

            const app = createTestApp();
            withAuth(app, { id: 4, username: 'operator1', role: 'operator' });
            app.use(grantPermissions(OPERATOR_PERMISSIONS));
            app.use(organizationsRoutes);

            const list = await request(app).get('/api/panel/org');
            expect(list.status).toBe(200);
            expect(signedStatement(apiClient.mock.calls.at(-1)[0]).slice(1, 5))
                .toEqual(['GET', '/api/org', 'operator1', 'operator']);

            apiClient.mockResolvedValue({ status: 200, data: { devices: [] } });
            const devices = await request(app).get('/api/panel/org/org-1/devices');
            expect(devices.status).toBe(200);
            expect(signedStatement(apiClient.mock.calls.at(-1)[0]).slice(1, 5))
                .toEqual(['GET', '/api/org/org-1/devices', 'operator1', 'operator']);

            apiClient.mockResolvedValue({ status: 201, data: { ok: true } });
            const assign = await request(app)
                .post('/api/panel/org/org-1/devices')
                .send({ device_id: '100000001' });
            expect(assign.status).toBe(201);
            const assignCall = apiClient.mock.calls.at(-1)[0];
            expect(signedStatement(assignCall).slice(1, 5))
                .toEqual(['POST', '/api/org/org-1/devices', 'operator1', 'operator']);
            expect(assignCall.data).toEqual({ device_id: '100000001' });
        });
    });

    it('forwards the Go membership rejection for organization requests', async () => {
        await withPanelTrustEnv('organizations-routes-test-secret', async () => {
            apiClient.mockRejectedValueOnce({
                response: { status: 403, data: { error: 'Not a member of this organization' } },
            });

            const app = createTestApp();
            withAuth(app, { id: 4, username: 'operator1', role: 'operator' });
            app.use(grantPermissions(OPERATOR_PERMISSIONS));
            app.use(organizationsRoutes);

            const res = await request(app).get('/api/panel/org/org-2/settings');

            expect(res.status).toBe(403);
            expect(res.body.error).toBe('Not a member of this organization');
        });
    });

    it('refuses to fall back to the shared admin key for scoped roles when the trust bridge is off', async () => {
        await withPanelTrustEnv(undefined, async () => {
            const app = createTestApp();
            withAuth(app, { id: 4, username: 'operator1', role: 'operator' });
            app.use(grantPermissions(OPERATOR_PERMISSIONS));
            app.use(organizationsRoutes);

            const list = await request(app).get('/api/panel/org');
            expect(list.status).toBe(503);
            expect(list.body.error).toBe('Panel trust bridge is not configured');

            const assign = await request(app)
                .post('/api/panel/org/org-1/devices')
                .send({ device_id: '100000001' });
            expect(assign.status).toBe(503);
            expect(apiClient).not.toHaveBeenCalled();
        });
    });

    it('allows global admins to use the shared key when the trust bridge is off', async () => {
        await withPanelTrustEnv(undefined, async () => {
            apiClient.mockResolvedValueOnce({ status: 200, data: { organizations: [] } });

            const app = createTestApp();
            withAuth(app, { id: 5, username: 'ga1', role: 'global_admin' });
            app.use(organizationsRoutes);

            const res = await request(app).get('/api/panel/org');

            expect(res.status).toBe(200);
            expect(apiClient).toHaveBeenCalledWith({ method: 'get', url: '/org' });
        });
    });

    it('verifies organization membership before returning local device groups', async () => {
        await withPanelTrustEnv('organizations-routes-test-secret', async () => {
            apiClient.mockResolvedValueOnce({ status: 200, data: { id: 'org-1', name: 'Acme' } });
            db.getAllDeviceGroups.mockResolvedValueOnce([]);
            db.getAllUserGroups.mockResolvedValueOnce([]);
            serverBackend.getAllDevices.mockResolvedValueOnce([]);

            const app = createTestApp();
            withAuth(app, { id: 4, username: 'operator1', role: 'operator' });
            app.use(grantPermissions(OPERATOR_PERMISSIONS));
            app.use(organizationsRoutes);

            const res = await request(app).get('/api/panel/org/org-1/device-groups');

            expect(res.status).toBe(200);
            expect(apiClient).toHaveBeenCalledTimes(1);
            expect(signedStatement(apiClient.mock.calls[0][0]).slice(1, 5))
                .toEqual(['GET', '/api/org/org-1', 'operator1', 'operator']);
        });
    });

    it('denies device groups to organization non-members', async () => {
        await withPanelTrustEnv('organizations-routes-test-secret', async () => {
            apiClient.mockRejectedValueOnce({
                response: { status: 403, data: { error: 'Not a member of this organization' } },
            });

            const app = createTestApp();
            withAuth(app, { id: 4, username: 'operator1', role: 'operator' });
            app.use(grantPermissions(OPERATOR_PERMISSIONS));
            app.use(organizationsRoutes);

            const res = await request(app).get('/api/panel/org/org-2/device-groups');

            expect(res.status).toBe(403);
            expect(res.body.error).toBe('Not a member of this organization');
            expect(db.getAllDeviceGroups).not.toHaveBeenCalled();
        });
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