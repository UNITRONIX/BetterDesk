'use strict';

const mockApi = {
    getBranding: jest.fn(),
    saveBranding: jest.fn(),
};
const mockBrandingService = {
    flattenAppearanceInput: jest.fn((input) => input?.appearance || input || {}),
    saveBranding: jest.fn().mockResolvedValue(undefined),
    resetBranding: jest.fn().mockResolvedValue(undefined),
    getBranding: jest.fn(() => ({ appName: 'LocalDesk', colors: {} })),
    getBrandingRevision: jest.fn(() => 'local-rev'),
};
const mockPanelTrust = {
    panelTrustEnabled: jest.fn(() => false),
    identityFromRequest: jest.fn(),
    panelTrustHeaders: jest.fn(() => ({})),
};

jest.mock('../services/betterdeskApi', () => mockApi);
jest.mock('../services/brandingService', () => mockBrandingService);
jest.mock('../services/panelTrust', () => mockPanelTrust);

const panelBranding = require('../services/panelBranding');

describe('panel branding owner and proxy', () => {
    const originalOwner = process.env.BACKEND_PANEL_BRANDING;

    afterEach(() => {
        jest.clearAllMocks();
        if (originalOwner === undefined) delete process.env.BACKEND_PANEL_BRANDING;
        else process.env.BACKEND_PANEL_BRANDING = originalOwner;
    });

    it('defaults to Go and supports the Node rollback switch', () => {
        delete process.env.BACKEND_PANEL_BRANDING;
        expect(panelBranding.panelBrandingOwner()).toBe('go');
        expect(panelBranding.writesGoToGo()).toBe(true);

        process.env.BACKEND_PANEL_BRANDING = 'node';
        expect(panelBranding.panelBrandingOwner()).toBe('node');
        expect(panelBranding.writesGoToGo()).toBe(false);
    });

    it('projects only client-facing settings supported by Go', () => {
        expect(panelBranding.toGoBranding({
            appName: 'Ops Desk',
            colors: { accentBlue: '#123456', textPrimary: '#eeeeee' },
            logoUrl: 'https://example.test/logo.png',
            customCss: '.local-only { color: red }',
        })).toEqual({
            company_name: 'Ops Desk',
            colors: { accentBlue: '#123456', textPrimary: '#eeeeee' },
            accent_color: '#123456',
            logo: { url: 'https://example.test/logo.png' },
        });
    });

    it('merges Go client-facing values into the local appearance model', () => {
        const merged = panelBranding.mergeGoBranding(
            { appName: 'LocalDesk', colors: { textPrimary: '#fff' } },
            { company_name: 'Client Desk', accent_color: '#abcdef', colors: { accentGreen: '#00ff00' } }
        );
        expect(merged).toMatchObject({
            appName: 'Client Desk',
            colors: {
                textPrimary: '#fff',
                accentBlue: '#abcdef',
                accentGreen: '#00ff00',
            },
        });
    });

    it('uses Go first, keeping Node branding as the console renderer/cache', async () => {
        mockApi.saveBranding.mockResolvedValue({
            success: true,
            data: { revision: '2', branding: { company_name: 'Ops Desk' } },
        });
        await panelBranding.saveBranding({ appName: 'Ops Desk' }, { session: { user: { username: 'admin', role: 'admin' } } });

        expect(mockApi.saveBranding).toHaveBeenCalledWith(
            { company_name: 'Ops Desk' },
            undefined
        );
        expect(mockBrandingService.saveBranding).toHaveBeenCalledWith({ appName: 'Ops Desk' });
    });

    it('falls back to Node only for unavailable Go APIs and surfaces real refusals', async () => {
        mockApi.saveBranding.mockResolvedValueOnce({ success: false, error: 'missing', status: 404 });
        await expect(panelBranding.saveBranding({ appName: 'Fallback' })).resolves.toMatchObject({
            goUnavailable: true,
        });
        expect(mockBrandingService.saveBranding).toHaveBeenCalledTimes(1);

        mockApi.saveBranding.mockResolvedValueOnce({ success: false, error: 'permission denied', status: 403 });
        await expect(panelBranding.saveBranding({ appName: 'Denied' })).rejects.toMatchObject({
            status: 403,
            fromGo: true,
        });
        expect(mockBrandingService.saveBranding).toHaveBeenCalledTimes(1);
    });

    it('keeps branding entirely in Node when rollback is selected', async () => {
        process.env.BACKEND_PANEL_BRANDING = 'node';
        await panelBranding.saveBranding({ customCss: 'body { color: red; }' });
        expect(mockApi.saveBranding).not.toHaveBeenCalled();
        expect(mockBrandingService.saveBranding).toHaveBeenCalledWith({ customCss: 'body { color: red; }' });
    });

    it('proxies the client-branding API to Go and falls back to Node on rollback', async () => {
        const remote = { company_name: 'Client Desk', revision: '7' };
        mockApi.getBranding.mockResolvedValue({ success: true, data: remote });
        await expect(panelBranding.loadClientBranding()).resolves.toEqual(remote);

        process.env.BACKEND_PANEL_BRANDING = 'node';
        await panelBranding.saveClientBranding({ company_name: 'Local Desk', accent_color: '#123456' });
        expect(mockApi.saveBranding).not.toHaveBeenCalled();
        expect(mockBrandingService.saveBranding).toHaveBeenCalledWith({
            appName: 'Local Desk',
            colors: { accentBlue: '#123456' },
        });
    });
});
