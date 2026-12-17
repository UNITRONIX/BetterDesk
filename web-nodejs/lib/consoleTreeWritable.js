'use strict';

const fs = require('fs');
const path = require('path');

/**
 * Console paths the panel rewrites during an update. A directory that the
 * service account cannot write means every file inside it fails with EACCES
 * half way through the update, leaving a partially applied tree — so the
 * preflight must ask before downloading anything.
 *
 * A foreign owner (uid/gid that does not exist on the host) is the usual
 * cause: a snapshot taken on Windows or copied with `tar`/`cp -a` as root
 * keeps the numeric ids, and the console user can read but not replace them.
 */
const CONSOLE_WRITABLE_TARGETS = [
    'server.js',
    'package.json',
    'lang',
    'public',
    'routes',
    'services',
    'views',
    'lib',
    'middleware',
    'config',
    'themes',
    'protos',
    'scripts',
];

function describeOwner(stat) {
    if (!stat || typeof stat.uid !== 'number') return null;
    const owner = `${stat.uid}:${stat.gid}`;
    // process.getuid exists only on POSIX; Windows has no meaningful owner.
    if (typeof process.getuid !== 'function') return { owner, foreignOwner: false };
    return { owner, foreignOwner: stat.uid !== process.getuid() };
}

/**
 * Which console deploy targets the running process cannot replace.
 *
 * @param {string} rootDir console root (`web-nodejs/` or flat install dir)
 * @param {{
 *   accessSync?: (p: string) => void,
 *   statSync?: (p: string) => fs.Stats,
 *   existsSync?: (p: string) => boolean,
 * }} [opts] injected for tests; real filesystem by default
 * @returns {{ ok: boolean, blocked: Array<{ path: string, code: string, owner?: string, foreignOwner?: boolean }> }}
 */
function findUnwritableConsoleTargets(rootDir, opts = {}) {
    const access = opts.accessSync || ((target) => fs.accessSync(target, fs.constants.W_OK));
    const stat = opts.statSync || ((target) => fs.statSync(target));
    const exists = opts.existsSync || ((target) => fs.existsSync(target));
    const blocked = [];

    if (!rootDir) return { ok: true, blocked };

    for (const relative of CONSOLE_WRITABLE_TARGETS) {
        const absolute = path.join(rootDir, relative);
        if (!exists(absolute)) continue;
        try {
            access(absolute);
        } catch (err) {
            const entry = { path: absolute, code: (err && err.code) || 'EACCES' };
            try {
                Object.assign(entry, describeOwner(stat(absolute)) || {});
            } catch (_statErr) { /* target disappeared mid-check */ }
            blocked.push(entry);
        }
    }

    return { ok: blocked.length === 0, blocked };
}

module.exports = {
    CONSOLE_WRITABLE_TARGETS,
    findUnwritableConsoleTargets,
};
