describe('clusterLease', () => {
    const ORIGINAL_ENV = process.env;

    beforeEach(() => {
        jest.resetModules();
        process.env = { ...ORIGINAL_ENV };
    });

    afterAll(() => {
        process.env = ORIGINAL_ENV;
    });

    function loadWith(dbType, adapter) {
        jest.doMock('../services/dbAdapter', () => ({
            DB_TYPE: dbType,
            getAdapter: () => adapter,
        }));
        return require('../services/clusterLease');
    }

    test('SQLite single-instance always holds the lease', async () => {
        const adapter = {};
        const lease = loadWith('sqlite', adapter);
        await expect(lease.acquire('node-alerts')).resolves.toBe(true);
        await expect(lease.runIfLeader('node-alerts', async () => 42)).resolves.toBe(42);
        await expect(lease.release('node-alerts')).resolves.toBe(false);
    });

    test('PostgreSQL uses the shared cluster_leases table', async () => {
        const adapter = {
            clusterLeaseAcquire: jest.fn(),
            clusterLeaseRelease: jest.fn(),
            clusterLeaseGet: jest.fn(),
        };
        process.env.INSTANCE_ID = 'node-alpha';
        const lease = loadWith('postgres', adapter);
        adapter.clusterLeaseAcquire.mockResolvedValueOnce(3);
        await expect(lease.acquire('node-alerts')).resolves.toBe(true);
        expect(adapter.clusterLeaseAcquire).toHaveBeenCalledWith('node-alerts', 'node-alpha', 15);

        adapter.clusterLeaseAcquire.mockResolvedValueOnce(null);
        const fn = jest.fn();
        await expect(lease.runIfLeader('node-backup', fn)).resolves.toEqual({ skipped: true, reason: 'not_leader' });
        expect(fn).not.toHaveBeenCalled();

        adapter.clusterLeaseAcquire.mockResolvedValueOnce(4);
        await expect(lease.runIfLeader('node-backup', async () => 'ran')).resolves.toBe('ran');

        adapter.clusterLeaseRelease.mockResolvedValueOnce(true);
        await expect(lease.release('node-backup')).resolves.toBe(true);
        expect(adapter.clusterLeaseRelease).toHaveBeenCalledWith('node-backup', 'node-alpha');
    });

    test('PostgreSQL fails closed when lease acquisition errors', async () => {
        const adapter = {
            clusterLeaseAcquire: jest.fn().mockRejectedValue(new Error('relation missing')),
        };
        const lease = loadWith('postgres', adapter);
        const warn = jest.spyOn(console, 'warn').mockImplementation(() => {});
        await expect(lease.acquire('node-alerts')).resolves.toBe(false);
        expect(warn).toHaveBeenCalled();
        warn.mockRestore();
    });

    test('owner id falls back to a stable host/pod identifier without INSTANCE_ID', () => {
        delete process.env.INSTANCE_ID;
        const lease = loadWith('postgres', {});
        const owner = lease.ownerInstanceId();
        expect(owner).toMatch(/^node-/);
        expect(owner.length).toBeLessThanOrEqual(64);
        expect(lease.leaseTtlSeconds()).toBe(15);
        process.env.CLUSTER_LEASE_TTL = '30';
        expect(lease.leaseTtlSeconds()).toBe(30);
        process.env.CLUSTER_LEASE_TTL = 'bogus';
        expect(lease.leaseTtlSeconds()).toBe(15);
    });

    test('startAlertEngine only runs periodic check while holding the lease', async () => {
        jest.useFakeTimers();
        const gate = jest.fn().mockResolvedValue(false);
        const adapter = {
            getAlertRules: jest.fn().mockResolvedValue([]),
            getAllPeers: jest.fn().mockResolvedValue([]),
        };
        jest.doMock('../services/dbAdapter', () => ({
            DB_TYPE: 'postgres',
            getAdapter: () => adapter,
        }));
        const engine = require('../services/alertRulesEngine');
        const log = jest.spyOn(console, 'log').mockImplementation(() => {});
        engine.startAlertEngine(60000, { gate, leaseName: 'node-alerts' });
        await jest.advanceTimersByTimeAsync(16000);
        expect(gate).toHaveBeenCalledWith('node-alerts');
        expect(adapter.getAlertRules).not.toHaveBeenCalled();
        gate.mockResolvedValue(true);
        await jest.advanceTimersByTimeAsync(60000);
        expect(adapter.getAlertRules).toHaveBeenCalled();
        engine.stopAlertEngine();
        log.mockRestore();
        jest.useRealTimers();
    });
});
