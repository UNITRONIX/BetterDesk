'use strict';

const betterdeskApi = require('../services/betterdeskApi');

describe('BetterDesk database status API helper', () => {
    afterEach(() => jest.restoreAllMocks());

    it('exports and proxies the Go database status endpoint', async () => {
        const status = {
            engine: 'sqlite',
            activeDevices: 10,
            limit: 10,
            migrationRequired: true,
            migrationAvailable: true,
        };
        const getSpy = jest.spyOn(betterdeskApi.apiClient, 'get').mockResolvedValue({ data: status });

        await expect(betterdeskApi.getDatabaseStatus()).resolves.toEqual({
            success: true,
            data: status,
        });
        expect(getSpy).toHaveBeenCalledWith('/system/database-status');
    });
});
