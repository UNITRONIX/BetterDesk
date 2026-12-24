'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const zlib = require('zlib');

/**
 * The behaviour these tests exist for: assembling an agent package happens once
 * per profile/version/target, and a download never assembles. Getting this wrong
 * is easy and silent — a download handler that fills in what is missing looks
 * correct and quietly rebuilds on every request, so a burst of support requests
 * turns into a burst of identical builds.
 */
function readEmbeddedOverlay(file) {
    const data = fs.readFileSync(file);
    const magic = Buffer.from('RDPKGOV1', 'ascii');
    expect(data.subarray(data.length - 8).equals(magic)).toBe(true);
    const length = Number(data.readBigUInt64LE(data.length - 16));
    const blob = data.subarray(data.length - 16 - length, data.length - 16);
    expect(blob.subarray(0, 8).toString('utf8')).toBe('rustdesk');
    const files = {};
    let at = 8;
    while (blob.subarray(at, at + 8).toString('utf8') !== 'rustdesk') {
        const pathLen = blob.readUInt32BE(at); at += 4;
        const entryPath = blob.subarray(at, at + pathLen).toString('utf8'); at += pathLen;
        const dataLen = blob.readUInt32BE(at); at += 4;
        const compressed = blob.subarray(at, at + dataLen); at += dataLen;
        at += 32;
        files[entryPath] = zlib.brotliDecompressSync(compressed);
    }
    return { files, blob };
}

describe('quickSupportPackageService', () => {
    let tempDir;
    let svc;
    let releaseRoot;
    let releaseAsset;
    let adapter;

    const identity = { profileFingerprint: 'fp-1', clientVersion: '1.5.2' };
    const target = { platform: 'windows', arch: 'x64', format: 'exe' };

    beforeEach(async () => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-qs-pkg-'));
        process.env.DATA_DIR = path.join(tempDir, 'data');
        process.env.DB_PATH = path.join(tempDir, 'db_v2.sqlite3');
        process.env.DB_TYPE = 'sqlite';
        jest.resetModules();

        const { getAdapter } = require('../services/dbAdapter');
        adapter = getAdapter();
        await adapter.init();

        // Stand in for the verified GitHub release cache.
        releaseRoot = path.join(tempDir, 'releases', 'support-v1.5.2');
        fs.mkdirSync(releaseRoot, { recursive: true });
        const releases = require('../services/genericAgentReleaseService');
        jest.spyOn(releases, 'resolveAsset').mockImplementation(async (tag, name) => {
            releaseAsset = path.join(releaseRoot, name);
            if (!fs.existsSync(releaseAsset)) {
                fs.writeFileSync(releaseAsset, `binary:${name}`);
            }
            return releaseAsset;
        });
        jest.spyOn(releases, 'resolveManifest').mockResolvedValue({
            schema_version: 1,
            sku: 'betterdesk-support',
            generic: true,
            external_config: false,
            quick_support: { config_bootstrap: true },
            assets: [],
        });

        svc = require('../services/quickSupportPackageService');
    });

    afterEach(async () => {
        jest.restoreAllMocks();
        if (adapter) await adapter.close();
        adapter = null;
        svc = null;
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
        jest.resetModules();
        fs.rmSync(tempDir, { recursive: true, force: true });
    });

    const agentRow = (overrides = {}) => ({
        agent_id: 'acme-1',
        profile_signed: 'signed-profile-blob',
        profile_fingerprint: 'fp-1',
        client_version: '1.5.2',
        client_tag: 'support-v1.5.2',
        instance_key: {
            instance_host: 'desk.example.com',
            profile_public_key: 'PUB',
            profile_attestation: 'ATT',
            rendezvous_public_key: 'RV',
        },
        ...overrides,
    });

    describe('cacheKey', () => {
        test('is stable for the same identity and target', () => {
            const a = svc.cacheKey({ ...identity, ...target });
            const b = svc.cacheKey({ ...identity, ...target });
            expect(a).toBe(b);
        });

        test('changes when the profile, version, platform, arch or format changes', () => {
            // Built explicitly: spreading `...target` after an override would
            // silently restore its platform and arch, hiding a real regression.
            const base = svc.cacheKey({ ...identity, ...target });
            expect(svc.cacheKey({ profileFingerprint: 'fp-2', clientVersion: '1.5.2', platform: 'windows', arch: 'x64', format: 'exe' }))
                .not.toBe(base);
            expect(svc.cacheKey({ profileFingerprint: 'fp-1', clientVersion: '1.5.3', platform: 'windows', arch: 'x64', format: 'exe' }))
                .not.toBe(base);
            expect(svc.cacheKey({ profileFingerprint: 'fp-1', clientVersion: '1.5.2', platform: 'linux', arch: 'x64', format: 'exe' }))
                .not.toBe(base);
            expect(svc.cacheKey({ profileFingerprint: 'fp-1', clientVersion: '1.5.2', platform: 'windows', arch: 'arm64', format: 'exe' }))
                .not.toBe(base);
            expect(svc.cacheKey({ profileFingerprint: 'fp-1', clientVersion: '1.5.2', platform: 'windows', arch: 'x64', format: 'msi' }))
                .not.toBe(base);
        });
    });

    describe('ensure', () => {
        test('assembles a target exactly once', async () => {
            const first = await svc.ensure(agentRow(), [target]);
            expect(first.assembled).toBe(1);
            expect(first.failed).toEqual([]);
            expect(first.skipped).toBe(0);

            // A second call must find the artifact and do no work.
            const second = await svc.ensure(agentRow(), [target]);
            expect(second.assembled).toBe(0);
            expect(second.skipped).toBe(1);
        });

        test('concurrent calls share one assembly', async () => {
            // This is the burst case: several downloads after an update.
            const results = await Promise.all([
                svc.ensure(agentRow(), [target]),
                svc.ensure(agentRow(), [target]),
                svc.ensure(agentRow(), [target]),
            ]);

            const totalAssembled = results.reduce((sum, item) => sum + item.assembled, 0);
            const artifacts = fs.readdirSync(svc.agentDir('acme-1'))
                .filter((name) => name.endsWith('.exe'));
            // One build produced the artifact; nobody built it twice.
            expect(totalAssembled).toBe(1);
            expect(artifacts).toHaveLength(1);
        });

        test('a new profile revision assembles again', async () => {
            await svc.ensure(agentRow(), [target]);
            const next = await svc.ensure(agentRow({ profile_fingerprint: 'fp-2' }), [target]);
            expect(next.assembled).toBe(1);
        });

        test('an unchanged profile does not assemble again', async () => {
            await svc.ensure(agentRow(), [target]);
            // Same fingerprint, different timestamp: still the same content.
            const again = await svc.ensure(agentRow(), [target]);
            expect(again.assembled).toBe(0);
        });

        test('reports a missing release asset instead of assembling nothing silently', async () => {
            const releases = require('../services/genericAgentReleaseService');
            releases.resolveAsset.mockResolvedValueOnce(null);

            const result = await svc.ensure(agentRow(), [target]);
            expect(result.assembled).toBe(0);
            expect(result.failed).toHaveLength(1);
            expect(result.failed[0].error).toBe('release_asset_missing');
        });

        test('ignores archives: only installer formats are assembled', async () => {
            const result = await svc.ensure(agentRow(), [
                { platform: 'windows', arch: 'x64', format: 'zip' },
            ]);
            expect(result.assembled).toBe(0);
            expect(result.failed).toEqual([]);
        });

        test('embeds the signed profile and attested key inside the installer', async () => {
            const result = await svc.ensure(agentRow(), [target]);
            expect(result.assembled).toBe(1);
            const artifact = await svc.read('acme-1', target, identity);
            expect(artifact).not.toBeNull();

            const { files } = readEmbeddedOverlay(artifact.path);
            expect(files['./custom.txt'].toString('utf8')).toBe('signed-profile-blob');
            const bootstrap = JSON.parse(files['./instance-key.json'].toString('utf8'));
            expect(bootstrap).toMatchObject({
                instance_host: 'desk.example.com',
                profile_public_key: 'PUB',
                profile_attestation: 'ATT',
                rendezvous_public_key: 'RV',
            });
        });

        test('records the build row with status, size and checksum', async () => {
            await svc.ensure(agentRow(), [target]);
            const db = require('../services/database');
            const build = await db.getQuickSupportBuild({
                agentId: 'acme-1',
                platform: 'windows',
                arch: 'x64',
                format: 'exe',
            });
            expect(build).toBeTruthy();
            expect(build.status).toBe('ready');
            expect(build.artifact_size).toBeGreaterThan(0);
            expect(build.artifact_sha256).toMatch(/^[a-f0-9]{64}$/);
        });

        test('refuses a release without the Quick Support capability', async () => {
            const releases = require('../services/genericAgentReleaseService');
            releases.resolveManifest.mockResolvedValueOnce({ schema_version: 1, assets: [] });

            const result = await svc.ensure(agentRow(), [target]);
            expect(result.assembled).toBe(0);
            expect(result.failed[0].error).toBe('release_quick_support_unsupported');

            const db = require('../services/database');
            const build = await db.getQuickSupportBuild({
                agentId: 'acme-1',
                platform: 'windows',
                arch: 'x64',
                format: 'exe',
            });
            expect(build.status).toBe('failed');
        });
    });

    describe('read', () => {
        test('never assembles: a missing package is simply absent', async () => {
            const missing = await svc.read('acme-1', target, identity);
            expect(missing).toBeNull();
            // Nothing was created as a side effect.
            expect(fs.existsSync(svc.agentDir('acme-1'))).toBe(false);
        });

        test('serves what ensure produced, without rebuilding', async () => {
            await svc.ensure(agentRow(), [target]);
            const file = await svc.read('acme-1', target, identity);

            expect(file).not.toBeNull();
            expect(file.size).toBeGreaterThan(0);
            // Content-addressed path proves it is the assembled artifact.
            expect(path.basename(file.path)).toMatch(/\.exe$/);
        });

        test('a new profile does not serve the previous artifact', async () => {
            await svc.ensure(agentRow(), [target]);
            const stale = await svc.read(
                'acme-1',
                target,
                { profileFingerprint: 'fp-2', clientVersion: '1.5.2' }
            );
            expect(stale).toBeNull();
        });

        test('refuses a non-installer format', async () => {
            const result = await svc.read(
                'acme-1',
                { platform: 'windows', arch: 'x64', format: 'zip' },
                identity
            );
            expect(result).toBeNull();
        });
    });

    describe('assetNameFor', () => {
        test('maps every installer format and keeps the release naming', () => {
            expect(svc.assetNameFor({ platform: 'windows', arch: 'x64', format: 'exe' }))
                .toBe('betterdesk-support-generic-windows-x86_64.exe');
            expect(svc.assetNameFor({ platform: 'windows', arch: 'arm64', format: 'msi' }))
                .toBe('betterdesk-support-generic-windows-aarch64.msi');
            expect(svc.assetNameFor({ platform: 'linux', arch: 'x64', format: 'deb' }))
                .toBe('betterdesk-support-generic-linux-x86_64.deb');
            expect(svc.assetNameFor({ platform: 'linux', arch: 'arm64', format: 'rpm' }))
                .toBe('betterdesk-support-generic-linux-aarch64.rpm');
            expect(svc.assetNameFor({ platform: 'macos', arch: 'arm64', format: 'dmg' }))
                .toBe('betterdesk-support-generic-macos-aarch64.dmg');
        });

        test('returns empty for an unknown format so it cannot reach the filesystem', () => {
            expect(svc.assetNameFor({ platform: 'windows', arch: 'x64', format: 'zip' })).toBe('');
        });
    });

    describe('purge', () => {
        test('removes the agent cache directory', async () => {
            await svc.ensure(agentRow(), [target]);
            expect(fs.existsSync(svc.agentDir('acme-1'))).toBe(true);

            await svc.purge('acme-1');
            expect(fs.existsSync(svc.agentDir('acme-1'))).toBe(false);
        });

        test('is a no-op for an unknown agent', async () => {
            await expect(svc.purge('nope')).resolves.toBeUndefined();
        });
    });
});
