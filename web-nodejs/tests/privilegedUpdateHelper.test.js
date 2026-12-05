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
                return JSON.stringify({ success: true, action: 'check', version: 3 });
            },
        }));
        try {
            const helper = require(helperPath);
            const result = helper.getBrokerVersion();
            expect(result).toEqual({ available: true, version: 3, stale: false });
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
        expect(src).toContain('ALLOW_SHARED_NAT_INITIATOR');
        expect(src).toContain('50-betterdesk-connection.conf');
    });
});
