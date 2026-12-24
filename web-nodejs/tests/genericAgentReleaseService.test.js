'use strict';

const crypto = require('crypto');
const fs = require('fs/promises');
const https = require('https');
const os = require('os');
const path = require('path');
const { EventEmitter } = require('events');
const nacl = require('tweetnacl');
const config = require('../config/config');
const {
    resolveAllowedGithubHost,
    GITHUB_FETCH_HOSTS,
    importLatest,
    listCached,
    resolveAsset,
    selectLatestRelease,
    followsDevelopmentChannel,
} = require('../services/genericAgentReleaseService');

describe('genericAgentReleaseService GitHub redirect allowlist', () => {
    it('allows the same GitHub download hosts as supportGeneratorModule (incl. release-assets CDN)', () => {
        expect(resolveAllowedGithubHost('release-assets.githubusercontent.com'))
            .toBe('release-assets.githubusercontent.com');
        expect(resolveAllowedGithubHost('objects.githubusercontent.com'))
            .toBe('objects.githubusercontent.com');
        expect(resolveAllowedGithubHost('api.github.com')).toBe('api.github.com');
        expect(resolveAllowedGithubHost('github.com')).toBe('github.com');
        expect(Object.keys(GITHUB_FETCH_HOSTS).sort()).toEqual([
            'api.github.com',
            'github.com',
            'objects.githubusercontent.com',
            'release-assets.githubusercontent.com',
        ].sort());
    });

    it('rejects unrelated redirect hosts (SSRF guard)', () => {
        expect(resolveAllowedGithubHost('evil.example')).toBeNull();
        expect(resolveAllowedGithubHost('127.0.0.1')).toBeNull();
        expect(resolveAllowedGithubHost('')).toBeNull();
    });
});

describe('configured Windows Support releases', () => {
    let dataDir;
    let previousDataDir;
    const tag = 'support-qs-v1.2.3';
    const repo = 'example/quick-support';
    const api = `https://api.github.com/repos/${repo}/releases`;
    const key = nacl.sign.keyPair();
    const portable = 'betterdesk-support-configured-windows-x86_64.exe';
    const setup = 'betterdesk-support-configured-windows-x86_64-install.exe';
    const requests = new Map();

    beforeEach(async () => {
        dataDir = await fs.mkdtemp(path.join(os.tmpdir(), 'bd-qs-releases-'));
        previousDataDir = config.dataDir;
        config.dataDir = dataDir;
        jest.replaceProperty(process, 'env', {
            ...process.env,
            BETTERDESK_SUPPORT_RELEASE_KIND: 'configured-windows',
            BETTERDESK_SUPPORT_RELEASE_REPO: repo,
            BETTERDESK_SUPPORT_RELEASE_PUBLIC_KEY: Buffer.from(key.publicKey).toString('base64'),
            BETTERDESK_GITHUB_TOKEN: 'test-token',
        });
        requests.clear();
        jest.spyOn(https, 'get').mockImplementation((url, options, callback) => {
            const result = requests.get(url);
            if (!result) throw new Error(`Unexpected request for ${url}`);
            expect(options.headers.Authorization).toBe(
                new URL(url).hostname === 'api.github.com' ? 'Bearer test-token' : undefined,
            );
            const req = new EventEmitter();
            queueMicrotask(() => {
                const res = Object.assign(new EventEmitter(), {
                    statusCode: result.statusCode || 200,
                    headers: result.headers || {},
                    resume() {},
                });
                callback(res);
                res.emit('data', result.body || Buffer.alloc(0));
                res.emit('end');
            });
            return req;
        });
    });

    afterEach(async () => {
        jest.restoreAllMocks();
        config.dataDir = previousDataDir;
        await fs.rm(dataDir, { recursive: true, force: true });
    });

    function setupRelease(names) {
        const files = new Map(names.map((name) => [name, Buffer.from(`MZ${name}`)]));
        const assets = names.map((name) => ({
            name, platform: 'windows', arch: 'x86_64', format: name === setup ? 'setup-exe' : 'exe',
            size: files.get(name).length,
            sha256: crypto.createHash('sha256').update(files.get(name)).digest('hex'),
        }));
        const manifest = Buffer.from(JSON.stringify({
            schema_version: 1, sku: 'betterdesk-support', generic: false, external_config: false, assets,
        }));
        files.set('manifest.json', manifest);
        files.set('SHA256SUMS', Buffer.from(assets.map((asset) => `${asset.sha256}  ${asset.name}\n`).join('')));
        files.set('manifest.sig', Buffer.from(Buffer.from(nacl.sign.detached(manifest, key.secretKey)).toString('base64')));
        const releaseAssets = Array.from(files, ([name, body], index) => {
            const id = index + 1;
            const cdn = `https://release-assets.githubusercontent.com/${id}`;
            requests.set(`${api}/assets/${id}`, { statusCode: 302, headers: { location: cdn } });
            requests.set(cdn, { body });
            return { id, name };
        });
        requests.set(`${api}?per_page=30`, { body: Buffer.from(JSON.stringify([
            { tag_name: 'support-v9.9.9' },
            { tag_name: tag, assets: releaseAssets },
        ])) });
    }

    it('imports, reuses and serves the signed pair from a private release', async () => {
        setupRelease([portable, setup]);
        const imported = await importLatest();
        expect(imported.tag).toBe(tag);
        expect(imported.alreadyImported).toBe(false);
        expect((await importLatest()).alreadyImported).toBe(true);
        expect((await listCached()).map((release) => release.tag)).toEqual([tag]);
        expect(await fs.readFile(await resolveAsset(tag, portable), 'utf8')).toBe(`MZ${portable}`);
    });

    it('rejects a signed release with an incomplete EXE pair', async () => {
        setupRelease([portable]);
        await expect(importLatest()).rejects.toThrow('generic_agent_release_manifest_invalid');
        expect(await listCached()).toEqual([]);
    });
});

describe('genericAgentReleaseService development release channel (#596)', () => {
    // GitHub lists releases newest-first, which is what selectLatestRelease walks.
    const releases = [
        { tag_name: 'support-v1.5.1-89-dev.89-73e0b25', draft: false, prerelease: true },
        { tag_name: 'support-v1.5.2', draft: false, prerelease: false },
    ];

    it('skips prereleases on the stable channel', () => {
        expect(selectLatestRelease(releases, false).tag_name).toBe('support-v1.5.2');
    });

    it('takes the newest dev prerelease on the development channel', () => {
        expect(selectLatestRelease(releases, true).tag_name)
            .toBe('support-v1.5.1-89-dev.89-73e0b25');
    });

    it('follows UPDATE_GITHUB_BRANCH=dev unless the channel variable says otherwise', () => {
        const previous = {
            UPDATE_GITHUB_BRANCH: process.env.UPDATE_GITHUB_BRANCH,
            BETTERDESK_SUPPORT_RELEASE_CHANNEL: process.env.BETTERDESK_SUPPORT_RELEASE_CHANNEL,
        };
        try {
            delete process.env.BETTERDESK_SUPPORT_RELEASE_CHANNEL;
            process.env.UPDATE_GITHUB_BRANCH = 'dev';
            expect(followsDevelopmentChannel()).toBe(true);

            process.env.BETTERDESK_SUPPORT_RELEASE_CHANNEL = 'stable';
            expect(followsDevelopmentChannel()).toBe(false);

            delete process.env.UPDATE_GITHUB_BRANCH;
            process.env.BETTERDESK_SUPPORT_RELEASE_CHANNEL = 'development';
            expect(followsDevelopmentChannel()).toBe(true);

            delete process.env.UPDATE_GITHUB_BRANCH;
            delete process.env.BETTERDESK_SUPPORT_RELEASE_CHANNEL;
            expect(followsDevelopmentChannel()).toBe(false);
        } finally {
            for (const [key, value] of Object.entries(previous)) {
                if (value === undefined) delete process.env[key];
                else process.env[key] = value;
            }
        }
    });

    it('ignores drafts and foreign tag prefixes on either channel', () => {
        expect(selectLatestRelease([
            { tag_name: 'support-v9.9.9', draft: true, prerelease: true },
            { tag_name: 'v1.5.2', draft: false, prerelease: false },
        ], true)).toBeNull();
    });
});
