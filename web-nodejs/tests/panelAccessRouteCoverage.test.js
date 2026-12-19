'use strict';

const { panelAccessGuard, findRule } = require('../middleware/panelAccess');
function run(path, role = 'admin', method = 'GET', access = 'write') {
    const req = { path, method, session: { userId: 1, user: { role } }, panelAccessPolicy: { sections: { users: { access }, tickets: { access }, devices: { access }, settings: { access }, system: { access } } } };
    const res = { status: jest.fn().mockReturnThis(), json: jest.fn(), render: jest.fn() };
    const next = jest.fn(); panelAccessGuard(req, res, next); return { res, next };
}
describe('default-deny panel route coverage', () => {
    test.each(['/unknown', '/api/unknown', '/api/panel/unknown'])('denies unmapped %s even for admin', path => {
        const { res, next } = run(path); expect(res.status).toHaveBeenCalledWith(403); expect(next).not.toHaveBeenCalled();
    });
    test.each(['helpdesk', 'pro', 'invalid'])('rejects %s on console endpoints', role => {
        for (const path of ['/users', '/api/users', '/api/panel/helpdesk-accounts', '/api/auth/verify']) {
            const { res, next } = run(path, role); expect(res.status).toHaveBeenCalledWith(403); expect(next).not.toHaveBeenCalled();
        }
    });
    test('maps company accounts to users and enforces read versus write', () => {
        expect(findRule('/api/panel/helpdesk-accounts/1')).toMatchObject({ section: 'users' });
        expect(run('/api/panel/helpdesk-accounts', 'user', 'GET', 'read').next).toHaveBeenCalled();
        expect(run('/api/panel/helpdesk-accounts', 'user', 'POST', 'read').res.status).toHaveBeenCalledWith(403);
    });
    test.each(['/login', '/health', '/api/auth/oidc/status', '/api/i18n/languages'])('keeps public route %s', path => {
        expect(run(path).next).toHaveBeenCalled();
    });
    test('classifies every full API registration outside delegated device endpoints', () => {
        const fs = require('fs'); const path = require('path');
        const { PUBLIC_ENDPOINTS, SESSION_ENDPOINTS, PUBLIC_READ_PATTERNS } = require('../middleware/panelAccess');
        const directory = path.join(__dirname, '..', 'routes');
        const missing = [];
        for (const name of fs.readdirSync(directory).filter(name => name.endsWith('.routes.js') && name !== 'rustdesk-api.routes.js')) {
            const source = fs.readFileSync(path.join(directory, name), 'utf8');
            for (const match of source.matchAll(/router\.(get|post|put|delete|patch)\(\s*['"]([^'"]+)['"]/g)) {
                const [ , method, route ] = match;
                if (!route.startsWith('/api/') || route.startsWith('/api/bd/')) continue;
                const endpoint = `${method.toUpperCase()} ${route}`;
                if (!findRule(route) && !PUBLIC_ENDPOINTS.has(endpoint) && !SESSION_ENDPOINTS.has(endpoint) && !(method === 'get' && PUBLIC_READ_PATTERNS.some(pattern => pattern.test(route)))) missing.push(`${name}: ${endpoint}`);
            }
        }
        expect(missing).toEqual([]);
    });
    test('maps panel aliases without granting unknown routes', () => {
        expect(findRule('/api/panel/scaling/status')).toMatchObject({ section: 'scaling' });
        expect(findRule('/api/panel/fleet/tasks')).toMatchObject({ section: 'fleet' });
        expect(findRule('/api/panel/not-registered')).toBeNull();
    });
});
