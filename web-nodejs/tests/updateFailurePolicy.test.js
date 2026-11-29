'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const {
    isNonCriticalUpdateFailure,
    isPhantomRepairFailure,
    splitUpdateFailures,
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
