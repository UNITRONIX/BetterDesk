'use strict';

const {
    parseReleaseTag,
    parseDisplayVersion,
    compareVersions,
    isNewer,
    isSameVersionNewerRevision,
    formatAgentVersion,
    clientVersionOf,
    isSupportReleaseTag,
} = require('../lib/agentVersion');

describe('agentVersion', () => {
    describe('parseReleaseTag', () => {
        test('accepts the published support release tag format', () => {
            expect(parseReleaseTag('support-v1.5.2')).toEqual({
                version: '1.5.2',
                parts: [1, 5, 2],
                prerelease: null,
            });
        });

        test('accepts a plain version and a bare v tag', () => {
            expect(parseReleaseTag('v1.5.2').version).toBe('1.5.2');
            expect(parseReleaseTag('1.5.2').version).toBe('1.5.2');
        });

        test('keeps the prerelease marker on development builds', () => {
            const parsed = parseReleaseTag('support-v1.5.0-dev.60-926b734');
            expect(parsed.version).toBe('1.5.0');
            expect(parsed.prerelease).toBe('dev.60-926b734');
        });

        test('rejects anything that is not a release version', () => {
            for (const bad of ['', null, undefined, 'support-v1.5', 'abc', '1.5.2.3', 'v1.5.2x']) {
                expect(parseReleaseTag(bad)).toBeNull();
            }
        });
    });

    describe('parseDisplayVersion', () => {
        test('parses a version with and without a profile revision', () => {
            expect(parseDisplayVersion('1.5.2')).toEqual({
                version: '1.5.2',
                parts: [1, 5, 2],
                revision: 0,
            });
            expect(parseDisplayVersion('1.5.2+rev7')).toEqual({
                version: '1.5.2',
                parts: [1, 5, 2],
                revision: 7,
            });
        });
    });

    describe('isNewer', () => {
        test('detects a newer client release', () => {
            expect(isNewer('1.5.3', '1.5.2')).toBe(true);
            expect(isNewer('1.6.0', '1.5.9')).toBe(true);
            expect(isNewer('2.0.0', '1.9.9')).toBe(true);
        });

        test('does not downgrade', () => {
            expect(isNewer('1.5.2', '1.5.2')).toBe(false);
            expect(isNewer('1.5.1', '1.5.2')).toBe(false);
        });

        test('ignores the profile revision when comparing client versions', () => {
            // A revision bump is not a new client build.
            expect(isNewer('1.5.2+rev9', '1.5.2')).toBe(false);
            expect(isNewer('1.5.2', '1.5.2+rev9')).toBe(false);
        });

        test('sorts a prerelease below its final release', () => {
            expect(isNewer('1.5.2', '1.5.2-dev.1')).toBe(true);
            expect(isNewer('1.5.2-dev.1', '1.5.2')).toBe(false);
        });

        test('treats an unknown installed version as older', () => {
            expect(isNewer('1.5.2', '')).toBe(true);
            expect(isNewer('1.5.2', 'unknown')).toBe(true);
        });

        test('never accepts an unparseable candidate', () => {
            // A malformed tag must not trigger a fleet-wide update.
            expect(isNewer('garbage', '1.5.2')).toBe(false);
            expect(isNewer('', '1.5.2')).toBe(false);
        });
    });

    describe('isSameVersionNewerRevision', () => {
        test('true only for a higher revision of the same client version', () => {
            expect(isSameVersionNewerRevision('1.5.2+rev2', '1.5.2+rev1')).toBe(true);
            expect(isSameVersionNewerRevision('1.5.2+rev1', '1.5.2+rev1')).toBe(false);
            expect(isSameVersionNewerRevision('1.5.3+rev1', '1.5.2+rev1')).toBe(false);
        });
    });

    describe('formatAgentVersion', () => {
        test('keeps the client version and appends the revision when present', () => {
            expect(formatAgentVersion('1.5.2', 0)).toBe('1.5.2');
            expect(formatAgentVersion('1.5.2', 7)).toBe('1.5.2+rev7');
            expect(formatAgentVersion('support-v1.5.2', 3)).toBe('1.5.2+rev3');
        });

        test('rejects an invalid client version or revision', () => {
            expect(() => formatAgentVersion('3.6.45', -1)).toThrow(/invalid_profile_revision/);
            expect(() => formatAgentVersion('nope', 1)).toThrow(/invalid_client_version/);
        });
    });

    describe('clientVersionOf', () => {
        test('strips the profile revision', () => {
            expect(clientVersionOf('1.5.2+rev7')).toBe('1.5.2');
            expect(clientVersionOf('support-v1.5.2')).toBe('1.5.2');
        });
    });

    describe('console version is never an agent version', () => {
        test('only a support release tag may drive an agent update decision', () => {
            // The console ships 3.6.x while the client ships 1.5.x. A bare
            // version comparison makes the console look newer than every
            // agent, so the update path must gate on the tag shape first.
            expect(isSupportReleaseTag('support-v1.5.2')).toBe(true);
            expect(isSupportReleaseTag('support-v1.5.0-dev.60-926b734')).toBe(true);
            for (const bad of ['3.6.45', 'v3.6.45', 'v1.5.2', '1.5.2', '', null]) {
                expect(isSupportReleaseTag(bad)).toBe(false);
            }
        });

        test('a console version would look like an upgrade, hence the tag gate', () => {
            // Documents the hazard the gate exists for: without it, 3.6.45
            // passes isNewer and would roll the fleet onto a non-existent build.
            expect(isNewer('3.6.45', '1.5.2')).toBe(true);
            expect(isSupportReleaseTag('3.6.45')).toBe(false);
        });

        test('compareVersions returns null when either side is unparseable', () => {
            expect(compareVersions('1.5.2', 'not-a-version')).toBeNull();
            expect(compareVersions('', '1.5.2')).toBeNull();
        });
    });
});
