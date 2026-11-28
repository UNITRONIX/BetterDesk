'use strict';

const {
    parseAuditDetails,
    buildActivityEvent,
    deviceDisplayName,
    collectDeviceIds
} = require('../lib/activityFeedFormat');

describe('activityFeedFormat', () => {
    test('parses connection-mode audit details', () => {
        const details = 'Device 1271946701 connection mode incoming-only -> normal; reason: bo tak; revision: 3; command: f39a8e45-cc43-4e85-8f47-62c51593ef2d';
        const parsed = parseAuditDetails('device_connection_mode', details);
        expect(parsed).toMatchObject({
            device_id: '1271946701',
            kind: 'connection_mode',
            from: 'incoming-only',
            to: 'normal',
            reason: 'bo tak'
        });
    });

    test('parses ban / unban / update rows', () => {
        expect(parseAuditDetails('device_banned', 'Device 42 banned: abuse')).toMatchObject({
            device_id: '42',
            kind: 'banned',
            reason: 'abuse'
        });
        expect(parseAuditDetails('device_unbanned', 'Device 42 unbanned')).toMatchObject({
            device_id: '42',
            kind: 'unbanned'
        });
        expect(parseAuditDetails('device_updated', 'Device 99 updated')).toMatchObject({
            device_id: '99',
            kind: 'updated'
        });
    });

    test('buildActivityEvent prefers username and mapped device name', () => {
        const ev = buildActivityEvent({
            action: 'device_connection_mode',
            username: 'admin',
            details: 'Device 1271946701 connection mode incoming-only -> normal; reason: bo tak; revision: 3; command: abc',
            created_at: '2026-03-28T12:00:00Z'
        }, {
            deviceNameById: { '1271946701': 'Komputer domowy 2026/2' }
        });
        expect(ev.username).toBe('admin');
        expect(ev.device_id).toBe('1271946701');
        expect(ev.device_name).toBe('Komputer domowy 2026/2');
        expect(ev.kind).toBe('connection_mode');
        expect(ev.from_mode).toBe('incoming-only');
        expect(ev.to_mode).toBe('normal');
        expect(ev.reason).toBe('bo tak');
    });

    test('deviceDisplayName falls back sensibly', () => {
        expect(deviceDisplayName({ display_name: 'Office PC' }, '1')).toBe('Office PC');
        expect(deviceDisplayName({ hostname: 'host-a' }, '1')).toBe('host-a');
        expect(deviceDisplayName(null, '9')).toBe('9');
    });

    test('collectDeviceIds includes unresolved ids', () => {
        const ids = collectDeviceIds([
            { device_id: '1', device_name: '1' },
            { device_id: '2', device_name: 'Laptop' },
            { device_id: '', device_name: '' }
        ]);
        expect(ids).toEqual(['1']);
    });
});
