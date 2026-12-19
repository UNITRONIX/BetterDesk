'use strict';

const request = require('supertest');

jest.mock('../services/database', () => ({
    logAction: jest.fn().mockResolvedValue(undefined),
    getPeerSysinfo: jest.fn().mockResolvedValue(null),
    getLatestPeerMetric: jest.fn().mockResolvedValue(null),
    getPeerMetrics: jest.fn().mockResolvedValue([]),
    getDeviceGroupsForPeer: jest.fn().mockResolvedValue([]),
    getDeviceGroupsForPeers: jest.fn().mockResolvedValue(new Map()),
    getDeviceGroupAccessForUser: jest.fn().mockResolvedValue([]),
    getUserGroupsForUser: jest.fn().mockResolvedValue([]),
    getAllDeviceGroups: jest.fn().mockResolvedValue([]),
    getDeviceGroupMembers: jest.fn().mockResolvedValue([]),
    getDeviceGroupByGuid: jest.fn().mockResolvedValue(null),
    createDeviceGroup: jest.fn(),
    updateDeviceGroup: jest.fn(),
    deleteDeviceGroup: jest.fn().mockResolvedValue(undefined),
    setDeviceGroupUserAccess: jest.fn(),
    setDeviceGroupUserGroupAccess: jest.fn(),
    getAllFolders: jest.fn().mockResolvedValue([]),
    getAllFolderAssignments: jest.fn().mockResolvedValue({}),
    cleanupDeletedPeerData: jest.fn().mockResolvedValue(undefined),
    cascadePeerIdChange: jest.fn().mockResolvedValue(undefined),
    purgePanelPeerRecord: jest.fn().mockResolvedValue(undefined),
}));

jest.mock('../services/serverBackend', () => ({
    getAllDevices: jest.fn().mockResolvedValue([]),
    getDeviceById: jest.fn().mockResolvedValue(null),
    updateDevice: jest.fn().mockResolvedValue(undefined),
    deleteDevice: jest.fn().mockResolvedValue(undefined),
    restoreDevice: jest.fn().mockResolvedValue({ success: true }),
    changePeerId: jest.fn().mockResolvedValue({ success: true }),
    isBetterDesk: jest.fn().mockResolvedValue(true),
    setPeerTags: jest.fn().mockResolvedValue({ success: true }),
}));

jest.mock('../services/betterdeskApi', () => ({
    getPeerTelemetry: jest.fn().mockResolvedValue({ success: false }),
    getConnectionMode: jest.fn().mockResolvedValue({ success: true, data: { controllable: false } }),
    getPeerAvailability: jest.fn().mockResolvedValue({ success: true, data: { enabled: true, events: [] } }),
    getPeerConnectionSessions: jest.fn().mockResolvedValue({ success: true, data: { sessions: [] } }),
    getPanelLegacyAddressBook: jest.fn().mockResolvedValue({ success: true, data: { data: '{}' } }),
    updatePanelLegacyAddressBookAlias: jest.fn().mockResolvedValue({ success: true, data: { address_book_alias: '' } }),
}));

jest.mock('../services/panelGrouping', () => ({
    writesGoToGo: jest.fn(() => false),
    saveGroupToGo: jest.fn(),
    deleteGroupFromGo: jest.fn(),
}));

jest.mock('../services/tagManagementService', () => ({}));
jest.mock('../services/rustdeskAddressBookSync', () => ({}));

const db = require('../services/database');
const panelGrouping = require('../services/panelGrouping');
const { createTestApp, withAuth } = require('./helpers');
const devicesRoutes = require('../routes/devices.routes');

describe('Devices routes company group consistency', () => {
    let app;

    beforeEach(() => {
        jest.clearAllMocks();
        panelGrouping.writesGoToGo.mockReturnValue(false);
        app = createTestApp();
        withAuth(app);
        app.use('/', devicesRoutes);
    });

    it('preserves source_type and organization binding when updating a company group through the generic form', async () => {
        db.getDeviceGroupByGuid.mockResolvedValue({
            guid: 'company-1', name: 'Acme', source_type: 'company', team_id: 'org-1',
        });
        db.updateDeviceGroup.mockImplementation(async (guid, fields) => ({
            guid, name: fields.name, source_type: fields.source_type, team_id: fields.team_id,
        }));

        const res = await request(app)
            .post('/api/device-groups')
            .send({
                guid: 'company-1',
                name: 'Acme Renamed',
                source_type: 'tag',
                tag_filter: 'workstation',
                team_id: 'other-org',
            });

        expect(res.status).toBe(200);
        expect(db.updateDeviceGroup).toHaveBeenCalledWith(
            'company-1',
            expect.objectContaining({
                name: 'Acme Renamed',
                source_type: 'company',
                tag_filter: '',
                team_id: 'org-1',
            }),
        );
    });

    it('refuses to create a company group through the generic group endpoint', async () => {
        const res = await request(app)
            .post('/api/device-groups')
            .send({ name: 'Rogue', source_type: 'company' });

        expect(res.status).toBe(400);
        expect(db.createDeviceGroup).not.toHaveBeenCalled();
    });

    it('does not delete company groups through the generic endpoint', async () => {
        db.getDeviceGroupByGuid.mockResolvedValue({
            guid: 'company-1', name: 'Acme', source_type: 'company', team_id: 'org-1',
        });

        const res = await request(app).delete('/api/device-groups/company-1');

        expect(res.status).toBe(400);
        expect(db.deleteDeviceGroup).not.toHaveBeenCalled();
    });
});
