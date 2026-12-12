/**
 * LAN registration poll secret — config must not leak by device_id alone.
 */
'use strict';

const crypto = require('crypto');
const request = require('supertest');
const { createTestApp } = require('./helpers');

const store = new Map();

const mockDb = {
    createPendingRegistration: jest.fn(async (data) => {
        const existing = [...store.values()].find((r) => r.device_id === data.device_id);
        if (existing && existing.status === 'approved') {
            return existing;
        }
        const id = existing ? existing.id : store.size + 1;
        const row = {
            id,
            device_id: data.device_id,
            hostname: data.hostname || '',
            platform: data.platform || '',
            version: data.version || '',
            ip_address: data.ip_address || '',
            public_key: data.public_key || '',
            uuid: data.uuid || '',
            status: 'pending',
            status_secret_hash: data.status_secret_hash || null,
            rejected_reason: '',
            access_token: null,
            console_url: null,
            server_address: null,
            server_key: null,
            created_at: new Date().toISOString(),
            updated_at: new Date().toISOString(),
        };
        store.set(id, row);
        return { ...row };
    }),
    getPendingRegistrationByDeviceId: jest.fn(async (deviceId) => {
        const row = [...store.values()].find((r) => r.device_id === deviceId);
        return row ? { ...row } : null;
    }),
    consumePendingRegistrationConfig: jest.fn(async (id) => {
        const row = store.get(id);
        if (!row || row.status !== 'approved') return null;
        row.access_token = null;
        row.console_url = null;
        row.server_address = null;
        row.server_key = null;
        row.updated_at = new Date().toISOString();
        return { ...row };
    }),
    logAction: jest.fn().mockResolvedValue(undefined),
};

jest.mock('../services/database', () => mockDb);
jest.mock('../services/betterdeskApi', () => ({}));
jest.mock('../services/deviceGroupService', () => ({}));
jest.mock('../services/serverBackend', () => ({}));
jest.mock('../services/keyService', () => ({
    resolvePublicKey: jest.fn().mockResolvedValue('dGVzdC1wdWJrZXktMzJieXRlc19hYmNkZWY='),
}));
jest.mock('../services/deviceStatusPush', () => ({
    publishPanelEvent: jest.fn(),
}));

const registrationRoutes = require('../routes/registration.routes');

describe('Registration status secret', () => {
    let app;

    beforeEach(() => {
        store.clear();
        jest.clearAllMocks();
        app = createTestApp();
        app.use('/api/bd', registrationRoutes);
    });

    it('issues status_secret on register-request and hides config without it', async () => {
        const create = await request(app)
            .post('/api/bd/register-request')
            .send({ device_id: 'DEV-SEC-1', hostname: 'pc1' });
        expect(create.status).toBe(200);
        expect(create.body.status).toBe('pending');
        expect(create.body.status_secret).toMatch(/^[a-f0-9]{64}$/);

        const row = store.get(create.body.id);
        row.status = 'approved';
        row.console_url = 'https://panel.example';
        row.server_address = 'example:21116';
        row.server_key = 'pubkey';
        row.access_token = 'tokensecret';

        const leaked = await request(app)
            .get('/api/bd/register-status')
            .query({ device_id: 'DEV-SEC-1' });
        expect(leaked.status).toBe(200);
        expect(leaked.body.status).toBe('approved');
        expect(leaked.body.config).toBeUndefined();
        expect(JSON.stringify(leaked.body)).not.toContain('tokensecret');
        expect(JSON.stringify(leaked.body)).not.toContain('pubkey');
    });

    it('returns config once with matching secret then clears tokens', async () => {
        const create = await request(app)
            .post('/api/bd/register-request')
            .send({ device_id: 'DEV-SEC-2', hostname: 'pc2' });
        const secret = create.body.status_secret;
        const row = store.get(create.body.id);
        row.status = 'approved';
        row.console_url = 'https://panel.example';
        row.server_address = 'example:21116';
        row.server_key = 'pubkey';
        row.access_token = 'tokensecret';

        const first = await request(app)
            .get('/api/bd/register-status')
            .set('X-Registration-Secret', secret)
            .query({ device_id: 'DEV-SEC-2' });
        expect(first.body.config).toEqual({
            console_url: 'https://panel.example',
            server_address: 'example:21116',
            server_key: 'pubkey',
            access_token: 'tokensecret',
        });
        expect(mockDb.consumePendingRegistrationConfig).toHaveBeenCalledWith(create.body.id);

        const second = await request(app)
            .get('/api/bd/register-status')
            .set('X-Registration-Secret', secret)
            .query({ device_id: 'DEV-SEC-2' });
        expect(second.body.status).toBe('approved');
        expect(second.body.config).toBeUndefined();
    });

    it('rejects wrong status_secret', async () => {
        const create = await request(app)
            .post('/api/bd/register-request')
            .send({ device_id: 'DEV-SEC-3' });
        const row = store.get(create.body.id);
        row.status = 'approved';
        row.server_key = 'pubkey';
        row.access_token = 'tokensecret';

        const wrong = await request(app)
            .get('/api/bd/register-status')
            .set('X-Registration-Secret', crypto.randomBytes(32).toString('hex'))
            .query({ device_id: 'DEV-SEC-3' });
        expect(wrong.body.config).toBeUndefined();
    });

    it('ignores status_secret supplied in the query string', async () => {
        const create = await request(app)
            .post('/api/bd/register-request')
            .send({ device_id: 'DEV-SEC-4' });
        const secret = create.body.status_secret;
        const row = store.get(create.body.id);
        row.status = 'approved';
        row.server_key = 'pubkey';
        row.access_token = 'tokensecret';

        const res = await request(app)
            .get('/api/bd/register-status')
            .query({ device_id: 'DEV-SEC-4', status_secret: secret });
        expect(res.body.config).toBeUndefined();
    });
});
