'use strict';

const {
    ALLOWED_SERVICES,
    PRIVILEGED_UPDATE_HELPER_PATH,
    invokePrivilegedUpdate,
    restartService,
} = require('../lib/privilegedUpdateHelper');

describe('privileged update broker client', () => {
    test('uses a fixed root-owned helper and a narrow service allowlist', () => {
        expect(PRIVILEGED_UPDATE_HELPER_PATH)
            .toBe('/usr/local/libexec/betterdesk/betterdesk-privileged-update.js');
        expect([...ALLOWED_SERVICES]).toEqual(
            expect.arrayContaining(['betterdesk-console', 'betterdesk-server']),
        );
        expect(ALLOWED_SERVICES.has('sshd')).toBe(false);
    });

    test('reads the broker version without extra sudo arguments', () => {
        const helperPath = require.resolve('../lib/privilegedUpdateHelper');
        const calls = [];
        jest.resetModules();
        jest.doMock('child_process', () => ({
            execFileSync: (command, args, opts) => {
                calls.push({ command, args, input: opts && opts.input });
                return JSON.stringify({ success: true, action: 'check', version: 6 });
            },
        }));
        try {
            const helper = require(helperPath);
            const result = helper.getBrokerVersion();
            expect(result).toEqual({ available: true, version: 6, stale: false });
            expect(calls).toHaveLength(1);
            expect(calls[0].args).not.toContain('--check');
            expect(calls[0].args[calls[0].args.length - 1]).toBe(PRIVILEGED_UPDATE_HELPER_PATH);
            expect(JSON.parse(calls[0].input)).toEqual({ action: 'check' });
        } finally {
            jest.dontMock('child_process');
            jest.resetModules();
        }
    });

    test('rejects malformed requests before invoking a privileged process', () => {
        expect(() => invokePrivilegedUpdate(null)).toThrow(/Invalid privileged update request/);
        expect(() => restartService('sshd')).toThrow(/Service is not allowlisted/);
    });

    test('surfaces the broker refusal reason instead of a generic exec failure', () => {
        const helperPath = require.resolve('../lib/privilegedUpdateHelper');
        jest.resetModules();
        jest.doMock('child_process', () => ({
            execFileSync: () => {
                const err = new Error('Command failed: sudo -n node broker');
                err.stdout = JSON.stringify({
                    success: false,
                    error: 'Go server runs as root, so the panel must not deploy its binary.',
                });
                throw err;
            },
        }));
        try {
            const helper = require(helperPath);
            expect(() => helper.deployServerBinaryViaBroker({ source: '/tmp/betterdesk-server' }))
                .toThrow(/runs as root/i);
        } finally {
            jest.dontMock('child_process');
            jest.resetModules();
        }
    });

    test('requests panel trust environment sync with only the allowlisted console env path', () => {
        const helperPath = require.resolve('../lib/privilegedUpdateHelper');
        const calls = [];
        jest.resetModules();
        jest.doMock('child_process', () => ({
            execFileSync: (command, args, opts) => {
                calls.push({ command, args, input: opts && opts.input });
                return JSON.stringify({
                    success: true,
                    action: 'sync_panel_trust_env',
                    version: 6,
                    changed: true,
                    needsRestart: true,
                });
            },
        }));
        try {
            const helper = require(helperPath);
            expect(helper.syncPanelTrustEnvViaBroker({ path: '/opt/betterdesk/.env' }))
                .toMatchObject({ changed: true, needsRestart: true });
            expect(JSON.parse(calls[0].input)).toEqual({
                action: 'sync_panel_trust_env',
                path: '/opt/betterdesk/.env',
            });
            expect(() => helper.syncPanelTrustEnvViaBroker({})).toThrow(/console environment path/i);
        } finally {
            jest.dontMock('child_process');
            jest.resetModules();
        }
    });

    test('broker source documents write_connection_env for panel settings', () => {
        const fs = require('fs');
        const path = require('path');
        const src = fs.readFileSync(
            path.join(__dirname, '..', 'scripts', 'betterdesk-privileged-update.js'),
            'utf8'
        );
        expect(src).toContain("case 'write_connection_env'");
        expect(src).toContain("case 'write_env'");
        expect(src).toContain("case 'restore_env'");
        expect(src).toContain("case 'sync_panel_trust_env'");
        expect(src).toContain('ALLOW_SHARED_NAT_INITIATOR');
        expect(src).toContain('50-betterdesk-connection.conf');
    });

    test('reports missing and stale root broker maintenance status', () => {
        const helperPath = require.resolve('../lib/privilegedUpdateHelper');
        const originalPlatform = Object.getOwnPropertyDescriptor(process, 'platform');
        const originalGetuid = process.getuid;

        function withBrokerCheck(versionPayload, assertFn) {
            jest.resetModules();
            jest.doMock('child_process', () => ({
                execFileSync: () => JSON.stringify(versionPayload),
            }));
            try {
                Object.defineProperty(process, 'platform', { value: 'linux' });
                process.getuid = () => 1000;
                const helper = require(helperPath);
                assertFn(helper);
            } finally {
                jest.dontMock('child_process');
                jest.resetModules();
                if (originalPlatform) Object.defineProperty(process, 'platform', originalPlatform);
                if (originalGetuid) process.getuid = originalGetuid;
                else delete process.getuid;
            }
        }

        withBrokerCheck({ success: true, action: 'check', version: 6 }, (helper) => {
            const status = helper.getRootBrokerMaintenanceStatus({
                consoleRoot: '/opt/BetterDeskConsole',
            });
            expect(status).toMatchObject({
                applicable: true,
                required: false,
                reason: null,
                version: 6,
                expectedVersion: 6,
                helperPath: PRIVILEGED_UPDATE_HELPER_PATH,
            });
            expect(status.command).toMatch(/^sudo node .+linux-ensure-console-user\.js$/);
            expect(status.command).toContain('BetterDeskConsole');
        });

        withBrokerCheck({ success: true, action: 'check', version: 3 }, (helper) => {
            const status = helper.getRootBrokerMaintenanceStatus({
                consoleRoot: '/opt/BetterDeskConsole',
            });
            expect(status).toMatchObject({
                applicable: true,
                required: true,
                reason: 'stale',
                version: 3,
                expectedVersion: 6,
            });
            expect(status.command).toContain('linux-ensure-console-user.js');
        });

        jest.resetModules();
        jest.doMock('child_process', () => ({
            execFileSync: () => { throw new Error('sudo denied'); },
        }));
        try {
            Object.defineProperty(process, 'platform', { value: 'linux' });
            process.getuid = () => 1000;
            const helper = require(helperPath);
            expect(helper.getRootBrokerMaintenanceStatus({
                consoleRoot: '/opt/BetterDeskConsole',
            })).toMatchObject({
                applicable: true,
                required: true,
                reason: 'missing',
                version: null,
            });
        } finally {
            jest.dontMock('child_process');
            jest.resetModules();
            if (originalPlatform) Object.defineProperty(process, 'platform', originalPlatform);
            if (originalGetuid) process.getuid = originalGetuid;
            else delete process.getuid;
        }
    });
});
