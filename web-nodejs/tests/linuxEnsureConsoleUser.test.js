'use strict';

const path = require('path');
const fs = require('fs');
const os = require('os');
const {
    buildUpdateSudoersContent,
    resolveSystemctlPath,
    getSharedGoDataDirPermissionSteps,
    listSharedGoDataFiles,
    applySharedGoFilePermissions,
    verifyConsoleUserAccess,
    resolveConsoleDataDir,
    extractWorkingDirectory,
    consoleRootMismatchWarning,
    readEnvFileValue,
    isTruthyEnvValue,
    resolveLetsEncryptLiveDir,
    shouldRedeployLetsEncryptMaterial,
    safeCopyTlsFile,
    upsertEnvFileValue,
    migrateServiceUserFromRoot,
    repairInvalidServiceUserLine,
    serviceUserLineIsValid,
    SHARED_GO_DATA_DIR_MODE,
    SHARED_GO_SSL_DIR_MODE,
    SVC_USER,
    PRIVILEGED_HELPER_PATH,
} = require('../scripts/linux-ensure-console-user');
const { ensureBindCapabilityInServiceUnit } = require('../lib/privilegedPorts');

describe('linux-ensure-console-user helpers', () => {
    test('buildUpdateSudoersContent allows only the fixed root-owned broker', () => {
        const content = buildUpdateSudoersContent();
        expect(content).toContain('# Managed by BetterDesk linux-ensure-console-user.js');
        expect(content).toContain(
            `${SVC_USER} ALL=(root) NOPASSWD: ${process.execPath} ${PRIVILEGED_HELPER_PATH}`,
        );
        expect(content).not.toContain('linux-deploy-server-binary.js');
        expect(content).not.toContain('linux-write-systemd-unit.js');
        expect(content).not.toContain('systemctl');
        expect(content).not.toContain('journalctl');
    });

    test('resolveSystemctlPath returns an existing path when available', () => {
        const resolved = resolveSystemctlPath();
        expect(typeof resolved).toBe('string');
        expect(resolved.endsWith('systemctl')).toBe(true);
    });

    test('ensureBindCapabilityInServiceUnit inserts capability lines after User=', () => {
        const unit = [
            '[Service]',
            'User=betterdesk',
            'ExecStart=/usr/bin/node server.js',
        ].join('\n');
        const patched = ensureBindCapabilityInServiceUnit(unit);
        expect(patched.changed).toBe(true);
        expect(patched.content.indexOf('User=betterdesk')).toBeLessThan(
            patched.content.indexOf('AmbientCapabilities=CAP_NET_BIND_SERVICE')
        );
    });

    test('getSharedGoDataDirPermissionSteps uses setgid modes for Go data dir (#206)', () => {
        const rustdeskPath = '/opt/betterdesk';
        const steps = getSharedGoDataDirPermissionSteps(rustdeskPath, SVC_USER);
        expect(steps).toEqual(expect.arrayContaining([
            { bin: 'chown', args: [`root:${SVC_USER}`, rustdeskPath] },
            { bin: 'chmod', args: [SHARED_GO_DATA_DIR_MODE, rustdeskPath] },
            { bin: 'chown', args: [`root:${SVC_USER}`, path.join(rustdeskPath, 'ssl')] },
            { bin: 'chmod', args: [SHARED_GO_SSL_DIR_MODE, path.join(rustdeskPath, 'ssl')] },
        ]));
        expect(SHARED_GO_DATA_DIR_MODE).toBe('2770');
        expect(SHARED_GO_SSL_DIR_MODE).toBe('2750');
    });

    test('listSharedGoDataFiles includes sqlite db and wal/shm sidecars', () => {
        const base = '/opt/betterdesk';
        const files = listSharedGoDataFiles(base);
        expect(files).toContain(path.join(base, '.env'));
        expect(files).toContain(path.join(base, 'db_v2.sqlite3'));
        expect(files).toContain(path.join(base, 'db_v2.sqlite3-wal'));
        expect(files).toContain(path.join(base, 'db_v2.sqlite3-shm'));
        expect(files).toContain(path.join(base, '.api_key'));
        expect(files).toContain(path.join(base, 'id_ed25519'));
        expect(files).toContain(path.join(base, 'mesh_agent_server.pem'));
        expect(files).toContain(path.join(base, 'blocklist.txt'));
        expect(files).toContain(path.join(base, 'audit.jsonl'));
    });

    test('applySharedGoFilePermissions sets group rw on db files', () => {
        const tmpDb = path.join(os.tmpdir(), `db_v2.sqlite3-test-${Date.now()}`);
        fs.writeFileSync(tmpDb, '');
        try {
            const calls = [];
            const runFn = (bin, args) => { calls.push([bin, ...args]); };
            applySharedGoFilePermissions(tmpDb, SVC_USER, runFn);
            expect(calls).toEqual([
                ['chown', `root:${SVC_USER}`, tmpDb],
                ['chmod', 'g+r', tmpDb],
                ['chmod', 'g+rw', tmpDb],
            ]);
        } finally {
            fs.unlinkSync(tmpDb);
        }
    });

    test('applySharedGoFilePermissions keeps the server key readable and the mesh cert writable (#572)', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-key-perm-'));
        const keyPath = path.join(dir, 'id_ed25519');
        const meshPath = path.join(dir, 'mesh_agent_server.pem');
        fs.writeFileSync(keyPath, 'key');
        fs.writeFileSync(meshPath, 'pem');
        try {
            const keyCalls = [];
            applySharedGoFilePermissions(keyPath, SVC_USER, (bin, args) => {
                keyCalls.push([bin, ...args]);
            });
            expect(keyCalls).toEqual([
                ['chown', `root:${SVC_USER}`, keyPath],
                ['chmod', 'g+r', keyPath],
                ['chmod', '640', keyPath],
            ]);
            const meshCalls = [];
            applySharedGoFilePermissions(meshPath, SVC_USER, (bin, args) => {
                meshCalls.push([bin, ...args]);
            });
            expect(meshCalls).toEqual([
                ['chown', `root:${SVC_USER}`, meshPath],
                ['chmod', 'g+r', meshPath],
                ['chmod', 'g+rw', meshPath],
            ]);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    test('verifies Go data directory as writable for SQLite sidecars (#568)', () => {
        const accesses = [];
        const result = verifyConsoleUserAccess({
            userExistsCheck: () => true,
            consolePath: '/opt/BetterDeskConsole',
            rustdeskPath: '/opt/rustdesk',
            sharedFiles: [
                '/opt/rustdesk/blocklist.txt',
                path.join('/opt/rustdesk', 'ssl', 'betterdesk.key'),
            ],
            fileExists: () => true,
            verifyAccess: (targetPath, mode, label, verb) => {
                accesses.push({ targetPath, mode, label, verb });
                return { ok: true };
            },
        });

        expect(result).toEqual({ ok: true });
        expect(accesses).toEqual([
            {
                targetPath: path.join('/opt/BetterDeskConsole', 'data'),
                mode: fs.constants.W_OK,
                label: 'console data',
                verb: 'write',
            },
            {
                targetPath: '/opt/rustdesk',
                mode: fs.constants.W_OK,
                label: 'Go server data',
                verb: 'write',
            },
            {
                targetPath: '/opt/rustdesk/blocklist.txt',
                mode: fs.constants.W_OK,
                label: 'Go server shared file',
                verb: 'write',
            },
            {
                targetPath: path.join('/opt/rustdesk', 'ssl', 'betterdesk.key'),
                mode: fs.constants.R_OK,
                label: 'Go TLS material',
                verb: 'read',
            },
        ]);
    });

    test('prefers configured DATA_DIR for console data write check (#535)', () => {
        const accesses = [];
        const customData = '/var/lib/betterdesk-console-data';
        const result = verifyConsoleUserAccess({
            userExistsCheck: () => true,
            consolePath: '/opt/BetterDeskConsole',
            configuredDataDir: customData,
            rustdeskPath: '/opt/rustdesk',
            sharedFiles: [],
            fileExists: () => false,
            verifyAccess: (targetPath, mode, label, verb) => {
                accesses.push({ targetPath, mode, label, verb });
                return { ok: true };
            },
        });
        expect(result.ok).toBe(true);
        expect(accesses[0]).toEqual({
            targetPath: path.resolve(customData),
            mode: fs.constants.W_OK,
            label: 'console data',
            verb: 'write',
        });
        expect(resolveConsoleDataDir('/opt/BetterDeskConsole', customData)).toBe(path.resolve(customData));
        expect(resolveConsoleDataDir('/opt/BetterDeskConsole', '')).toBe(
            path.join('/opt/BetterDeskConsole', 'data')
        );
    });

    test('warns when systemd WorkingDirectory differs from script console root (#535)', () => {
        expect(extractWorkingDirectory('[Service]\nWorkingDirectory=/opt/BetterDeskConsole\n'))
            .toBe('/opt/BetterDeskConsole');
        expect(extractWorkingDirectory('[Service]\nUser=betterdesk\n')).toBeNull();

        const mismatch = consoleRootMismatchWarning('/home/user/Rustdesk-FreeConsole/web-nodejs', {
            content: 'WorkingDirectory=/opt/BetterDeskConsole\n',
        });
        expect(mismatch).toMatch(/WorkingDirectory/);
        expect(mismatch).toMatch(/BetterDeskConsole/);
        expect(mismatch).toMatch(/Rustdesk-FreeConsole/);

        expect(consoleRootMismatchWarning('/opt/BetterDeskConsole', {
            content: 'WorkingDirectory=/opt/BetterDeskConsole\n',
        })).toBeNull();
    });

    test('fails verify when Go data directory is not writable (#568)', () => {
        const result = verifyConsoleUserAccess({
            userExistsCheck: () => true,
            consolePath: '/opt/BetterDeskConsole',
            rustdeskPath: '/opt/rustdesk',
            sharedFiles: [],
            fileExists: () => false,
            verifyAccess: (targetPath, mode, label, verb) => {
                if (label === 'Go server data') {
                    return {
                        ok: false,
                        error: `${SVC_USER} cannot ${verb} ${label} (${targetPath})`,
                    };
                }
                return { ok: true };
            },
        });
        expect(result.ok).toBe(false);
        expect(result.error).toMatch(/cannot write Go server data/);
    });

    test('applies group write to console-managed Go files (#535)', () => {
        const tmpFiles = ['.env', 'blocklist.txt', 'audit.jsonl'].map((name) => {
            const filePath = path.join(os.tmpdir(), `bd-${Date.now()}-${name}`);
            fs.writeFileSync(filePath, '');
            return filePath;
        });
        try {
            const calls = [];
            for (const filePath of tmpFiles) {
                applySharedGoFilePermissions(filePath, SVC_USER, (bin, args) => {
                    calls.push([bin, ...args]);
                });
            }
            expect(calls.filter(call => call[0] === 'chmod' && call[1] === 'g+rw')).toHaveLength(3);
        } finally {
            for (const filePath of tmpFiles) {
                try { fs.unlinkSync(filePath); } catch (_) { /* already removed */ }
            }
        }
    });

    test('reports a non-writable console code tree only when asked', () => {
        const base = {
            userExistsCheck: () => true,
            consolePath: '/opt/BetterDeskConsole',
            rustdeskPath: '/opt/rustdesk',
            sharedFiles: [],
            fileExists: () => true,
            consoleWritableTargets: ['server.js', 'lang'],
            verifyAccess: (targetPath, mode, label, verb) => (label === 'console code tree'
                ? { ok: false, error: `${SVC_USER} cannot ${verb} ${label} (${targetPath})` }
                : { ok: true }),
        };
        // Default check stays about data/shared files: the tree is not fatal.
        expect(verifyConsoleUserAccess(base)).toEqual({ ok: true });
        const withTree = verifyConsoleUserAccess({ ...base, includeConsoleTree: true });
        expect(withTree.ok).toBe(false);
        expect(withTree.error).toMatch(/console code tree is not writable by betterdesk/);
        expect(withTree.consoleTree.blocked).toEqual([
            path.join('/opt/BetterDeskConsole', 'server.js'),
            path.join('/opt/BetterDeskConsole', 'lang'),
        ]);
    });

    test('resolveLetsEncryptLiveDir prefers LE_CERT_LIVE_DIR then cert path (#219)', () => {
        expect(resolveLetsEncryptLiveDir({
            leCertLiveDir: '/etc/letsencrypt/live/desk.example.com',
            sslCertPath: '/opt/rustdesk/ssl/betterdesk.crt',
        })).toBe('/etc/letsencrypt/live/desk.example.com');

        expect(resolveLetsEncryptLiveDir({
            sslCertPath: '/etc/letsencrypt/live/desk.example.com/fullchain.pem',
        })).toBe('/etc/letsencrypt/live/desk.example.com');
    });

    test('resolveLetsEncryptLiveDir falls back to LE_CERT_DOMAIN (#219)', () => {
        const envPath = path.join(os.tmpdir(), `le-domain-env-${Date.now()}.env`);
        fs.writeFileSync(envPath, 'LE_CERT_DOMAIN=desk.example.com\n');
        try {
            expect(resolveLetsEncryptLiveDir({
                envPath,
                sslCertPath: '/opt/rustdesk/ssl/betterdesk.crt',
                leCertDomain: 'desk.example.com',
            })).toBe(path.join('/etc/letsencrypt/live', 'desk.example.com'));
        } finally {
            fs.unlinkSync(envPath);
        }
    });

    test('shouldRedeployLetsEncryptMaterial when LE paths or unreadable key (#219)', () => {
        expect(shouldRedeployLetsEncryptMaterial({
            httpsEnabled: 'false',
            sslKeyPath: '/etc/letsencrypt/live/x/privkey.pem',
        })).toBe(false);

        expect(shouldRedeployLetsEncryptMaterial({
            httpsEnabled: 'true',
            sslKeyPath: '/etc/letsencrypt/live/x/privkey.pem',
            sslCertPath: '/opt/rustdesk/ssl/betterdesk.crt',
            keyReadable: true,
        })).toBe(true);

        expect(shouldRedeployLetsEncryptMaterial({
            httpsEnabled: 'true',
            sslKeyPath: '/opt/rustdesk/ssl/betterdesk.key',
            sslCertPath: '/opt/rustdesk/ssl/betterdesk.crt',
            keyReadable: false,
        })).toBe(true);

        expect(shouldRedeployLetsEncryptMaterial({
            httpsEnabled: 'true',
            sslKeyPath: '/opt/rustdesk/ssl/betterdesk.key',
            sslCertPath: '/opt/rustdesk/ssl/betterdesk.crt',
            keyReadable: true,
        })).toBe(false);
    });

    test('readEnvFileValue and upsertEnvFileValue round-trip', () => {
        const envPath = path.join(os.tmpdir(), `betterdesk-env-${Date.now()}.env`);
        fs.writeFileSync(envPath, 'HTTPS_ENABLED=true\nPORT=5000\n');
        try {
            expect(readEnvFileValue('HTTPS_ENABLED', envPath)).toBe('true');
            expect(isTruthyEnvValue(readEnvFileValue('HTTPS_ENABLED', envPath))).toBe(true);
            upsertEnvFileValue('SSL_KEY_PATH', '/opt/rustdesk/ssl/betterdesk.key', envPath);
            expect(readEnvFileValue('SSL_KEY_PATH', envPath)).toBe('/opt/rustdesk/ssl/betterdesk.key');
            upsertEnvFileValue('PORT', '5001', envPath);
            expect(readEnvFileValue('PORT', envPath)).toBe('5001');
        } finally {
            fs.unlinkSync(envPath);
        }
    });

    test('safeCopyTlsFile removes same-file dest before cp (#219)', () => {
        const src = '/etc/letsencrypt/live/desk.example.com/fullchain.pem';
        const dest = '/opt/betterdesk/ssl/betterdesk.crt';
        const sameInode = '/same/inode/fullchain.pem';
        const realpathSpy = jest.spyOn(fs, 'realpathSync').mockImplementation((p) => {
            if (p === src || p === dest) return sameInode;
            return p;
        });
        const existsSpy = jest.spyOn(fs, 'existsSync').mockImplementation((p) => p === src || p === dest);

        const calls = [];
        safeCopyTlsFile(src, dest, (bin, args) => { calls.push([bin, ...args]); });

        expect(calls[0]).toEqual(['rm', '-f', dest]);
        expect(calls).toEqual(expect.arrayContaining([
            ['cp', '-L', src, expect.stringMatching(/\.tmp$/)],
            ['mv', '-f', expect.stringMatching(/\.tmp$/), dest],
        ]));

        realpathSpy.mockRestore();
        existsSpy.mockRestore();
    });

    test('safeCopyTlsFile uses temp file for normal copy (#219)', () => {
        const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-tls-'));
        const src = path.join(tmpDir, 'privkey.pem');
        const dest = path.join(tmpDir, 'betterdesk.key');
        fs.writeFileSync(src, 'KEY');
        const calls = [];
        safeCopyTlsFile(src, dest, (bin, args) => { calls.push([bin, ...args]); });
        expect(calls[0][0]).toBe('cp');
        expect(calls[0][1]).toBe('-L');
        expect(calls[1][0]).toBe('mv');
        fs.rmSync(tmpDir, { recursive: true, force: true });
    });

    test('serviceUserLineIsValid accepts root or betterdesk only (#219)', () => {
        expect(migrateServiceUserFromRoot('[Service]\nUser=root\nExecStart=/usr/local/bin/betterdesk-server').content)
            .toMatch(/^User=betterdesk$/m);
        expect(migrateServiceUserFromRoot('[Service]\nExecStart=/usr/local/bin/betterdesk-server').content)
            .toMatch(/\[Service\]\nUser=betterdesk/);
        expect(migrateServiceUserFromRoot('[Service]\nUser=betterdesk\n').changed).toBe(false);
        expect(migrateServiceUserFromRoot('[Service]\nUser=hbbs\n').skipped).toBe(true);
        expect(serviceUserLineIsValid('[Service]\nUser=betterdesk\nExecStart=node server.js')).toBe(true);
        expect(serviceUserLineIsValid('[Service]\nUser=root\nExecStart=node server.js')).toBe(true);
        expect(serviceUserLineIsValid('[Service]\nUser=!\nUser=betterdesk\n')).toBe(false);
    });

    test('repairInvalidServiceUserLine fixes stdout-polluted User= (#219)', () => {
        const corrupted = [
            '[Service]',
            'User=! LE certificate symlinks detected but live dir not found',
            'betterdesk',
            'ExecStart=/usr/bin/node server.js',
        ].join('\n');
        const repaired = repairInvalidServiceUserLine(corrupted, SVC_USER);
        expect(repaired.changed).toBe(true);
        expect(repaired.content).toMatch(/^User=betterdesk$/m);
        expect(repaired.content.match(/^User=/gm)).toHaveLength(1);
        expect(serviceUserLineIsValid(repaired.content)).toBe(true);
    });
});
