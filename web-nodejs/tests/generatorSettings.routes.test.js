'use strict';

const request = require('supertest');

jest.mock('../services/database', () => ({
    getSetting: jest.fn(),
    setSetting: jest.fn(),
    logAction: jest.fn(),
}));

jest.mock('../services/clientConfigHost', () => ({
    resolveRustDeskEndpoints: jest.fn(() => ({
        host: 'desk.example.test',
        relay: 'desk.example.test',
        api: 'https://desk.example.test',
    })),
    resolveClientFacingHost: jest.fn(() => 'desk.example.test'),
}));

const db = require('../services/database');
const { createTestApp, withAuth } = require('./helpers');
const generatorRoutes = require('../routes/generator.routes');

describe('Agent Generator settings API', () => {
    beforeEach(() => {
        jest.clearAllMocks();
        db.getSetting.mockResolvedValue(null);
        db.setSetting.mockResolvedValue(undefined);
        db.logAction.mockResolvedValue(undefined);
    });

    function makeApp() {
        const app = createTestApp();
        withAuth(app);
        app.use(generatorRoutes);
        return app;
    }

    it('returns defaults merged with saved settings', async () => {
        db.getSetting.mockResolvedValue(JSON.stringify({
            agent_name_suffix: 'Support',
            server_url: 'saved.example.test',
            api_url: 'https://saved.example.test',
            relay_url: 'relay.example.test',
            incoming_only: false,
        }));

        const res = await request(makeApp()).get('/api/generator/settings');

        expect(res.status).toBe(200);
        expect(res.body.success).toBe(true);
        expect(res.body.data.configured).toBe(true);
        expect(res.body.data.settings).toMatchObject({
            agent_name_suffix: 'Support',
            app_name: 'BetterDesk - Support',
            server_url: 'saved.example.test',
            api_url: 'https://saved.example.test',
            relay_url: 'relay.example.test',
            incoming_only: false,
            use_https: true,
        });
    });

    it('validates and persists settings, then records an audit entry', async () => {
        const payload = {
            agent_name_suffix: 'Helpdesk',
            server_url: 'panel.example.test',
            api_url: 'https://panel.example.test',
            relay_url: 'relay.example.test:21117',
            client_release: 'support-v1.5.2',
            incoming_only: true,
            ignored: 'not persisted',
        };

        const res = await request(makeApp()).put('/api/generator/settings').send(payload);

        expect(res.status).toBe(200);
        expect(res.body.success).toBe(true);
        expect(res.body.data.settings).toMatchObject({
            agent_name_suffix: 'Helpdesk',
            app_name: 'BetterDesk - Helpdesk',
            server_url: 'panel.example.test',
            api_url: 'https://panel.example.test',
            relay_url: 'relay.example.test:21117',
            rendezvous_server: 'panel.example.test',
            client_release: 'support-v1.5.2',
            incoming_only: true,
            use_https: true,
        });
        expect(res.body.data.settings).not.toHaveProperty('ignored');
        expect(db.setSetting).toHaveBeenCalledWith(
            'generator_agents_settings',
            expect.any(String)
        );
        const saved = JSON.parse(db.setSetting.mock.calls[0][1]);
        expect(saved.app_name).toBe('BetterDesk - Helpdesk');
        expect(db.logAction).toHaveBeenCalledWith(
            expect.anything(),
            'generator_settings_updated',
            expect.stringContaining('BetterDesk - Helpdesk'),
            expect.anything()
        );
    });

    it('rejects invalid connection settings without saving', async () => {
        const res = await request(makeApp()).put('/api/generator/settings').send({
            agent_name_suffix: 'bad/name',
            server_url: 'has spaces',
            api_url: 'not-a-url',
        });

        expect(res.status).toBe(400);
        expect(res.body.success).toBe(false);
        expect(db.setSetting).not.toHaveBeenCalled();
        expect(db.logAction).not.toHaveBeenCalled();
    });

    it('redirects legacy agent and generator pages to Agent Generator', async () => {
        const app = makeApp();
        const agents = await request(app).get('/agents');
        const generator = await request(app).get('/generator');
        expect(agents.status).toBe(301);
        expect(agents.headers.location).toBe('/client-builds');
        expect(generator.status).toBe(301);
        expect(generator.headers.location).toBe('/client-builds');
    });
});
