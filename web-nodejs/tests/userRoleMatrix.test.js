'use strict';

const { requestHasPermission } = require('../middleware/auth');

function userRequest(permissions, method = 'POST') {
    return {
        method,
        headers: {},
        session: { user: { role: 'user' } },
        panelAccessSection: 'devices',
        panelAccessPolicy: { sections: { devices: { access: 'write' } } },
        permissionContextLoaded: true,
        effectivePermissions: new Set(permissions),
    };
}

describe('User role matrix cap', () => {
    it('allows a write section action when the role matrix keeps the permission', () => {
        expect(requestHasPermission(userRequest(['device.edit']), 'device.edit')).toBe(true);
    });

    it('denies a write section action when the role matrix removed the permission', () => {
        expect(requestHasPermission(userRequest(['device.view']), 'device.edit')).toBe(false);
    });

    it('keeps the section policy authoritative for read-only sections', () => {
        const req = userRequest(['device.view']);
        req.panelAccessPolicy.sections.devices.access = 'read';
        expect(requestHasPermission(req, 'device.edit')).toBe(false);
        req.method = 'GET';
        expect(requestHasPermission(req, 'device.view')).toBe(true);
    });
});
