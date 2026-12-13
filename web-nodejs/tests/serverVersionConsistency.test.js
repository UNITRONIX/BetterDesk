'use strict';

const { resolveVersionConsistency, normalizeVersion } = require('../lib/serverVersionConsistency');

describe('serverVersionConsistency', () => {
    test('normalizeVersion strips a v prefix and trailing detail', () => {
        expect(normalizeVersion('3.6.41')).toBe('3.6.41');
        expect(normalizeVersion(' v3.6.41')).toBe('3.6.41');
        expect(normalizeVersion('3.6.41 (built unknown)')).toBe('3.6.41');
        expect(normalizeVersion(null)).toBe('');
    });

    test('matching versions are consistent', () => {
        const result = resolveVersionConsistency({ runningVersion: '3.6.41', productVersion: '3.6.41' });
        expect(result).toEqual({
            runningVersion: '3.6.41',
            productVersion: '3.6.41',
            mismatch: false,
            reason: null,
        });
    });

    test('a running binary behind the panel is a mismatch (#568)', () => {
        // 3.6.38 shipped, but systemd still runs the 3.6.20 binary.
        const result = resolveVersionConsistency({ runningVersion: '3.6.20', productVersion: '3.6.38' });
        expect(result.mismatch).toBe(true);
        expect(result.reason).toBe('version-mismatch');
    });

    test('a development build never matches a product version', () => {
        const result = resolveVersionConsistency({ runningVersion: 'dev', productVersion: '3.6.41' });
        expect(result.mismatch).toBe(true);
    });

    test('an unreachable Go API reports no verdict', () => {
        // A server that is simply down is covered by the health banner; the
        // version check must not double-report it as a stale binary.
        const result = resolveVersionConsistency({ runningVersion: '', productVersion: '3.6.41' });
        expect(result.mismatch).toBe(false);
        expect(result.reason).toBe('running-version-unavailable');
    });

    test('an unknown product version disables the check', () => {
        const result = resolveVersionConsistency({ runningVersion: '3.6.41', productVersion: '' });
        expect(result.mismatch).toBe(false);
        expect(result.reason).toBe('product-version-unknown');
    });
});
