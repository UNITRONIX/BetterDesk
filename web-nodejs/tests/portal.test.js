'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const vm = require('vm');
const express = require('express');
const request = require('supertest');
const { createTestApp } = require('./helpers');

jest.mock('../services/database', () => ({}));
jest.mock('../services/betterdeskApi', () => ({}));
jest.mock('../services/genericAgentReleaseService', () => ({
    listCached: jest.fn(),
    resolveAsset: jest.fn(),
    root: jest.fn(() => require('path').join(__dirname, '..', 'data', 'modules', 'betterdesk-support-releases')),
}));

const releases = require('../services/genericAgentReleaseService');
const security = require('../middleware/security');
const routes = require('../routes/phase4_5.routes');
const script = fs.readFileSync(path.join(__dirname, '../public/js/portal.js'), 'utf8');
const installer = {
    platform: 'windows', arch: 'x64', format: 'exe',
    url: 'https://console.example/downloads/generic-agent/support-v0.0.4/agent.exe',
};

function buildApp() {
    const app = createTestApp();
    app.use(security);
    app.use(express.static(path.join(__dirname, '../public')));
    app.use(routes);
    return app;
}

// Reject HTML sinks so metadata must pass through text nodes in these tests.
function element(tag) {
    return {
        tag, children: [],
        set innerHTML(_value) { throw new Error('Unsafe HTML sink'); },
        append(...children) { this.children.push(...children); },
        replaceChildren(...children) { this.children = children; },
        setAttribute(name, value) { this[name] = value; },
        addEventListener(name, callback) { this[name] = callback; },
    };
}

async function render(data, response = {}) {
    const grid = element('div');
    grid.instructions = {
        'windows-quicksupport-instructions': { hidden: true },
        'windows-generic-instructions': { hidden: true },
        'package-switch': { hidden: true },
        'show-portable': element('button'),
        'show-installers': element('button'),
    };
    const fetch = jest.fn();
    if (response instanceof Error) fetch.mockRejectedValue(response);
    else fetch.mockResolvedValue({ ok: true, json: async () => data, ...response });
    vm.runInNewContext(script, {
        document: {
            getElementById: id => id === 'installer-grid' ? grid : grid.instructions[id],
            createElement: element,
        },
        window: { location: { origin: 'https://console.example' } },
        URL, fetch, Object,
    });
    await new Promise(setImmediate);
    expect(fetch).toHaveBeenCalledWith('/api/portal/installers', { credentials: 'omit' });
    return grid;
}

describe('Public installer portal', () => {
    beforeEach(() => {
        releases.listCached.mockResolvedValue([]);
        releases.root.mockReturnValue(path.join(__dirname, '..', 'data', 'modules', 'betterdesk-support-releases'));
    });

    test('serves an anonymous page and same-origin script under restrictive CSP', async () => {
        const app = buildApp();
        const page = await request(app).get('/portal');
        expect(page.status).toBe(200);
        expect(page.text).toContain('generic, signed releases');
        expect(page.text).toContain('Preconfigured signed clients require the server Generator');
        expect(page.text.match(/<script\b[^>]*>/gi)).toEqual(['<script src="/js/portal.js" defer>']);
        expect(page.text).not.toMatch(/\son\w+\s*=/i);
        const csp = page.headers['content-security-policy'];
        expect(csp).toMatch(/script-src 'self' 'nonce-[^']+'/);
        expect(csp).toContain("script-src-attr 'none'");
        expect(csp.match(/script-src ([^;]+)/)[1]).not.toContain('unsafe-');
        expect(page.headers['x-frame-options']).toBe('SAMEORIGIN');
        expect(page.headers['x-content-type-options']).toBe('nosniff');
        expect(page.headers['permissions-policy']).toContain('geolocation=()');
        const js = await request(app).get('/js/portal.js');
        expect(js.status).toBe(200);
        expect(js.headers['content-type']).toMatch(/javascript/);
        expect(js.text).toBe(script);
    });

    test('returns cached installer metadata without authentication', async () => {
        releases.listCached.mockResolvedValue([{ tag: 'support-v0.0.4', manifest: {
            assets: [{ platform: 'windows', arch: 'x64', format: 'exe', name: 'agent setup.exe' }],
        } }]);
        const res = await request(buildApp()).get('/api/portal/installers').set('Host', 'console.example');
        expect(res.status).toBe(200);
        expect(res.body).toEqual({
            success: true,
            release: 'support-v0.0.4',
            reason: null,
            installers: [{
                ...installer, release: 'support-v0.0.4',
                url: 'http://console.example/downloads/generic-agent/support-v0.0.4/agent%20setup.exe',
            }],
        });
    });

    test('returns an empty list when no release is cached', async () => {
        const res = await request(buildApp()).get('/api/portal/installers');
        expect(res.status).toBe(200);
        expect(res.body.success).toBe(true);
        expect(res.body.release).toBeNull();
        expect(res.body.installers).toEqual([]);
        expect(['no_release_imported', 'release_cache_incomplete']).toContain(res.body.reason);
    });

    test('shows configured QuickSupport instructions for imported EXEs', async () => {
        releases.listCached.mockResolvedValue([{ tag: 'support-qs-v1.0.0', manifest: {
            generic: false,
            assets: [{ platform: 'windows', arch: 'x86_64', format: 'setup-exe',
                name: 'betterdesk-support-configured-windows-x86_64-install.exe' }],
        } }]);
        const res = await request(buildApp()).get('/api/portal/installers').set('Host', 'console.example');
        expect(res.body.installers[0].configured).toBe(true);
        const configured = res.body.installers.map((item) => ({
            ...item, url: new URL(item.url).pathname,
        }));
        const grid = await render({ success: true, installers: configured });
        expect(grid.instructions['windows-quicksupport-instructions'].hidden).toBe(false);
        expect(grid.instructions['windows-generic-instructions'].hidden).toBe(true);
        expect(grid.instructions['package-switch'].hidden).toBe(true);
        expect(grid.children[0].children[1].textContent).toContain('Installer EXE');
    });

    test('keeps verified download assets publicly accessible', async () => {
        releases.resolveAsset.mockResolvedValueOnce(__filename);
        const res = await request(buildApp()).get('/downloads/generic-agent/support-v0.0.4/agent.exe');
        expect(res.status).toBe(200);
        expect(res.headers['content-disposition']).toContain('attachment;');
        expect(releases.resolveAsset).toHaveBeenCalledWith('support-v0.0.4', 'agent.exe');
    });

    test('serves configured Windows EXEs as-is and gives them priority over generic Windows releases', async () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'betterdesk-portal-'));
        const names = ['betterdesk-support-configured-windows-x86_64.exe',
            'betterdesk-support-configured-windows-x86_64-install.exe'];
        const previousRoot = process.env.BETTERDESK_PORTAL_WINDOWS_QS_DIR;
        process.env.BETTERDESK_PORTAL_WINDOWS_QS_DIR = root;
        try {
            releases.listCached.mockResolvedValue([{ tag: 'support-v0.0.4', manifest: { assets: [
                { platform: 'windows', arch: 'x86_64', format: 'exe', name: 'generic.exe' },
                { platform: 'linux', arch: 'x86_64', format: 'portable', name: 'linux.tar.gz' },
            ] } }]);
            for (const name of names) fs.writeFileSync(path.join(root, name), name);
            fs.writeFileSync(path.join(root, 'signing.seed'), 'private fixture');
            const app = buildApp();
            const response = await request(app).get('/api/portal/installers');
            const windows = response.body.installers.filter((asset) => asset.platform === 'windows');
            expect(windows.map(({ format }) => format).sort()).toEqual(['exe', 'setup-exe']);
            expect(response.body.installers.some(({ platform }) => platform === 'linux')).toBe(true);
            for (const name of names) {
                const url = `/downloads/configured-agent/${name}`;
                expect(windows.some((asset) => asset.url === url)).toBe(true);
                const download = await request(app).get(url);
                expect(download.status).toBe(200);
                expect(download.headers['content-disposition']).toContain(name);
                expect(download.body.toString()).toBe(name);
            }
            expect((await request(app).get('/downloads/configured-agent/signing.seed')).status).toBe(404);
            const grid = await render({ success: true, installers: windows });
            expect(grid.instructions['windows-quicksupport-instructions'].hidden).toBe(false);
            expect(grid.instructions['windows-generic-instructions'].hidden).toBe(true);
            expect(grid.children.map((card) => card.children[1].textContent)).toEqual(['x86_64 · Portable EXE']);
            grid.instructions['show-installers'].click();
            expect(grid.children.map((card) => card.children[1].textContent)).toEqual(['x86_64 · Installer EXE']);
        } finally {
            if (previousRoot === undefined) delete process.env.BETTERDESK_PORTAL_WINDOWS_QS_DIR;
            else process.env.BETTERDESK_PORTAL_WINDOWS_QS_DIR = previousRoot;
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    test.each(['/api/users/me/profile', '/api/agent-templates'])('keeps %s authenticated', async (url) => {
        expect((await request(buildApp()).get(url)).status).toBe(401);
    });

    test('renders installer cards and working download URLs', async () => {
        const grid = await render({ success: true, installers: [installer] });
        expect(grid.children).toHaveLength(1);
        expect(grid.instructions['windows-quicksupport-instructions'].hidden).toBe(true);
        expect(grid.instructions['windows-generic-instructions'].hidden).toBe(true);
        const [heading, arch, link] = grid.children[0].children;
        expect(heading.textContent).toBe('Windows');
        expect(arch.textContent).toBe('x64 · Portable EXE');
        expect(link.href).toBe(installer.url);
    });

    test('switches between portable packages and installers across platforms', async () => {
        const packages = [
            { ...installer, format: 'portable' },
            { ...installer, format: 'msi' },
            { ...installer, platform: 'linux', format: 'deb' },
            { ...installer, platform: 'macos', format: 'dmg' },
            { ...installer, platform: 'macos', format: 'portable' },
        ];
        const grid = await render({ success: true, installers: packages });
        const controls = grid.instructions;
        const platformNames = () => grid.children.map((card) => card.children[0].textContent);

        expect(controls['package-switch'].hidden).toBe(false);
        expect(controls['show-portable']['aria-pressed']).toBe('true');
        expect(controls['windows-generic-instructions'].hidden).toBe(false);
        expect(platformNames()).toEqual(['Windows', 'macOS']);

        controls['show-installers'].click();
        expect(controls['show-installers']['aria-pressed']).toBe('true');
        expect(controls['show-portable']['aria-pressed']).toBe('false');
        expect(controls['windows-generic-instructions'].hidden).toBe(true);
        expect(platformNames()).toEqual(['Windows', 'Linux', 'macOS']);

        controls['show-portable'].click();
        expect(platformNames()).toEqual(['Windows', 'macOS']);
    });

    test('prefers Windows EXEs and keeps ZIP and MSI as fallbacks per architecture', async () => {
        const grid = await render({
            success: true,
            installers: [
                { ...installer, format: 'portable' },
                { ...installer, format: 'msi' },
                installer,
                { ...installer, format: 'setup-exe' },
                { ...installer, arch: 'aarch64', format: 'portable' },
                { ...installer, arch: 'aarch64', format: 'msi' },
            ],
        });
        const formats = () => grid.children.map((card) => card.children[1].textContent);
        expect(formats()).toEqual(['x64 · Portable EXE', 'aarch64 · portable']);
        expect(grid.instructions['windows-generic-instructions'].hidden).toBe(false);
        grid.instructions['show-installers'].click();
        expect(formats()).toEqual(['x64 · Installer EXE', 'aarch64 · msi']);
    });

    test('renders the empty state', async () => {
        const grid = await render({ success: true, installers: [] });
        expect(grid.children[0].textContent).toBe('No installers available yet.');
    });

    test('renders diagnostic empty states from reason codes', async () => {
        const missing = await render({ success: true, reason: 'no_release_imported', installers: [] });
        expect(missing.children[0].textContent).toContain('published by your administrator');
        const incomplete = await render({ success: true, reason: 'release_cache_incomplete', installers: [] });
        expect(incomplete.children[0].textContent).toContain('files are incomplete');
    });

    test.each([
        [null, {}],
        [{ success: false, installers: [] }, {}],
        [{ success: true, installers: [] }, { ok: false }],
        [null, { json: async () => { throw new Error('Invalid JSON'); } }],
        [null, new Error('Network unavailable')],
    ])('renders an error for unsuccessful or malformed responses (%#)', async (data, response) => {
        const grid = await render(data, response);
        expect(grid.children[0].textContent).toBe('Failed to load installers.');
    });

    test('renders untrusted metadata as text', async () => {
        const metadata = '<img src=x onerror=alert(1)>';
        const grid = await render({ success: true, installers: [{ ...installer, platform: metadata, arch: metadata, format: metadata }] });
        const [heading, arch] = grid.children[0].children;
        expect(heading.textContent).toBe(metadata);
        expect(arch.textContent).toBe(metadata + ' · ' + metadata);
    });

    test.each(['javascript:alert(1)', 'https://evil.example/agent.exe', '//evil.example/agent.exe', '/api/users/me/profile'])('rejects unsafe download URL %s', async (url) => {
        const grid = await render({ success: true, installers: [{ ...installer, url }] });
        expect(grid.children[0].textContent).toBe('Failed to load installers.');
    });
});
