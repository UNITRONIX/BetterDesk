/**
 * Go server version consistency.
 *
 * The panel reads the product version from VERSION, while the running Go
 * process reports the version stamped into its binary. An update that installs
 * onto a path systemd does not execute — or a unit left on a copy inside the
 * data directory — leaves the two disagreeing: the panel says 3.6.38 while
 * `BetterDesk Server` logs 3.6.20 (#568).
 *
 * This module only decides whether they match; callers supply both values.
 */

'use strict';

const SEMVER = /^\d+\.\d+\.\d+$/;

function normalizeVersion(value) {
    if (value === null || value === undefined) return '';
    const first = String(value).trim().split(/\s+/)[0] || '';
    return first.replace(/^v/i, '');
}

/**
 * Compare the running Go server version with the product VERSION.
 *
 * @param {{ runningVersion?: string, productVersion?: string, reportedAt?: string|null }} input
 * @returns {{ runningVersion: string, productVersion: string, mismatch: boolean, reason: string|null }}
 */
function resolveVersionConsistency(input = {}) {
    const runningVersion = normalizeVersion(input.runningVersion);
    const productVersion = normalizeVersion(input.productVersion);

    // A development binary stamps "dev", which never equals a semver product
    // version; report it as a mismatch so the panel offers a rebuild instead of
    // pretending the host is current.
    if (!productVersion || !SEMVER.test(productVersion)) {
        return {
            runningVersion,
            productVersion,
            mismatch: false,
            reason: 'product-version-unknown',
        };
    }
    if (!runningVersion) {
        // The Go API could not be reached, so there is nothing to compare.
        // A server that is simply down is already covered by the health banner.
        return {
            runningVersion,
            productVersion,
            mismatch: false,
            reason: 'running-version-unavailable',
        };
    }
    if (runningVersion === productVersion) {
        return { runningVersion, productVersion, mismatch: false, reason: null };
    }
    return { runningVersion, productVersion, mismatch: true, reason: 'version-mismatch' };
}

module.exports = { resolveVersionConsistency, normalizeVersion };
