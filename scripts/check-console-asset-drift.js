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
const SHARED = [
    'js/utils.js',
    'js/i18n-client.js',
    'css/theme.css',
    'css/variables.css',
    'css/material-icons-local.css',
    'css/mobile-shell.css'
];

function sha256(file) {
    return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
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

    if (problems.length) {
        console.error('Console asset drift detected:');
        for (const problem of problems) {
            console.error(`  - ${problem}`);
        }
        console.error('');
        console.error('Copy the canonical file from web-nodejs/public to');
        console.error('betterdesk-server/web/assets so both consoles stay in step.');
        process.exit(1);
    }

    console.log(`Console assets in sync (${SHARED.length} shared files).`);
}

main();
