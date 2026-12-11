'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const express = require('express');
const request = require('supertest');
const nacl = require('tweetnacl');

const TEST_SEED = Buffer.alloc(32, 21).toString('base64');
const TEST_PUBLIC_KEY = Buffer.from(
    nacl.sign.keyPair.fromSeed(new Uint8Array(Buffer.from(TEST_SEED, 'base64'))).publicKey
).toString('base64');

/**
 * Mounts the Quick Support router with a stubbed auth layer, so the test covers
 * route behaviour (validation, status codes, public access) rather than the
 * panel's session machinery.
 */
function buildApp({ authenticated = true } = {}) {
    const routerPath = require.resolve('../routes/quick-support.routes');
    delete require.cache[routerPath];

    const authPath = require.resolve('../middleware/auth');
    const rateLimiterPath = require.resolve('../middleware/rateLimiter');

    jest.doMock(authPath, () => ({
        requireAuth: (req, res, next) => {
            if (!authenticated) return res.status(401).json({ success: false, error: 'unauthorized' });
            req.session = req.session || {};
            req.session.userId = 1;
            return next();
        },
        requirePermission: () => (req, res, next) => next(),
    }));
    jest.doMock(rateLimiterPath, () => ({
        fileAccessLimiter: (req, res, next) => next(),
    }));

    const router = require('../routes/quick-support.routes');

    const app = express();
    app.use(express.json({ limit: '2mb' }));
    app.use((req, res, next) => {
        req.t = (key) => key;
        next();
    });
    app.set('views', path.join(__dirname, '..', 'views'));
    app.set('view engine', 'ejs');
    app.use(router);
    return app;
}

describe('quick-support routes', () => {
    let tempDir;
    let adapter;

    beforeEach(async () => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-qs-routes-'));
        process.env.DATA_DIR = path.join(tempDir, 'data');
        process.env.DB_PATH = path.join(tempDir, 'db_v2.sqlite3');
        process.env.DB_TYPE = 'sqlite';
        process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_SEED = TEST_SEED;
        process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_PUBLIC_KEY = TEST_PUBLIC_KEY;
        jest.resetModules();

        const { getAdapter } = require('../services/dbAdapter');
        adapter = getAdapter();
        await adapter.init();
    });

    afterEach(async () => {
        if (adapter) await adapter.close();
        adapter = null;
        jest.dontMock(require.resolve('../middleware/auth'));
        jest.dontMock(require.resolve('../middleware/rateLimiter'));
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
        delete process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_SEED;
        delete process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_PUBLIC_KEY;
        jest.resetModules();
        fs.rmSync(tempDir, { recursive: true, force: true });
    });

    const validBody = {
        name: 'ACME Support',
        client_tag: 'support-v1.5.2',
        connection: {
            server_host: 'desk.example.com',
            use_https: true,
            api_port: '443',
            public_key: 'SERVERKEY',
        },
    };

    test('signing status reports readiness without leaking the seed', async () => {
        const app = buildApp();
        const res = await request(app).get('/api/quick-support/signing').expect(200);

        expect(res.body.data.ready).toBe(true);
        expect(res.body.data.public_key).toBe(TEST_PUBLIC_KEY);
        const serialized = JSON.stringify(res.body);
        expect(serialized).not.toContain(TEST_SEED);
        expect(serialized).not.toContain('seed_source');
    });

    test('creates an agent and returns it without the signed profile', async () => {
        const app = buildApp();
        const res = await request(app).post('/api/quick-support/agents').send(validBody).expect(201);

        expect(res.body.success).toBe(true);
        expect(res.body.data.agent.client_version).toBe('1.5.2');
        expect(res.body.data.agent.agent_version).toBe('1.5.2+rev1');
        expect(res.body.data.agent.profile_signed).toBeUndefined();
    });

    test('rejects an invalid client tag with a machine-readable code', async () => {
        const app = buildApp();
        const res = await request(app)
            .post('/api/quick-support/agents')
            .send({ ...validBody, client_tag: '3.6.45' })
            .expect(400);

        expect(res.body.success).toBe(false);
        expect(res.body.code).toBe('client_tag_invalid');
    });

    test('reports connection field errors', async () => {
        const app = buildApp();
        const res = await request(app)
            .post('/api/quick-support/agents')
            .send({ ...validBody, connection: { server_host: '', public_key: '' } })
            .expect(400);

        expect(res.body.code).toBe('connection_invalid');
        expect(res.body.details).toEqual(
            expect.arrayContaining(['server_host_required', 'public_key_required'])
        );
    });

    test('lists agents after creation', async () => {
        const app = buildApp();
        await request(app).post('/api/quick-support/agents').send(validBody).expect(201);

        const res = await request(app).get('/api/quick-support/agents').expect(200);
        expect(res.body.data.agents).toHaveLength(1);
        expect(res.body.data.agents[0].name).toBe('ACME Support');
    });

    test('serves the signed profile publicly for an active agent', async () => {
        const app = buildApp();
        const created = await request(app).post('/api/quick-support/agents').send(validBody).expect(201);
        const agentId = created.body.data.agent.agent_id;

        const res = await request(app).get(`/qs/${agentId}/profile`).expect(200);
        // A release client must be able to verify what the server hands out.
        const profileLib = require('../lib/agentProfile');
        expect(profileLib.verifyProfile(res.text, TEST_PUBLIC_KEY).valid).toBe(true);
        expect(res.headers['x-robots-tag']).toMatch(/noindex/);
    });

    test('refuses the profile of a revoked agent', async () => {
        const app = buildApp();
        const created = await request(app).post('/api/quick-support/agents').send(validBody).expect(201);
        const agentId = created.body.data.agent.agent_id;
        await request(app).put(`/api/quick-support/agents/${agentId}`).send({ revoked: true }).expect(200);

        await request(app).get(`/qs/${agentId}/profile`).expect(403);
    });

    test('a queued build is a 404, never an empty download', async () => {
        const app = buildApp();
        const created = await request(app).post('/api/quick-support/agents').send(validBody).expect(201);
        const agentId = created.body.data.agent.agent_id;

        const res = await request(app)
            .get(`/qs/${agentId}/download/windows/x64/portable`)
            .expect(404);
        expect(res.body.error).toBe('build_not_ready');
    });

    test('deletes an agent', async () => {
        const app = buildApp();
        const created = await request(app).post('/api/quick-support/agents').send(validBody).expect(201);
        const agentId = created.body.data.agent.agent_id;

        await request(app).delete(`/api/quick-support/agents/${agentId}`).expect(200);
        await request(app).get(`/api/quick-support/agents/${agentId}`).expect(404);
    });

    test('operator endpoints require authentication', async () => {
        const app = buildApp({ authenticated: false });
        await request(app).get('/api/quick-support/agents').expect(401);
        await request(app).post('/api/quick-support/agents').send(validBody).expect(401);
    });
});
