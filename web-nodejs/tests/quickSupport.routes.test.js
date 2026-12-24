'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const express = require('express');
const request = require('supertest');
const nacl = require('tweetnacl');

/**
 * The console signs through the instance server, so the route tests stub that
 * API with a real throwaway key pair. Signatures are genuine, which keeps the
 * public-profile verification meaningful.
 */
const SERVER_SEED = Buffer.alloc(32, 21).toString('base64');
const SERVER_PAIR = nacl.sign.keyPair.fromSeed(new Uint8Array(Buffer.from(SERVER_SEED, 'base64')));
const SERVER_PUBLIC = Buffer.from(SERVER_PAIR.publicKey).toString('base64');

function sortKeys(value) {
    if (value === null || typeof value !== 'object') return value;
    if (Array.isArray(value)) return value.map(sortKeys);
    const out = {};
    for (const key of Object.keys(value).sort()) out[key] = sortKeys(value[key]);
    return out;
}

function serverSign(payload) {
    const canonical = Buffer.from(JSON.stringify(sortKeys(payload)), 'utf8');
    const signature = nacl.sign.detached(new Uint8Array(canonical), SERVER_PAIR.secretKey);
    return Buffer.from(Buffer.concat([Buffer.from(signature), canonical])).toString('base64');
}

/**
 * Mounts the Quick Support router with stubbed auth and server API, so the test
 * covers route behaviour (validation, status codes, public access).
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

    const api = require('../services/betterdeskApi');
    jest.spyOn(api, 'signQuickSupportProfile').mockImplementation(async (payload) => ({
        success: true,
        data: {
            signed: serverSign(payload),
            public_key: SERVER_PUBLIC,
            attestation: 'attestation-blob',
            instance_host: 'desk.example.com',
        },
    }));
    jest.spyOn(api, 'getQuickSupportInstanceKeys').mockResolvedValue({
        success: true,
        data: {
            profile_key: SERVER_PUBLIC,
            attestation_available: true,
            instance_host: 'desk.example.com',
            rendezvous_public_key: 'rendezvous-key',
        },
    });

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
        jest.resetModules();

        const { getAdapter } = require('../services/dbAdapter');
        adapter = getAdapter();
        await adapter.init();
    });

    afterEach(async () => {
        if (adapter) await adapter.close();
        adapter = null;
        jest.restoreAllMocks();
        jest.dontMock(require.resolve('../middleware/auth'));
        jest.dontMock(require.resolve('../middleware/rateLimiter'));
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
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

    test('signing status reports server readiness without key material', async () => {
        const app = buildApp();
        const res = await request(app).get('/api/quick-support/signing').expect(200);

        expect(res.body.data.ready).toBe(true);
        // The public key is public; the seed and its path must never appear.
        const serialized = JSON.stringify(res.body);
        expect(serialized).not.toContain(SERVER_SEED);
        expect(serialized).not.toContain('seed_source');
        expect(serialized).not.toContain('seed_path');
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
        expect(profileLib.verifyProfile(res.text, SERVER_PUBLIC).valid).toBe(true);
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
            .get(`/qs/${agentId}/download/windows/x64/exe`)
            .expect(404);
        expect(res.body.error).toBe('build_not_ready');
    });

    test('downloading never assembles a package', async () => {        // The guarantee: assembly happens once, after create or a profile change.
        // A download that assembled on miss would rebuild on every request, so
        // this asserts the package service is only ever read from this route.
        const app = buildApp();
        const created = await request(app).post('/api/quick-support/agents').send(validBody).expect(201);
        const agentId = created.body.data.agent.agent_id;

        const packages = require('../services/quickSupportPackageService');
        const ensureSpy = jest.spyOn(packages, 'ensure');
        const readSpy = jest.spyOn(packages, 'read');

        // Several downloads in a row, the realistic burst after an update.
        for (let i = 0; i < 3; i += 1) {
            await request(app).get(`/qs/${agentId}/download/windows/x64/exe`).expect(404);
        }

        expect(ensureSpy).not.toHaveBeenCalled();
        expect(readSpy).toHaveBeenCalledTimes(3);
        ensureSpy.mockRestore();
        readSpy.mockRestore();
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

    test('rejects a loopback or Docker-internal server_host for a proxy-hosted console', async () => {
        const app = buildApp();
        const res = await request(app)
            .post('/api/quick-support/agents')
            .set('Host', 'desk.example.com')
            .set('X-Forwarded-Proto', 'https')
            .send({
                ...validBody,
                connection: { ...validBody.connection, server_host: 'betterdesk-server' },
            })
            .expect(400);

        expect(res.body.code).toBe('internal_server_host');
    });
});
