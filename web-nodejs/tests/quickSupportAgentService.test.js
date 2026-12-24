'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const nacl = require('tweetnacl');

/**
 * The console no longer signs locally: it asks the instance server, which owns
 * the key pair. These tests therefore mock the server API and assert the console
 * behaves correctly around it — verifying what it receives, refusing a bad
 * signature, and never persisting key material.
 *
 * A throwaway pair stands in for the server's so signatures are real.
 */
const SERVER_SEED = Buffer.alloc(32, 13).toString('base64');
const SERVER_PAIR = nacl.sign.keyPair.fromSeed(new Uint8Array(Buffer.from(SERVER_SEED, 'base64')));
const SERVER_PUBLIC = Buffer.from(SERVER_PAIR.publicKey).toString('base64');

/** Build the base64(signature || message) blob the server returns. */
function serverSign(payload) {
    const canonical = Buffer.from(JSON.stringify(sortKeys(payload)), 'utf8');
    const signature = nacl.sign.detached(new Uint8Array(canonical), SERVER_PAIR.secretKey);
    return Buffer.from(Buffer.concat([Buffer.from(signature), canonical])).toString('base64');
}

function sortKeys(value) {
    if (value === null || typeof value !== 'object') return value;
    if (Array.isArray(value)) return value.map(sortKeys);
    const out = {};
    for (const key of Object.keys(value).sort()) out[key] = sortKeys(value[key]);
    return out;
}

describe('quickSupportAgentService', () => {
    let tempDir;
    let service;
    let profileLib;
    let adapter;
    let signMock;
    let statusMock;

    beforeEach(async () => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-qs-service-'));
        process.env.DATA_DIR = path.join(tempDir, 'data');
        process.env.DB_PATH = path.join(tempDir, 'db_v2.sqlite3');
        process.env.DB_TYPE = 'sqlite';
        jest.resetModules();

        const { getAdapter } = require('../services/dbAdapter');
        adapter = getAdapter();
        await adapter.init();

        // Stand in for the instance server.
        const api = require('../services/betterdeskApi');
        signMock = jest.spyOn(api, 'signQuickSupportProfile').mockImplementation(async (payload) => ({
            success: true,
            data: {
                signed: serverSign(payload),
                public_key: SERVER_PUBLIC,
                attestation: 'attestation-blob',
                instance_host: 'desk.example.com',
                rendezvous_public_key: 'rendezvous-key',
            },
        }));
        statusMock = jest.spyOn(api, 'getQuickSupportInstanceKeys').mockResolvedValue({
            success: true,
            data: {
                profile_key: SERVER_PUBLIC,
                attestation_available: true,
                instance_host: 'desk.example.com',
                rendezvous_public_key: 'rendezvous-key',
            },
        });

        service = require('../services/quickSupportAgentService');
        profileLib = require('../lib/agentProfile');
    });

    afterEach(async () => {
        if (signMock) signMock.mockRestore();
        if (statusMock) statusMock.mockRestore();
        if (adapter) await adapter.close();
        adapter = null;
        service = null;
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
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

        test('asks the server to sign rather than signing locally', async () => {
            await service.createAgent(validInput());
            expect(signMock).toHaveBeenCalledTimes(1);
            const payload = signMock.mock.calls[0][0];
            // The payload the server signs must be the incoming-only profile.
            expect(payload['conn-type']).toBe('incoming');
            expect(payload['disable-settings']).toBe('Y');
        });

        test('stores the complete attested instance-key bootstrap', async () => {
            const created = await service.createAgent(validInput());
            const db = require('../services/database');
            const row = await db.getQuickSupportAgent(created.agent.agent_id);
            const bootstrap = JSON.parse(row.instance_key_json);
            expect(bootstrap).toMatchObject({
                instance_host: 'desk.example.com',
                profile_public_key: SERVER_PUBLIC,
                profile_attestation: 'attestation-blob',
                rendezvous_public_key: 'rendezvous-key',
            });
        });

        test('the stored profile verifies against the server public key', async () => {
            await service.createAgent(validInput());
            const agentId = (await service.listAgents())[0].agent_id;
            const signed = await service.readSignedProfile(agentId);
            expect(signed.ok).toBe(true);

            const verified = profileLib.verifyProfile(signed.content, SERVER_PUBLIC);
            expect(verified.valid).toBe(true);
            expect(verified.payload['conn-type']).toBe('incoming');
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

        test('refuses to store anything when the server signature does not verify', async () => {
            // A response that does not verify must never become an agent: the
            // client would reject the profile and the device would silently stay
            // a full client.
            signMock.mockResolvedValueOnce({
                success: true,
                data: {
                    signed: Buffer.from('garbage-that-is-not-a-signature-at-all').toString('base64'),
                    public_key: SERVER_PUBLIC,
                    attestation: 'x',
                    instance_host: 'desk.example.com',
                },
            });

            const result = await service.createAgent(validInput());
            expect(result.ok).toBe(false);
            expect(result.error).toBe('profile_signature_not_verified');
            expect(await service.listAgents()).toEqual([]);
        });

        test('reports a server refusal as a failure', async () => {
            signMock.mockResolvedValueOnce({ success: false, error: 'signing_unavailable' });
            const result = await service.createAgent(validInput());
            expect(result.ok).toBe(false);
            expect(result.error).toBe('signing_unavailable');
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
            const verified = profileLib.verifyProfile(signed.content, SERVER_PUBLIC);
            expect(verified.payload['override-settings']['custom-rendezvous-server'])
                .toBe('other.example.com');
        });

        test('keeps the revision when the profile payload is unchanged', async () => {
            const created = await service.createAgent(validInput());
            const agentId = created.agent.agent_id;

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
            expect(await service.buildUpdateManifest(created.agent.agent_id, { latestTag: '3.6.45' }))
                .toBeNull();
        });
    });

    describe('assembly happens on create, not on download', () => {
        test('createAgent assembles the package set exactly once', async () => {
            // The other half of the guarantee: the work happens here, once, so
            // every later download is a pure read.
            const packages = require('../services/quickSupportPackageService');
            const ensureSpy = jest.spyOn(packages, 'ensure').mockResolvedValue({
                assembled: 0,
                skipped: 1,
                failed: [],
            });

            const result = await service.createAgent(validInput());
            expect(result.ok).toBe(true);
            expect(ensureSpy).toHaveBeenCalledTimes(1);

            // The agent is returned together with the assembly outcome, so the
            // panel can show "no package" without a second round trip.
            expect(result.assembly).toBeTruthy();
            ensureSpy.mockRestore();
        });

        test('a failed assembly does not fail the agent', async () => {
            // A missing release asset must not lose the record: the operator can
            // fix the release and rebuild, and the agent id stays stable.
            const packages = require('../services/quickSupportPackageService');
            const ensureSpy = jest.spyOn(packages, 'ensure').mockResolvedValue({
                assembled: 0,
                skipped: 0,
                failed: [{ error: 'release_asset_missing' }],
            });

            const result = await service.createAgent(validInput());
            expect(result.ok).toBe(true);
            expect(result.assembly.failed).toHaveLength(1);
            expect(await service.listAgents()).toHaveLength(1);
            ensureSpy.mockRestore();
        });

        test('a rename does not reassemble', async () => {
            const packages = require('../services/quickSupportPackageService');
            const ensureSpy = jest.spyOn(packages, 'ensure').mockResolvedValue({
                assembled: 0,
                skipped: 0,
                failed: [],
            });

            const created = await service.createAgent(validInput());
            ensureSpy.mockClear();

            await service.updateAgent(created.agent.agent_id, { name: 'Renamed' });
            expect(ensureSpy).not.toHaveBeenCalled();
            ensureSpy.mockRestore();
        });

        test('a connection change reassembles once', async () => {
            const packages = require('../services/quickSupportPackageService');
            const ensureSpy = jest.spyOn(packages, 'ensure').mockResolvedValue({
                assembled: 0,
                skipped: 0,
                failed: [],
            });

            const created = await service.createAgent(validInput());
            ensureSpy.mockClear();

            await service.updateAgent(created.agent.agent_id, {
                connection: {
                    server_host: 'other.example.com',
                    use_https: true,
                    api_port: '443',
                    public_key: 'KEY2',
                },
            });
            expect(ensureSpy).toHaveBeenCalledTimes(1);
            ensureSpy.mockRestore();
        });
    });

    describe('serializeAgent', () => {
        test('never exposes key material or the raw profile blob', async () => {
            const created = await service.createAgent(validInput());
            const serialized = JSON.stringify(created.agent);
            expect(serialized).not.toContain(SERVER_SEED);
            expect(serialized).not.toContain(SERVER_PUBLIC);
            expect(created.agent.profile_signed).toBeUndefined();
        });
    });
});
