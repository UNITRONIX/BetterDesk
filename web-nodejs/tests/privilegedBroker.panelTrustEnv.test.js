'use strict';

const path = require('path');
const broker = require('../scripts/betterdesk-privileged-update');

describe('privileged broker panel-trust environment sync', () => {
    it('builds a private env file with a secret and optional host allowlist', () => {
        const secret = 'a'.repeat(64);
        expect(broker.buildPanelTrustEnvContent(secret)).toBe(`PANEL_TRUST_SECRET=${secret}\n`);
        expect(broker.buildPanelTrustEnvContent(secret, '127.0.0.0/8,::1/128')).toBe(
            `PANEL_TRUST_SECRET=${secret}\nPANEL_TRUST_ALLOWED_HOSTS=127.0.0.0/8,::1/128\n`
        );
    });

    it('rejects empty, multiline, quoted or overlong values', () => {
        expect(() => broker.buildPanelTrustEnvContent('')).toThrow(/missing or invalid/);
        expect(() => broker.buildPanelTrustEnvContent('line1\nline2')).toThrow(/missing or invalid/);
        expect(() => broker.buildPanelTrustEnvContent('secret"quoted')).toThrow(/missing or invalid/);
        expect(() => broker.buildPanelTrustEnvContent('x'.repeat(4097))).toThrow(/missing or invalid/);
        expect(() => broker.validatePanelTrustEnvValue('PANEL_TRUST_ALLOWED_HOSTS', '172.16.0.0/12,::1/128'))
            .not.toThrow();
    });

    it('loads the env file solely through a fixed systemd drop-in', () => {
        expect(broker.PANEL_TRUST_ENV_PATH).toBe(path.join('/etc/betterdesk', 'panel-trust.env'));
        expect(broker.PANEL_TRUST_DROPIN_PATH).toBe(
            path.join('/etc/systemd/system/betterdesk-server.service.d', '60-betterdesk-panel-trust.conf')
        );
        expect(broker.buildPanelTrustDropinContent()).toBe(
            `[Service]\nEnvironmentFile=-${broker.PANEL_TRUST_ENV_PATH}\n`
        );
    });

    it('accepts only allowlisted console .env paths as the secret source', () => {
        expect(() => broker.syncPanelTrustEnv({ path: '/tmp/evil.env' }))
            .toThrow(/Environment path is not allowlisted/);
        expect(() => broker.syncPanelTrustEnv({ path: '/etc/shadow' }))
            .toThrow(/Environment path is not allowlisted/);
    });

    it('declares protocol version 6 and exposes the action without accepting secret payloads', () => {
        const fs = require('fs');
        const source = fs.readFileSync(
            path.join(__dirname, '..', 'scripts', 'betterdesk-privileged-update.js'),
            'utf8'
        );
        expect(broker.BROKER_VERSION).toBe(6);
        expect(source).toContain("case 'sync_panel_trust_env'");
        expect(source).toContain("readManagedEnvValue(sourcePath, 'PANEL_TRUST_SECRET')");
        expect(source).not.toMatch(/payload\.(secret|vars\.PANEL_TRUST_SECRET)/);
    });
});
