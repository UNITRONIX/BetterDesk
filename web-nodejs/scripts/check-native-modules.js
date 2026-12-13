#!/usr/bin/env node
'use strict';

/**
 * Native addon probe for the console tree (#577).
 *
 * `require.resolve` only locates a package — it never loads the compiled
 * `.node`, so a tree whose addon was built for a different Node ABI reports
 * "installed" and then kills the process on the first `require`. The symptom is
 * a systemd `status=11/SEGV` with no Node output at all, because a segfault in
 * an addon cannot be caught in-process.
 *
 * Each addon is therefore loaded in a child process: a crash is observable in
 * the parent (`signal`) instead of fatal.
 *
 * Usage:
 *   node scripts/check-native-modules.js [--root <consoleDir>] [--only pkg[,pkg]] [--json]
 *
 * Exit codes:
 *   0  every required addon loads
 *   1  at least one required addon is missing or crashes
 *   2  the probe itself could not run
 */

const { spawnSync } = require('child_process');
const fs = require('fs');
const path = require('path');

const CHILD_TIMEOUT_MS = 30000;
const STDERR_TAIL_BYTES = 2000;

/**
 * Addons with a compiled component. `load` runs a minimal real operation so a
 * stale ABI crashes here rather than in the console.
 */
const NATIVE_MODULES = [
    {
        pkg: 'better-sqlite3',
        optional: false,
        load: [
            'const Database = require("better-sqlite3");',
            'const db = new Database(":memory:");',
            'db.prepare("SELECT 1 AS one").get();',
            'db.close();',
        ].join('\n'),
    },
    {
        pkg: 'bcrypt',
        optional: false,
        load: 'require("bcrypt").hashSync("betterdesk-probe", 4);',
    },
    {
        // Installed by a separate best-effort step, so it is the copy most
        // likely to be stale. The console degrades to pipe mode without it.
        pkg: 'node-pty',
        optional: true,
        load: 'require("node-pty");',
    },
];

function parseArgs(argv) {
    const args = { root: process.env.BETTERDESK_CONSOLE_ROOT || '', json: false, only: [] };
    for (let i = 0; i < argv.length; i += 1) {
        const arg = argv[i];
        if (arg === '--root' && argv[i + 1]) {
            args.root = argv[i + 1];
            i += 1;
        } else if (arg.startsWith('--root=')) {
            args.root = arg.slice('--root='.length);
        } else if (arg === '--only' && argv[i + 1]) {
            args.only = argv[i + 1].split(',').map((name) => name.trim()).filter(Boolean);
            i += 1;
        } else if (arg.startsWith('--only=')) {
            args.only = arg.slice('--only='.length).split(',').map((name) => name.trim()).filter(Boolean);
        } else if (arg === '--json') {
            args.json = true;
        }
    }
    return args;
}

/**
 * Restrict the probe to the named packages. An empty list probes all of them.
 * @param {string[]} only
 */
function selectModules(only) {
    if (!only || only.length === 0) return NATIVE_MODULES;
    return NATIVE_MODULES.filter((mod) => only.includes(mod.pkg));
}

function tail(text) {
    if (!text) return '';
    const trimmed = String(text).trim();
    return trimmed.length > STDERR_TAIL_BYTES
        ? trimmed.slice(-STDERR_TAIL_BYTES)
        : trimmed;
}

/**
 * Distinguish "not installed" from "installed but cannot load".
 * @param {string} stderr
 * @returns {boolean}
 */
function looksMissing(stderr) {
    return /Cannot find module|MODULE_NOT_FOUND/i.test(String(stderr || ''));
}

/**
 * Load one addon in a child process.
 * @param {{pkg: string, optional: boolean, load: string}} mod
 * @param {string} rootDir
 * @returns {{pkg: string, optional: boolean, ok: boolean, missing?: boolean, crashed?: boolean, signal?: string, exitCode?: number, error?: string}}
 */
function probeModule(mod, rootDir) {
    const child = spawnSync(process.execPath, ['-e', mod.load], {
        cwd: rootDir,
        timeout: CHILD_TIMEOUT_MS,
        encoding: 'utf8',
        env: { ...process.env, NODE_ENV: process.env.NODE_ENV || 'production' },
    });

    if (child.error) {
        return {
            pkg: mod.pkg,
            optional: mod.optional,
            ok: false,
            error: tail(child.error.message),
        };
    }

    if (child.signal) {
        // The addon crashed the interpreter while loading — the #577 symptom.
        return {
            pkg: mod.pkg,
            optional: mod.optional,
            ok: false,
            crashed: true,
            signal: child.signal,
            error: tail(child.stderr) || `terminated by ${child.signal}`,
        };
    }

    if (child.status === 0) {
        return { pkg: mod.pkg, optional: mod.optional, ok: true };
    }

    const stderr = tail(child.stderr);
    const missing = looksMissing(stderr);
    return {
        pkg: mod.pkg,
        optional: mod.optional,
        ok: false,
        missing,
        // An ABI mismatch is a plain exit with a V8 error, not a signal: the
        // addon is present but cannot be loaded.
        crashed: !missing,
        exitCode: typeof child.status === 'number' ? child.status : undefined,
        error: stderr || `exited with status ${child.status}`,
    };
}

/**
 * @param {string} rootDir
 * @param {{pkg: string, optional: boolean, load: string}[]} [modules]
 * @returns {object} report
 */
function runProbe(rootDir, modules = NATIVE_MODULES) {
    const resolvedRoot = path.resolve(rootDir);
    const results = modules.map((mod) => probeModule(mod, resolvedRoot));

    const failed = results.filter((m) => !m.ok && !m.optional).map((m) => m.pkg);
    const missing = results.filter((m) => m.missing).map((m) => m.pkg);
    // An addon that resolves but cannot be loaded is the case the old
    // `require.resolve` check could not see. On POSIX it dies from a signal;
    // an ABI mismatch instead exits with a V8 error, which counts too.
    const crashed = results
        .filter((m) => !m.ok && m.crashed)
        .map((m) => ({ pkg: m.pkg, signal: m.signal || `exit ${m.exitCode}` }));
    const degraded = results.filter((m) => !m.ok && m.optional).map((m) => m.pkg);

    return {
        ok: failed.length === 0,
        root: resolvedRoot,
        nodeVersion: process.version,
        abi: process.versions.modules,
        arch: process.arch,
        platform: process.platform,
        modules: results,
        failed,
        missing,
        crashed,
        degraded,
    };
}

function formatReport(report) {
    const lines = [
        `Console native addons — ${report.root}`,
        `Node ${report.nodeVersion} (ABI ${report.abi}, ${report.arch})`,
    ];
    for (const mod of report.modules) {
        if (mod.ok) {
            lines.push(`  ok        ${mod.pkg}`);
        } else if (mod.signal) {
            lines.push(`  CRASHED   ${mod.pkg} (${mod.signal})${mod.optional ? ' [optional]' : ''}`);
        } else if (mod.missing) {
            lines.push(`  missing   ${mod.pkg}${mod.optional ? ' [optional]' : ''}`);
        } else {
            lines.push(`  CRASHED   ${mod.pkg} (cannot load)${mod.optional ? ' [optional]' : ''}`);
        }
    }
    if (!report.ok) {
        lines.push('Repair: npm rebuild (or reinstall dependencies) inside this tree.');
    }
    return lines.join('\n');
}

function main() {
    const args = parseArgs(process.argv.slice(2));
    const rootDir = args.root || path.join(__dirname, '..');
    const modules = selectModules(args.only);
    // An optional-only subset cannot fail the probe.
    const requiredCount = modules.filter((mod) => !mod.optional).length;

    if (!fs.existsSync(path.join(rootDir, 'node_modules'))) {
        const report = {
            ok: requiredCount === 0,
            root: path.resolve(rootDir),
            nodeVersion: process.version,
            abi: process.versions.modules,
            arch: process.arch,
            platform: process.platform,
            modules: [],
            failed: requiredCount === 0 ? [] : ['node_modules'],
            missing: ['node_modules'],
            crashed: [],
            degraded: [],
            error: `node_modules not found under ${path.resolve(rootDir)}`,
        };
        process.stdout.write(`${JSON.stringify(report, null, 2)}\n`);
        return report.ok ? 0 : 1;
    }

    const report = runProbe(rootDir, modules);
    if (args.json) {
        process.stdout.write(`${JSON.stringify(report, null, 2)}\n`);
    } else {
        process.stdout.write(`${formatReport(report)}\n`);
    }
    return report.ok ? 0 : 1;
}

let exitCode = 2;
try {
    exitCode = main();
} catch (err) {
    process.stderr.write(`[check-native-modules] ${err.message || String(err)}\n`);
    exitCode = 2;
}
// Set rather than force the exit: `process.exit()` can truncate a piped
// stdout write, and the caller parses this output.
process.exitCode = exitCode;
