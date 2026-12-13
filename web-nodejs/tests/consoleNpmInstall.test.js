'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const {
    DEFAULT_REQUIRED_PACKAGES,
    buildNpmInstallEnv,
    ensureConsoleNpmDirs,
    runConsoleNpmInstall,
    verifyConsoleNodeModules,
} = require('../lib/consoleNpmInstall');

describe('consoleNpmInstall', () => {
    let tmpRoot;
    let dataDir;

    beforeEach(() => {
        tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-npm-'));
        dataDir = path.join(tmpRoot, 'data');
        fs.mkdirSync(dataDir, { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'package.json'), JSON.stringify({
            name: 'test-console',
            dependencies: { express: '^4.18.0' },
        }));
    });

    afterEach(() => {
        fs.rmSync(tmpRoot, { recursive: true, force: true });
    });

    test('buildNpmInstallEnv uses writable cache and HOME under dataDir', () => {
        const env = buildNpmInstallEnv(dataDir, {});
        expect(env.HOME).toBe(path.join(dataDir, 'service-home'));
        expect(env.npm_config_cache).toBe(path.join(dataDir, 'npm-cache'));
        expect(fs.existsSync(env.HOME)).toBe(true);
        expect(fs.existsSync(env.npm_config_cache)).toBe(true);
    });

    test('runConsoleNpmInstall retries and reports nodeModulesOk on failure', () => {
        let calls = 0;
        const execSync = () => {
            calls += 1;
            const err = new Error('EACCES cache');
            err.stderr = Buffer.from('npm ERR! EACCES');
            throw err;
        };
        fs.mkdirSync(path.join(tmpRoot, 'node_modules', 'express'), { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'node_modules', 'express', 'package.json'), '{}');
        const result = runConsoleNpmInstall({
            rootDir: tmpRoot,
            dataDir,
            execSync,
        });
        expect(calls).toBe(2);
        expect(result.success).toBe(false);
        expect(result.nodeModulesOk).toBe(false);
    });

    test('verifyConsoleNodeModules checks required packages', () => {
        fs.mkdirSync(path.join(tmpRoot, 'node_modules', 'express'), { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'node_modules', 'express', 'index.js'), 'module.exports = {};\n');
        fs.writeFileSync(path.join(tmpRoot, 'node_modules', 'express', 'package.json'), '{"name":"express"}');
        expect(verifyConsoleNodeModules(tmpRoot, ['express'])).toBe(true);
        expect(verifyConsoleNodeModules(tmpRoot, ['missing-package-xyz'])).toBe(false);
    });

    test('compression counts as a required console package (#568)', () => {
        // The middleware degrades to identity responses when the package is
        // absent, so a missing copy must be reported as an incomplete install
        // rather than pass silently.
        expect(DEFAULT_REQUIRED_PACKAGES).toContain('compression');
        expect(verifyConsoleNodeModules(tmpRoot, ['compression'])).toBe(false);
    });

    test('ensureConsoleNpmDirs is idempotent', () => {
        ensureConsoleNpmDirs(dataDir);
        ensureConsoleNpmDirs(dataDir);
        expect(fs.existsSync(path.join(dataDir, 'npm-cache'))).toBe(true);
        expect(fs.existsSync(path.join(dataDir, 'service-home', '.npm'))).toBe(true);
    });

    test('rebuild runs npm rebuild after install and reports the probe (#577)', () => {
        const commands = [];
        const execSync = (command) => {
            commands.push(command);
        };
        const probe = jest.fn(() => ({ ok: true, modules: [], failed: [], crashed: [], degraded: [] }));

        const result = runConsoleNpmInstall({
            rootDir: tmpRoot,
            dataDir,
            execSync,
            rebuild: true,
            probe,
        });

        expect(result.success).toBe(true);
        expect(result.rebuilt).toBe(true);
        expect(result.nativeOk).toBe(true);
        expect(commands[0]).toContain('npm install');
        expect(commands[1]).toContain('npm rebuild');
        expect(commands[1]).not.toContain('--build-from-source');
    });

    test('rebuild falls back to --build-from-source when the first rebuild fails', () => {
        const commands = [];
        const execSync = (command) => {
            commands.push(command);
            if (command.includes('npm rebuild') && !command.includes('--build-from-source')) {
                const err = new Error('prebuilt binary download failed');
                err.stderr = Buffer.from('npm ERR! prebuild-install');
                throw err;
            }
        };
        const probe = jest.fn(() => ({ ok: true, modules: [], failed: [], crashed: [], degraded: [] }));

        const result = runConsoleNpmInstall({
            rootDir: tmpRoot,
            dataDir,
            execSync,
            rebuild: true,
            probe,
        });

        expect(result.rebuilt).toBe(true);
        expect(commands.some((c) => c.includes('--build-from-source'))).toBe(true);
    });

    test('a failing probe after a successful install is reported, not hidden', () => {
        const execSync = () => { /* install succeeds */ };
        const probe = jest.fn(() => ({
            ok: false,
            modules: [],
            failed: ['better-sqlite3'],
            crashed: [{ pkg: 'better-sqlite3', signal: 'SIGSEGV' }],
            degraded: [],
        }));

        const result = runConsoleNpmInstall({
            rootDir: tmpRoot,
            dataDir,
            execSync,
            rebuild: true,
            probe,
        });

        expect(result.success).toBe(true);
        expect(result.nativeOk).toBe(false);
        expect(result.nodeModulesOk).toBe(false);
        expect(result.error).toMatch(/better-sqlite3/);
    });

    test('no rebuild is requested unless asked for', () => {
        const commands = [];
        const probe = jest.fn(() => ({ ok: true, modules: [], failed: [], crashed: [], degraded: [] }));
        runConsoleNpmInstall({
            rootDir: tmpRoot,
            dataDir,
            execSync: (command) => { commands.push(command); },
            probe,
        });
        expect(commands.some((c) => c.includes('npm rebuild'))).toBe(false);
    });
});
