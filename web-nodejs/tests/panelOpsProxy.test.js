'use strict';

const mockApi = {
    listPanelActivity: jest.fn(),
    getPanelActivityDevice: jest.fn(),
    getPanelActivityTop: jest.fn(),
    listPanelAlertRules: jest.fn(),
    createPanelAlertRule: jest.fn(),
    listPanelAlertHistory: jest.fn(),
    listPanelSavedReports: jest.fn(),
};

jest.mock('../services/betterdeskApi', () => mockApi);
jest.mock('../services/panelTrust', () => ({
    panelTrustEnabled: () => false,
    identityFromRequest: () => null,
    panelTrustHeaders: () => ({}),
}));

const proxy = require('../services/panelOpsProxy');
const activity = require('../services/panelActivity');
const automation = require('../services/panelAutomation');
const reports = require('../services/panelReports');

describe('P5 panel operations proxies', () => {
    const original = {
        activity: process.env.BACKEND_PANEL_ACTIVITY,
        automation: process.env.BACKEND_PANEL_AUTOMATION,
        reports: process.env.BACKEND_PANEL_REPORTS,
    };

    afterEach(() => {
        jest.clearAllMocks();
        for (const [domain, value] of Object.entries(original)) {
            const key = `BACKEND_PANEL_${domain.toUpperCase()}`;
            if (value === undefined) delete process.env[key];
            else process.env[key] = value;
        }
    });

    it('defaults the moved domains to Go and supports individual Node rollback switches', () => {
        delete process.env.BACKEND_PANEL_ACTIVITY;
        delete process.env.BACKEND_PANEL_AUTOMATION;
        delete process.env.BACKEND_PANEL_REPORTS;
        expect(activity.useGo()).toBe(true);
        expect(automation.useGo()).toBe(true);
        expect(reports.useGo()).toBe(true);

        process.env.BACKEND_PANEL_AUTOMATION = 'node';
        expect(automation.useGo()).toBe(false);
        expect(activity.useGo()).toBe(true);
    });

    it.each([404, 501, 503])('allows legacy fallback for a Go endpoint response %s', async (status) => {
        mockApi.listPanelActivity.mockResolvedValue({
            success: false, error: 'Go endpoint unavailable', status,
        });
        expect(await activity.listFromGo({})).toBeNull();
    });

    it('does not fallback through a permission denial', async () => {
        mockApi.createPanelAlertRule.mockResolvedValue({
            success: false, error: 'Insufficient permissions', status: 403,
        });
        await expect(automation.createRuleInGo({ name: 'High CPU' })).rejects.toMatchObject({
            message: 'Insufficient permissions',
            status: 403,
            fromGo: true,
        });
    });

    it('treats a successful Go response as the authoritative owner', async () => {
        const data = { summaries: [], total: 0 };
        mockApi.listPanelActivity.mockResolvedValue({ success: true, data });
        expect(await activity.listFromGo({ from: '2026-01-01' })).toBe(data);
        expect(mockApi.listPanelActivity).toHaveBeenCalledTimes(1);
    });

    it('classifies only the documented fallback statuses as unavailable', () => {
        for (const status of [404, 501, 503]) {
            expect(proxy.isUnavailable({ status })).toBe(true);
        }
        expect(proxy.isUnavailable({ status: 403 })).toBe(false);
        expect(proxy.isUnavailable({ status: 500 })).toBe(false);
    });
});
