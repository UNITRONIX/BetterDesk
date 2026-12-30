'use strict';

/**
 * Gated Go server binary deploy through the fixed root broker.
 *
 * The panel may not execute repository scripts as root (audit C3), so the only
 * way it can replace a binary in a root-owned directory is the broker. That is
 * a privilege boundary whenever the Go server holds more rights than the panel
 * — the default layout runs it as root, which would make the console account
 * able to choose root's next executable.
 *
 * The contract pinned here:
 *   - deploy is refused when the service runs as root,
 *   - deploy is refused when the service account differs from the caller,
 *   - deploy is refused when the request does not come from a sudo caller,
 *   - deploy is allowed only for the same non-root account,
 *   - the deployed binary stays root-owned 0755.
 */

const fs = require('fs');
const os = require('os');
const path = require('path');
const { spawnSync } = require('child_process');

const BROKER_PATH = path.join(__dirname, '..', 'scripts', 'betterdesk-privileged-update.js');
const BROKER_SOURCE = fs.readFileSync(BROKER_PATH, 'utf8');

/**
 * Root-only harness. The broker validates that it runs as root and reads the
 * unit through systemctl/id, so the child process fakes only those two probes
 * and records nothing else.
 */
const HARNESS = `
'use strict';
const childProcess = require('child_process');
const input = JSON.parse(process.env.BROKER_HARNESS_INPUT || '{}');

process.env.BD_BROKER_RUN_WHEN_REQUIRED = '1';
process.getuid = () => 0;
if (input.sudoUid === null) {
    delete process.env.SUDO_UID;
} else {
    process.env.SUDO_UID = String(input.sudoUid);
}

// Patch the module object before the broker destructures it at load time.
childProcess.execFileSync = (bin, args) => {
    const joined = Array.isArray(args) ? args.join(' ') : String(args || '');
    if (/systemctl$/.test(String(bin))) {
        if (/property=User/.test(joined)) return input.envUser || '';
        if (/property=ExecStart/.test(joined)) return input.envExecStart || '';
        return '';
    }
    if (bin === 'id') {
        const name = Array.isArray(args) ? args[args.length - 1] : '';
        const map = input.envIds || {};
        if (Object.prototype.hasOwnProperty.call(map, name)) return String(map[name]);
        throw new Error('no such user');
    }
    throw new Error('unexpected binary in broker harness: ' + bin);
};

require(input.brokerPath);
`;

function runBrokerWith(overrides, payload) {
    // The broker reports refusals with exit code 1, so spawnSync keeps stdout.
    const child = spawnSync(process.execPath, ['-e', HARNESS], {
        // Payload travels on stdin, exactly like the panel invokes the broker.
        input: JSON.stringify(payload),
        encoding: 'utf8',
        env: {
            ...process.env,
            BROKER_HARNESS_INPUT: JSON.stringify({
                brokerPath: BROKER_PATH,
                sudoUid: overrides.sudoUid === null ? null : (overrides.sudoUid ?? 1001),
                envUser: overrides.envUser,
                envExecStart: overrides.envExecStart,
                envIds: overrides.envIds,
            }),
        },
        timeout: 20000,
    });
    const out = String(child.stdout || '').trim();
    if (!out) {
        throw new Error(`broker harness produced no output: ${child.stderr || ''}`);
    }
    return JSON.parse(out);
}

const EXEC_START = '{ path=/opt/rustdesk/betterdesk-server ; argv[]=/opt/rustdesk/betterdesk-server -mode all }';

describe('broker server binary deploy gate', () => {
    let tmpRoot;
    let sourcePath;

    beforeEach(() => {
        tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-broker-deploy-'));
        sourcePath = path.join(tmpRoot, 'betterdesk-server');
        fs.writeFileSync(sourcePath, Buffer.alloc(600 * 1024, 7));
    });

    afterEach(() => {
        fs.rmSync(tmpRoot, { recursive: true, force: true });
    });

    it('refuses to deploy when the Go server runs as root', () => {
        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: 'root',
            envExecStart: EXEC_START,
            envIds: { root: 0 },
        }, { action: 'deploy_server_binary', source: sourcePath });

        expect(result.success).toBe(false);
        expect(result.error).toMatch(/runs as root/i);
    });

    it('refuses to deploy when the unit has no User= directive', () => {
        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: '',
            envExecStart: EXEC_START,
            envIds: {},
        }, { action: 'deploy_server_binary', source: sourcePath });

        expect(result.success).toBe(false);
        expect(result.error).toMatch(/no User= directive/i);
    });

    it('refuses to deploy when the service account differs from the caller', () => {
        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: 'othersvc',
            envExecStart: EXEC_START,
            envIds: { othersvc: 1099 },
        }, { action: 'deploy_server_binary', source: sourcePath });

        expect(result.success).toBe(false);
        expect(result.error).toMatch(/different account than the console/i);
    });

    it('refuses a deploy request that did not come from a sudo caller', () => {
        const result = runBrokerWith({
            sudoUid: null,
            envUser: 'betterdesk',
            envExecStart: EXEC_START,
            envIds: { betterdesk: 1001 },
        }, { action: 'deploy_server_binary', source: sourcePath });

        expect(result.success).toBe(false);
        expect(result.error).toMatch(/requires a sudo invocation/i);
    });

    it('refuses a small or misnamed source binary', () => {
        const tiny = path.join(tmpRoot, 'betterdesk-server');
        fs.writeFileSync(tiny, Buffer.alloc(64, 1));
        const small = runBrokerWith({
            sudoUid: 1001,
            envUser: 'betterdesk',
            envExecStart: EXEC_START,
            envIds: { betterdesk: 1001 },
        }, { action: 'deploy_server_binary', source: tiny });
        expect(small.success).toBe(false);
        expect(small.error).toMatch(/unexpectedly small/i);

        const misnamed = path.join(tmpRoot, 'evil');
        fs.writeFileSync(misnamed, Buffer.alloc(600 * 1024, 7));
        const named = runBrokerWith({
            sudoUid: 1001,
            envUser: 'betterdesk',
            envExecStart: EXEC_START,
            envIds: { betterdesk: 1001 },
        }, { action: 'deploy_server_binary', source: misnamed });
        expect(named.success).toBe(false);
        expect(named.error).toMatch(/must be named betterdesk-server/i);
    });

    it('reports capability without writing when the gate passes', () => {
        const targetDir = path.join(tmpRoot, 'bin');
        fs.mkdirSync(targetDir, { recursive: true });
        const target = path.join(targetDir, 'betterdesk-server');
        fs.writeFileSync(target, Buffer.from('old-binary'));

        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: 'betterdesk',
            envExecStart: `{ path=${target} ; argv[]=${target} }`,
            envIds: { betterdesk: 1001 },
        }, { action: 'deploy_server_binary_check' });

        expect(result.success).toBe(true);
        expect(result.allowed).toBe(true);
        expect(result.targetPath).toBe(path.resolve(target));
        // Nothing was written by the check.
        expect(fs.readFileSync(target, 'utf8')).toBe('old-binary');
    });

    it('reports the denial reason from check mode', () => {
        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: 'root',
            envExecStart: EXEC_START,
            envIds: { root: 0 },
        }, { action: 'deploy_server_binary_check' });

        expect(result.success).toBe(true);
        expect(result.allowed).toBe(false);
        expect(result.reason).toMatch(/runs as root/i);
    });

    it('deploys and keeps a backup when the gate passes', () => {
        const targetDir = path.join(tmpRoot, 'bin');
        fs.mkdirSync(targetDir, { recursive: true });
        const target = path.join(targetDir, 'betterdesk-server');
        fs.writeFileSync(target, Buffer.from('old-binary'));

        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: 'betterdesk',
            envExecStart: `{ path=${target} ; argv[]=${target} }`,
            envIds: { betterdesk: 1001 },
        }, { action: 'deploy_server_binary', source: sourcePath });

        expect(result.success).toBe(true);
        expect(result.targetPath).toBe(path.resolve(target));
        expect(fs.statSync(target).size).toBe(600 * 1024);
        expect(result.backupPath).toBeTruthy();
        expect(fs.readFileSync(result.backupPath, 'utf8')).toBe('old-binary');
        // Staging files must not be left behind.
        expect(fs.readdirSync(targetDir).filter((n) => n.includes('.new.'))).toEqual([]);
    });

    it('refuses to deploy over a symlinked service binary', () => {
        const targetDir = path.join(tmpRoot, 'bin');
        fs.mkdirSync(targetDir, { recursive: true });
        const realTarget = path.join(targetDir, 'other-file');
        fs.writeFileSync(realTarget, 'not-the-server');
        const target = path.join(targetDir, 'betterdesk-server');
        try {
            fs.symlinkSync(realTarget, target);
        } catch (_) {
            // Windows without symlink privileges — nothing to assert.
            return;
        }

        const result = runBrokerWith({
            sudoUid: 1001,
            envUser: 'betterdesk',
            envExecStart: `{ path=${target} ; argv[]=${target} }`,
            envIds: { betterdesk: 1001 },
        }, { action: 'deploy_server_binary', source: sourcePath });

        expect(result.success).toBe(false);
        expect(result.error).toMatch(/symbolic link/i);
        // The link destination must be untouched.
        expect(fs.readFileSync(realTarget, 'utf8')).toBe('not-the-server');
    });

    it('declares broker protocol version 3 for the gated deploy action', () => {
        const declared = Number(BROKER_SOURCE.match(/const BROKER_VERSION = (\d+);/)[1]);
        expect(declared).toBeGreaterThanOrEqual(3);
        expect(BROKER_SOURCE).toContain("case 'deploy_server_binary'");
        expect(BROKER_SOURCE).toContain("case 'deploy_server_binary_check'");
    });

    it('keeps the service binary root-owned 0755 after a deploy', () => {
        expect(BROKER_SOURCE).toMatch(/chownSync\(stagingPath, 0, 0\)/);
        expect(BROKER_SOURCE).toMatch(/chownSync\(targetPath, 0, 0\)/);
        expect(BROKER_SOURCE).toMatch(/chmodSync\(targetPath, 0o755\)/);
        // The deploy must never execute the repository helper through sudo.
        expect(BROKER_SOURCE).not.toContain('linux-deploy-server-binary.js');
        expect(BROKER_SOURCE).not.toContain('linux-ensure-console-user.js');
    });
});
