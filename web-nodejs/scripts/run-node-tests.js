#!/usr/bin/env node
/**
 * Run the console's `node:test` suites under the Node test runner.
 *
 * Jest cannot execute them (they register tests on `require('node:test')`
 * rather than the Jest globals), so `jest.config.js` excludes them and this
 * script keeps them in the pipeline.
 *
 *   node scripts/run-node-tests.js
 */
'use strict';

const { spawnSync } = require('child_process');
const fs = require('fs');
const path = require('path');

const TESTS_DIR = path.join(__dirname, '..', 'tests');

const suites = fs
    .readdirSync(TESTS_DIR)
    .filter((name) => name.endsWith('.test.js'))
    .filter((name) => {
        const source = fs.readFileSync(path.join(TESTS_DIR, name), 'utf8');
        return source.includes("require('node:test')");
    })
    .map((name) => path.join('tests', name));

if (suites.length === 0) {
    console.log('No node:test suites found.');
    process.exit(0);
}

console.log(`Running ${suites.length} node:test suite(s): ${suites.join(', ')}\n`);

const result = spawnSync(process.execPath, ['--test', ...suites], {
    cwd: path.join(__dirname, '..'),
    stdio: 'inherit',
});

process.exit(result.status === null ? 1 : result.status);
