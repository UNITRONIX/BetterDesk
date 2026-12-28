#!/usr/bin/env node
'use strict';

/**
 * Synchronize the shared console UI kit stylesheet from the Node console to
 * the Go console asset tree. Use --check in CI to fail on drift instead of
 * writing files.
 */

const crypto = require('crypto');
const fs = require('fs');
const path = require('path');

const SOURCE = path.join(__dirname, '..', 'public', 'css', 'console-kit.css');
const TARGET = path.join(__dirname, '..', '..', 'betterdesk-server', 'web', 'assets', 'css', 'console-kit.css');
const checkOnly = process.argv.includes('--check');

function digest(file) {
    return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}

if (!fs.existsSync(SOURCE)) {
    console.error(`Missing source stylesheet: ${SOURCE}`);
    process.exit(1);
}

if (checkOnly) {
    if (!fs.existsSync(TARGET)) {
        console.error(`Missing Go console kit: ${TARGET}`);
        process.exit(1);
    }
    if (digest(SOURCE) !== digest(TARGET)) {
        console.error('console-kit.css differs between web-nodejs and betterdesk-server. Run npm run kit:sync.');
        process.exit(1);
    }
    console.log('console-kit.css is in sync');
} else {
    fs.mkdirSync(path.dirname(TARGET), { recursive: true });
    fs.copyFileSync(SOURCE, TARGET);
    console.log(`Copied console-kit.css -> ${TARGET}`);
}
