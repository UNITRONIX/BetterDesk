'use strict';

const fs = require('fs');
const path = require('path');

// Packages the console cannot run without. `compression` is listed too: the
// middleware degrades to identity responses when it is missing (so the panel
// still boots), but the dependency is required by package.json and a missing
// copy means npm install did not complete (#568).
const DEFAULT_REQUIRED_PACKAGES = [
    'express',
    'ejs',
    'better-sqlite3',
    'axios',
    'compression',
];

/**
 * Packages with a compiled addon. Resolving one of these proves only that the
 * entry file exists; the `.node` is loaded on first `require` and can kill the
 * process when it was built for another Node ABI (#577).
 */
const NATIVE_PACKAGES = ['better-sqlite3', 'bcrypt', 'node-pty'];

/** Records which Node ABI the installed addons were built for. */
const ABI_STAMP_NAME = '.betterdesk-abi';

function resolveAbiStampPath(rootDir) {
    return path.join(rootDir, 'node_modules', ABI_STAMP_NAME);
}

function currentAbiInfo() {
    return {
        abi: process.versions.modules,
        nodeVersion: process.version,
        arch: process.arch,
        platform: process.platform,
    };
}

/**
 * @param {string} rootDir
 * @returns {{abi: string, nodeVersion: string, arch: string, platform: string, at: string, native?: object}|null}
 */
function readConsoleAbiStamp(rootDir) {
    if (!rootDir) return null;
    try {
        const raw = fs.readFileSync(resolveAbiStampPath(rootDir), 'utf8');
        const parsed = JSON.parse(raw);
        if (!parsed || typeof parsed !== 'object' || !parsed.abi) return null;
        return parsed;
    } catch (_) {
        return null;
    }
}

/**
 * @param {string} rootDir
 * @param {object} [extra] additional fields to persist (e.g. probe result)
 * @returns {object|null} the written stamp, or null when it cannot be written
 */
function writeConsoleAbiStamp(rootDir, extra = {}) {
    if (!rootDir) return null;
    const stamp = { ...currentAbiInfo(), at: new Date().toISOString(), ...extra };
    try {
        fs.mkdirSync(path.join(rootDir, 'node_modules'), { recursive: true });
        fs.writeFileSync(resolveAbiStampPath(rootDir), `${JSON.stringify(stamp, null, 2)}\n`, 'utf8');
        return stamp;
    } catch (_) {
        return null;
    }
}

/**
 * A missing stamp counts as stale: it means the tree was installed before the
 * stamp existed or by a different toolchain (#577).
 * @param {string} rootDir
 * @param {{abi?: string, arch?: string}} [actual]
 * @returns {{current: boolean, reason: string, stamp?: object, actual: object}}
 */
function inspectConsoleAbiStamp(rootDir, actual = currentAbiInfo()) {
    const info = { abi: actual.abi, arch: actual.arch, platform: actual.platform };
    const stamp = readConsoleAbiStamp(rootDir);
    if (!stamp) {
        return { current: false, reason: 'missing', actual: info };
    }
    if (String(stamp.abi) !== String(info.abi)) {
        return { current: false, reason: 'abi-changed', stamp, actual: info };
    }
    if (stamp.arch && info.arch && String(stamp.arch) !== String(info.arch)) {
        return { current: false, reason: 'arch-changed', stamp, actual: info };
    }
    return { current: true, reason: 'ok', stamp, actual: info };
}

function isConsoleAbiCurrent(rootDir, actual) {
    return inspectConsoleAbiStamp(rootDir, actual).current;
}

function ensureConsoleNpmDirs(dataDir) {
    const npmCache = path.join(dataDir, 'npm-cache');
    const serviceHome = path.join(dataDir, 'service-home');
    fs.mkdirSync(npmCache, { recursive: true });
    fs.mkdirSync(path.join(serviceHome, '.npm'), { recursive: true });
    return { npmCache, serviceHome };
}

function buildNpmInstallEnv(dataDir, baseEnv = process.env) {
    const { npmCache, serviceHome } = ensureConsoleNpmDirs(dataDir);
    return {
        ...baseEnv,
        HOME: serviceHome,
        npm_config_cache: npmCache,
        NPM_CONFIG_CACHE: npmCache,
        npm_config_update_notifier: 'false',
    };
}

/**
 * Load every native addon in a child process (see scripts/check-native-modules.js).
 * A segfaulting addon makes the child die, not this process.
 *
 * @param {string} rootDir
 * @param {{execFileSync?: Function, scriptPath?: string, timeout?: number, only?: string[]}} [opts]
 * @returns {{ok: boolean, modules: object[], failed: string[], crashed: object[], degraded: string[], error?: string}}
 */
function probeConsoleNativeModules(rootDir, opts = {}) {
    const execFileSync = opts.execFileSync || require('child_process').execFileSync;
    const scriptPath = opts.scriptPath || path.join(__dirname, '..', 'scripts', 'check-native-modules.js');
    const fallback = { ok: false, modules: [], failed: [], crashed: [], degraded: [] };

    if (!rootDir || !fs.existsSync(scriptPath)) {
        return { ...fallback, error: 'native-module probe script is missing' };
    }

    const probeArgs = [scriptPath, '--root', rootDir, '--json'];
    if (Array.isArray(opts.only) && opts.only.length) {
        probeArgs.push('--only', opts.only.join(','));
    }

    let stdout = '';
    try {
        stdout = execFileSync(process.execPath, probeArgs, {
            encoding: 'utf8',
            timeout: opts.timeout || 90000,
            stdio: 'pipe',
        });
    } catch (err) {
        // The probe exits 1 for a failing addon; its JSON is still on stdout.
        stdout = (err && err.stdout && String(err.stdout)) || '';
        if (!stdout) {
            return { ...fallback, error: String((err && err.message) || err || 'probe failed').slice(0, 500) };
        }
    }

    try {
        const report = JSON.parse(stdout);
        return {
            ok: !!report.ok,
            modules: report.modules || [],
            failed: report.failed || [],
            crashed: report.crashed || [],
            degraded: report.degraded || [],
            nodeVersion: report.nodeVersion,
            abi: report.abi,
            arch: report.arch,
        };
    } catch (_) {
        return { ...fallback, error: 'native-module probe returned unparseable output' };
    }
}

/**
 * Resolve the required packages and load the native ones. A package that
 * resolves but throws on load is reported as broken (#577).
 */
function verifyConsoleNodeModules(rootDir, requiredPackages = DEFAULT_REQUIRED_PACKAGES, opts = {}) {
    for (const pkg of requiredPackages) {
        try {
            require.resolve(pkg, { paths: [rootDir] });
        } catch (_) {
            return false;
        }
    }

    const nativeRequired = requiredPackages.filter((pkg) => NATIVE_PACKAGES.includes(pkg));
    if (nativeRequired.length === 0) return true;

    const probe = opts.probe || probeConsoleNativeModules;
    const report = probe(rootDir, { ...opts, only: nativeRequired });
    if (report.ok) return true;
    // Only the addons that were actually requested can fail the check.
    return !(report.failed || []).some((pkg) => nativeRequired.includes(pkg));
}

const NPM_INSTALL_COMMAND = 'npm install --omit=dev --no-audit --no-fund';
const NPM_REBUILD_COMMAND = 'npm rebuild --no-audit --no-fund';
const NPM_REBUILD_SOURCE_COMMAND = 'npm rebuild --build-from-source --no-audit --no-fund';

function runCommand(execSync, command, opts) {
    try {
        execSync(command, opts);
        return null;
    } catch (err) {
        return err;
    }
}

function runConsoleNpmInstall(opts = {}) {
    const {
        rootDir,
        dataDir,
        execSync = require('child_process').execSync,
        timeout = 120000,
        rebuild = false,
        probe = probeConsoleNativeModules,
    } = opts;
    if (!rootDir || !dataDir) {
        throw new Error('rootDir and dataDir are required for npm install');
    }

    ensureConsoleNpmDirs(dataDir);
    const env = buildNpmInstallEnv(dataDir);
    const execOpts = { cwd: rootDir, timeout, stdio: 'pipe', env };
    let lastError = null;
    let attempts = 0;

    for (let attempt = 1; attempt <= 2; attempt++) {
        attempts = attempt;
        lastError = runCommand(execSync, NPM_INSTALL_COMMAND, execOpts);
        if (!lastError) break;
        ensureConsoleNpmDirs(dataDir);
    }

    let rebuilt = false;
    let rebuildError = null;
    if (rebuild) {
        // A preserved node_modules tree keeps addons built for another Node, and
        // `npm install` is a no-op when package.json/lock did not change (#577).
        for (const command of [NPM_REBUILD_COMMAND, NPM_REBUILD_SOURCE_COMMAND]) {
            const err = runCommand(execSync, command, execOpts);
            if (!err) {
                rebuilt = true;
                rebuildError = null;
                break;
            }
            rebuildError = err;
        }
    }

    const native = probe(rootDir, opts);
    if (rebuilt && native.ok) {
        writeConsoleAbiStamp(rootDir);
    }
    // `nodeModulesOk` must cover both halves: every required package resolves
    // AND the compiled addons load. Reuse the probe result instead of running it
    // twice.
    const requiredResolve = DEFAULT_REQUIRED_PACKAGES.every((pkg) => {
        try {
            require.resolve(pkg, { paths: [rootDir] });
            return true;
        } catch (_) {
            return false;
        }
    });
    const nodeModulesOk = requiredResolve && native.ok;

    if (!lastError) {
        // `success` reflects the npm run itself; `nativeOk` says whether the
        // console can actually load its addons afterwards (#577).
        return {
            success: true,
            attempts,
            rebuilt,
            native,
            nativeOk: native.ok,
            nodeModulesOk: native.ok,
            ...(native.ok ? {} : { error: nativeError(native) }),
        };
    }

    const detail = (lastError.stderr && lastError.stderr.toString())
        || lastError.message
        || 'npm install failed';
    return {
        success: false,
        attempts,
        rebuilt,
        native,
        nativeOk: native.ok,
        error: String(detail).trim().slice(0, 500),
        rebuildError: rebuildError
            ? String((rebuildError.stderr && rebuildError.stderr.toString()) || rebuildError.message || rebuildError)
                .trim()
                .slice(0, 500)
            : undefined,
        nodeModulesOk: native.ok,
    };
}

function nativeError(native) {
    if (!native) return 'native addon probe unavailable';
    const crashes = (native.crashed || []).map((entry) => `${entry.pkg} (${entry.signal})`);
    if (crashes.length) return `native addon crashed on load: ${crashes.join(', ')}`;
    if (native.failed && native.failed.length) {
        return `native addon failed to load: ${native.failed.join(', ')}`;
    }
    return native.error || 'native addon probe reported a failure';
}

module.exports = {
    DEFAULT_REQUIRED_PACKAGES,
    NATIVE_PACKAGES,
    ABI_STAMP_NAME,
    resolveAbiStampPath,
    currentAbiInfo,
    readConsoleAbiStamp,
    writeConsoleAbiStamp,
    inspectConsoleAbiStamp,
    isConsoleAbiCurrent,
    ensureConsoleNpmDirs,
    buildNpmInstallEnv,
    probeConsoleNativeModules,
    verifyConsoleNodeModules,
    runConsoleNpmInstall,
    NPM_INSTALL_COMMAND,
    NPM_REBUILD_COMMAND,
};
