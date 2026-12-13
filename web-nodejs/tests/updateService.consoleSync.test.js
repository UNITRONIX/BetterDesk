'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const config = require('../config/config');
const { createConsoleDeployGraph } = require('../lib/consoleDeployGraph');
const {
    GITHUB_COMPARE_FILE_LIMIT,
    isCompareLikelyTruncated,
    isRetryableDownloadStatus,
    getDownloadRetryDelayMs,
    ensureGoServerSignalRelayPorts,
    ensureGoServerEnvironmentFile,
    stripEmptyGoDbUrlAssignment,
    unitLoadsConsoleEnvironmentFile,
    mergeEnvVarsIntoWindowsServiceExtra,
    restoreServerBinaryBackup,
    restoreFromBackup,
    repairMissingConsoleFiles,
} = require('../services/updateService');

describe('updateService console sync helpers', () => {
    test('detects truncated GitHub compare responses', () => {
        expect(GITHUB_COMPARE_FILE_LIMIT).toBe(300);
        expect(isCompareLikelyTruncated(299)).toBe(false);
        expect(isCompareLikelyTruncated(300)).toBe(true);
        expect(isCompareLikelyTruncated(450)).toBe(true);
    });

    test('resolves relative console require paths', () => {
        const graph = createConsoleDeployGraph(require('path').join(__dirname, '..'));
        expect(graph.resolveConsoleRequire('routes/auth.routes.js', '../services/serverAttestation'))
            .toBe('services/serverAttestation.js');
        const palettes = graph.resolveConsoleRequire('services/brandingService.js', '../config/theme-palettes.json');
        expect(palettes).toBe('config/theme-palettes.json');
        expect(palettes.endsWith('.json.js')).toBe(false);
        expect(graph.resolveConsoleRequire('routes/index.js', './devices.routes'))
            .toBe('routes/devices.routes.js');
        expect(graph.resolveConsoleRequire('server.js', './routes'))
            .toBe('routes/index.js');
        expect(graph.resolveConsoleRequire('server.js', 'express')).toBeNull();
    });

    test('skips phantom routes.js when routes/index.js exists during repair scan', () => {
        const graph = createConsoleDeployGraph(require('path').join(__dirname, '..'));
        expect(graph.isResolvedByIndexModule('routes.js')).toBe(true);
        expect(graph.isResolvedByIndexModule('routes/auth.routes.js')).toBe(false);
    });

    test('ignores require examples inside comments when scanning dependencies', () => {
        const graph = createConsoleDeployGraph(require('path').join(__dirname, '..'));
        const required = graph.collectConsoleRequiredFiles([
            { localPath: 'scripts/linux-ensure-console-user.js' },
        ]);
        expect(required.has('scripts/linux-ensure-console-user.js')).toBe(true);
        expect(required.has('scripts/scripts/linux-ensure-console-user.js')).toBe(false);
        expect(required.has('routes.js')).toBe(false);
        expect(required.has('routes/index.js')).toBe(true);
    });

    test('collects serverAttestation from auth.routes integrity seeds', () => {
        const graph = createConsoleDeployGraph(require('path').join(__dirname, '..'));
        const required = graph.collectConsoleRequiredFiles([
            { localPath: 'routes/auth.routes.js' },
        ]);
        expect(required.has('routes/auth.routes.js')).toBe(true);
        expect(required.has('services/serverAttestation.js')).toBe(true);
    });

    test('retries GitHub raw downloads on rate limit status codes', () => {
        expect(isRetryableDownloadStatus(429)).toBe(true);
        expect(isRetryableDownloadStatus(503)).toBe(true);
        expect(isRetryableDownloadStatus(404)).toBe(false);
        expect(getDownloadRetryDelayMs(1)).toBe(1000);
        expect(getDownloadRetryDelayMs(2)).toBe(2000);
        expect(getDownloadRetryDelayMs(6)).toBe(15000);
    });

    test('ensureGoServerSignalRelayPorts adds SIGNAL_PORT, RELAY_PORT, and GO_API_PORT (#219)', () => {
        const unit = [
            '[Service]',
            'User=root',
            'Environment=AUTH_DB_PATH=/opt/console/data/auth.db',
            'ExecStart=/opt/betterdesk/betterdesk-server -mode all',
        ].join('\n');
        const patched = ensureGoServerSignalRelayPorts(unit);
        expect(patched.changed).toBe(true);
        expect(patched.text).toMatch(/^Environment=SIGNAL_PORT=21116$/m);
        expect(patched.text).toMatch(/^Environment=RELAY_PORT=21117$/m);
        expect(patched.text).toMatch(/^Environment=GO_API_PORT=21114$/m);

        const again = ensureGoServerSignalRelayPorts(patched.text);
        expect(again.changed).toBe(false);
    });

    test('stripEmptyGoDbUrlAssignment removes only a blank DB_URL (#572)', () => {
        const unit = [
            '[Service]',
            'Environment=DB_URL=',
            'Environment=DB_URL=/opt/rustdesk/db_v2.sqlite3',
            'Environment="DB_URL="',
            'ExecStart=/bin/server',
            '',
        ].join('\n');
        const patched = stripEmptyGoDbUrlAssignment(unit);
        expect(patched.changed).toBe(true);
        expect(patched.text).not.toMatch(/^Environment=DB_URL=\s*$/m);
        expect(patched.text).not.toMatch(/^Environment="DB_URL="\s*$/m);
        expect(patched.text).toContain('Environment=DB_URL=/opt/rustdesk/db_v2.sqlite3');
        expect(stripEmptyGoDbUrlAssignment(patched.text).changed).toBe(false);
    });

    test('ensureGoServerEnvironmentFile adds console .env when missing (#567)', () => {
        const consoleEnv = '/opt/BetterDesk/web-nodejs/.env';
        const unit = [
            '[Service]',
            'User=root',
            'Environment=AUTH_DB_PATH=/opt/console/data/auth.db',
            'ExecStart=/opt/betterdesk/betterdesk-server -mode all',
        ].join('\n');
        const patched = ensureGoServerEnvironmentFile(unit, consoleEnv);
        expect(patched.changed).toBe(true);
        expect(patched.text).toContain(`EnvironmentFile=-${consoleEnv}`);
        expect(unitLoadsConsoleEnvironmentFile(patched.text, consoleEnv)).toBe(true);

        const again = ensureGoServerEnvironmentFile(patched.text, consoleEnv);
        expect(again.changed).toBe(false);
    });

    test('ensureGoServerEnvironmentFile still adds console .env when another EnvironmentFile exists (#567)', () => {
        const consoleEnv = '/opt/BetterDesk/web-nodejs/.env';
        const unit = [
            '[Service]',
            'EnvironmentFile=-/etc/default/betterdesk-server',
            'Environment=AUTH_DB_PATH=/opt/console/data/auth.db',
            'ExecStart=/opt/betterdesk/betterdesk-server -mode all',
        ].join('\n');
        const patched = ensureGoServerEnvironmentFile(unit, consoleEnv);
        expect(patched.changed).toBe(true);
        expect(patched.text).toContain('EnvironmentFile=-/etc/default/betterdesk-server');
        expect(patched.text).toContain(`EnvironmentFile=-${consoleEnv}`);
        expect(unitLoadsConsoleEnvironmentFile(patched.text, consoleEnv)).toBe(true);
    });

    test('mergeEnvVarsIntoWindowsServiceExtra merges panel-trust keys without dropping others (#567)', () => {
        const existing = 'DB_URL=postgres://x\nMESH_ENABLED=Y\n';
        const patched = mergeEnvVarsIntoWindowsServiceExtra(existing, {
            PANEL_TRUST_SECRET: 'abc123secretvaluewithenoughlength000',
            PANEL_TRUST_ALLOWED_HOSTS: '172.18.0.0/16',
        });
        expect(patched.changed).toBe(true);
        expect(patched.text).toContain('DB_URL=postgres://x');
        expect(patched.text).toContain('MESH_ENABLED=Y');
        expect(patched.text).toContain('PANEL_TRUST_SECRET=abc123secretvaluewithenoughlength000');
        expect(patched.text).toContain('PANEL_TRUST_ALLOWED_HOSTS=172.18.0.0/16');

        const again = mergeEnvVarsIntoWindowsServiceExtra(patched.text, {
            PANEL_TRUST_SECRET: 'abc123secretvaluewithenoughlength000',
        });
        expect(again.changed).toBe(false);
    });

    test('restores a validated server binary backup atomically', () => {
        const root = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-binary-rollback-'));
        const target = path.join(root, 'betterdesk-server.exe');
        const backup = `${target}.bak.test`;
        try {
            fs.writeFileSync(target, 'new');
            fs.writeFileSync(backup, 'old');
            expect(restoreServerBinaryBackup(backup, target)).toMatchObject({ restored: true });
            expect(fs.readFileSync(target, 'utf8')).toBe('old');
        } finally {
            fs.rmSync(root, { recursive: true, force: true });
        }
    });

    test('rejects a binary backup outside the target directory', () => {
        expect(restoreServerBinaryBackup(
            path.join(os.tmpdir(), 'betterdesk-server.exe.bak.test'),
            path.join(os.tmpdir(), 'other', 'betterdesk-server.exe')
        )).toMatchObject({
            restored: false,
            error: 'Server binary backup path failed validation',
        });
    });

    test('rejects traversal paths from a backup manifest', () => {
        const backupRoot = path.join(config.dataDir, 'backups');
        const backupName = `pre-update-${Date.now()}-${process.pid}`;
        const backupPath = path.join(backupRoot, backupName);
        fs.mkdirSync(backupPath, { recursive: true });
        fs.writeFileSync(path.join(backupPath, 'manifest.json'), JSON.stringify({
            files: ['../outside.txt'],
        }));

        try {
            expect(() => restoreFromBackup(backupName))
                .toThrow('Invalid path in backup manifest');
        } finally {
            fs.rmSync(backupPath, { recursive: true, force: true });
        }
    });

    test('refuses to restore protected runtime files from a backup manifest', () => {
        const backupRoot = path.join(config.dataDir, 'backups');
        const backupName = `pre-update-${Date.now()}-${process.pid}`;
        const backupPath = path.join(backupRoot, backupName);
        fs.mkdirSync(backupPath, { recursive: true });
        fs.writeFileSync(path.join(backupPath, 'manifest.json'), JSON.stringify({
            files: ['console/.env'],
        }));

        try {
            expect(() => restoreFromBackup(backupName))
                .toThrow('Refusing to restore protected runtime path');
        } finally {
            fs.rmSync(backupPath, { recursive: true, force: true });
        }
    });

    test('refuses to remove protected runtime files from a backup manifest', () => {
        const backupRoot = path.join(config.dataDir, 'backups');
        const backupName = `pre-update-${Date.now()}-${process.pid}`;
        const backupPath = path.join(backupRoot, backupName);
        fs.mkdirSync(backupPath, { recursive: true });
        fs.writeFileSync(path.join(backupPath, 'manifest.json'), JSON.stringify({
            removeOnRestore: ['console/.env'],
        }));

        try {
            expect(() => restoreFromBackup(backupName))
                .toThrow('Refusing to remove protected runtime path');
        } finally {
            fs.rmSync(backupPath, { recursive: true, force: true });
        }
    });

    test('restores mesh_agent_server.pem from special/ without Invalid path segment (#473)', () => {
        const backupRoot = path.join(config.dataDir, 'backups');
        const backupName = `pre-update-${Date.now()}-${process.pid}`;
        const backupPath = path.join(backupRoot, backupName);
        const keysRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-keys-'));
        const prevKeys = config.keysPath;
        const prevRustdesk = config.rustdeskDir;

        fs.mkdirSync(path.join(backupPath, 'special'), { recursive: true });
        fs.writeFileSync(path.join(backupPath, 'manifest.json'), JSON.stringify({
            files: [],
            version: 'test',
            sha: 'abc',
        }));
        fs.writeFileSync(path.join(backupPath, 'special', 'mesh_agent_server.pem'), 'mesh-cert');

        try {
            config.keysPath = keysRoot;
            config.rustdeskDir = keysRoot;
            const result = restoreFromBackup(backupName);
            expect(result.restored).toBeGreaterThanOrEqual(1);
            expect(fs.readFileSync(path.join(keysRoot, 'mesh_agent_server.pem'), 'utf8')).toBe('mesh-cert');
        } finally {
            config.keysPath = prevKeys;
            config.rustdeskDir = prevRustdesk;
            fs.rmSync(backupPath, { recursive: true, force: true });
            fs.rmSync(keysRoot, { recursive: true, force: true });
        }
    });
});

describe('issue #540 theme-palettes.json repair', () => {
    test('preserves explicit json and yaml extensions on a fixture tree', () => {
        const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-540-graph-'));
        try {
            fs.mkdirSync(path.join(tmp, 'services'), { recursive: true });
            fs.mkdirSync(path.join(tmp, 'config'), { recursive: true });
            fs.writeFileSync(path.join(tmp, 'config', 'theme-palettes.json'), '{"ok":true}\n');
            fs.writeFileSync(path.join(tmp, 'config', 'extra.yaml'), 'k: v\n');
            fs.writeFileSync(
                path.join(tmp, 'services', 'brandingService.js'),
                "const THEME_PALETTES = require('../config/theme-palettes.json');\n"
                + "require('../config/extra.yaml');\n"
            );
            const graph = createConsoleDeployGraph(tmp);
            const jsonPath = graph.resolveConsoleRequire(
                'services/brandingService.js',
                '../config/theme-palettes.json'
            );
            const yamlPath = graph.resolveConsoleRequire(
                'services/brandingService.js',
                '../config/extra.yaml'
            );
            expect(jsonPath).toBe('config/theme-palettes.json');
            expect(jsonPath.endsWith('.json.js')).toBe(false);
            expect(yamlPath).toBe('config/extra.yaml');
            expect(yamlPath.endsWith('.yaml.js')).toBe(false);

            const required = graph.collectConsoleRequiredFiles([
                { localPath: 'services/brandingService.js' },
            ]);
            expect(required.has('config/theme-palettes.json')).toBe(true);
            expect(required.has('config/theme-palettes.json.js')).toBe(false);
            expect(required.has('config/extra.yaml')).toBe(true);
            expect(required.has('config/extra.yaml.js')).toBe(false);
        } finally {
            fs.rmSync(tmp, { recursive: true, force: true });
        }
    });

    test('live brandingService graph never asks for theme-palettes.json.js', () => {
        const graph = createConsoleDeployGraph(path.join(__dirname, '..'));
        const required = graph.collectConsoleRequiredFiles([
            { localPath: 'services/brandingService.js' },
        ]);
        expect(required.has('config/theme-palettes.json')).toBe(true);
        expect(required.has('config/theme-palettes.json.js')).toBe(false);
    });

    test('repairMissingConsoleFiles does not download theme-palettes.json.js', async () => {
        const downloaded = [];
        const result = await repairMissingConsoleFiles(
            'deadbeef',
            [{ localPath: 'services/brandingService.js' }],
            {
                downloadConsoleFile: async (_sha, localPath) => {
                    downloaded.push(localPath);
                },
            }
        );
        expect(downloaded.some((p) => p.endsWith('.json.js'))).toBe(false);
        expect(downloaded).not.toContain('config/theme-palettes.json.js');
        expect((result.failed || []).every((f) => !String(f.path || '').endsWith('.json.js'))).toBe(true);
    });
});
