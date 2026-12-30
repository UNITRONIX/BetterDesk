'use strict';

const betterdeskApi = require('../services/betterdeskApi');

describe('BetterDesk API panel-trust 401 normalization', () => {
    afterEach(() => jest.restoreAllMocks());

    it('turns a signed panel 401 into a non-logout 503 bridge error', () => {
        const error = {
            config: { headers: { 'X-BetterDesk-Panel': 'v1.statement.signature' } },
            response: { status: 401, data: { error: 'Invalid or missing credentials' } },
        };
        const normalized = betterdeskApi.normalizePanelTrustAuthError(error);
        expect(normalized.response.status).toBe(503);
        expect(normalized.response.data).toMatchObject({
            code: 'panel_trust_unavailable',
            error: expect.stringMatching(/PANEL_TRUST_SECRET/),
        });
    });

    it('supports AxiosHeaders .get() for the panel header', () => {
        const error = {
            config: { headers: { get: (name) => name === 'X-BetterDesk-Panel' ? 'signed' : null } },
            response: { status: 401, data: {} },
        };
        expect(betterdeskApi.normalizePanelTrustAuthError(error).response.status).toBe(503);
    });

    it('leaves ordinary 401 responses alone', () => {
        const plain = {
            config: { headers: { 'X-API-Key': 'key' } },
            response: { status: 401, data: { error: 'Invalid or missing credentials' } },
        };
        expect(betterdeskApi.normalizePanelTrustAuthError(plain).response.status).toBe(401);
        expect(betterdeskApi.normalizePanelTrustAuthError(plain).response.data)
            .toEqual({ error: 'Invalid or missing credentials' });
    });

    it('normalizes through the live axios response interceptor', async () => {
        const client = betterdeskApi.apiClient;
        const originalAdapter = client.defaults.adapter;
        client.defaults.adapter = async (config) => {
            const error = new Error('Request failed with status code 401');
            error.config = config;
            error.response = {
                status: 401,
                headers: {},
                config,
                data: { error: 'Invalid or missing credentials' },
            };
            throw error;
        };
        try {
            await expect(client.get('/panel/tickets/stats', {
                headers: { 'X-BetterDesk-Panel': 'v1.statement.signature' },
            })).rejects.toMatchObject({
                response: {
                    status: 503,
                    data: expect.objectContaining({ code: 'panel_trust_unavailable' }),
                },
            });
        } finally {
            client.defaults.adapter = originalAdapter;
        }
    });
});
