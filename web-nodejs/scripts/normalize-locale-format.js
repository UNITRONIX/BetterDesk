#!/usr/bin/env node
/**
 * One-off repair: rewrite locale JSON with the repository's original 2-space
 * indentation. Earlier patch scripts wrote 4 spaces, which turned every added
 * key into a whole-file diff.
 *
 *   node web-nodejs/scripts/normalize-locale-format.js
 */
'use strict';

const fs = require('fs');
const path = require('path');

const LANG_DIR = path.join(__dirname, '..', 'lang');

let rewritten = 0;
for (const file of fs.readdirSync(LANG_DIR)) {
    if (!file.endsWith('.json')) continue;
    const full = path.join(LANG_DIR, file);
    const raw = fs.readFileSync(full, 'utf8');
    const data = JSON.parse(raw);
    const normalized = JSON.stringify(data, null, 2) + '\n';
    if (normalized !== raw) {
        fs.writeFileSync(full, normalized, 'utf8');
        rewritten++;
    }
}

console.log(`Normalized ${rewritten} locale file(s) to 2-space indentation.`);
