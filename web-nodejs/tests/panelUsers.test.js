'use strict';

const mockApi = {
    listPanelUsers: jest.fn(),
    createPanelUser: jest.fn(),
    updatePanelUser: jest.fn(),
    deletePanelUser: jest.fn(),
};

jest.mock('../services/betterdeskApi', () => mockApi);

const panelUsers = require('../services/panelUsers');

describe('panel users owner', () => {
    const originalOwner = process.env.BACKEND_PANEL_USERS;
    const originalTrustSecret = process.env.PANEL_TRUST_SECRET;

    afterEach(() => {
        jest.clearAllMocks();
        if (originalOwner === undefined) delete process.env.BACKEND_PANEL_USERS;
        else process.env.BACKEND_PANEL_USERS = originalOwner;
        if (originalTrustSecret === undefined) delete process.env.PANEL_TRUST_SECRET;
        else process.env.PANEL_TRUST_SECRET = originalTrustSecret;
    });

    it('defaults to Go and honours the Node rollback switch', () => {
        delete process.env.BACKEND_PANEL_USERS;
        expect(panelUsers.panelUsersOwner()).toBe('go');
        expect(panelUsers.writesGoToGo()).toBe(true);

        process.env.BACKEND_PANEL_USERS = 'node';
        expect(panelUsers.panelUsersOwner()).toBe('node');
        expect(panelUsers.writesGoToGo()).toBe(false);
    });

    it('treats unknown owner values as Go', () => {
        process.env.BACKEND_PANEL_USERS = 'sqlite';
        expect(panelUsers.panelUsersOwner()).toBe('go');
    });

    it('falls back for missing endpoints and unavailable statuses only', () => {
        [404, 501, 503].forEach((status) => {
            expect(panelUsers.isUnavailable({ status })).toBe(true);
        });
        expect(panelUsers.isUnavailable({ error: 'connect ECONNREFUSED 127.0.0.1:21114' })).toBe(true);
        [400, 401, 403, 409, 422].forEach((status) => {
            expect(panelUsers.isUnavailable({ status })).toBe(false);
        });
    });

    it('sends the original plaintext password to Go for its single hash', async () => {
        const user = { id: 8, username: 'operator1', role: 'viewer' };
        mockApi.createPanelUser.mockResolvedValue({ success: true, data: user });

        expect(await panelUsers.createUserInGo({
            username: 'operator1',
            password: 'StrongPass123!',
            role: 'viewer',
        })).toEqual(user);
        expect(mockApi.createPanelUser).toHaveBeenCalledWith(
            { username: 'operator1', password: 'StrongPass123!', role: 'viewer' },
            undefined
        );
    });

    it('resolves Go ids by username and signs user writes when panel trust is enabled', async () => {
        process.env.PANEL_TRUST_SECRET = 'test-panel-trust-secret';
        const req = { session: { user: { username: 'admin', role: 'super_admin' } } };
        mockApi.listPanelUsers.mockResolvedValue({
            success: true,
            data: [{ id: 81, username: 'Operator1', role: 'viewer' }],
        });
        mockApi.updatePanelUser.mockResolvedValue({ success: true, data: { status: 'updated' } });

        await expect(panelUsers.updateUserInGo('operator1', { role: 'operator' }, req))
            .resolves.toEqual({ status: 'updated' });
        expect(mockApi.updatePanelUser).toHaveBeenCalledWith(
            81,
            { role: 'operator' },
            expect.objectContaining({ headers: expect.objectContaining({
                'X-BetterDesk-Panel': expect.any(String),
            }) })
        );
    });

    it('returns null for unavailable Go APIs and never retries real refusals', async () => {
        mockApi.createPanelUser.mockResolvedValueOnce({ success: false, error: 'old server', status: 404 });
        expect(await panelUsers.createUserInGo({ username: 'x', password: 'x' })).toBeNull();

        mockApi.createPanelUser.mockResolvedValueOnce({ success: false, error: 'permission denied', status: 403 });
        await expect(panelUsers.createUserInGo({ username: 'x', password: 'x' }))
            .rejects.toMatchObject({ status: 403, fromGo: true });

        mockApi.createPanelUser.mockResolvedValueOnce({ success: false, error: 'invalid role', status: 400 });
        await expect(panelUsers.createUserInGo({ username: 'x', password: 'x' }))
            .rejects.toMatchObject({ status: 400, fromGo: true });
    });
});
