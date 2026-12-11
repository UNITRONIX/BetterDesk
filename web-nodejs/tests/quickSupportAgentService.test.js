'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const nacl = require('tweetnacl');

/**
 * The service must sign a profile a released client accepts. The test pins the
 * seed so the derived public key is known, then sets that key as the expected
 * client key — the same pairing the console proves at runtime.
 */
const TEST_SEED = Buffer.alloc(32, 11).toString('base64');
const TEST_PUBLIC_KEY = Buffer.from(
    nacl.sign.keyPair.fromSeed(new Uint8Array(Buffer.from(TEST_SEED, 'base64'))).publicKey
).toString('base64');

describe('quickSupportAgentService', () => {
    let tempDir;
    let service;
    let profileLib;
    let adapter;

    beforeEach(async () => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-qs-service-'));
        process.env.DATA_DIR = path.join(tempDir, 'data');
        process.env.DB_PATH = path.join(tempDir, 'db_v2.sqlite3');
        process.env.DB_TYPE = 'sqlite';
        process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_SEED = TEST_SEED;
        process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_PUBLIC_KEY = TEST_PUBLIC_KEY;
        jest.resetModules();

        const { getAdapter } = require('../services/dbAdapter');
        adapter = getAdapter();
        await adapter.init();

        service = require('../services/quickSupportAgentService');
        profileLib = require('../lib/agentProfile');
    });

    afterEach(async () => {
        // Windows keeps the SQLite file open until the adapter releases it, so
        // the temp tree cannot be removed otherwise.
        if (adapter) await adapter.close();
        adapter = null;
        service = null;
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
        delete process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_SEED;
        delete process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_PUBLIC_KEY;
        jest.resetModules();
        fs.rmSync(tempDir, { recursive: true, force: true });
    });

    const validInput = (overrides = {}) => ({
        name: 'ACME Support',
        client_tag: 'support-v1.5.2',
        connection: {
            server_host: 'desk.example.com',
            use_https: true,
            api_port: '443',
            public_key: 'SERVERKEY',
        },
        ...overrides,
    });

    describe('resolveClientVersion', () => {
        test('accepts a support release tag only', () => {
            // A console version (3.6.x) must never become an agent version.
            expect(service.resolveClientVersion('support-v1.5.2')).toEqual({
                valid: true,
                tag: 'support-v1.5.2',
                version: '1.5.2',
            });
            expect(service.resolveClientVersion('3.6.45').error).toBe('client_tag_invalid');
            expect(service.resolveClientVersion('v1.5.2').error).toBe('client_tag_invalid');
            expect(service.resolveClientVersion('').error).toBe('client_tag_required');
        });
    });

    describe('createAgent', () => {
        test('creates an agent whose version comes from the client tag', async () => {
            const result = await service.createAgent(validInput());
            expect(result.ok).toBe(true);
            expect(result.agent.client_version).toBe('1.5.2');
            expect(result.agent.client_tag).toBe('support-v1.5.2');
            expect(result.agent.agent_version).toBe('1.5.2+rev1');
            expect(result.agent.profile_revision).toBe(1);
            expect(result.agent.revoked).toBe(false);
        });

        test('the stored profile verifies against the client public key', async () => {
            await service.createAgent(validInput());
            const signed = await service.readSignedProfile(
                (await service.listAgents())[0].agent_id
            );
            expect(signed.ok).toBe(true);

            const verified = profileLib.verifyProfile(signed.content, TEST_PUBLIC_KEY);
            expect(verified.valid).toBe(true);
            // The keys that make a client incoming-only must be top-level.
            expect(verified.payload['conn-type']).toBe('incoming');
            expect(verified.payload['disable-settings']).toBe('Y');
            expect(verified.payload['override-settings']).toMatchObject({
                'custom-rendezvous-server': 'desk.example.com',
                'api-server': 'https://desk.example.com',
                'hide-server-settings': 'Y',
            });
        });

        test('rejects a missing name', async () => {
            const result = await service.createAgent(validInput({ name: '  ' }));
            expect(result).toMatchObject({ ok: false, error: 'name_required' });
        });

        test('rejects an invalid client tag', async () => {
            const result = await service.createAgent(validInput({ client_tag: '3.6.45' }));
            expect(result).toMatchObject({ ok: false, error: 'client_tag_invalid' });
        });

        test('rejects an incomplete connection and reports the fields', async () => {
            const result = await service.createAgent(
                validInput({ connection: { server_host: '', public_key: '' } })
            );
            expect(result.ok).toBe(false);
            expect(result.error).toBe('connection_invalid');
            expect(result.errors).toEqual(
                expect.arrayContaining(['server_host_required', 'public_key_required'])
            );
        });

        test('refuses to create anything when the signing key does not match the client', async () => {
            // A mismatched key produces profiles every release client ignores,
            // so creation must fail loudly instead of storing a dead profile.
            process.env.BETTERDESK_CUSTOM_CLIENT_SIGNING_PUBLIC_KEY =
                Buffer.alloc(32, 3).toString('base64');

            const result = await service.createAgent(validInput());
            expect(result.ok).toBe(false);
            expect(result.error).toBe('signing_seed_key_mismatch');
            expect(await service.listAgents()).toEqual([]);
        });

        test('rejects a duplicate agent id', async () => {
            const first = await service.createAgent(validInput({ agent_id: 'fixed-id-1' }));
            expect(first.ok).toBe(true);
            const second = await service.createAgent(validInput({ agent_id: 'fixed-id-1' }));
            expect(second).toMatchObject({ ok: false, error: 'agent_id_taken' });
        });
    });

    describe('updateAgent', () => {
        test('re-signs and bumps the revision when the connection changes', async () => {
            const created = await service.createAgent(validInput());
            const agentId = created.agent.agent_id;

            const updated = await service.updateAgent(agentId, {
                connection: {
                    server_host: 'other.example.com',
                    use_https: true,
                    api_port: '443',
                    public_key: 'SERVERKEY2',
                },
            });

            expect(updated.ok).toBe(true);
            expect(updated.agent.profile_revision).toBe(2);
            expect(updated.agent.agent_version).toBe('1.5.2+rev2');
            // The client version never moves on a profile edit.
            expect(updated.agent.client_version).toBe('1.5.2');

            const signed = await service.readSignedProfile(agentId);
            const verified = profileLib.verifyProfile(signed.content, TEST_PUBLIC_KEY);
            expect(verified.payload['override-settings']['custom-rendezvous-server'])
                .toBe('other.example.com');
        });

        test('keeps the revision when the profile payload is unchanged', async () => {
            const created = await service.createAgent(validInput());
            const agentId = created.agent.agent_id;

            // Same connection content in a different key order -> same payload.
            const updated = await service.updateAgent(agentId, {
                connection: {
                    public_key: 'SERVERKEY',
                    api_port: '443',
                    use_https: true,
                    server_host: 'desk.example.com',
                },
            });

            expect(updated.ok).toBe(true);
            expect(updated.agent.profile_revision).toBe(1);
            expect(updated.agent.agent_version).toBe('1.5.2+rev1');
        });

        test('renames without touching the signed profile', async () => {
            const created = await service.createAgent(validInput());
            const before = await service.readSignedProfile(created.agent.agent_id);

            const updated = await service.updateAgent(created.agent.agent_id, { name: 'Renamed' });
            const after = await service.readSignedProfile(created.agent.agent_id);

            expect(updated.agent.name).toBe('Renamed');
            expect(after.content).toBe(before.content);
        });

        test('reports a missing agent', async () => {
            expect(await service.updateAgent('nope', { name: 'x' })).toMatchObject({
                ok: false,
                error: 'not_found',
            });
        });
    });

    describe('readSignedProfile', () => {
        test('is refused for a revoked agent', async () => {
            const created = await service.createAgent(validInput());
            await service.updateAgent(created.agent.agent_id, { revoked: true });

            expect(await service.readSignedProfile(created.agent.agent_id)).toMatchObject({
                ok: false,
                error: 'revoked',
            });
        });
    });

    describe('buildUpdateManifest', () => {
        test('is offered only for a strictly newer client release', async () => {
            const created = await service.createAgent(validInput());
            const agentId = created.agent.agent_id;

            expect(await service.buildUpdateManifest(agentId, { latestTag: 'support-v1.5.2' }))
                .toBeNull();
            expect(await service.buildUpdateManifest(agentId, { latestTag: 'support-v1.5.3' }))
                .toMatchObject({ current_version: '1.5.2', latest_version: '1.5.3' });
        });

        test('never accepts a console version as an update', async () => {
            const created = await service.createAgent(validInput());
            // 3.6.45 compares newer than 1.5.2 but is not a client release.
            expect(await service.buildUpdateManifest(created.agent.agent_id, { latestTag: '3.6.45' }))
                .toBeNull();
        });
    });

    describe('serializeAgent', () => {
        test('never exposes the signing seed or the raw profile blob', async () => {
            const created = await service.createAgent(validInput());
            const serialized = JSON.stringify(created.agent);
            expect(serialized).not.toContain(TEST_SEED);
            expect(serialized).not.toContain('profile_signed');
            expect(created.agent.profile_signed).toBeUndefined();
        });
    });
});
