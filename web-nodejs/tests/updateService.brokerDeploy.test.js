'use strict';

/**
 * Panel side of the gated Go server binary deploy (#535 follow-up).
 *
 * When the console account cannot write the service binary directory, the panel
 * asks the fixed root broker instead of refusing outright. The broker allows
 * the deploy only when the Go server runs as the same non-root account as the
 * console. On every other layout the panel must report a manual root step with
 * a ready-to-run command — never a dead end.
 */

const fs = require('fs');
const os = require('os');
const path = require('path');

const BROKER_MODULE = '../lib/privilegedUpdateHelper';

/**
 * Load updateService while pretending to be the non-root Linux console.
 * `process.platform` and `process.getuid` are read once at module load.
 */
function loadServiceOnLinux(broker) {
    jest.resetModules();
    const originalPlatform = Object.getOwnPropertyDescriptor(process, 'platform');
    const originalGetuid = process.getuid;

    Object.defineProperty(process, 'platform', { value: 'linux', configurable: true });
    process.getuid = () => 1001;
    jest.doMock(BROKER_MODULE, () => broker);

    const service = require('../services/updateService');

    const restore = () => {
        Object.defineProperty(process, 'platform', originalPlatform);
        if (originalGetuid) process.getuid = originalGetuid; else delete process.getuid;
        jest.dontMock(BROKER_MODULE);
        jest.resetModules();
    };
    return { service, restore };
}

function writeBinary(filePath) {
    fs.mkdirSync(path.dirname(filePath), { recursive: true });
    fs.writeFileSync(filePath, Buffer.alloc(600 * 1024, 3));
}

describe('updateService gated server binary deploy', () => {
    let tmpRoot;
    let sourcePath;

    beforeEach(() => {
        tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-panel-deploy-'));
        sourcePath = path.join(tmpRoot, 'betterdesk-server');
        writeBinary(sourcePath);
    });

    afterEach(() => {
        fs.rmSync(tmpRoot, { recursive: true, force: true });
        jest.dontMock(BROKER_MODULE);
        jest.resetModules();
    });

    function brokerStub(overrides = {}) {
        return {
            canUsePrivilegedUpdate: () => true,
            daemonReload: jest.fn(),
            restartService: jest.fn(),
            isRoot: () => false,
            getBrokerVersion: () => ({ available: true, version: 5, stale: false }),
            deployServerBinaryViaBroker: jest.fn(),
            inspectServerBinaryDeployViaBroker: () => ({ allowed: true }),
            buildEnsureConsoleUserCommand: (consoleRoot) => (
                `sudo node ${path.join(path.resolve(consoleRoot || process.cwd()), 'scripts', 'linux-ensure-console-user.js')}`
            ),
            getRootBrokerMaintenanceStatus: () => ({
                applicable: false,
                required: false,
                reason: null,
                version: null,
                expectedVersion: 5,
                command: null,
                helperPath: '/usr/local/libexec/betterdesk/betterdesk-privileged-update.js',
            }),
            ...overrides,
        };
    }

    it('deploys through the broker when the gate allows it', () => {
        const deployServerBinaryViaBroker = jest.fn(() => ({
            success: true,
            targetPath: '/opt/rustdesk/betterdesk-server',
            backupPath: '/opt/rustdesk/betterdesk-server.bak.1',
        }));
        const { service, restore } = loadServiceOnLinux(brokerStub({ deployServerBinaryViaBroker }));
        try {
            const result = service.deployServerBinary(sourcePath, '/opt/rustdesk/betterdesk-server');
            expect(deployServerBinaryViaBroker).toHaveBeenCalledWith({ source: sourcePath });
            expect(result).toMatchObject({
                success: true,
                method: 'broker',
                backupPath: '/opt/rustdesk/betterdesk-server.bak.1',
            });
        } finally {
            restore();
        }
    });

    it('turns a broker refusal into a manual root step with a runnable command', () => {
        const deployServerBinaryViaBroker = jest.fn(() => {
            throw new Error('Go server runs as root, so the panel must not deploy its binary.');
        });
        const { service, restore } = loadServiceOnLinux(brokerStub({ deployServerBinaryViaBroker }));
        try {
            const result = service.deployServerBinary(sourcePath, '/opt/rustdesk/betterdesk-server');
            expect(result.success).toBe(false);
            expect(result.error).toMatch(/runs as root/i);
            expect(result.manualCommand).toContain('linux-deploy-server-binary.js');
            expect(result.manualCommand).toContain('/opt/rustdesk/betterdesk-server');
            expect(result.manualCommand).toMatch(/^sudo node /);
            // The payload travels on stdin, so the command is copy-pasteable.
            expect(result.manualCommand).toContain('"source"');
        } finally {
            restore();
        }
    });

    it('reports a stale broker instead of attempting the deploy', () => {
        const deployServerBinaryViaBroker = jest.fn();
        const { service, restore } = loadServiceOnLinux(brokerStub({
            getBrokerVersion: () => ({ available: true, version: 2, stale: true }),
            deployServerBinaryViaBroker,
        }));
        try {
            const result = service.deployServerBinary(sourcePath, '/opt/rustdesk/betterdesk-server');
            expect(result.success).toBe(false);
            expect(result.error).toMatch(/older than this panel/i);
            expect(deployServerBinaryViaBroker).not.toHaveBeenCalled();
        } finally {
            restore();
        }
    });

    it('reports a missing broker instead of attempting the deploy', () => {
        const deployServerBinaryViaBroker = jest.fn();
        const { service, restore } = loadServiceOnLinux(brokerStub({
            getBrokerVersion: () => ({ available: false, version: null, stale: false }),
            deployServerBinaryViaBroker,
        }));
        try {
            const result = service.deployServerBinary(sourcePath, '/opt/rustdesk/betterdesk-server');
            expect(result.success).toBe(false);
            expect(result.error).toMatch(/broker is not installed/i);
            expect(result.error).toContain('linux-ensure-console-user.js');
            expect(result.error).toMatch(/sudo node .+scripts[/\\]linux-ensure-console-user\.js/);
            expect(result.ensureCommand).toMatch(/sudo node .+scripts[/\\]linux-ensure-console-user\.js/);
            expect(deployServerBinaryViaBroker).not.toHaveBeenCalled();
        } finally {
            restore();
        }
    });
});
