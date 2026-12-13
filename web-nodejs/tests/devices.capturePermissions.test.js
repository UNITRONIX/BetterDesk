/**
 * GHSA-452p-g8mh-rmvm: a read-only viewer could screenshot the remote device
 * and read its clipboard. Both are capture actions, not passive device
 * viewing, so they now require device.edit / device.connect.
 */

const request = require('supertest');
const { createTestApp } = require('./helpers');

jest.mock('../services/database', () => ({
    logAction: jest.fn().mockResolvedValue(undefined),
}));

jest.mock('../services/serverBackend', () => ({
    getDeviceById: jest.fn(async () => ({ id: 'PEER01', hostname: 'peer' })),
}));

jest.mock('../services/bdRelay', () => ({
    requestFromDevice: jest.fn(async () => ({ ok: true })),
}));

jest.mock('../services/deviceGroupService', () => ({
    userCanAccessDevice: jest.fn(async () => true),
}));

const bdRelay = require('../services/bdRelay');
const devicesRoutes = require('../routes/devices.routes');

function appWithRole(role) {
    const app = createTestApp();
    app.use((req, _res, next) => {
        req.session.userId = 7;
        req.session.user = { id: 7, username: role, role };
        next();
    });
    app.use('/', devicesRoutes);
    return app;
}

describe('viewer capture permissions', () => {
    beforeEach(() => jest.clearAllMocks());

    it('denies clipboard reads to viewers', async () => {
        const res = await request(appWithRole('viewer')).get('/api/devices/PEER01/clipboard');
        expect(res.status).toBe(403);
        expect(bdRelay.requestFromDevice).not.toHaveBeenCalled();
    });

    it('denies screenshots to viewers', async () => {
        const res = await request(appWithRole('viewer')).post('/api/devices/PEER01/screenshot');
        expect(res.status).toBe(403);
        expect(bdRelay.requestFromDevice).not.toHaveBeenCalled();
    });

    it('allows clipboard reads to operators', async () => {
        const res = await request(appWithRole('operator')).get('/api/devices/PEER01/clipboard');
        expect(res.status).toBe(200);
        expect(bdRelay.requestFromDevice).toHaveBeenCalledWith(
            'PEER01', 'clipboard.get', null, expect.any(Number)
        );
    });

    it('allows screenshots to operators', async () => {
        const res = await request(appWithRole('operator')).post('/api/devices/PEER01/screenshot');
        expect(res.status).toBe(200);
        expect(bdRelay.requestFromDevice).toHaveBeenCalledWith(
            'PEER01', 'screenshot.capture', null, expect.any(Number)
        );
    });
});
