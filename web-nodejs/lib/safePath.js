'use strict';

const fs = require('fs');
const path = require('path');

/**
 * True when resolvedPath is rootDir or a descendant (no .. escape).
 */
function normalizeComparablePath(value) {
    let normalized = path.resolve(value);
    const unresolvedSegments = [];
    let existingPath = normalized;
    while (!fs.existsSync(existingPath)) {
        const parent = path.dirname(existingPath);
        if (parent === existingPath) break;
        unresolvedSegments.unshift(path.basename(existingPath));
        existingPath = parent;
    }
    if (fs.existsSync(existingPath)) {
        try {
            normalized = path.join(
                fs.realpathSync.native(existingPath),
                ...unresolvedSegments
            );
        } catch (_e) {
            // Keep the lexical path when the filesystem cannot resolve it.
        }
    }
    if (process.platform === 'win32') {
        // realpathSync.native may return the extended-length form while
        // path.resolve returns a regular drive path.
        normalized = normalized.replace(/^\\\\\?\\/, '').toLowerCase();
    }
    return normalized;
}

function isPathInsideRoot(resolvedPath, rootDir) {
    const root = normalizeComparablePath(rootDir);
    const target = normalizeComparablePath(resolvedPath);
    const rel = path.relative(root, target);
    return rel === '' || (!rel.startsWith('..') && !path.isAbsolute(rel));
}

// ─── Protected server secrets ────────────────────────────────────────────────
// The server management file browser must never expose or overwrite key
// material: the server identity keypair, the API key file and environment
// secrets (.env). Matching is case-insensitive and applied to the resolved
// realpath so a symlink cannot alias a protected file.

const SENSITIVE_BASENAMES = new Set([
    '.env',
    '.api_key',
    'id_ed25519',
    'id_ed25519.pub',
]);

function configuredKeyEntries() {
    const entries = [];
    const keysPath = process.env.KEYS_PATH || process.env.RUSTDESK_DIR || process.env.RUSTDESK_PATH;
    if (typeof keysPath === 'string' && keysPath.trim()) {
        entries.push({ value: keysPath.trim(), isDir: true });
    }
    const keyFile = process.env.KEY_FILE;
    if (typeof keyFile === 'string' && keyFile.trim()) {
        entries.push({ value: keyFile.trim(), isDir: false, addsPub: true });
    }
    for (const envName of ['PUB_KEY_PATH', 'API_KEY_PATH']) {
        const configured = process.env[envName];
        if (typeof configured === 'string' && configured.trim()) {
            entries.push({ value: configured.trim(), isDir: false });
        }
    }
    return entries;
}

function platformDefaultKeyDirs() {
    const defaults = process.platform === 'win32'
        ? ['C:\\BetterDesk', 'C:\\RustDesk']
        : ['/opt/betterdesk', '/opt/rustdesk'];
    const dirs = [];
    for (const dir of defaults) {
        try {
            if (fs.existsSync(path.join(dir, 'id_ed25519'))) dirs.push(dir);
        } catch (_e) { /* unreadable candidate — ignore */ }
    }
    return dirs;
}

function getKeyDirectories() {
    const dirs = new Set();
    for (const entry of configuredKeyEntries()) {
        if (entry.isDir) {
            dirs.add(path.resolve(entry.value));
            continue;
        }
        if (entry.value.includes('/') || entry.value.includes('\\')) {
            dirs.add(path.dirname(path.resolve(entry.value)));
        }
    }
    for (const dir of platformDefaultKeyDirs()) {
        dirs.add(path.resolve(dir));
    }
    return [...dirs];
}

function isSensitiveBasename(name) {
    if (typeof name !== 'string' || name.length === 0) return false;
    const lower = name.toLowerCase();
    if (SENSITIVE_BASENAMES.has(lower)) return true;
    if (lower.startsWith('.env.')) return true;
    for (const entry of configuredKeyEntries()) {
        if (entry.isDir) continue;
        const base = path.basename(entry.value.replace(/\\/g, '/')).toLowerCase();
        if (!base) continue;
        if (lower === base) return true;
        if (entry.addsPub && lower === `${base}.pub`) return true;
    }
    return false;
}

function pathCandidates(absPath) {
    const candidates = new Set([path.resolve(absPath)]);
    try {
        if (fs.existsSync(absPath)) candidates.add(fs.realpathSync.native(absPath));
    } catch (_e) { /* unresolvable — lexical candidate stands */ }
    return [...candidates];
}

function isInsideKeyDirectory(absPath) {
    const keyDirs = getKeyDirectories();
    if (keyDirs.length === 0) return false;
    const candidates = pathCandidates(absPath);
    for (const dir of keyDirs) {
        const comparableKeyDir = normalizeComparablePath(dir);
        for (const candidate of candidates) {
            const target = normalizeComparablePath(candidate);
            const rel = path.relative(comparableKeyDir, target);
            if (rel === '' || (!rel.startsWith('..') && !path.isAbsolute(rel))) return true;
        }
    }
    return false;
}

function isSensitivePath(absPath) {
    if (typeof absPath !== 'string' || absPath.length === 0) return false;
    if (isInsideKeyDirectory(absPath)) return true;
    return pathCandidates(absPath).some((candidate) => isSensitiveBasename(path.basename(candidate)));
}

function assertNotSensitivePath(absPath) {
    if (isSensitivePath(absPath)) {
        const err = new Error('Path refers to a protected server secret and cannot be accessed');
        err.code = 'SENSITIVE_PATH';
        throw err;
    }
    return absPath;
}

/**
 * Resolve a single path segment under rootDir (no slashes in childName).
 */
function resolveChildPath(rootDir, childName) {
    if (typeof childName !== 'string' || childName.length === 0) {
        throw new Error('Invalid path segment');
    }
    if (childName.includes('\0') || childName.includes('/') || childName.includes('\\')) {
        throw new Error('Invalid path segment');
    }
    if (childName === '.' || childName === '..') {
        throw new Error('Invalid path segment');
    }
    const root = path.resolve(rootDir);
    const rootPrefix = root.endsWith(path.sep) ? root : root + path.sep;
    const target = path.resolve(path.join(root, childName));
    if (!target.startsWith(rootPrefix)) {
        throw new Error('Path outside allowed directory');
    }
    if (!isPathInsideRoot(target, root)) {
        throw new Error('Path outside allowed directory');
    }
    return target;
}

/**
 * Resolve userPath and ensure it stays within rootDir.
 */
function resolvePathWithinRoot(userPath, rootDir) {
    if (typeof userPath !== 'string' || userPath.length === 0) {
        throw new Error('Path is required');
    }
    if (userPath.includes('\0')) {
        throw new Error('Invalid path');
    }
    const root = path.resolve(rootDir);
    const rootPrefix = root.endsWith(path.sep) ? root : root + path.sep;
    const abs = path.resolve(userPath);
    if (abs !== root) {
        if (!abs.startsWith(rootPrefix)) {
            throw new Error('Path outside allowed directory');
        }
    }
    if (!isPathInsideRoot(abs, root)) {
        throw new Error('Path outside allowed directory');
    }
    if (fs.existsSync(abs)) {
        const real = fs.realpathSync.native(abs);
        if (!isPathInsideRoot(real, root)) {
            throw new Error('Path resolves outside allowed directory');
        }
        return real;
    }
    return abs;
}

/**
 * Resolve userPath within the first matching allowed root.
 */
function resolvePathWithinAnyRoot(userPath, roots) {
    if (typeof userPath !== 'string' || userPath.length === 0) {
        throw new Error('Path is required');
    }
    if (userPath.includes('\0')) {
        throw new Error('Invalid path');
    }
    const abs = path.resolve(userPath);
    const normalizedRoots = roots.map((r) => path.resolve(r));
    const matched = normalizedRoots.some((root) => isPathInsideRoot(abs, root));
    if (!matched) {
        throw new Error('Path outside allowed directory roots');
    }
    if (fs.existsSync(abs)) {
        const real = fs.realpathSync.native(abs);
        const realMatched = normalizedRoots.some((root) => isPathInsideRoot(real, root));
        if (!realMatched) {
            throw new Error('Path resolves outside allowed directory roots');
        }
        return real;
    }
    return abs;
}

/**
 * Language JSON file under langDir (BCP 47 code validated by caller).
 */
function resolveLangFilePath(langDir, code) {
    const root = path.resolve(langDir);
    return resolveChildPath(root, `${code}.json`);
}

function readLangFileText(langDir, code) {
    const filePath = resolveLangFilePath(langDir, code);
    return fs.readFileSync(filePath, 'utf8');
}

function langFileExists(langDir, code) {
    const filePath = resolveLangFilePath(langDir, code);
    return fs.existsSync(filePath);
}

/**
 * Resolve a relative path (may contain slashes) under rootDir.
 */
function resolvePathUnderRoot(rootDir, relativePath) {
    if (typeof relativePath !== 'string' || relativePath.length === 0) {
        throw new Error('Relative path is required');
    }
    if (relativePath.includes('\0')) {
        throw new Error('Invalid relative path');
    }
    const normalized = relativePath.replace(/\\/g, '/');
    if (path.isAbsolute(normalized) || normalized.startsWith('/')) {
        throw new Error('Invalid relative path');
    }
    const segments = normalized.split('/').filter((s) => s.length > 0);
    let current = path.resolve(rootDir);
    for (const segment of segments) {
        current = resolveChildPath(current, segment);
    }
    return current;
}

/**
 * Confined filesystem helpers — validation and I/O in one step so paths
 * never leave the allowed root between check and use.
 */
function existsConfinedChild(rootDir, childName) {
    const root = path.resolve(rootDir);
    const target = resolveChildPath(root, childName);
    return fs.existsSync(target);
}

function writeConfinedChild(rootDir, childName, data) {
    const root = path.resolve(rootDir);
    const target = resolveChildPath(root, childName);
    fs.writeFileSync(target, data, 'utf8');
    return target;
}

function removeConfinedChild(rootDir, childName, options = { recursive: true, force: true }) {
    const root = path.resolve(rootDir);
    const target = resolveChildPath(root, childName);
    if (target === root) {
        throw new Error('Refusing to delete the root directory');
    }
    if (!fs.existsSync(target)) {
        throw new Error('Path not found');
    }
    fs.rmSync(target, options);
    return target;
}

function readTextConfinedWithinRoot(userPath, rootDir) {
    const abs = finalizedConfinedPathWithinRoot(userPath, rootDir);
    return fs.readFileSync(abs, 'utf8');
}

function existsConfinedWithinRoot(userPath, rootDir) {
    const abs = finalizedConfinedPathWithinRoot(userPath, rootDir);
    return fs.existsSync(abs);
}

/**
 * Resolve and finalize a confined path (realpath when present) before fs I/O.
 */
function finalizedConfinedPath(userPath, roots) {
    const abs = resolvePathWithinAnyRoot(userPath, roots);
    const resolvedRoots = roots.map((r) => path.resolve(r));
    if (fs.existsSync(abs)) {
        const real = fs.realpathSync.native(abs);
        if (!resolvedRoots.some((root) => isPathInsideRoot(real, root))) {
            throw new Error('Path resolves outside allowed directory roots');
        }
        return real;
    }
    return abs;
}

function finalizedConfinedPathWithinRoot(userPath, rootDir) {
    const abs = resolvePathWithinRoot(userPath, rootDir);
    const root = path.resolve(rootDir);
    if (fs.existsSync(abs)) {
        const real = fs.realpathSync.native(abs);
        if (!isPathInsideRoot(real, root)) {
            throw new Error('Path resolves outside allowed directory');
        }
        return real;
    }
    return abs;
}

function renameConfinedWithinRoots(oldPath, newPath, roots) {
    const a = finalizedConfinedPath(oldPath, roots);
    const b = finalizedConfinedPath(newPath, roots);
    fs.renameSync(a, b);
    return { from: a, to: b };
}

function unlinkConfinedWithinRoots(userPath, roots) {
    const abs = finalizedConfinedPath(userPath, roots);
    fs.unlinkSync(abs);
    return abs;
}

function mkdirConfinedWithinRoots(userPath, roots) {
    const abs = finalizedConfinedPath(userPath, roots);
    fs.mkdirSync(abs, { recursive: false });
    return abs;
}

function rmDirConfinedWithinRoots(userPath, roots) {
    const abs = finalizedConfinedPath(userPath, roots);
    fs.rmSync(abs, { recursive: true, force: false });
    return abs;
}

module.exports = {
    isPathInsideRoot,
    isSensitivePath,
    assertNotSensitivePath,
    resolveChildPath,
    resolvePathWithinRoot,
    resolvePathWithinAnyRoot,
    resolveLangFilePath,
    resolvePathUnderRoot,
    readLangFileText,
    langFileExists,
    existsConfinedChild,
    writeConfinedChild,
    removeConfinedChild,
    readTextConfinedWithinRoot,
    existsConfinedWithinRoot,
    renameConfinedWithinRoots,
    unlinkConfinedWithinRoots,
    mkdirConfinedWithinRoots,
    rmDirConfinedWithinRoots,
};
