#!/usr/bin/env node
'use strict';

/**
 * Asset drift guard (docs/important/go-console-parity-and-api-surface.md, D3).
 *
 * The Go console embeds its own copy of the assets the panel shell loads, so a
 * change to one copy can silently leave the other stale. The browser client
 * (/remote) is not affected: it lives only in web-nodejs/public and the Go
 * console proxies it there.
 *
 * This script fails when a shared asset differs between the two trees. Run it
 * from the repository root:
 *
 *   node scripts/check-console-asset-drift.js
 *
 * Exit codes: 0 identical, 1 drift or a missing file.
 */

const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const ROOT = path.resolve(__dirname, '..');
const NODE_ROOT = path.join(ROOT, 'web-nodejs', 'public');
const GO_ROOT = path.join(ROOT, 'betterdesk-server', 'web', 'assets');

// Assets the Go panel shell and the Node console both serve. The viewer assets
// (remote*, rdclient*, bdclient/**, cdap-audio, billing-report,
// device-capabilities, remote.css, remote-dashboard.css, bdclient-login.css)
// are deliberately absent: they live only in web-nodejs/public.
//
// The Material Symbols subset is listed because the Go console embeds its own
// copy and serves it ahead of the Node one (web/handler.go serveAssetOrProxy),
// while its stylesheet pins a `?v=` hash that the server marks `immutable`. If
// the two copies diverge — or the hash does not describe the bytes — a browser
// keeps the stale font for a year and every icon in the console renders as its
// raw ligature text (#583). ux36/base.css declares the same @font-face, so it
// carries a cache-buster of its own and drifts independently.
const SHARED = [
    'js/utils.js',
    'js/i18n-client.js',
    'css/theme.css',
    'css/variables.css',
    'css/material-icons-local.css',
    'css/mobile-shell.css',
    'css/ux36/base.css',
    'fonts/MaterialSymbolsOutlined.woff2',
    'fonts/MaterialSymbolsRounded.woff2',
    'fonts/MATERIAL_SYMBOLS_VERSION.txt'
];

function sha256(file) {
    return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}

// Stylesheets that declare the self-hosted @font-face. Each pins a `?v=` that
// must describe the font bytes, because the Go console answers a `?v=` URL with
// `Cache-Control: immutable` — a wrong hash is cached for a year.
const FONT_CSS = [
    'css/material-icons-local.css',
    'css/ux36/base.css'
];

const FONT_URL = /MaterialSymbols(Outlined|Rounded)\.woff2(?:\?v=([A-Za-z0-9]+))?/g;

/**
 * The `?v=` in a stylesheet has to be the font's own sha256 prefix, otherwise
 * the browser never revalidates and an outdated font outlives the update.
 */
function cacheBusterProblems(problems) {
    for (const rel of FONT_CSS) {
        const cssFile = path.join(NODE_ROOT, rel);
        if (!fs.existsSync(cssFile)) continue;
        const css = fs.readFileSync(cssFile, 'utf8');
        FONT_URL.lastIndex = 0;
        let match;
        let seen = 0;
        while ((match = FONT_URL.exec(css)) !== null) {
            seen++;
            const family = `MaterialSymbols${match[1]}.woff2`;
            const declared = match[2];
            const fontFile = path.join(NODE_ROOT, 'fonts', family);
            if (!fs.existsSync(fontFile)) {
                problems.push(`${rel}: references ${family}, which does not exist`);
                continue;
            }
            const actual = sha256(fontFile).slice(0, 12);
            if (!declared) {
                problems.push(`${rel}: ${family} has no ?v= cache-buster (expected v=${actual})`);
            } else if (declared !== actual) {
                problems.push(
                    `${rel}: ${family}?v=${declared} does not match the font hash (v=${actual})`
                );
            }
        }
        if (!seen) {
            problems.push(`${rel}: no Material Symbols @font-face found`);
        }
    }
}

function main() {
    const problems = [];
    for (const rel of SHARED) {
        const nodeFile = path.join(NODE_ROOT, rel);
        const goFile = path.join(GO_ROOT, rel);
        if (!fs.existsSync(nodeFile)) {
            problems.push(`${rel}: missing in web-nodejs/public`);
            continue;
        }
        if (!fs.existsSync(goFile)) {
            problems.push(`${rel}: missing in betterdesk-server/web/assets`);
            continue;
        }
        if (sha256(nodeFile) !== sha256(goFile)) {
            problems.push(`${rel}: the two copies differ`);
        }
    }
    cacheBusterProblems(problems);

    if (problems.length) {
        console.error('Console asset drift detected:');
        for (const problem of problems) {
            console.error(`  - ${problem}`);
        }
        console.error('');
        console.error('Re-run `node scripts/update-material-symbols.mjs` to regenerate');
        console.error('the subset (it writes both trees and both cache-busters), or');
        console.error('copy the canonical file from web-nodejs/public to');
        console.error('betterdesk-server/web/assets so both consoles stay in step.');
        process.exit(1);
    }

    console.log(`Console assets in sync (${SHARED.length} shared files).`);
}

main();
