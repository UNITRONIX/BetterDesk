'use strict';

/**
 * Unit tests written against `node:test` run under `node --test`, not Jest:
 * Jest would load them as a suite without any `test()` calls and fail with
 * "Your test suite must contain at least one test."
 *
 * @jest-environment node
 */

const fs = require('fs');
const path = require('path');

const TEST_DIR = __dirname;

describe('test runner split', () => {
    test('node:test suites are excluded from the Jest run', () => {
        const config = fs.readFileSync(path.join(TEST_DIR, '..', 'jest.config.js'), 'utf8');
        expect(config).toMatch(/testPathIgnorePatterns/);
        for (const suite of ['alertNotifications', 'alertRuleScope']) {
            expect(config).toContain(`tests/${suite}.test.js`);
        }
    });

    test('every excluded suite is really a node:test file', () => {
        const config = fs.readFileSync(path.join(TEST_DIR, '..', 'jest.config.js'), 'utf8');
        const excluded = [...config.matchAll(/tests\/([A-Za-z0-9_.-]+)\.test\.js/g)].map((m) => m[1]);
        expect(excluded.length).toBeGreaterThan(0);
        for (const name of excluded) {
            const source = fs.readFileSync(path.join(TEST_DIR, `${name}.test.js`), 'utf8');
            expect(source).toMatch(/require\('node:test'\)/);
        }
    });
});
