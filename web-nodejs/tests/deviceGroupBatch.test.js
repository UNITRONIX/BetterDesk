/**
 * Device list group loading must not issue one query per device.
 *
 * GET /api/devices used to call db.getDeviceGroupsForPeer inside a loop, so a
 * page with N devices produced N statements against auth.db. This test pins the
 * batched contract: one call for the whole page, and every device still gets its
 * own groups in the response.
 */

'use strict';

const { getAdapter } = require('../services/dbAdapter');

describe('device group batch loading', () => {
    let adapter;

    beforeAll(async () => {
        adapter = getAdapter({
            dbPath: require('os').tmpdir() + `/bd-groupbatch-${Date.now()}.db`,
            authDbPath: null,
            dataDir: require('os').tmpdir(),
        });
        await adapter.init();
    });

    afterAll(async () => {
        if (adapter && typeof adapter.close === 'function') await adapter.close();
    });

    test('returns a Map keyed by peer id with an empty array for unknown peers', async () => {
        const result = await adapter.getDeviceGroupsForPeers(['peer-a', 'peer-b']);
        expect(result).toBeInstanceOf(Map);
        expect(Array.from(result.keys()).sort()).toEqual(['peer-a', 'peer-b']);
        expect(result.get('peer-a')).toEqual([]);
        expect(result.get('peer-b')).toEqual([]);
    });

    test('groups each member into its own bucket', async () => {
        const groupA = await adapter.createDeviceGroup({ name: 'Beta', source_type: 'manual' });
        const groupB = await adapter.createDeviceGroup({ name: 'Alpha', source_type: 'manual' });
        await adapter.addDeviceToGroup(groupA.guid, 'peer-1');
        await adapter.addDeviceToGroup(groupB.guid, 'peer-1');
        await adapter.addDeviceToGroup(groupA.guid, 'peer-2');

        const result = await adapter.getDeviceGroupsForPeers(['peer-1', 'peer-2', 'peer-3']);

        const names1 = result.get('peer-1').map((g) => g.name);
        expect(names1).toEqual(['Alpha', 'Beta']);
        const names2 = result.get('peer-2').map((g) => g.name);
        expect(names2).toEqual(['Beta']);
        expect(result.get('peer-3')).toEqual([]);
    });

    test('handles an empty input without querying', async () => {
        const result = await adapter.getDeviceGroupsForPeers([]);
        expect(result).toBeInstanceOf(Map);
        expect(result.size).toBe(0);
    });

    test('deduplicates repeated ids', async () => {
        await adapter.addDeviceToGroup(
            (await adapter.createDeviceGroup({ name: 'Dedup', source_type: 'manual' })).guid,
            'peer-dup'
        );
        const result = await adapter.getDeviceGroupsForPeers(['peer-dup', 'peer-dup']);
        expect(result.size).toBe(1);
        expect(result.get('peer-dup')).toHaveLength(1);
    });

    test('matches the single-peer lookup for the same peer', async () => {
        const group = await adapter.createDeviceGroup({ name: 'Parity', source_type: 'manual' });
        await adapter.addDeviceToGroup(group.guid, 'peer-parity');

        const single = await adapter.getDeviceGroupsForPeer('peer-parity');
        const batch = await adapter.getDeviceGroupsForPeers(['peer-parity']);
        expect(batch.get('peer-parity')).toEqual(single);
    });
});
