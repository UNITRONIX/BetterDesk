'use strict';

/**
 * Preflight must block panel install when the console code tree is not writable
 * by the panel user, and must pass when it is. A blocked target fails per file
 * half way through the update, so the check has to run before download.
 */

const fs = require('fs');
const os = require('os');
const path = require('path');

const TREE_MODULE = '../lib/consoleTreeWritable';
const BROKER_MODULE = '../lib/privilegedUpdateHelper';

function loadService(treeResult, dataDir) {
    jest.resetModules();
    const originalPlatform = Object.getOwnPropertyDescriptor(process, 'platform');
    Object.defineProperty(process, 'platform', { value: 'linux', configurable: true });

    jest.doMock('../config/config', () => ({
        isDocker: false,
        dataDir,
        appVersion: '3.0.0-test',
        keysPath: path.join(dataDir, 'keys'),
    }));
    jest.doMock(BROKER_MODULE, () => ({
        ...jest.requireActual(BROKER_MODULE),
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
    }));
    jest.doMock(TREE_MODULE, () => ({
        CONSOLE_WRITABLE_TARGETS: ['server.js', 'lang'],
        findUnwritableConsoleTargets: jest.fn(() => treeResult),
    }));

    const service = require('../services/updateService');
    return {
        service,
        restore() {
            Object.defineProperty(process, 'platform', originalPlatform);
            jest.dontMock(TREE_MODULE);
            jest.dontMock(BROKER_MODULE);
            jest.dontMock('../config/config');
            jest.resetModules();
        },
    };
}

describe('updateService preflight console tree', () => {
    let dataDir;

    beforeEach(() => {
        dataDir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-tree-preflight-'));
        fs.mkdirSync(path.join(dataDir, 'npm-cache'), { recursive: true });
    });

    afterEach(() => {
        try { fs.rmSync(dataDir, { recursive: true, force: true }); } catch (_) { /* ok */ }
    });

    it('blocks the update and points at the root command when a target is not writable', async () => {
        const blockedPath = path.join('/opt/BetterDeskConsole', 'lang');
        const { service, restore } = loadService({
            ok: false,
            blocked: [{ path: blockedPath, code: 'EACCES', owner: '197609:197121', foreignOwner: true }],
        }, dataDir);
        const remoteSpy = jest.spyOn(service, 'getRemoteHeadSHA')
            .mockResolvedValue({ sha: 'abc123def4567890abcdef1234567890abcdef12' });
        try {
            const pf = await service.runUpdatePreflight({});
            expect(pf.ready).toBe(false);
            expect(pf.consoleTree).toMatchObject({ ok: false });
            const text = pf.issues.join(' ');
            expect(text).toMatch(/Console code tree is not writable/i);
            expect(text).toContain(blockedPath);
            expect(text).toMatch(/Run once as root: sudo node .+linux-ensure-console-user\.js/);
        } finally {
            remoteSpy.mockRestore();
            restore();
        }
    });

    it('stays ready when every console target is writable', async () => {
        const { service, restore } = loadService({ ok: true, blocked: [] }, dataDir);
        const remoteSpy = jest.spyOn(service, 'getRemoteHeadSHA')
            .mockResolvedValue({ sha: 'abc123def4567890abcdef1234567890abcdef12' });
        try {
            const pf = await service.runUpdatePreflight({});
            expect(pf.consoleTree).toEqual({ ok: true, blocked: [] });
            expect(pf.issues.join(' ')).not.toMatch(/Console code tree is not writable/i);
        } finally {
            remoteSpy.mockRestore();
            restore();
        }
    });
});
