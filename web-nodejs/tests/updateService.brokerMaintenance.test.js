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
            getBrokerVersion: () => ({ available: true, version: 5, stale: false }),
            getRootBrokerMaintenanceStatus: () => ({
                applicable: true,
                required: false,
                reason: null,
                version: 5,
                expectedVersion: 5,
                command: 'sudo node /opt/BetterDeskConsole/scripts/linux-ensure-console-user.js',
                helperPath: '/usr/local/libexec/betterdesk/betterdesk-privileged-update.js',
            }),
            inspectServerBinaryDeployViaBroker: () => ({ allowed: true }),
            isRoot: () => false,
            restartService: () => ({ success: true }),
            stopService: () => ({ success: true }),
            ...overrides,
        };
    }

    it('blocks preflight when the root broker is stale', async () => {
        const { service, restore } = loadServiceOnLinux(brokerStub({
            getRootBrokerMaintenanceStatus: () => ({
                applicable: true,
                required: true,
                reason: 'stale',
                version: 3,
                expectedVersion: 5,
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
            getRootBrokerMaintenanceStatus: () => ({
                applicable: true,
                required: true,
                reason: 'missing',
                version: null,
                expectedVersion: 5,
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
});
