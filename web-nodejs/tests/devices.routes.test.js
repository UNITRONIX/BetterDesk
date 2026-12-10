/**
 * BetterDesk Console - Devices Routes Tests
 */

const request = require('supertest');
const { createTestApp } = require('./helpers');

jest.mock('../services/betterdeskApi', () => ({
    getPeerTelemetry: jest.fn().mockResolvedValue({ success: false }),
    getConnectionMode: jest.fn().mockResolvedValue({ success: true, data: { controllable: false } }),
    getPeerAvailability: jest.fn().mockResolvedValue({
        success: true,
        data: { enabled: true, events: [] }
    }),
    getPeerConnectionSessions: jest.fn().mockResolvedValue({
        success: true,
        data: { sessions: [] }
    }),
    setConnectionMode: jest.fn(),
    getPanelLegacyAddressBook: jest.fn().mockResolvedValue({
        success: true,
        data: { data: '{}' }
    }),
    updatePanelLegacyAddressBookAlias: jest.fn().mockResolvedValue({
        success: true,
        data: { address_book_alias: '' }
    })
}));

// Mock dependencies
jest.mock('../services/database', () => ({
    logAction: jest.fn().mockResolvedValue(undefined),
    createStrategy: jest.fn().mockImplementation(async payload => ({
        guid: 'strategy-1',
        ...payload,
    })),
    getPeerSysinfo: jest.fn().mockResolvedValue(null),
    getLatestPeerMetric: jest.fn().mockResolvedValue(null),
    getPeerMetrics: jest.fn().mockResolvedValue([]),
    getAddressBook: jest.fn().mockResolvedValue({ data: '{}' }),
    saveAddressBook: jest.fn().mockResolvedValue(undefined),
    getDeviceGroupsForPeer: jest.fn().mockResolvedValue([]),
    getDeviceGroupsForPeers: jest.fn().mockResolvedValue(new Map()),
    getDeviceGroupAccessForUser: jest.fn().mockResolvedValue([]),
    getUserGroupsForUser: jest.fn().mockResolvedValue([]),
    getAllDeviceGroups: jest.fn().mockResolvedValue([]),
    getDeviceGroupMembers: jest.fn().mockResolvedValue([]),
    getDeviceGroupByGuid: jest.fn().mockResolvedValue(null),
    createDeviceGroup: jest.fn().mockResolvedValue({ guid: 'group-1', name: 'Group 1', source_type: 'manual', tag_filter: '', allowed_users: [] }),
    updateDeviceGroup: jest.fn().mockResolvedValue(null),
    deleteDeviceGroup: jest.fn().mockResolvedValue(undefined),
    setDeviceGroupUserAccess: jest.fn().mockImplementation((_guid, users) => Promise.resolve({ guid: 'group-1', name: 'Group 1', allowed_users: users })),
    setDeviceGroupUserGroupAccess: jest.fn().mockImplementation((_guid, groups) => Promise.resolve({ guid: 'group-1', name: 'Group 1', allowed_groups: groups })),
    addDeviceToGroup: jest.fn().mockResolvedValue(undefined),
    removeDeviceFromGroup: jest.fn().mockResolvedValue(undefined),
    getAllFolders: jest.fn().mockResolvedValue([]),
    getAllFolderAssignments: jest.fn().mockResolvedValue({}),
    cleanupDeletedPeerData: jest.fn().mockResolvedValue(undefined),
    cascadePeerIdChange: jest.fn().mockResolvedValue(undefined),
    purgePanelPeerRecord: jest.fn().mockResolvedValue(undefined)
}));

jest.mock('../services/serverBackend', () => ({
    getAllDevices: jest.fn().mockResolvedValue([]),
    getDeviceById: jest.fn().mockResolvedValue(null),
    updateDevice: jest.fn().mockResolvedValue(undefined),
    deleteDevice: jest.fn().mockResolvedValue(undefined),
    restoreDevice: jest.fn().mockResolvedValue({ success: true }),
    changePeerId: jest.fn().mockResolvedValue({ success: true }),
    isBetterDesk: jest.fn().mockResolvedValue(true),
    setPeerTags: jest.fn().mockResolvedValue({ success: true })
}));

const serverBackend = require('../services/serverBackend');
const db = require('../services/database');
const betterdeskApi = require('../services/betterdeskApi');
const devicesRoutes = require('../routes/devices.routes');

describe('Devices Routes', () => {
    let app;

    beforeEach(() => {
        app = createTestApp();
        // Inject auth for all requests
        app.use((req, _res, next) => {
            req.session.userId = 1;
            req.session.user = { id: 1, username: 'admin', role: 'admin' };
            next();
        });
        app.use('/', devicesRoutes);
        jest.clearAllMocks();
    });

    describe('GET /api/devices', () => {
        it('should return empty device list', async () => {
            serverBackend.getAllDevices.mockResolvedValue([]);

            const res = await request(app).get('/api/devices');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.devices).toEqual([]);
            expect(res.body.data.total).toBe(0);
        });

        it('should return devices with default sort', async () => {
            const mockDevices = [
                { id: '123456789', hostname: 'PC-1', last_online: '2026-03-26T12:00:00Z' },
                { id: '987654321', hostname: 'PC-2', last_online: '2026-03-25T12:00:00Z' }
            ];
            serverBackend.getAllDevices.mockResolvedValue(mockDevices);

            const res = await request(app).get('/api/devices');

            expect(res.status).toBe(200);
            expect(res.body.data.devices).toHaveLength(2);
            expect(serverBackend.getAllDevices).toHaveBeenCalledWith(
                expect.objectContaining({
                    sortBy: 'last_online',
                    sortOrder: 'desc'
                })
            );
        });

        it('should expose only the logged-in user address book aliases', async () => {
            serverBackend.getAllDevices.mockResolvedValue([
                { id: '123456789', hostname: 'PC-1' },
                { id: '987654321', hostname: 'PC-2' }
            ]);
            betterdeskApi.getPanelLegacyAddressBook.mockResolvedValue({
                success: true,
                data: {
                    data: JSON.stringify({
                        peers: [{ id: '123456789', alias: 'Office PC' }]
                    })
                }
            });

            const res = await request(app).get('/api/devices');

            expect(res.status).toBe(200);
            expect(res.body.data.devices).toEqual(expect.arrayContaining([
                expect.objectContaining({ id: '123456789', address_book_alias: 'Office PC' }),
                expect.objectContaining({ id: '987654321', address_book_alias: '' })
            ]));
            expect(betterdeskApi.getPanelLegacyAddressBook).toHaveBeenCalled();
        });

        it('should sanitize sort parameters', async () => {
            serverBackend.getAllDevices.mockResolvedValue([]);

            await request(app).get('/api/devices?sortBy=DROP_TABLE&sortOrder=INJECT');

            expect(serverBackend.getAllDevices).toHaveBeenCalledWith(
                expect.objectContaining({
                    sortBy: 'last_online',
                    sortOrder: 'desc'
                })
            );
        });

        it('should accept valid sort parameters', async () => {
            serverBackend.getAllDevices.mockResolvedValue([]);

            await request(app).get('/api/devices?sortBy=hostname&sortOrder=asc');

            expect(serverBackend.getAllDevices).toHaveBeenCalledWith(
                expect.objectContaining({
                    sortBy: 'hostname',
                    sortOrder: 'asc'
                })
            );
        });

        it('should pass search filter', async () => {
            serverBackend.getAllDevices.mockResolvedValue([]);

            await request(app).get('/api/devices?search=test');

            expect(serverBackend.getAllDevices).toHaveBeenCalledWith(
                expect.objectContaining({
                    search: 'test'
                })
            );
        });

        it('should pass includeDeleted filter', async () => {
            serverBackend.getAllDevices.mockResolvedValue([]);

            await request(app).get('/api/devices?includeDeleted=true');

            expect(serverBackend.getAllDevices).toHaveBeenCalledWith(
                expect.objectContaining({
                    includeDeleted: true
                })
            );
        });
    });

    describe('GET /api/devices/:id', () => {
        it('should return 404 for unknown device', async () => {
            serverBackend.getDeviceById.mockResolvedValue(null);

            const res = await request(app).get('/api/devices/UNKNOWN');

            expect(res.status).toBe(404);
            expect(res.body.success).toBe(false);
        });

        it('should return device with sysinfo and metrics', async () => {
            serverBackend.getDeviceById.mockResolvedValue({
                id: '123456789',
                hostname: 'PC-1'
            });
            db.getPeerSysinfo.mockResolvedValue({
                hostname: 'PC-1',
                os: 'Windows 11',
                version: '10.0'
            });
            db.getLatestPeerMetric.mockResolvedValue({
                cpu_usage: 45.2,
                memory_usage: 67.8,
                disk_usage: 55.0,
                created_at: '2026-03-26T12:00:00Z'
            });

            const res = await request(app).get('/api/devices/123456789');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.id).toBe('123456789');
            expect(res.body.data.sysinfo).toBeDefined();
            expect(res.body.data.sysinfo.os).toBe('Windows 11');
            expect(res.body.data.metrics).toBeDefined();
            expect(res.body.data.metrics.cpu_usage).toBe(45.2);
        });

        it('should return device even if sysinfo fails', async () => {
            serverBackend.getDeviceById.mockResolvedValue({
                id: '123456789',
                hostname: 'PC-1'
            });
            db.getPeerSysinfo.mockRejectedValue(new Error('table missing'));

            const res = await request(app).get('/api/devices/123456789');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.id).toBe('123456789');
        });

        it('should expose Go peer basics when legacy sysinfo is unavailable', async () => {
            serverBackend.getDeviceById.mockResolvedValue({
                id: '123456789',
                hostname: 'PC-1',
                platform: 'windows',
                os: 'Windows 10',
                version: '10.0'
            });

            const res = await request(app).get('/api/devices/123456789');

            expect(res.status).toBe(200);
            expect(res.body.data.sysinfo).toEqual(expect.objectContaining({
                hostname: 'PC-1',
                platform: 'windows',
                os_full: 'Windows 10',
                version: '10.0'
            }));
        });

        it('should include the current user address book alias', async () => {
            serverBackend.getDeviceById.mockResolvedValue({
                id: '123456789',
                hostname: 'PC-1'
            });
            betterdeskApi.getPanelLegacyAddressBook.mockResolvedValue({
                success: true,
                data: {
                    data: JSON.stringify({ peers: [{ id: '123456789', alias: 'Office PC' }] })
                }
            });

            const res = await request(app).get('/api/devices/123456789');

            expect(res.status).toBe(200);
            expect(res.body.data.address_book_alias).toBe('Office PC');
        });
    });

    describe('GET device metrics history', () => {
        it('checks soft-deleted devices before returning availability history', async () => {
            serverBackend.getDeviceById
                .mockResolvedValueOnce(null)
                .mockResolvedValueOnce({ id: '123456789', soft_deleted: true });

            const res = await request(app)
                .get('/api/devices/123456789/availability?day=2026-11-28&tz_offset=-60');

            expect(res.status).toBe(200);
            expect(serverBackend.getDeviceById).toHaveBeenNthCalledWith(
                2,
                '123456789',
                { includeDeleted: true }
            );
            expect(betterdeskApi.getPeerAvailability).toHaveBeenCalledWith('123456789', {
                day: '2026-11-28',
                tzOffset: '-60'
            });
        });

        it('checks soft-deleted devices before returning connection sessions', async () => {
            serverBackend.getDeviceById
                .mockResolvedValueOnce(null)
                .mockResolvedValueOnce({ id: '123456789', soft_deleted: true });

            const res = await request(app)
                .get('/api/devices/123456789/connection-sessions?limit=50');

            expect(res.status).toBe(200);
            expect(serverBackend.getDeviceById).toHaveBeenNthCalledWith(
                2,
                '123456789',
                { includeDeleted: true }
            );
            expect(betterdeskApi.getPeerConnectionSessions).toHaveBeenCalledWith(
                '123456789',
                { limit: 50 }
            );
        });
    });

    describe('PATCH /api/devices/:id/address-book-alias', () => {
        it('updates one alias in the legacy address book without changing other fields', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', hostname: 'PC-1' });
            betterdeskApi.updatePanelLegacyAddressBookAlias.mockResolvedValue({
                success: true,
                data: { address_book_alias: 'New name' }
            });

            const res = await request(app)
                .patch('/api/devices/123456789/address-book-alias')
                .send({ alias: 'New name' });

            expect(res.status).toBe(200);
            expect(res.body.data.address_book_alias).toBe('New name');
            expect(betterdeskApi.updatePanelLegacyAddressBookAlias)
                .toHaveBeenCalledWith('123456789', 'New name', expect.any(Object));
            expect(db.saveAddressBook).not.toHaveBeenCalled();
        });

        it('creates a legacy address book peer when assigning a new alias', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: 'NEW123', hostname: 'PC-1' });

            const res = await request(app)
                .patch('/api/devices/NEW123/address-book-alias')
                .send({ alias: 'New device' });

            expect(res.status).toBe(200);
            expect(betterdeskApi.updatePanelLegacyAddressBookAlias)
                .toHaveBeenCalledWith('NEW123', 'New device', expect.any(Object));
        });

        it('rejects aliases longer than the client-compatible limit', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', hostname: 'PC-1' });

            const res = await request(app)
                .patch('/api/devices/123456789/address-book-alias')
                .send({ alias: 'x'.repeat(129) });

            expect(res.status).toBe(400);
            expect(db.saveAddressBook).not.toHaveBeenCalled();
        });
    });

    describe('GET /api/tags', () => {
        it('should return unique device tags without folder names', async () => {
            serverBackend.getAllDevices.mockResolvedValue([
                { id: '123456789', tags: ['Internal', 'Windows'], folder_id: 1 },
                { id: '987654321', tags: 'External,Windows' }
            ]);
            db.getAllFolders.mockResolvedValue([{ id: 1, name: 'Servers' }]);
            db.getAllFolderAssignments.mockResolvedValue({ '123456789': 1 });

            const res = await request(app).get('/api/tags');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.tags).toEqual(['External', 'Internal', 'Windows']);
        });
    });

    describe('POST /api/tags/rename', () => {
        it('should rename a tag on visible devices and update dynamic group filters', async () => {
            serverBackend.getAllDevices.mockResolvedValue([
                { id: 'A1', tags: ['Linux', 'Kiosk'] },
                { id: 'A2', tags: ['Windows'] },
                { id: 'A3', tags: 'linux,Lab' }
            ]);
            db.getAllDeviceGroups.mockResolvedValue([
                { guid: 'linux', name: 'Linux Devices', source_type: 'tag', tag_filter: 'Linux', allowed_users: [] }
            ]);
            serverBackend.setPeerTags.mockResolvedValue({ success: true });

            const res = await request(app)
                .post('/api/tags/rename')
                .send({ from: 'Linux', to: 'GNU/Linux' });

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.updatedDevices).toBe(2);
            expect(res.body.data.updatedGroups).toBe(1);
            expect(serverBackend.setPeerTags).toHaveBeenCalledWith('A1', ['GNU/Linux', 'Kiosk']);
            expect(serverBackend.setPeerTags).toHaveBeenCalledWith('A3', ['GNU/Linux', 'Lab']);
            expect(serverBackend.setPeerTags).not.toHaveBeenCalledWith('A2', expect.anything());
            expect(db.updateDeviceGroup).toHaveBeenCalledWith('linux', { tag_filter: 'GNU/Linux' });
            expect(db.logAction).toHaveBeenCalledWith(
                1,
                'device_tag_renamed',
                expect.stringContaining('Linux'),
                expect.anything()
            );
        });

        it('should reject empty or identical rename', async () => {
            const empty = await request(app).post('/api/tags/rename').send({ from: '', to: 'X' });
            expect(empty.status).toBe(400);

            const identical = await request(app).post('/api/tags/rename').send({ from: 'Same', to: 'Same' });
            expect(identical.status).toBe(400);
            expect(serverBackend.setPeerTags).not.toHaveBeenCalled();
        });

        it('should reject rename when backend is not BetterDesk', async () => {
            serverBackend.isBetterDesk.mockResolvedValueOnce(false);
            const res = await request(app).post('/api/tags/rename').send({ from: 'A', to: 'B' });
            expect(res.status).toBe(400);
            expect(serverBackend.setPeerTags).not.toHaveBeenCalled();
        });

        it('should only rewrite devices in operator scope', async () => {
            app = createTestApp();
            app.use((req, _res, next) => {
                req.session.userId = 2;
                req.session.user = { id: 2, username: 'operator1', role: 'operator' };
                next();
            });
            app.use('/', devicesRoutes);

            serverBackend.getAllDevices.mockResolvedValue([
                { id: 'VISIBLE', tags: ['Fleet'] },
                { id: 'HIDDEN', tags: ['Fleet'] }
            ]);
            db.getAllDeviceGroups.mockResolvedValue([
                {
                    guid: 'ops',
                    name: 'Ops',
                    source_type: 'manual',
                    tag_filter: '',
                    allowed_users: ['operator1']
                },
                {
                    guid: 'other',
                    name: 'Other',
                    source_type: 'manual',
                    tag_filter: '',
                    allowed_users: ['someone_else']
                }
            ]);
            db.getDeviceGroupMembers.mockImplementation(async (guid) => {
                if (guid === 'ops') return ['VISIBLE'];
                if (guid === 'other') return ['HIDDEN'];
                return [];
            });
            serverBackend.setPeerTags.mockResolvedValue({ success: true });

            const res = await request(app)
                .post('/api/tags/rename')
                .send({ from: 'Fleet', to: 'Prod' });

            expect(res.status).toBe(200);
            expect(res.body.data.updatedDevices).toBe(1);
            expect(serverBackend.setPeerTags).toHaveBeenCalledTimes(1);
            expect(serverBackend.setPeerTags).toHaveBeenCalledWith('VISIBLE', ['Prod']);
            expect(serverBackend.setPeerTags).not.toHaveBeenCalledWith('HIDDEN', expect.anything());
        });
    });

    describe('POST /api/tags/delete', () => {
        it('should remove a tag from all visible devices', async () => {
            serverBackend.getAllDevices.mockResolvedValue([
                { id: 'A1', tags: ['Temp', 'Keep'] },
                { id: 'A2', tags: ['Keep'] },
                { id: 'A3', tags: 'temp' }
            ]);
            db.getAllDeviceGroups.mockResolvedValue([
                { guid: 'temp-g', name: 'Temp', source_type: 'tag', tag_filter: 'Temp', allowed_users: [] }
            ]);
            serverBackend.setPeerTags.mockResolvedValue({ success: true });

            const res = await request(app)
                .post('/api/tags/delete')
                .send({ tag: 'Temp' });

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.updatedDevices).toBe(2);
            expect(res.body.data.affectedGroups).toBe(1);
            expect(serverBackend.setPeerTags).toHaveBeenCalledWith('A1', ['Keep']);
            expect(serverBackend.setPeerTags).toHaveBeenCalledWith('A3', []);
            expect(db.updateDeviceGroup).not.toHaveBeenCalled();
            expect(db.logAction).toHaveBeenCalledWith(
                1,
                'device_tag_deleted',
                expect.stringContaining('Temp'),
                expect.anything()
            );
        });

        it('should reject empty tag delete', async () => {
            const res = await request(app).post('/api/tags/delete').send({ tag: '  ' });
            expect(res.status).toBe(400);
            expect(serverBackend.setPeerTags).not.toHaveBeenCalled();
        });
    });

    describe('Device groups', () => {
        it('should count dynamic tag groups from visible devices', async () => {
            serverBackend.getAllDevices.mockResolvedValue([
                { id: 'LINUX1', tags: ['Linux', 'Kiosk'] },
                { id: 'WIN1', tags: ['Windows'] }
            ]);
            db.getAllDeviceGroups.mockResolvedValue([
                { guid: 'linux', name: 'Linux Devices', source_type: 'tag', tag_filter: 'Linux', allowed_users: [] }
            ]);

            const res = await request(app).get('/api/device-groups');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.groups[0].member_count).toBe(1);
        });

        it('should create a dynamic group with allowed users and user groups', async () => {
            db.createDeviceGroup.mockResolvedValue({ guid: 'group-1', name: 'Linux', source_type: 'tag', tag_filter: 'Linux' });

            const res = await request(app)
                .post('/api/device-groups')
                .send({
                    name: 'Linux',
                    source_type: 'tag',
                    tag_filter: 'Linux',
                    allowed_users: 'operator1, operator2',
                    allowed_groups: ['volunteers']
                });

            expect(res.status).toBe(200);
            expect(db.createDeviceGroup).toHaveBeenCalledWith(expect.objectContaining({
                name: 'Linux',
                source_type: 'tag',
                tag_filter: 'Linux'
            }));
            expect(db.setDeviceGroupUserAccess).toHaveBeenCalledWith('group-1', ['operator1', 'operator2']);
            expect(db.setDeviceGroupUserGroupAccess).toHaveBeenCalledWith('group-1', ['volunteers']);
        });

        it('should preserve team_id when switching an org group to tag mode without resending team_id', async () => {
            db.updateDeviceGroup.mockResolvedValue({
                guid: 'org-group-1',
                name: 'Org Devices',
                team_id: 'org-abc',
                source_type: 'tag',
                tag_filter: 'Linux'
            });

            const res = await request(app)
                .post('/api/device-groups')
                .send({
                    guid: 'org-group-1',
                    name: 'Org Devices',
                    source_type: 'tag',
                    tag_filter: 'Linux'
                });

            expect(res.status).toBe(200);
            expect(db.updateDeviceGroup).toHaveBeenCalledWith('org-group-1', {
                name: 'Org Devices',
                source_type: 'tag',
                tag_filter: 'Linux'
            });
            expect(db.updateDeviceGroup.mock.calls[0][1]).not.toHaveProperty('team_id');
        });

        it('should preserve team_id when editing allowed users/groups without resending team_id (Refs #230)', async () => {
            db.updateDeviceGroup.mockResolvedValue({
                guid: 'org-group-1',
                name: 'Org Devices',
                team_id: 'org-abc',
                source_type: 'manual',
                tag_filter: ''
            });
            db.setDeviceGroupUserAccess.mockResolvedValueOnce({
                guid: 'org-group-1',
                name: 'Org Devices',
                allowed_users: ['operator1']
            });

            const res = await request(app)
                .post('/api/device-groups')
                .send({
                    guid: 'org-group-1',
                    name: 'Org Devices',
                    source_type: 'manual',
                    allowed_users: 'operator1',
                    allowed_groups: ['volunteers']
                });

            expect(res.status).toBe(200);
            expect(db.updateDeviceGroup).toHaveBeenCalledWith('org-group-1', {
                name: 'Org Devices',
                source_type: 'manual',
                tag_filter: ''
            });
            expect(db.updateDeviceGroup.mock.calls[0][1]).not.toHaveProperty('team_id');
            expect(db.setDeviceGroupUserAccess).toHaveBeenCalledWith('org-group-1', ['operator1']);
            expect(db.setDeviceGroupUserGroupAccess).toHaveBeenCalledWith('org-group-1', ['volunteers']);
        });

        it('should scope operator devices through user group ACLs', async () => {
            const scopedApp = createTestApp();
            scopedApp.use((req, _res, next) => {
                req.session.userId = 2;
                req.session.user = { id: 2, username: 'operator1', role: 'operator' };
                next();
            });
            scopedApp.use('/', devicesRoutes);

            serverBackend.getAllDevices.mockResolvedValue([
                { id: 'LINUX1', tags: ['Linux'] },
                { id: 'WIN1', tags: ['Windows'] }
            ]);
            db.getUserGroupsForUser.mockResolvedValue([{ guid: 'volunteers', name: 'Volunteers' }]);
            db.getAllDeviceGroups.mockResolvedValue([
                { guid: 'linux', name: 'Linux', source_type: 'tag', tag_filter: 'Linux', allowed_groups: ['volunteers'], allowed_users: [] },
                { guid: 'windows', name: 'Windows', source_type: 'tag', tag_filter: 'Windows', allowed_groups: ['coordinators'], allowed_users: [] }
            ]);

            const res = await request(scopedApp).get('/api/devices');

            expect(res.status).toBe(200);
            expect(res.body.data.devices.map(device => device.id)).toEqual(['LINUX1']);
        });

        it('should replace manual group memberships without touching dynamic groups', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', tags: ['Linux'] });
            serverBackend.getAllDevices.mockResolvedValue([{ id: '123456789', tags: ['Linux'] }]);
            db.getAllDeviceGroups.mockResolvedValue([
                { guid: 'manual-a', name: 'Manual A', source_type: 'manual' },
                { guid: 'tag-linux', name: 'Linux', source_type: 'tag', tag_filter: 'Linux' }
            ]);

            const res = await request(app)
                .put('/api/devices/123456789/groups')
                .send({ groupGuids: ['manual-a', 'tag-linux'] });

            expect(res.status).toBe(200);
            expect(db.addDeviceToGroup).toHaveBeenCalledWith('manual-a', '123456789');
            expect(db.addDeviceToGroup).not.toHaveBeenCalledWith('tag-linux', '123456789');
        });
    });

    describe('PATCH /api/devices/:id', () => {
        it('should update display name and note', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', hostname: 'PC-1' });
            serverBackend.updateDevice.mockResolvedValue({ changes: 1 });

            const res = await request(app)
                .patch('/api/devices/123456789')
                .send({ display_name: 'Accounting PC', note: 'Front desk' });

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.data.changes).toBe(1);
            expect(serverBackend.updateDevice).toHaveBeenCalledWith('123456789', {
                user: undefined,
                note: 'Front desk',
                display_name: 'Accounting PC'
            });
        });

        it('should return backend update errors instead of reporting success', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', hostname: 'PC-1' });
            serverBackend.updateDevice.mockResolvedValue({ changes: 0, error: 'Go API update failed' });

            const res = await request(app)
                .patch('/api/devices/123456789')
                .send({ display_name: 'Accounting PC' });

            expect(res.status).toBe(502);
            expect(res.body.success).toBe(false);
            expect(res.body.error).toBe('Go API update failed');
        });

        it('should not fail the update when audit logging fails', async () => {
            const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', hostname: 'PC-1' });
            serverBackend.updateDevice.mockResolvedValue({ changes: 1 });
            db.logAction.mockRejectedValueOnce(new Error('audit unavailable'));

            const res = await request(app)
                .patch('/api/devices/123456789')
                .send({ display_name: 'Accounting PC' });

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(warnSpy).toHaveBeenCalledWith('Device update audit log failed:', 'audit unavailable');
            warnSpy.mockRestore();
        });
    });

    describe('POST /api/devices/:id/change-id', () => {
        it('should return reserved-deleted error when target ID is soft-deleted', async () => {
            serverBackend.getDeviceById
                .mockResolvedValueOnce(null)
                .mockResolvedValueOnce({ id: 'MACPRO', soft_deleted: true });

            const res = await request(app)
                .post('/api/devices/NEWCLIENT/change-id')
                .send({ newId: 'MACPRO' });

            expect(res.status).toBe(400);
            expect(res.body.success).toBe(false);
            expect(res.body.error).toBe('devices.id_reserved_deleted');
        });

        it('should propagate soft-deleted ID conflicts from the backend', async () => {
            const message = 'This ID belongs to a deleted device. Restore or permanently delete that device before reusing the ID.';
            serverBackend.getDeviceById.mockResolvedValue(null);
            serverBackend.changePeerId.mockResolvedValue({ success: false, error: message });

            const res = await request(app)
                .post('/api/devices/NEWCLIENT/change-id')
                .send({ newId: 'MACPRO' });

            expect(res.status).toBe(400);
            expect(res.body.success).toBe(false);
            expect(res.body.error).toBe('devices.id_reserved_deleted');
        });

        it('should preserve mixed-case IDs when cascading panel peer ID change', async () => {
            serverBackend.getDeviceById.mockImplementation(async (id) => {
                if (id === 'MacPro') return { id: 'MacPro', online: true };
                return null;
            });
            serverBackend.changePeerId.mockResolvedValue({ success: true });

            const res = await request(app)
                .post('/api/devices/MacPro/change-id')
                .send({ newId: 'MacPro1' });

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(serverBackend.changePeerId).toHaveBeenCalledWith('MacPro', 'MacPro1');
            expect(db.cascadePeerIdChange).toHaveBeenCalledWith('MacPro', 'MacPro1');
        });
    });

    describe('DELETE /api/devices/:id', () => {
        it('should pass hard delete option through to the backend', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: 'MACPRO', hostname: 'Mac Pro' });
            serverBackend.deleteDevice.mockResolvedValue({ success: true });

            const res = await request(app).delete('/api/devices/MACPRO?hard=true');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(res.body.hard).toBe(true);
            expect(serverBackend.deleteDevice).toHaveBeenCalledWith('MACPRO', {
                revoke: false,
                cascade: false,
                hard: true
            });
            expect(db.purgePanelPeerRecord).toHaveBeenCalledWith('MACPRO');
        });

        it('should hard delete a soft-deleted device when active lookup misses', async () => {
            serverBackend.getDeviceById
                .mockResolvedValueOnce(null)
                .mockResolvedValueOnce({ id: 'MACPRO', soft_deleted: true });
            serverBackend.deleteDevice.mockResolvedValue({ success: true });

            const res = await request(app).delete('/api/devices/MACPRO?hard=true');

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(serverBackend.getDeviceById).toHaveBeenCalledWith('MACPRO', { includeDeleted: true });
            expect(serverBackend.deleteDevice).toHaveBeenCalledWith('MACPRO', {
                revoke: false,
                cascade: false,
                hard: true
            });
        });
    });

    describe('GET /api/devices (unauthenticated)', () => {
        it('should return 401 without session', async () => {
            const unauthApp = createTestApp();
            unauthApp.use('/', devicesRoutes);

            const res = await request(unauthApp).get('/api/devices');

            expect(res.status).toBe(401);
        });
    });

    describe('POST /api/devices/:id/connection-mode', () => {
        it('should reject viewers without the connection-mode permission', async () => {
            const viewerApp = createTestApp();
            viewerApp.use((req, _res, next) => {
                req.session.userId = 2;
                req.session.user = { id: 2, username: 'viewer', role: 'viewer' };
                next();
            });
            viewerApp.use('/', devicesRoutes);

            const res = await request(viewerApp)
                .post('/api/devices/123456789/connection-mode')
                .send({ mode: 'incoming-only', reason: 'support session' });

            expect(res.status).toBe(403);
            expect(betterdeskApi.setConnectionMode).not.toHaveBeenCalled();
        });

        it('should proxy the command and audit the operator', async () => {
            serverBackend.getDeviceById.mockResolvedValue({ id: '123456789', hostname: 'PC-1' });
            betterdeskApi.setConnectionMode.mockResolvedValue({
                success: true,
                data: {
                    created: true,
                    command: {
                        command_id: 'cmd-1',
                        revision: 2,
                        previous_mode: 'normal',
                        mode: 'incoming-only'
                    }
                }
            });

            const res = await request(app)
                .post('/api/devices/123456789/connection-mode')
                .send({ mode: 'incoming-only', reason: 'support session' });

            expect(res.status).toBe(200);
            expect(res.body.success).toBe(true);
            expect(betterdeskApi.setConnectionMode).toHaveBeenCalledWith('123456789', {
                mode: 'incoming-only',
                reason: 'support session',
                operator_id: '1',
                operator_name: 'admin'
            });
            // The client IP form depends on how Node reports the loopback socket
            // (`::ffff:127.0.0.1` on some platforms, `127.0.0.1` on others).
            const loggedIp = db.logAction.mock.calls.at(-1)[3];
            expect(['::ffff:127.0.0.1', '127.0.0.1', '::1']).toContain(loggedIp);
            const details = db.logAction.mock.calls.at(-1)[2];
            expect(details).toContain('normal -> incoming-only');
            expect(details).toContain('support session');
            expect(details).toContain('cmd-1');
        });
    });

    describe('POST /api/panel/strategies', () => {
        it('drops RustDesk 1.5.x locked endpoint keys before persistence', async () => {
            const res = await request(app)
                .post('/api/panel/strategies')
                .send({
                    name: 'Restricted',
                    permissions: {
                        'enable-audio': true,
                        'relay-server': 'relay.example.com:21117',
                        key: 'secret',
                    },
                });

            expect(res.status).toBe(200);
            expect(db.createStrategy).toHaveBeenCalledWith({
                name: 'Restricted',
                user_group_guid: '',
                device_group_guid: '',
                enabled: true,
                permissions: {
                    'enable-audio': 'Y',
                },
            });
        });
    });
});
