'use strict';

/**
 * BetterDesk Console — Jest configuration.
 *
 * Two families of tests live in `tests/`:
 *
 *   * Jest suites (`describe`/`test` globals) — the bulk of the console.
 *   * `node:test` suites that run under `node --test` (`npm run test:node`).
 *
 * Jest cannot execute the second family: it evaluates the file, finds no
 * `test()` calls, and fails the suite with "Your test suite must contain at
 * least one test." Keeping them out of the Jest run is why the ignore list
 * below exists — add a file here whenever a new `node:test` suite appears.
 */

const NODE_TEST_SUITES = [
    '<rootDir>/tests/alertNotifications.test.js',
    '<rootDir>/tests/alertRuleScope.test.js',
];

module.exports = {
    testEnvironment: 'node',
    testPathIgnorePatterns: ['/node_modules/', ...NODE_TEST_SUITES],
    // `node:test` files are run by scripts/run-node-tests.js instead.
    testMatch: ['<rootDir>/tests/**/*.test.js'],
};
