'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const {
    isNonCriticalUpdateFailure,
    isRootOwnedUpdateArtifact,
    isPhantomRepairFailure,
    splitUpdateFailures,
    presentUpdateFailures,
    canScheduleConsoleRestart,
} = require('../lib/updateFailurePolicy');

describe('updateFailurePolicy', () => {
    let tmpRoot;

    beforeEach(() => {
        tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-policy-'));
        fs.mkdirSync(path.join(tmpRoot, 'routes'), { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'routes', 'index.js'), 'module.exports = {};\n');
    });

    afterEach(() => {
        fs.rmSync(tmpRoot, { recursive: true, force: true });
    });

    test('treats npm install and service config as non-critical', () => {
        expect(isNonCriticalUpdateFailure('npm install')).toBe(true);
        expect(isNonCriticalUpdateFailure('betterdesk-server.service')).toBe(true);
        expect(isNonCriticalUpdateFailure('support-agent-source-sync')).toBe(true);
        expect(isNonCriticalUpdateFailure('support-agent-rebuild-defer')).toBe(true);
    });

    test('treats root-owned installer scripts as non-critical', () => {
        expect(isNonCriticalUpdateFailure('install.sh')).toBe(true);
        expect(isNonCriticalUpdateFailure('docker/docker-entrypoint.sh')).toBe(true);
        expect(isNonCriticalUpdateFailure('docker/entrypoint.sh')).toBe(true);
        expect(isNonCriticalUpdateFailure('betterdesk.sh')).toBe(true);
        expect(isNonCriticalUpdateFailure('betterdesk-docker.sh')).toBe(true);
        expect(isRootOwnedUpdateArtifact('docker/entrypoint.sh')).toBe(true);
        expect(isRootOwnedUpdateArtifact('npm install')).toBe(false);
    });

    test('presentUpdateFailures keeps root script EACCES out of critical', () => {
        const buckets = presentUpdateFailures({
            failed: [
                { file: 'install.sh', error: 'EACCES: permission denied, open \'/opt/BetterDeskConsole/install.sh\'' },
                { file: 'docker/entrypoint.sh', error: 'EACCES: permission denied' },
                { file: 'betterdesk.sh', error: 'EACCES: permission denied' },
                { file: 'betterdesk-docker.sh', error: 'EACCES: permission denied' },
                { file: 'docker/docker-entrypoint.sh', error: 'EACCES: permission denied' },
                { file: 'web-nodejs/services/dbAdapter.js', error: 'disk full' },
            ],
        });
        expect(buckets.critical.map((f) => f.file)).toEqual(['web-nodejs/services/dbAdapter.js']);
        expect(buckets.rootSkips.map((f) => f.file)).toEqual([
            'install.sh',
            'docker/entrypoint.sh',
            'betterdesk.sh',
            'betterdesk-docker.sh',
            'docker/docker-entrypoint.sh',
        ]);
    });

    test('presentUpdateFailures prefers explicit critical and non-critical arrays', () => {
        const buckets = presentUpdateFailures({
            criticalFailures: [],
            nonCriticalFailures: [
                { file: 'betterdesk.sh', error: 'EACCES', nonCritical: true },
                { file: 'npm install', error: 'optional warning', nonCritical: true },
            ],
            failed: [{ file: 'web-nodejs/server.js', error: 'should be ignored when arrays exist' }],
        });
        expect(buckets.critical).toEqual([]);
        expect(buckets.rootSkips.map((f) => f.file)).toEqual(['betterdesk.sh']);
        expect(buckets.skipped).toHaveLength(2);
    });

    test('detects phantom repair paths', () => {
        expect(isPhantomRepairFailure('web-nodejs/routes.js', tmpRoot)).toBe(true);
        expect(isPhantomRepairFailure('web-nodejs/scripts/scripts/foo.js', tmpRoot)).toBe(true);
    });

    test('treats theme-palettes.json.js as phantom when sibling json exists (#540)', () => {
        fs.mkdirSync(path.join(tmpRoot, 'config'), { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'config', 'theme-palettes.json'), '{}\n');
        expect(isPhantomRepairFailure('web-nodejs/config/theme-palettes.json.js', tmpRoot)).toBe(true);
        expect(isPhantomRepairFailure('config/theme-palettes.json.js', tmpRoot)).toBe(true);
    });

    test('keeps json.js repair critical when sibling json is missing (#540)', () => {
        expect(isPhantomRepairFailure('web-nodejs/config/theme-palettes.json.js', tmpRoot)).toBe(false);
    });

    test('splitUpdateFailures marks json.js 404 non-critical when sibling exists (#540)', () => {
        fs.mkdirSync(path.join(tmpRoot, 'config'), { recursive: true });
        fs.writeFileSync(path.join(tmpRoot, 'config', 'theme-palettes.json'), '{}\n');
        const { critical, nonCritical } = splitUpdateFailures([
            { file: 'web-nodejs/config/theme-palettes.json.js', error: 'Download failed (404): web-nodejs/config/theme-palettes.json.js' },
            { file: 'web-nodejs/services/dbAdapter.js', error: 'disk full' },
        ], tmpRoot);
        expect(nonCritical.map((f) => f.file)).toEqual(['web-nodejs/config/theme-palettes.json.js']);
        expect(critical.map((f) => f.file)).toEqual(['web-nodejs/services/dbAdapter.js']);
    });

    test('splitUpdateFailures separates critical console file errors', () => {
        const { critical, nonCritical } = splitUpdateFailures([
            { file: 'web-nodejs/routes.js', error: '404' },
            { file: 'npm install', error: 'failed', nodeModulesOk: true },
            { file: 'web-nodejs/services/dbAdapter.js', error: 'disk full' },
        ], tmpRoot);
        expect(critical.map(f => f.file)).toEqual(['web-nodejs/services/dbAdapter.js']);
        expect(nonCritical.length).toBe(2);
    });

    test('canScheduleConsoleRestart allows writable data dir despite patch warning', () => {
        const dataDir = path.join(tmpRoot, 'data');
        fs.mkdirSync(dataDir, { recursive: true });
        const gate = canScheduleConsoleRestart({
            needsConsoleRestart: true,
            servicePatch: { consolePermissionsOk: false, consoleUserError: 'stale check' },
        }, dataDir);
        expect(gate.allowed).toBe(true);
    });

    test('blocks console restart after critical update failures (#540)', () => {
        const dataDir = path.join(tmpRoot, 'data');
        fs.mkdirSync(dataDir, { recursive: true });
        const gate = canScheduleConsoleRestart({
            needsConsoleRestart: true,
            criticalFailures: [{ file: 'web-nodejs/config/theme-palettes.json.js', error: '404' }],
            servicePatch: { consolePermissionsOk: true },
        }, dataDir);
        expect(gate.allowed).toBe(false);
        expect(gate.blockedReason).toMatch(/Critical update steps failed/i);
    });

    test('allows console restart when json.js 404 is only a non-critical phantom (#540)', () => {
        const dataDir = path.join(tmpRoot, 'data');
        fs.mkdirSync(dataDir, { recursive: true });
        const gate = canScheduleConsoleRestart({
            needsConsoleRestart: true,
            criticalFailures: [],
            failed: [{
                file: 'web-nodejs/config/theme-palettes.json.js',
                error: '404',
                nonCritical: true,
            }],
            servicePatch: { consolePermissionsOk: true },
        }, dataDir);
        expect(gate.allowed).toBe(true);
    });
});
