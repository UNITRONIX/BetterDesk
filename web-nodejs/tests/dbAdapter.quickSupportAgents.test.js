'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const Database = require('better-sqlite3');

describe('dbAdapter quick support agents', () => {
    let tempDir;
    let dbPath;
    let adapter;

    beforeEach(() => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-qs-agents-'));
        dbPath = path.join(tempDir, 'db_v2.sqlite3');
        process.env.DATA_DIR = path.join(tempDir, 'data');
        process.env.DB_PATH = dbPath;
        process.env.DB_TYPE = 'sqlite';
        jest.resetModules();
    });

    afterEach(async () => {
        if (adapter) await adapter.close();
        adapter = null;
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
        jest.resetModules();
        fs.rmSync(tempDir, { recursive: true, force: true });
    });

    async function init() {
        const { getAdapter } = require('../services/dbAdapter');
        adapter = getAdapter();
        await adapter.init();
        return adapter;
    }

    const baseAgent = {
        agentId: 'qs-agent-1',
        name: 'ACME Support',
        profileJson: '{"conn-type":"incoming"}',
        profileSigned: 'signed-blob',
        profileFingerprint: 'fp-1',
        profileRevision: 1,
        clientVersion: '1.5.2',
        agentVersion: '1.5.2+rev1',
        clientTag: 'support-v1.5.2',
        connectionJson: '{"server_host":"desk.example.com"}',
        sessionJson: '{}',
        brandingJson: '{"app_name":"ACME"}',
        platformsJson: '["windows/x64/portable"]',
        createdBy: 1,
    };

    test('creates the tables on init', async () => {
        await init();
        const db = new Database(dbPath, { readonly: true });
        const tables = db
            .prepare("SELECT name FROM sqlite_master WHERE type='table'")
            .all()
            .map((row) => row.name);
        db.close();

        expect(tables).toEqual(
            expect.arrayContaining(['quick_support_agents', 'quick_support_agent_builds'])
        );
    });

    test('round-trips an agent and keeps the client version separate from the console', async () => {
        await init();
        const created = await adapter.createQuickSupportAgent(baseAgent);

        expect(created.agent_id).toBe('qs-agent-1');
        expect(created.client_version).toBe('1.5.2');
        expect(created.agent_version).toBe('1.5.2+rev1');
        expect(created.client_tag).toBe('support-v1.5.2');
        expect(created.profile_revision).toBe(1);
        expect(created.revoked).toBe(0);

        const fetched = await adapter.getQuickSupportAgent('qs-agent-1');
        expect(fetched.name).toBe('ACME Support');
    });

    test('rejects a duplicate agent id', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);
        await expect(adapter.createQuickSupportAgent(baseAgent)).rejects.toThrow();
    });

    test('updates only the fields it is given', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);

        const updated = await adapter.updateQuickSupportAgent('qs-agent-1', {
            name: 'ACME Support v2',
            profile_revision: 2,
            agent_version: '1.5.2+rev2',
        });

        expect(updated.name).toBe('ACME Support v2');
        expect(updated.profile_revision).toBe(2);
        expect(updated.agent_version).toBe('1.5.2+rev2');
        // Untouched columns survive.
        expect(updated.client_version).toBe('1.5.2');
        expect(updated.profile_signed).toBe('signed-blob');
    });

    test('ignores unknown columns instead of writing them', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);

        const updated = await adapter.updateQuickSupportAgent('qs-agent-1', {
            name: 'Renamed',
            totally_bogus_column: 'nope',
        });
        expect(updated.name).toBe('Renamed');
        expect(updated.totally_bogus_column).toBeUndefined();
    });

    test('lists active agents and can include revoked ones', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);
        await adapter.createQuickSupportAgent({
            ...baseAgent,
            agentId: 'qs-agent-2',
            name: 'Second',
        });
        await adapter.updateQuickSupportAgent('qs-agent-2', { revoked: true });

        const active = await adapter.listQuickSupportAgents();
        expect(active.map((row) => row.agent_id)).toEqual(['qs-agent-1']);

        const all = await adapter.listQuickSupportAgents({ includeRevoked: true });
        expect(all.map((row) => row.agent_id).sort()).toEqual(['qs-agent-1', 'qs-agent-2']);
    });

    test('counts downloads without touching updated_at semantics', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);
        await adapter.incrementQuickSupportAgentDownload('qs-agent-1');
        await adapter.incrementQuickSupportAgentDownload('qs-agent-1');

        const row = await adapter.getQuickSupportAgent('qs-agent-1');
        expect(row.download_count).toBe(2);
    });

    test('upserts builds idempotently and normalizes status', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);

        const first = await adapter.upsertQuickSupportBuild({
            agentId: 'qs-agent-1',
            platform: 'windows',
            arch: 'x64',
            format: 'portable',
            status: 'pending',
            artifactPath: null,
            artifactSize: 0,
            artifactSha256: null,
            errorMessage: '',
        });
        expect(first.status).toBe('queued');

        const second = await adapter.upsertQuickSupportBuild({
            agentId: 'qs-agent-1',
            platform: 'windows',
            arch: 'x64',
            format: 'portable',
            status: 'ready',
            artifactPath: '/tmp/pkg.zip',
            artifactSize: 1234,
            artifactSha256: 'a'.repeat(64),
            errorMessage: '',
        });

        // One row per (agent, platform, arch, format) — an upsert, never a duplicate.
        const builds = await adapter.listQuickSupportBuilds('qs-agent-1');
        expect(builds).toHaveLength(1);
        expect(second.status).toBe('ready');
        expect(builds[0].artifact_path).toBe('/tmp/pkg.zip');
        expect(builds[0].artifact_sha256).toBe('a'.repeat(64));
    });

    test('keeps a known artifact path when a later update omits it', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);
        await adapter.upsertQuickSupportBuild({
            agentId: 'qs-agent-1',
            platform: 'linux',
            arch: 'x64',
            format: 'deb',
            status: 'ready',
            artifactPath: '/tmp/pkg.deb',
            artifactSize: 99,
            artifactSha256: 'b'.repeat(64),
        });

        // A transient status update must not erase the built artifact.
        const updated = await adapter.upsertQuickSupportBuild({
            agentId: 'qs-agent-1',
            platform: 'linux',
            arch: 'x64',
            format: 'deb',
            status: 'ready',
        });
        expect(updated.artifact_path).toBe('/tmp/pkg.deb');
        expect(updated.artifact_size).toBe(99);
    });

    test('deleting an agent removes its builds', async () => {
        await init();
        await adapter.createQuickSupportAgent(baseAgent);
        await adapter.upsertQuickSupportBuild({
            agentId: 'qs-agent-1',
            platform: 'windows',
            arch: 'arm64',
            format: 'portable',
            status: 'ready',
        });

        expect(await adapter.deleteQuickSupportAgent('qs-agent-1')).toBe(true);
        expect(await adapter.getQuickSupportAgent('qs-agent-1')).toBeNull();
        expect(await adapter.listQuickSupportBuilds('qs-agent-1')).toEqual([]);
    });

    test('deleting an unknown agent reports false', async () => {
        await init();
        expect(await adapter.deleteQuickSupportAgent('nope')).toBe(false);
    });
});
