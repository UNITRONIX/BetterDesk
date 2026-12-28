'use strict';

const fs = require('fs');
const path = require('path');

const en = JSON.parse(fs.readFileSync(path.join(__dirname, '..', 'lang', 'en.json'), 'utf8'));
const Utils = require('../public/js/utils');

function translate(key) {
    const value = key.split('.').reduce((cur, part) => (
        cur && typeof cur === 'object' && part in cur ? cur[part] : undefined
    ), en);
    return typeof value === 'string' ? value : key;
}

beforeAll(() => {
    global._ = translate;
});

afterAll(() => {
    delete global._;
});

describe('audit description humanization', () => {
    it('turns session_replaced details into a plain sentence without code tokens', () => {
        const details = Utils.formatAuditDetails(
            'session_replaced',
            '2FA login replaced 1 prior session(s); newIp=192.168.0.116',
            { ip: '192.168.0.5' }
        );
        expect(details).toBe('Signed in from 192.168.0.116 (2FA); ended earlier sessions: 1.');
        expect(details).not.toContain('newIp=');
        expect(details).not.toContain('prior session(s)');
    });

    it('formats key=value details into labelled values', () => {
        const details = Utils.formatAuditDetails('login_failed', 'username=admin; reason=bad password');
        expect(details).toContain('Username: admin');
        expect(details).toContain('Reason: bad password');
        expect(details).not.toContain('username=');
    });

    it('summarizes user agent strings and device state changes', () => {
        const ua = Utils.formatAuditDetails(
            'session_ip_change',
            'loginIp=10.0.0.2; currentIp=10.0.0.3; ua=Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0.0.0 Safari/537.36'
        );
        expect(ua).toContain('10.0.0.2');
        expect(ua).toContain('10.0.0.3');
        expect(ua).toContain('Chrome (Windows)');
        expect(Utils.formatAuditDetails('device_banned', 'Device abc123 banned: lost')).toBe('Device abc123 was banned (lost).');
    });

    it('transforms activity feed events into action label and details', () => {
        const event = Utils.formatAuditEvent({
            action: 'session_replaced',
            details: '2FA login replaced 1 prior session(s); newIp=192.168.0.116',
            ip_address: '192.168.0.5',
            username: 'admin'
        });
        expect(event.actionLabel).toBe('Session Replaced');
        expect(event.details).toBe('Signed in from 192.168.0.116 (2FA); ended earlier sessions: 1.');
        expect(event.actor).toBe('admin');
        expect(event.ip).toBe('192.168.0.5');
    });

    it('humanizes unknown action codes instead of returning raw snake_case', () => {
        expect(Utils.formatAuditAction('some_new_event')).toBe('Some new event');
    });
});
