'use strict';

/**
 * Quick Support agent versioning.
 *
 * The agent version is the **client version from BetterDesk-Client**, never the
 * console version. The console and the client version independently (3.x vs
 * 1.x); mixing them made "which build are my agents on" unanswerable.
 *
 * Source of truth is the signed GitHub release tag the console imported
 * (`support-v1.5.2`), because that tag is what was actually tested and
 * published. Nothing here may read the console VERSION file.
 */

/** `support-v1.5.2`, `v1.5.2`, `1.5.2`, optionally with a prerelease suffix. */
const RELEASE_TAG_RE = /^(?:support-)?v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?$/;

/** `1.5.2` or `1.5.2+rev7`. */
const DISPLAY_VERSION_RE = /^(\d+)\.(\d+)\.(\d+)(?:\+rev(\d+))?$/;

const REVISION_MAX = 999999;

/**
 * Parse a release tag into its client version parts.
 *
 * @param {string} tag
 * @returns {{ version: string, parts: number[], prerelease: string|null }|null}
 */
function parseReleaseTag(tag) {
    const match = RELEASE_TAG_RE.exec(String(tag || '').trim());
    if (!match) return null;
    const [, major, minor, patch, prerelease] = match;
    return {
        version: `${Number(major)}.${Number(minor)}.${Number(patch)}`,
        parts: [Number(major), Number(minor), Number(patch)],
        prerelease: prerelease || null,
    };
}

/**
 * Parse a display version (`1.5.2`, `1.5.2+rev7`).
 *
 * @param {string} value
 * @returns {{ version: string, parts: number[], revision: number }|null}
 */
function parseDisplayVersion(value) {
    const match = DISPLAY_VERSION_RE.exec(String(value || '').trim());
    if (!match) return null;
    const [, major, minor, patch, revision] = match;
    return {
        version: `${Number(major)}.${Number(minor)}.${Number(patch)}`,
        parts: [Number(major), Number(minor), Number(patch)],
        revision: revision ? Number(revision) : 0,
    };
}

/**
 * Compare two semver triples. Prerelease builds sort below their release.
 *
 * @param {{ parts: number[], prerelease?: string|null }} a
 * @param {{ parts: number[], prerelease?: string|null }} b
 * @returns {number} -1, 0 or 1
 */
function compareParsed(a, b) {
    for (let i = 0; i < 3; i += 1) {
        if (a.parts[i] !== b.parts[i]) return a.parts[i] < b.parts[i] ? -1 : 1;
    }
    const aPre = a.prerelease || null;
    const bPre = b.prerelease || null;
    if (aPre === bPre) return 0;
    if (aPre === null) return 1;
    if (bPre === null) return -1;
    return aPre < bPre ? -1 : aPre > bPre ? 1 : 0;
}

/**
 * Compare two versions in any accepted form.
 *
 * @param {string} a
 * @param {string} b
 * @returns {number|null} null when either side is unparseable
 */
function compareVersions(a, b) {
    const left = parseDisplayVersion(a) || parseReleaseTag(a);
    const right = parseDisplayVersion(b) || parseReleaseTag(b);
    if (!left || !right) return null;
    return compareParsed(left, right);
}

/**
 * True when `candidate` is strictly newer than `current`.
 *
 * An unparseable or missing current version counts as older, so a fresh agent
 * always receives the published build. An unparseable candidate never wins —
 * a broken tag must not trigger a fleet-wide update.
 *
 * @param {string} candidate
 * @param {string} current
 * @returns {boolean}
 */
function isNewer(candidate, current) {
    const next = parseReleaseTag(candidate) || parseDisplayVersion(candidate);
    if (!next) return false;
    const installed = parseDisplayVersion(current) || parseReleaseTag(current);
    if (!installed) return true;
    return compareParsed(next, installed) > 0;
}

/**
 * Same client version, different profile revision. Revisions let an operator
 * republish branding/connectivity without a new client release.
 *
 * @param {string} candidate
 * @param {string} current
 * @returns {boolean}
 */
function isSameVersionNewerRevision(candidate, current) {
    const next = parseDisplayVersion(candidate);
    const installed = parseDisplayVersion(current);
    if (!next || !installed) return false;
    if (compareParsed(next, installed) !== 0) return false;
    return next.revision > installed.revision;
}

/**
 * Build the version string stored on an agent and shown in the panel.
 *
 * @param {string} clientVersion e.g. `1.5.2` (from the release tag)
 * @param {number} [revision] non-negative integer
 * @returns {string} `1.5.2` or `1.5.2+rev7`
 */
function formatAgentVersion(clientVersion, revision = 0) {
    const parsed = parseReleaseTag(clientVersion) || parseDisplayVersion(clientVersion);
    if (!parsed) {
        const err = new Error('invalid_client_version');
        err.code = 'invalid_client_version';
        throw err;
    }
    const rev = Number(revision);
    if (!Number.isInteger(rev) || rev < 0 || rev > REVISION_MAX) {
        const err = new Error('invalid_profile_revision');
        err.code = 'invalid_profile_revision';
        throw err;
    }
    return rev > 0 ? `${parsed.version}+rev${rev}` : parsed.version;
}

/**
 * Version reported to the agent for update comparison: the client version
 * without the profile revision. An agent installs a new client build only when
 * this changes; a revision bump is handled by refetching the profile.
 *
 * @param {string} value
 * @returns {string|null}
 */
function clientVersionOf(value) {
    const parsed = parseDisplayVersion(value) || parseReleaseTag(value);
    return parsed ? parsed.version : null;
}

/**
 * True only for a published Support release tag (`support-v1.5.2`).
 *
 * The console and the client version independently (3.x vs 1.x). Version
 * comparison alone cannot tell them apart — a console version always looks
 * newer than a client version — so every code path that decides "is there an
 * update for my agents" must accept only tags that came from a Support release.
 *
 * @param {string} tag
 * @returns {boolean}
 */
function isSupportReleaseTag(tag) {
    return /^support-v\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(String(tag || '').trim());
}

module.exports = {
    parseReleaseTag,
    parseDisplayVersion,
    compareVersions,
    isNewer,
    isSameVersionNewerRevision,
    formatAgentVersion,
    clientVersionOf,
    isSupportReleaseTag,
};
