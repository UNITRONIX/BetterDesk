'use strict';

/**
 * Outgoing mail must carry the operator's branding (name, colour, logo) rather
 * than a hard-coded product name. The branding lookup is stubbed so the test
 * does not depend on a live branding store.
 */

jest.mock('../services/brandingService', () => ({
    getBranding: jest.fn(),
}));

jest.mock('../services/dbAdapter', () => ({
    getAdapter: () => ({
        getSetting: jest.fn().mockResolvedValue(null),
        setSetting: jest.fn().mockResolvedValue(undefined),
    }),
}));

const brandingService = require('../services/brandingService');
const emailService = require('../services/emailService');

describe('getMailBranding', () => {
    test('uses the configured product name and accent colour', () => {
        brandingService.getBranding.mockReturnValue({
            appName: 'AcmeDesk',
            colors: { primary: '#ff6600' },
            logoType: 'text',
            logoUrl: '',
            footerText: 'support@acme.test',
        });
        const brand = emailService.getMailBranding();
        expect(brand.appName).toBe('AcmeDesk');
        expect(brand.accentColor).toBe('#ff6600');
        expect(brand.footerText).toBe('support@acme.test');
    });

    test('turns a relative logo path into an absolute URL', () => {
        brandingService.getBranding.mockReturnValue({
            appName: 'AcmeDesk',
            logoType: 'image',
            logoUrl: '/branding/logo.png',
        });
        const brand = emailService.getMailBranding();
        expect(brand.logoUrl).toMatch(/^https?:\/\/.+\/branding\/logo\.png$/);
    });

    test('rejects a colour that is not a CSS hex value', () => {
        brandingService.getBranding.mockReturnValue({
            appName: 'AcmeDesk',
            colors: { primary: 'url(javascript:alert(1))' },
        });
        const brand = emailService.getMailBranding();
        expect(brand.accentColor).toBe('#2563eb');
    });

    test('falls back to BetterDesk when branding throws', () => {
        brandingService.getBranding.mockImplementation(() => {
            throw new Error('no db');
        });
        const brand = emailService.getMailBranding();
        expect(brand.appName).toBe('BetterDesk');
        expect(brand.accentColor).toBe('#2563eb');
    });
});
