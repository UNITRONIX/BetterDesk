'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnSync } = require('child_process');

const {
    ABI_STAMP_NAME,
    NATIVE_PACKAGES,
    inspectConsoleAbiStamp,
    isConsoleAbiCurrent,
    probeConsoleNativeModules,
    readConsoleAbiStamp,
    verifyConsoleNodeModules,
    writeConsoleAbiStamp,
} = require('../lib/consoleNpmInstall');

const PROBE_SCRIPT = path.join(__dirname, '..', 'scripts', 'check-native-modules.js');

function runProbeCli(args) {
    return spawnSync(process.execPath, [PROBE_SCRIPT, ...args], { encoding: 'utf8' });
}

function makeTree() {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-native-'));
    fs.mkdirSync(path.join(root, 'node_modules'), { recursive: true });
    return root;
}

/**
 * A package that dies inside `require` is the #577 case: the process is gone
 * before Node can print an error, so only a child-process probe can see it.
 */
function installAbortingAddon(root, pkg = 'better-sqlite3') {
    const dir = path.join(root, 'node_modules', pkg);
    fs.mkdirSync(dir, { recursive: true });
    fs.writeFileSync(path.join(dir, 'package.json'), JSON.stringify({ name: pkg, main: 'index.js' }));
    fs.writeFileSync(path.join(dir, 'index.js'), 'process.abort();\n');
}

describe('console native addon probe (#577)', () => {
    let tmpRoot;

    afterEach(() => {
        if (tmpRoot) fs.rmSync(tmpRoot, { recursive: true, force: true });
        tmpRoot = null;
    });

    test('reports node ABI and a machine-readable module list', () => {
        tmpRoot = makeTree();
        const result = runProbeCli(['--root', tmpRoot, '--json']);

        const report = JSON.parse(result.stdout);
        expect(report.abi).toBe(process.versions.modules);
        expect(report.arch).toBe(process.arch);
        expect(Array.isArray(report.modules)).toBe(true);
        // Every addon is missing in an empty tree, so the probe must fail.
        expect(result.status).toBe(1);
        expect(report.ok).toBe(false);
        expect(report.failed).toEqual(expect.arrayContaining(['better-sqlite3', 'bcrypt']));
        // node-pty is optional: a missing copy degrades to the pipe fallback.
        expect(report.failed).not.toContain('node-pty');
        expect(report.degraded).toContain('node-pty');
    });

    test('an addon that dies on load is reported, not fatal to the probe', () => {
        tmpRoot = makeTree();
        installAbortingAddon(tmpRoot);

        const result = runProbeCli(['--root', tmpRoot, '--json']);
        const report = JSON.parse(result.stdout);

        expect(result.status).toBe(1);
        expect(report.ok).toBe(false);
        expect(report.failed).toContain('better-sqlite3');
        const entry = report.modules.find((m) => m.pkg === 'better-sqlite3');
        expect(entry.ok).toBe(false);
        // POSIX reports the signal; Windows only an exit status. Either way the
        // addon must be reported as broken rather than silently resolved.
        expect(entry.signal || entry.exitCode).toBeTruthy();
        // The probe itself survived the crash and still returned JSON.
        expect(report.modules.length).toBeGreaterThan(1);
    });

    test('--only restricts the probe to the named packages', () => {
        tmpRoot = makeTree();
        installAbortingAddon(tmpRoot, 'bcrypt');

        const result = runProbeCli(['--root', tmpRoot, '--only', 'bcrypt', '--json']);
        const report = JSON.parse(result.stdout);

        expect(report.modules).toHaveLength(1);
        // bcrypt is required, so a crash must still fail the probe.
        expect(result.status).toBe(1);
        expect(report.failed).toEqual(['bcrypt']);
    });

    test('probeConsoleNativeModules turns the child JSON into a report', () => {
        tmpRoot = makeTree();
        installAbortingAddon(tmpRoot);

        const report = probeConsoleNativeModules(tmpRoot, { only: ['better-sqlite3'] });

        expect(report.ok).toBe(false);
        expect(report.failed).toContain('better-sqlite3');
        expect(report.crashed.length).toBeGreaterThan(0);
        expect(report.nodeVersion).toBe(process.version);
    });

    test('probeConsoleNativeModules tolerates a probe that cannot run', () => {
        const report = probeConsoleNativeModules(path.join(__dirname, '..'), {
            scriptPath: path.join(os.tmpdir(), 'definitely-missing-probe.js'),
        });
        expect(report.ok).toBe(false);
        expect(report.error).toMatch(/probe script is missing/);
    });
});

describe('console ABI stamp (#577)', () => {
    let tmpRoot;

    beforeEach(() => {
        tmpRoot = makeTree();
    });

    afterEach(() => {
        fs.rmSync(tmpRoot, { recursive: true, force: true });
    });

    test('writeConsoleAbiStamp records this runtime and round-trips', () => {
        const written = writeConsoleAbiStamp(tmpRoot);
        expect(written).not.toBeNull();
        expect(fs.existsSync(path.join(tmpRoot, 'node_modules', ABI_STAMP_NAME))).toBe(true);

        const stamp = readConsoleAbiStamp(tmpRoot);
        expect(stamp.abi).toBe(process.versions.modules);
        expect(stamp.nodeVersion).toBe(process.version);
        expect(stamp.arch).toBe(process.arch);
    });

    test('a missing stamp counts as stale', () => {
        const result = inspectConsoleAbiStamp(tmpRoot);
        expect(result.current).toBe(false);
        expect(result.reason).toBe('missing');
    });

    test('an ABI mismatch is detected and reported', () => {
        writeConsoleAbiStamp(tmpRoot);
        const stale = inspectConsoleAbiStamp(tmpRoot, {
            abi: '1',
            arch: process.arch,
            platform: process.platform,
        });
        expect(stale.current).toBe(false);
        expect(stale.reason).toBe('abi-changed');
        expect(isConsoleAbiCurrent(tmpRoot, { abi: '1', arch: process.arch })).toBe(false);
    });

    test('an architecture change invalidates the stamp', () => {
        writeConsoleAbiStamp(tmpRoot);
        expect(isConsoleAbiCurrent(tmpRoot, {
            abi: process.versions.modules,
            arch: process.arch === 'x64' ? 'arm64' : 'x64',
        })).toBe(false);
    });
});

describe('verifyConsoleNodeModules loads addons instead of only resolving them (#577)', () => {
    let tmpRoot;

    beforeEach(() => {
        tmpRoot = makeTree();
        fs.writeFileSync(path.join(tmpRoot, 'package.json'), JSON.stringify({ name: 'console' }));
        fs.mkdirSync(path.join(tmpRoot, 'node_modules', 'express'), { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'node_modules', 'express', 'package.json'), '{"name":"express"}');
        fs.writeFileSync(path.join(tmpRoot, 'node_modules', 'express', 'index.js'), 'module.exports = {};\n');
    });

    afterEach(() => {
        fs.rmSync(tmpRoot, { recursive: true, force: true });
    });

    test('non-native packages are still resolved only', () => {
        expect(verifyConsoleNodeModules(tmpRoot, ['express'])).toBe(true);
    });

    test('an addon that resolves but crashes fails the check', () => {
        const probe = jest.fn(() => ({
            ok: false,
            modules: [],
            failed: ['better-sqlite3'],
            crashed: [{ pkg: 'better-sqlite3', signal: 'SIGSEGV' }],
            degraded: [],
        }));
        installAbortingAddon(tmpRoot);

        expect(verifyConsoleNodeModules(tmpRoot, ['better-sqlite3'], { probe })).toBe(false);
        // Only the addons that were asked for are probed.
        expect(probe).toHaveBeenCalledWith(tmpRoot, expect.objectContaining({ only: ['better-sqlite3'] }));
    });

    test('a broken optional addon does not fail a required-package check', () => {
        const probe = jest.fn(() => ({
            ok: true,
            modules: [],
            failed: [],
            crashed: [],
            degraded: ['node-pty'],
        }));
        expect(verifyConsoleNodeModules(tmpRoot, ['express'], { probe })).toBe(true);
        // express is not native, so no addon probe is needed at all.
        expect(probe).not.toHaveBeenCalled();
    });
});

describe('NATIVE_PACKAGES', () => {
    test('lists the compiled console dependencies', () => {
        expect(NATIVE_PACKAGES).toEqual(expect.arrayContaining(['better-sqlite3', 'bcrypt', 'node-pty']));
    });
});

describe('node-pty is loaded lazily (#577)', () => {
    const PTY_CACHE_PATTERN = /node_modules[\\/]node-pty[\\/]/;

    afterEach(() => {
        jest.dontMock('../lib/consoleNpmInstall');
        jest.resetModules();
    });

    test('requiring the terminal proxy does not load the addon', () => {
        let proxy;
        jest.isolateModules(() => {
            proxy = require('../services/serverTerminalProxy');
        });

        // Eagerly requiring node-pty at module load is what killed the console
        // before it could print a banner: the crash cannot be caught.
        const loaded = Object.keys(require.cache).some((file) => PTY_CACHE_PATTERN.test(file));
        expect(loaded).toBe(false);
        expect(typeof proxy.isPtyAvailable).toBe('function');
    });

    test('a failing probe disables the PTY instead of loading a crashing addon', () => {
        jest.isolateModules(() => {
            jest.doMock('../lib/consoleNpmInstall', () => ({
                probeConsoleNativeModules: () => ({
                    ok: false,
                    modules: [],
                    failed: [],
                    crashed: [{ pkg: 'node-pty', signal: 'SIGSEGV' }],
                    degraded: [],
                }),
            }));
            const proxy = require('../services/serverTerminalProxy');

            // Must degrade to the pipe fallback rather than `require` a module
            // that would take the whole process down.
            expect(proxy.isPtyAvailable()).toBe(false);
            const loaded = Object.keys(require.cache).some((file) => PTY_CACHE_PATTERN.test(file));
            expect(loaded).toBe(false);
        });
    });
});
