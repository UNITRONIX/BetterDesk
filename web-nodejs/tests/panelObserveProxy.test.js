'use strict';

const mockApi = {
    listPanelNetworkTargets: jest.fn(),
    listPanelDlpPolicies: jest.fn(),
    createPanelDlpPolicy: jest.fn(),
};

jest.mock('../services/betterdeskApi', () => mockApi);
jest.mock('../services/panelTrust', () => ({
    panelTrustEnabled: () => false,
    identityFromRequest: () => null,
    panelTrustHeaders: () => ({}),
}));

const network = require('../services/panelNetwork');
const dataguard = require('../services/panelDataGuard');

describe('panel network and dataguard owners', () => {
    const original = {
        BACKEND_PANEL_NETWORK: process.env.BACKEND_PANEL_NETWORK,
        BACKEND_PANEL_DATAGUARD: process.env.BACKEND_PANEL_DATAGUARD,
    };

    afterEach(() => {
        jest.clearAllMocks();
        for (const [key, value] of Object.entries(original)) {
            if (value === undefined) delete process.env[key];
            else process.env[key] = value;
        }
    });

    it('defaults both domains to Go and rolls one back to Node', () => {
        delete process.env.BACKEND_PANEL_NETWORK;
        delete process.env.BACKEND_PANEL_DATAGUARD;
        expect(network.useGo()).toBe(true);
        expect(dataguard.useGo()).toBe(true);
        process.env.BACKEND_PANEL_DATAGUARD = 'node';
        expect(dataguard.useGo()).toBe(false);
        expect(network.useGo()).toBe(true);
    });

    it('falls back when Go has not learned the route yet', async () => {
        mockApi.listPanelNetworkTargets.mockResolvedValue({ success: false, status: 404, error: 'missing' });
        expect(await network.listFromGo({})).toBeNull();
    });

    it('does not fall back on a permission denial', async () => {
        mockApi.createPanelDlpPolicy.mockResolvedValue({ success: false, status: 403, error: 'Insufficient permissions' });
        await expect(dataguard.createPolicyFromGo({ name: 'Block' })).rejects.toMatchObject({
            status: 403,
            fromGo: true,
        });
    });
});
