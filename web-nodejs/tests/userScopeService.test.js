/**
 * User scope — peer grant sync fail-closed behaviour (Issue #380 follow-up)
 */

const userScopeService = require('../services/userScopeService');
const deviceGroupService = require('../services/deviceGroupService');

describe('userScopeService peer grants', () => {
    it('syncUserPeerGrants persists normalized peer ids', async () => {
        const db = {
            setUserPeerGrants: jest.fn().mockResolvedValue(['a', 'b']),
            getPeerById: jest.fn().mockResolvedValue({ id: 'a' }),
        };

        const result = await userScopeService.syncUserPeerGrants(db, 7, [' a ', 'b', 'a', '']);

        expect(db.setUserPeerGrants).toHaveBeenCalledWith(7, ['a', 'b']);
        expect(result).toEqual(['a', 'b']);
    });

    it('syncUserPeerGrants fails closed when setter is missing', async () => {
        await expect(userScopeService.syncUserPeerGrants({}, 7, ['123']))
            .rejects.toMatchObject({
                code: 'PEER_GRANTS_UNAVAILABLE',
                status: 500,
            });
    });

    it('getUserPeerGrantIds soft-fails to [] when getter is missing', async () => {
        const spy = jest.spyOn(console, 'error').mockImplementation(() => {});
        await expect(userScopeService.getUserPeerGrantIds({}, 7)).resolves.toEqual([]);
        expect(spy).toHaveBeenCalled();
        spy.mockRestore();
    });

    it('warnUnknownPeerIds never throws and logs unknown devices', async () => {
        const warn = jest.spyOn(console, 'warn').mockImplementation(() => {});
        const db = {
            getPeerById: jest.fn()
                .mockResolvedValueOnce({ id: '1' })
                .mockResolvedValueOnce(null),
        };

        await expect(userScopeService.warnUnknownPeerIds(db, ['1', 'missing'])).resolves.toBeUndefined();
        expect(warn).toHaveBeenCalledWith(
            '[userScope] peer grant references unknown device id:',
            'missing'
        );
        warn.mockRestore();
    });
});

describe('userScopeService.countEffectiveScope', () => {
    afterEach(() => {
        jest.restoreAllMocks();
    });

    it('counts every device when scope is unrestricted', async () => {
        jest.spyOn(deviceGroupService, 'getDeviceScopeForUser').mockResolvedValue(null);
        const devices = [{ id: 'a' }, { id: 'b' }, { id: 'c' }];

        await expect(userScopeService.countEffectiveScope({}, { id: 1 }, devices))
            .resolves.toEqual({ count: 3, restricted: false });
    });

    it('counts the restricted scope set', async () => {
        jest.spyOn(deviceGroupService, 'getDeviceScopeForUser').mockResolvedValue(new Set(['a', 'b']));

        await expect(userScopeService.countEffectiveScope({}, { id: 2 }, [{ id: 'a' }, { id: 'b' }, { id: 'c' }]))
            .resolves.toEqual({ count: 2, restricted: true });
    });

    it('treats a missing device list as zero when unrestricted', async () => {
        jest.spyOn(deviceGroupService, 'getDeviceScopeForUser').mockResolvedValue(null);

        await expect(userScopeService.countEffectiveScope({}, { id: 1 }, null))
            .resolves.toEqual({ count: 0, restricted: false });
    });
});
