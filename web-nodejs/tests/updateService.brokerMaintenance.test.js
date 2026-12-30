'use strict';

/**
 * Preflight must block panel install when the fixed root broker is missing
 * or older than BROKER_PROTOCOL_VERSION, and expose a paste-ready ensure command.
 */

const fs = require('fs');
const os = require('os');
const path = require('path');

const BROKER_MODULE = '../lib/privilegedUpdateHelper';

function loadServiceOnLinux(broker, dataDir) {
    jest.resetModules();
    const originalPlatform = Object.getOwnPropertyDescriptor(process, 'platform');
    const originalGetuid = process.getuid;

    Object.defineProperty(process, 'platform', { value: 'linux', configurable: true });
    process.getuid = () => 1001;
    jest.doMock('../config/config', () => ({
        isDocker: false,
        dataDir,
        appVersion: '3.0.0-test',
        keysPath: path.join(dataDir, 'keys'),
    }));
    jest.doMock(BROKER_MODULE, () => broker);

    const service = require('../services/updateService');
    return {
        service,
        restore() {
            Object.defineProperty(process, 'platform', originalPlatform);
            if (originalGetuid) process.getuid = originalGetuid;
            else delete process.getuid;
            jest.dontMock(BROKER_MODULE);
            jest.dontMock('../config/config');
            jest.resetModules();
        },
    };
}

describe('updateService broker maintenance preflight', () => {
    let dataDir;

    beforeEach(() => {
        dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-broker-maint-'));
        fs.mkdirSync(path.join(dataDir, 'npm-cache'), { recursive: true });
    });

    afterEach(() => {
        try { fs.rmSync(dataDir, { recursive: true, force: true }); } catch (_) { /* ok */ }
        jest.dontMock(BROKER_MODULE);
        jest.dontMock('../config/config');
        jest.resetModules();
    });

    function brokerStub(overrides = {}) {
        return {
            canUsePrivilegedUpdate: () => true,
            daemonReload: () => ({ success: true }),
            deployServerBinaryViaBroker: () => ({ success: true }),
            getBrokerVersion: () => ({ available: true, version: 6, stale: false }),
            buildEnsureConsoleUserCommand: (consoleRoot) => (
                `sudo node ${path.join(path.resolve(consoleRoot || process.cwd()), 'scripts', 'linux-ensure-console-user.js')}`
            ),
            getRootBrokerMaintenanceStatus: () => ({
                applicable: true,
                required: false,
                reason: null,
                version: 6,
                expectedVersion: 6,
                command: 'sudo node /opt/BetterDeskConsole/scripts/linux-ensure-console-user.js',
                helperPath: '/usr/local/libexec/betterdesk/betterdesk-privileged-update.js',
            }),
            inspectServerBinaryDeployViaBroker: () => ({ allowed: true }),
            isRoot: () => false,
            restartService: () => ({ success: true }),
            stopService: () => ({ success: true }),
            syncPanelTrustEnvViaBroker: () => ({
                changed: true,
                needsRestart: true,
                path: '/etc/betterdesk/panel-trust.env',
                dropinPath: '/etc/systemd/system/betterdesk-server.service.d/60-betterdesk-panel-trust.conf',
            }),
            ...overrides,
        };
    }

    it('blocks preflight when the root broker is stale', async () => {
        const { service, restore } = loadServiceOnLinux(brokerStub({
            buildEnsureConsoleUserCommand: (consoleRoot) => (
                `sudo node ${path.join(path.resolve(consoleRoot || process.cwd()), 'scripts', 'linux-ensure-console-user.js')}`
            ),
            getRootBrokerMaintenanceStatus: () => ({
                applicable: true,
                required: true,
                reason: 'stale',
                version: 3,
                expectedVersion: 6,
                command: 'sudo node /opt/BetterDeskConsole/scripts/linux-ensure-console-user.js',
                helperPath: '/usr/local/libexec/betterdesk/betterdesk-privileged-update.js',
            }),
        }), dataDir);
        const remoteSpy = jest.spyOn(service, 'getRemoteHeadSHA')
            .mockResolvedValue({ sha: 'abc123def4567890abcdef1234567890abcdef12' });
        try {
            const pf = await service.runUpdatePreflight({
                serverUpdateRequired: true,
                remoteSHA: 'abc123def4567890abcdef1234567890abcdef12',
            });
            expect(pf.ready).toBe(false);
            expect(pf.brokerMaintenance).toMatchObject({ required: true, reason: 'stale', version: 3 });
            expect(pf.issues.join(' ')).toMatch(/older than this panel/i);
            expect(pf.issues.join(' ')).toContain('linux-ensure-console-user.js');
        } finally {
            remoteSpy.mockRestore();
            restore();
        }
    });

    it('blocks preflight when the root broker is missing', async () => {
        const { service, restore } = loadServiceOnLinux(brokerStub({
            buildEnsureConsoleUserCommand: (consoleRoot) => (
                `sudo node ${path.join(path.resolve(consoleRoot || process.cwd()), 'scripts', 'linux-ensure-console-user.js')}`
            ),
            getRootBrokerMaintenanceStatus: () => ({
                applicable: true,
                required: true,
                reason: 'missing',
                version: null,
                expectedVersion: 6,
                command: 'sudo node /opt/BetterDeskConsole/scripts/linux-ensure-console-user.js',
                helperPath: '/usr/local/libexec/betterdesk/betterdesk-privileged-update.js',
            }),
        }), dataDir);
        const remoteSpy = jest.spyOn(service, 'getRemoteHeadSHA')
            .mockResolvedValue({ sha: 'abc123def4567890abcdef1234567890abcdef12' });
        try {
            const pf = await service.runUpdatePreflight({});
            expect(pf.ready).toBe(false);
            expect(pf.brokerMaintenance.reason).toBe('missing');
            expect(pf.issues.join(' ')).toMatch(/not installed/i);
        } finally {
            remoteSpy.mockRestore();
            restore();
        }
    });

    it('syncs PANEL_TRUST_SECRET through broker v6 and requests a server restart', () => {
        const envPath = path.join(dataDir, '.env');
        fs.writeFileSync(envPath, `PANEL_TRUST_SECRET=${'a'.repeat(64)}\n`);
        const syncPanelTrustEnvViaBroker = jest.fn(() => ({
            changed: true,
            needsRestart: true,
            path: '/etc/betterdesk/panel-trust.env',
            dropinPath: '/etc/systemd/system/betterdesk-server.service.d/60-betterdesk-panel-trust.conf',
        }));
        const { service, restore } = loadServiceOnLinux(brokerStub({ syncPanelTrustEnvViaBroker }), dataDir);
        try {
            const result = service.syncPanelTrustEnvToLinuxGoServer({ envPath });
            expect(syncPanelTrustEnvViaBroker).toHaveBeenCalledWith({ path: envPath });
            expect(result).toMatchObject({
                changed: true,
                needsRestart: true,
                path: '/etc/betterdesk/panel-trust.env',
            });
        } finally {
            restore();
        }
    });

    it('reports the root maintenance command when the broker is stale', () => {
        const envPath = path.join(dataDir, '.env');
        fs.writeFileSync(envPath, `PANEL_TRUST_SECRET=${'b'.repeat(64)}\n`);
        const syncPanelTrustEnvViaBroker = jest.fn();
        const { service, restore } = loadServiceOnLinux(brokerStub({
            getBrokerVersion: () => ({ available: true, version: 5, stale: true }),
            syncPanelTrustEnvViaBroker,
        }), dataDir);
        try {
            const result = service.syncPanelTrustEnvToLinuxGoServer({ envPath });
            expect(result.changed).toBe(false);
            expect(result.error).toMatch(/older than this panel/i);
            expect(result.error).toContain('linux-ensure-console-user.js');
            expect(syncPanelTrustEnvViaBroker).not.toHaveBeenCalled();
        } finally {
            restore();
        }
    });

    it('skips the sync when the console has no panel trust secret', () => {
        const envPath = path.join(dataDir, '.env');
        fs.writeFileSync(envPath, 'PORT=5000\nPANEL_TRUST_SECRET=\n');
        const syncPanelTrustEnvViaBroker = jest.fn();
        const { service, restore } = loadServiceOnLinux(brokerStub({ syncPanelTrustEnvViaBroker }), dataDir);
        try {
            const result = service.syncPanelTrustEnvToLinuxGoServer({ envPath });
            expect(result).toMatchObject({ changed: false, skipped: true, reason: 'panel-trust-disabled' });
            expect(syncPanelTrustEnvViaBroker).not.toHaveBeenCalled();
        } finally {
            restore();
        }
    });
});
