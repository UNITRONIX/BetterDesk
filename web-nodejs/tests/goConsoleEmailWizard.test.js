'use strict';

const fs = require('fs');
const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const E = require(path.join(goWeb, 'assets', 'js', 'email_wizard.js'));

function baseState(overrides) {
    return Object.assign({
        smtp_enabled: true,
        smtp_host: 'smtp.example.test',
        smtp_port: 587,
        smtp_security: 'starttls',
        smtp_username: 'mailer',
        smtp_password: '',
        smtp_from: 'BetterDesk <ops@example.test>',
        smtp_alert_email: 'alerts@example.test',
        smtp_tls_verify: true,
        _has_password: true,
        _configured: true,
        _test_to: ''
    }, overrides || {});
}

describe('Go console email wizard — pure helpers', () => {
    test('maps the mail settings view and preserves legacy secure flag', () => {
        expect(E.securityFromMailView({ security: 'none', secure: false })).toBe('none');
        expect(E.securityFromMailView({ security: 'TLS', secure: false })).toBe('tls');
        expect(E.securityFromMailView({ security: '', secure: true })).toBe('tls');
        expect(E.securityFromMailView({ secure: false })).toBe('starttls');
        expect(E.securityFromMailView(null)).toBe('starttls');

        const initial = E.createInitialState({
            enabled: true,
            host: ' smtp.example.test ',
            port: 465,
            security: 'tls',
            username: 'mailer',
            from: 'Ops <ops@example.test>',
            alert_email: 'alerts@example.test',
            secure: true,
            tls_verify: false,
            has_password: true,
            configured: true,
            password: 'never-read'
        });
        expect(initial).toMatchObject({
            smtp_enabled: true,
            smtp_host: 'smtp.example.test',
            smtp_port: 465,
            smtp_security: 'tls',
            smtp_username: 'mailer',
            smtp_password: '',
            smtp_from: 'Ops <ops@example.test>',
            smtp_alert_email: 'alerts@example.test',
            smtp_tls_verify: false,
            _has_password: true,
            _configured: true
        });
        const defaults = E.createInitialState({});
        expect(defaults).toMatchObject({
            smtp_enabled: false,
            smtp_host: '',
            smtp_port: 587,
            smtp_security: 'starttls',
            smtp_password: '',
            smtp_tls_verify: true,
            _has_password: false
        });
        expect(E.createInitialState({ port: 70000 }).smtp_port).toBe(587);
    });

    test('parses ports, addresses and password masks', () => {
        expect(E.parsePortInput('587')).toBe(587);
        expect(E.parsePortInput(' 465 ')).toBe(465);
        expect(E.parsePortInput('')).toBeNaN();
        expect(E.parsePortInput('587.5')).toBeNaN();
        expect(E.parsePortInput('abc')).toBeNaN();
        expect(E.validPort(587)).toBe(true);
        expect(E.validPort(1)).toBe(true);
        expect(E.validPort(65535)).toBe(true);
        expect(E.validPort(0)).toBe(false);
        expect(E.validPort(65536)).toBe(false);
        expect(E.validPort(NaN)).toBe(false);

        expect(E.isValidFromAddress('ops@example.test')).toBe(true);
        expect(E.isValidFromAddress('BetterDesk <ops@example.test>')).toBe(true);
        expect(E.isValidFromAddress('not-an-email')).toBe(false);
        expect(E.isValidFromAddress('')).toBe(false);
        expect(E.isValidFromAddress('Ops <not-an-email>')).toBe(false);

        expect(E.isMaskedSecret('••••••••')).toBe(true);
        expect(E.isMaskedSecret('********')).toBe(true);
        expect(E.isMaskedSecret(' real-secret ')).toBe(false);
        expect(E.isMaskedSecret('')).toBe(false);
        expect(E.effectivePassword(baseState({ smtp_password: '•'.repeat(8) }))).toBe('');
        expect(E.effectivePassword(baseState({ smtp_password: 'real-secret' }))).toBe('real-secret');
    });

    test('validates enabled and disabled states', () => {
        expect(E.validateState(baseState(), baseState())).toBe('');
        // Disabled configurations may stay incomplete, but port/security stay valid.
        const disabled = baseState({ smtp_enabled: false, smtp_host: '', smtp_from: '', smtp_username: '' });
        expect(E.validateState(disabled, baseState())).toBe('');
        expect(E.validateState(baseState({ smtp_port: NaN }), baseState())).not.toBe('');
        expect(E.validateState(baseState({ smtp_port: 0 }), baseState())).not.toBe('');
        expect(E.validateState(baseState({ smtp_security: 'ssl' }), baseState())).not.toBe('');
        expect(E.validateState(baseState({ smtp_host: '  ' }), baseState())).not.toBe('');
        expect(E.validateState(baseState({ smtp_from: '' }), baseState())).not.toBe('');
        expect(E.validateState(baseState({ smtp_from: 'nope' }), baseState())).not.toBe('');
        // Stored password satisfies username when the field is left empty.
        expect(E.validateState(baseState({ smtp_password: '' }), baseState())).toBe('');
        const noStored = baseState({ _has_password: false });
        expect(E.validateState(baseState({ smtp_password: '', _has_password: false }), noStored)).not.toBe('');
        expect(E.validateState(baseState({ smtp_password: 'new-secret', _has_password: false }), noStored)).toBe('');
        expect(E.validateState(baseState({ smtp_username: '', _has_password: false }), noStored)).toBe('');
        // Masked input keeps the stored secret instead of counting as a password.
        expect(E.validateState(baseState({ smtp_password: '********', _has_password: false }), noStored)).not.toBe('');

        expect(E.validateForTest(baseState({ smtp_enabled: false }), baseState())).not.toBe('');
        expect(E.validateForTest(baseState(), baseState())).toBe('');
    });

    test('flags every SMTP change as critical, ignoring unchanged masks', () => {
        const initial = baseState();
        expect(E.isCriticalChange(initial, baseState())).toBe(false);
        expect(E.isCriticalChange(initial, baseState({ smtp_password: '********' }))).toBe(false);
        expect(E.isCriticalChange(initial, baseState({ smtp_password: '••••••••' }))).toBe(false);
        [
            { smtp_enabled: false },
            { smtp_host: 'smtp.other.test' },
            { smtp_port: 465 },
            { smtp_security: 'tls' },
            { smtp_username: 'other' },
            { smtp_password: 'new-secret' },
            { smtp_from: 'other@example.test' },
            { smtp_alert_email: '' },
            { smtp_tls_verify: false }
        ].forEach((change) => {
            expect(E.isCriticalChange(initial, baseState(change))).toBe(true);
        });
        // Trimming whitespace does not create a spurious change.
        expect(E.isCriticalChange(initial, baseState({ smtp_host: ' smtp.example.test ' }))).toBe(false);
    });

    test('builds the existing-endpoint payload and keeps stored secrets', () => {
        const payload = E.buildMailPayload(baseState({ smtp_password: '' }));
        expect(payload).toEqual({
            enabled: true,
            host: 'smtp.example.test',
            port: 587,
            username: 'mailer',
            password: '',
            from: 'BetterDesk <ops@example.test>',
            alert_email: 'alerts@example.test',
            secure: false,
            security: 'starttls',
            tls_verify: true
        });
        expect(E.buildMailPayload(baseState({ smtp_password: '********' })).password).toBe('');
        expect(E.buildMailPayload(baseState({ smtp_password: '••••••••' })).password).toBe('');
        expect(E.buildMailPayload(baseState({ smtp_password: ' new-secret ' })).password).toBe(' new-secret ');
        const tls = E.buildMailPayload(baseState({ smtp_security: 'tls', smtp_port: 465, smtp_tls_verify: false }));
        expect(tls.secure).toBe(true);
        expect(tls.security).toBe('tls');
        expect(tls.tls_verify).toBe(false);
        expect(tls.host).toBe('smtp.example.test');
        expect(tls.alert_email).toBe('alerts@example.test');
    });

    test('builds apply and test plans over existing endpoints only', () => {
        const initial = baseState();
        const unchanged = E.buildApplyPlan(initial, baseState());
        expect(unchanged.operations).toEqual([
            { id: 'complete', method: 'POST', url: '/api/panel/deployment/wizards/email/complete', body: {} }
        ]);

        const changed = E.buildApplyPlan(initial, baseState({
            smtp_host: 'smtp.other.test',
            smtp_security: 'tls',
            smtp_port: 465,
            smtp_password: 'new-secret'
        }));
        expect(changed.operations.map((op) => op.id)).toEqual(['mail_smtp', 'complete']);
        expect(changed.operations[0]).toEqual({
            id: 'mail_smtp',
            method: 'PUT',
            url: '/api/panel/settings/mail',
            body: {
                enabled: true,
                host: 'smtp.other.test',
                port: 465,
                username: 'mailer',
                password: 'new-secret',
                from: 'BetterDesk <ops@example.test>',
                alert_email: 'alerts@example.test',
                secure: true,
                security: 'tls',
                tls_verify: true
            }
        });
        expect(changed.operations[1].url).toBe('/api/panel/deployment/wizards/email/complete');

        // A masked password never lands in the apply payload.
        const masked = E.buildApplyPlan(initial, baseState({ smtp_host: 'smtp.other.test', smtp_password: '********' }));
        expect(masked.operations[0].body.password).toBe('');
        expect(masked.operations[0].body.host).toBe('smtp.other.test');

        const testUnchanged = E.buildTestPlan(initial, baseState(), ' ops@example.test ');
        expect(testUnchanged.operations).toEqual([
            { id: 'mail_test', method: 'POST', url: '/api/panel/settings/mail/test', body: { to: 'ops@example.test' } }
        ]);

        const testChanged = E.buildTestPlan(initial, baseState({ smtp_host: 'smtp.other.test' }), '');
        expect(testChanged.operations.map((op) => op.id)).toEqual(['mail_smtp', 'mail_test']);
        expect(testChanged.operations[1]).toEqual({
            id: 'mail_test', method: 'POST', url: '/api/panel/settings/mail/test', body: { to: '' }
        });

        const known = new Set(Object.values(E.ENDPOINTS));
        changed.operations.concat(testChanged.operations).forEach((op) => {
            expect(known.has(op.url)).toBe(true);
            expect(op.url.startsWith('/api/')).toBe(true);
        });
    });

    test('records that a test save stored the password without clearing summary state', () => {
        const ctx = { initial: baseState({ _has_password: false, _configured: false }) };
        const wizard = {
            initialState: baseState({ _has_password: false, _configured: false }),
            baseline: baseState({ _has_password: false, _configured: false })
        };
        const state = baseState({ _has_password: false, _configured: false, smtp_password: 'typed-secret' });
        E.markPasswordSaved(ctx, wizard, state);
        expect(ctx.initial._has_password).toBe(true);
        expect(wizard.initialState._has_password).toBe(true);
        expect(wizard.baseline._has_password).toBe(true);
        expect(state._has_password).toBe(true);
        expect(state._configured).toBe(true);
        // The typed password stays in memory for the summary/apply, never in drafts.
        expect(state.smtp_password).toBe('typed-secret');
        expect(ctx.initial.smtp_password).toBe('');
    });

    test('formats summary labels and values', () => {
        const previous = globalThis.BetterDeskWizard;
        globalThis.BetterDeskWizard = {
            t: (key, fallback) => ({
                'settings.email.smtp_host': 'SMTP host',
                'wizard.email.security': 'Connection security',
                'wizard.email.security_none': 'None',
                'wizard.email.security_starttls': 'StartTLS',
                'wizard.email.security_tls': 'TLS',
                'deployment.first_start.yes': 'Yes',
                'deployment.first_start.no': 'No'
            }[key] || fallback)
        };
        try {
            expect(E.summaryLabel('smtp_host')).toBe('SMTP host');
            expect(E.summaryLabel('smtp_security')).toBe('Connection security');
            expect(E.summaryLabel('unknown_field')).toBe('unknown_field');
            expect(E.summaryValue('none', { key: 'smtp_security' })).toBe('None');
            expect(E.summaryValue('starttls', { key: 'smtp_security' })).toBe('StartTLS');
            expect(E.summaryValue('tls', { key: 'smtp_security' })).toBe('TLS');
            expect(E.summaryValue(true, { key: 'smtp_enabled' })).toBe('Yes');
            expect(E.summaryValue(false, { key: 'smtp_tls_verify' })).toBe('No');
            expect(E.summaryValue(587, { key: 'smtp_port' })).toBe('587');
            expect(E.summaryValue(null, { key: 'smtp_from' })).toBe('');
        } finally {
            if (previous === undefined) delete globalThis.BetterDeskWizard;
            else globalThis.BetterDeskWizard = previous;
        }
        // Without a shell the English fallbacks still resolve.
        expect(E.summaryValue('tls', { key: 'smtp_security' })).toBe('TLS');
        expect(E.summaryValue(true, { key: 'smtp_enabled' })).toBe('Yes');
    });

    test('pins the endpoint table to existing routes', () => {
        expect(E.ENDPOINTS).toEqual({
            state: '/api/panel/deployment/state',
            draft: '/api/panel/deployment/wizards/email/draft',
            complete: '/api/panel/deployment/wizards/email/complete',
            reauth: '/api/panel/session/reauth',
            mail: '/api/panel/settings/mail',
            mailTest: '/api/panel/settings/mail/test'
        });
        Object.values(E.ENDPOINTS).forEach((url) => {
            expect(url).not.toContain('/api/settings/email');
            expect(url).not.toContain('/api/settings/smtp');
        });
    });
});

describe('Go console email wizard — markup contracts', () => {
    const js = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'email_wizard.js'), 'utf8');
    const css = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'email_wizard.css'), 'utf8');
    const settings = fs.readFileSync(path.join(goWeb, 'templates', 'pages', 'settings.html'), 'utf8');
    const pages = fs.readFileSync(path.join(goWeb, 'pages.go'), 'utf8');

    test('registers with the shared wizard shell and wires the Settings card', () => {
        expect(js).toContain("registerWizard('email'");
        expect(js).toContain('data-open-deployment-wizard');
        expect(js).toContain('complete: false');
        expect(js).toContain("secretFields: ['smtp_password']");
        expect(js).toContain('wizard.promptReauth');
        expect(js).not.toContain('modal-overlay');
        expect(js).not.toMatch(/createElement\('div'\)/);
        expect(settings).toContain('data-open-deployment-wizard="email"');
        expect(settings).toContain('id="settings-email-card"');
        expect(settings).toContain('deployment.email.open_wizard');
        expect(pages).toContain('"email_wizard"');
    });

    test('stylesheet stays flat and covers the wizard markup', () => {
        expect(css).toContain('.email-fields');
        expect(css).toContain('.email-grid');
        expect(css).toContain('.email-test');
        expect(css).not.toMatch(/gradient\s*\(/i);
        expect(css).not.toMatch(/backdrop-filter/i);
    });
});
