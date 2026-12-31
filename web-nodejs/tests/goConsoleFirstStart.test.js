'use strict';

const fs = require('fs');
const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const F = require(path.join(goWeb, 'assets', 'js', 'first_start.js'));

function baseState(overrides) {
    return Object.assign({
        branding_company_name: 'Acme',
        branding_accent: '',
        branding_sidebar: '',
        branding_topbar: '',
        branding_background: '',
        branding_footer: '',
        admin_totp_enabled: false,
        require_totp_admins: false,
        admin_password: '',
        admin_current_password: '',
        connection_mode: 'p2p_first',
        enrollment_mode: 'open',
        _branding_logo_state: '',
        _branding_logo_data: '',
        _branding_logo_clear: false,
        _admin_password_confirm: ''
    }, overrides || {});
}

function baseContext(overrides) {
    return Object.assign({
        consoleBranding: {
            colors: {},
            texts: { powered_by: 'Powered by BetterDesk', login_tagline: 'Welcome' }
        },
        connection: {
            mode: 'p2p_first',
            p2p_fallback_ms: 1500,
            same_nat_relay: true,
            allow_shared_nat_initiator: false,
            logged_in_only_initiator: false,
            operator_only_outbound: false
        },
        canEditClientBranding: true,
        enrollmentViaSettings: false
    }, overrides || {});
}

describe('Go console first-start wizard — pure helpers', () => {
    test('normalizes and validates hex colours', () => {
        expect(F.normalizeColor('  #AbC ')).toBe('#abc');
        expect(F.isHexColor('')).toBe(true);
        expect(F.isHexColor('#fff')).toBe(true);
        expect(F.isHexColor('#A1B2C3')).toBe(true);
        expect(F.isHexColor('red')).toBe(false);
        expect(F.isHexColor('#12')).toBe(false);
        expect(F.isHexColor('#1234567')).toBe(false);
        expect(F.validateBrandingState(baseState())).toBe('');
        expect(F.validateBrandingState(baseState({ branding_accent: 'not-a-colour' }))).not.toBe('');
    });

    test('parses logo data URLs with mime and size limits', () => {
        expect(F.parseLogoDataUrl('data:image/png;base64,iVBORw0KGgo=')).toEqual({
            mime: 'image/png',
            data_base64: 'iVBORw0KGgo='
        });
        expect(F.parseLogoDataUrl('data:image/jpg;base64,iVBORw0KGgo=').mime).toBe('image/jpeg');
        expect(F.parseLogoDataUrl('data:image/webp;base64,AAAA')).toEqual({ mime: 'image/webp', data_base64: 'AAAA' });
        expect(F.parseLogoDataUrl('data:image/png;base64, iVBO Rw0K Ggo=')).toEqual({ mime: 'image/png', data_base64: 'iVBORw0KGgo=' });
        expect(F.parseLogoDataUrl('https://example.test/logo.png')).toBeNull();
        expect(F.parseLogoDataUrl('data:image/gif;base64,AAAA')).toBeNull();
        expect(F.parseLogoDataUrl('data:image/png,iVBORw0KGgo=')).toBeNull();
        expect(F.parseLogoDataUrl('data:image/png;base64,!!!!')).toBeNull();
        expect(F.parseLogoDataUrl('data:image/png;base64,' + 'A'.repeat(400000))).toBeNull();
    });

    test('validates admin password fields', () => {
        expect(F.hasPasswordChange(baseState())).toBe(false);
        expect(F.hasPasswordChange(baseState({ admin_password: 'x' }))).toBe(true);
        expect(F.validateAdminFields(baseState())).toBe('');
        expect(F.validateAdminFields(baseState({ admin_password: 'newpassword123' }))).not.toBe('');
        expect(F.validateAdminFields(baseState({
            admin_current_password: 'admin-pass-123',
            admin_password: 'short'
        }))).not.toBe('');
        expect(F.validateAdminFields(baseState({
            admin_current_password: 'admin-pass-123',
            admin_password: 'newpassword123',
            _admin_password_confirm: 'different'
        }))).not.toBe('');
        expect(F.validateAdminFields(baseState({
            admin_current_password: 'admin-pass-123',
            admin_password: 'newpassword123',
            _admin_password_confirm: 'newpassword123'
        }))).toBe('');
    });

    test('validates server and enrollment modes', () => {
        expect(F.validateServerState(baseState({ connection_mode: 'p2p_first' }))).toBe('');
        expect(F.validateServerState(baseState({ connection_mode: 'relay_only' }))).toBe('');
        expect(F.validateServerState(baseState({ connection_mode: '' }))).not.toBe('');
        expect(F.validateServerState(baseState({ connection_mode: 'bogus' }))).not.toBe('');
        expect(F.validateEnrollmentState(baseState({ enrollment_mode: 'open' }))).toBe('');
        expect(F.validateEnrollmentState(baseState({ enrollment_mode: 'managed' }))).toBe('');
        expect(F.validateEnrollmentState(baseState({ enrollment_mode: 'locked' }))).toBe('');
        expect(F.validateEnrollmentState(baseState({ enrollment_mode: '' }))).not.toBe('');
        expect(F.validateEnrollmentState(baseState({ enrollment_mode: 'anything' }))).not.toBe('');
    });

    test('flags only critical changes', () => {
        expect(F.isCriticalChange(baseState(), baseState())).toBe(false);
        expect(F.isCriticalChange(baseState(), baseState({ admin_password: 'newpassword123' }))).toBe(true);
        expect(F.isCriticalChange(baseState(), baseState({ require_totp_admins: true }))).toBe(true);
        expect(F.isCriticalChange(baseState({ require_totp_admins: true }), baseState())).toBe(true);
        expect(F.isCriticalChange(baseState(), baseState({ admin_totp_enabled: true }))).toBe(false);
        expect(F.isCriticalChange(baseState(), baseState({ enrollment_mode: 'managed' }))).toBe(false);
    });

    test('builds console, client and connection request bodies', () => {
        const initial = baseState();
        expect(F.buildConsoleBrandingBody(initial, initial, baseContext())).toBeNull();
        expect(F.buildClientBrandingBody(initial, initial, baseContext())).toBeNull();
        expect(F.buildConnectionBody(initial, initial, baseContext())).toBeNull();

        const changed = baseState({
            branding_accent: '#ABCDEF',
            branding_footer: '  Hello  ',
            _branding_logo_state: 'new',
            _branding_logo_data: 'data:image/png;base64,iVBORw0KGgo=',
            branding_company_name: '  Beta  '
        });
        expect(F.buildConsoleBrandingBody(initial, changed, baseContext())).toEqual({
            colors: { accent: '#abcdef', sidebar: '', topbar: '', background: '' },
            texts: { powered_by: 'Powered by BetterDesk', login_tagline: 'Welcome', login_footer: 'Hello' },
            logo: { mime: 'image/png', data_base64: 'iVBORw0KGgo=' }
        });
        expect(F.buildClientBrandingBody(initial, changed, baseContext())).toEqual({ company_name: 'Beta' });
        expect(F.buildClientBrandingBody(initial, changed, baseContext({ canEditClientBranding: false }))).toBeNull();

        const cleared = baseState({ _branding_logo_state: 'cleared' });
        expect(F.buildConsoleBrandingBody(initial, cleared, baseContext())).toEqual({ clear_logo: true });

        const relay = baseState({ connection_mode: 'relay_only' });
        expect(F.buildConnectionBody(initial, relay, baseContext())).toEqual({
            mode: 'relay_only',
            p2p_fallback_ms: 1500,
            same_nat_relay: true,
            allow_shared_nat_initiator: false,
            logged_in_only_initiator: false,
            operator_only_outbound: false
        });
        expect(F.buildConnectionBody(initial, relay, {})).toEqual({ mode: 'relay_only', p2p_fallback_ms: 0 });
    });

    test('builds an ordered apply plan over existing endpoints only', () => {
        const initial = baseState();

        const unchanged = F.buildApplyPlan(initial, baseState(), baseContext());
        expect(unchanged.needsPasswordVerify).toBe(false);
        expect(unchanged.hasPassword).toBe(false);
        expect(unchanged.operations).toEqual([
            { id: 'complete', method: 'POST', url: '/api/panel/deployment/wizards/first-start/complete', body: {} }
        ]);

        const enrollment = F.buildApplyPlan(initial, baseState({ enrollment_mode: 'managed' }), baseContext());
        expect(enrollment.operations.map((op) => op.id)).toEqual(['enrollment_mode', 'complete']);
        expect(enrollment.operations[0]).toEqual({
            id: 'enrollment_mode', method: 'PUT', url: '/api/enrollment/mode', body: { mode: 'managed' }
        });
        const viaSettings = F.buildApplyPlan(initial, baseState({ enrollment_mode: 'locked' }), baseContext({ enrollmentViaSettings: true }));
        expect(viaSettings.operations[0]).toEqual({
            id: 'enrollment_mode', method: 'PUT', url: '/api/settings/enrollment_mode', body: { value: 'locked' }
        });

        const security = F.buildApplyPlan(initial, baseState({ require_totp_admins: true }), baseContext());
        expect(security.operations[0]).toEqual({
            id: 'security_policy', method: 'PUT', url: '/api/panel/settings/security', body: { require_totp_admins: true }
        });

        const branding = F.buildApplyPlan(initial, baseState({
            branding_company_name: 'Beta',
            branding_accent: '#112233'
        }), baseContext());
        expect(branding.operations.map((op) => op.id)).toEqual(['console_branding', 'client_branding', 'complete']);
        expect(branding.operations[0].method).toBe('PUT');
        expect(branding.operations[0].url).toBe('/api/panel/settings/branding');
        expect(branding.operations[1].method).toBe('POST');
        expect(branding.operations[1].url).toBe('/api/panel/branding');
        expect(branding.operations[1].body).toEqual({ company_name: 'Beta' });

        const everything = F.buildApplyPlan(initial, baseState({
            branding_company_name: 'Beta',
            branding_accent: '#112233',
            require_totp_admins: true,
            connection_mode: 'relay_only',
            enrollment_mode: 'managed',
            admin_current_password: 'admin-pass-123',
            admin_password: 'newpassword123'
        }), baseContext());
        expect(everything.needsPasswordVerify).toBe(true);
        expect(everything.hasPassword).toBe(true);
        expect(everything.operations.map((op) => op.id)).toEqual([
            'console_branding', 'client_branding', 'security_policy', 'connection', 'enrollment_mode', 'complete', 'admin_password'
        ]);
        const passwordOp = everything.operations[everything.operations.length - 1];
        expect(passwordOp).toEqual({
            id: 'admin_password',
            method: 'POST',
            url: '/api/panel/account/password',
            body: { current_password: 'admin-pass-123', new_password: 'newpassword123' }
        });
        const known = new Set(Object.values(F.ENDPOINTS));
        everything.operations.forEach((op) => {
            expect(known.has(op.url)).toBe(true);
            expect(op.url.startsWith('/api/')).toBe(true);
        });
    });

    test('strips wizard query parameters and gates auto-open', () => {
        expect(F.stripWizardQuery('?wizard=first-start&auto=1')).toBe('');
        expect(F.stripWizardQuery('?foo=1&wizard=first-start&bar=2')).toBe('?foo=1&bar=2');
        expect(F.stripWizardQuery('wizard=first-start')).toBe('');
        expect(F.stripWizardQuery('?auto=1')).toBe('');
        expect(F.stripWizardQuery('')).toBe('');
        expect(F.stripWizardQuery('?tab=general')).toBe('?tab=general');

        expect(F.shouldAutoOpen({ auto_open: true, completed: false })).toBe(true);
        expect(F.shouldAutoOpen({ auto_open: true })).toBe(true);
        expect(F.shouldAutoOpen({ auto_open: true, completed: true })).toBe(false);
        expect(F.shouldAutoOpen({ auto_open: false })).toBe(false);
        expect(F.shouldAutoOpen(null)).toBe(false);
        expect(F.shouldAutoOpen(undefined)).toBe(false);
    });

    test('formats summary labels and values', () => {
        const previous = globalThis.BetterDeskWizard;
        globalThis.BetterDeskWizard = {
            t: (key, fallback) => ({
                'deployment.first_start.fields.name': 'Display name'
            }[key] || fallback)
        };
        try {
            expect(F.summaryLabel('branding_company_name')).toBe('Display name');
            expect(F.summaryLabel('unknown_field')).toBe('unknown_field');
        } finally {
            if (previous === undefined) delete globalThis.BetterDeskWizard;
            else globalThis.BetterDeskWizard = previous;
        }
        expect(F.summaryValue(true, { key: 'require_totp_admins' })).toBe('Yes');
        expect(F.summaryValue(false, { key: 'admin_totp_enabled' })).toBe('No');
        expect(F.summaryValue('relay_only', { key: 'connection_mode' })).toBe('Relay only');
        expect(F.summaryValue('p2p_first', { key: 'connection_mode' })).toBe('Direct P2P with relay fallback');
        expect(F.summaryValue('open', { key: 'enrollment_mode' })).toBe('Open registration');
        expect(F.summaryValue('managed', { key: 'enrollment_mode' })).toBe('Approval required');
        expect(F.summaryValue('locked', { key: 'enrollment_mode' })).toBe('Token required');
        expect(F.summaryValue('new', { key: '_branding_logo_state' })).toBe('Updated');
        expect(F.summaryValue('cleared', { key: '_branding_logo_state' })).toBe('Removed');
        expect(F.summaryValue('Acme', { key: 'branding_company_name' })).toBe('Acme');
        expect(F.summaryValue(null, { key: 'branding_company_name' })).toBe('');
    });

    test('pins the endpoint table to existing routes', () => {
        expect(F.SNOOZE_KEY).toBe('first_start_snooze');
        expect(F.ENDPOINTS).toEqual({
            state: '/api/panel/deployment/state',
            draft: '/api/panel/deployment/wizards/first-start/draft',
            complete: '/api/panel/deployment/wizards/first-start/complete',
            reauth: '/api/panel/session/reauth',
            consoleBranding: '/api/panel/settings/branding',
            clientBranding: '/api/panel/branding',
            account: '/api/panel/account',
            accountPassword: '/api/panel/account/password',
            totpSetup: '/api/panel/account/totp/setup',
            totpEnable: '/api/panel/account/totp/enable',
            keys: '/api/panel/keys',
            keysQr: '/api/panel/keys/qr.png',
            connection: '/api/connection/config',
            enrollment: '/api/enrollment/mode',
            enrollmentSetting: '/api/settings/enrollment_mode',
            security: '/api/panel/settings/security',
            snoozeAck: '/api/panel/notices/first_start_snooze/ack'
        });
    });

    test('final step previews changes per section with edit jump buttons', () => {
        const W = require(path.join(goWeb, 'assets', 'js', 'wizard.js'));
        const initial = baseState();
        const step = W.createSummaryStep({
            fields: F.SUMMARY_FIELDS,
            initial: initial,
            editLabel: 'Edit',
            sectionEmptyLabel: 'No changes in this section.',
            secretFields: ['admin_password'],
            labelFor: (key) => key,
            formatValue: F.summaryValue,
            sections: [
                { stepId: 'branding', title: 'Branding', fields: ['branding_company_name', 'branding_accent'] },
                { stepId: 'admin', title: 'Administrator account', fields: ['admin_totp_enabled', 'require_totp_admins', 'admin_password'] },
                { stepId: 'server', title: 'Server address & keys', fields: ['connection_mode'] },
                { stepId: 'enrollment', title: 'Device enrollment', fields: ['enrollment_mode'] }
            ]
        });
        const html = step.render(baseState({
            branding_company_name: 'Beta',
            admin_password: 'newpassword123',
            enrollment_mode: 'managed'
        }), { initialState: initial });
        ['branding', 'admin', 'server', 'enrollment'].forEach((id) => {
            expect(html).toContain(`data-wizard-summary-section="${id}"`);
            expect(html).toContain(`data-wizard-jump="${id}"`);
        });
        expect(html).toContain('Beta');
        expect(html).toContain('Approval required');
        expect(html).toContain('Changed (hidden)');
        expect(html).not.toContain('newpassword123');
        expect(html).toContain('No changes in this section.');
        const unchanged = step.render(baseState(), { initialState: initial });
        expect(unchanged).toContain('data-wizard-jump="branding"');
        expect(unchanged).not.toContain('wizard-diff-old');
    });
});

describe('Go console first-start wizard — markup contracts', () => {
    const js = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'first_start.js'), 'utf8');
    const css = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'first_start.css'), 'utf8');
    const dashboard = fs.readFileSync(path.join(goWeb, 'templates', 'pages', 'dashboard.html'), 'utf8');
    const layout = fs.readFileSync(path.join(goWeb, 'templates', 'layouts', 'app.html'), 'utf8');

    test('registers with the shared wizard shell and wires the dashboard card', () => {
        const wizardJs = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'wizard.js'), 'utf8');
        const wizardCss = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'wizard.css'), 'utf8');
        expect(js).toContain("registerWizard('first-start'");
        expect(js).toContain('data-first-start-open');
        expect(js).toContain('maybeAutoOpen');
        expect(js).toContain('first_start_snooze');
        expect(js).toContain('complete: false');
        expect(js).toContain('sections: [');
        expect(js).toContain('summary_section_empty');
        expect(js).not.toContain('modal-overlay');
        expect(js).not.toMatch(/createElement\('div'\)/);
        expect(wizardJs).toContain('data-wizard-jump');
        expect(wizardJs).toContain('wizard-summary-section');
        expect(wizardJs).not.toContain('wizard-aside');
        expect(wizardCss).not.toContain('.wizard-aside');
        expect(dashboard).toContain('first-start-card');
        expect(dashboard).toContain('data-first-start-open');
        expect(dashboard).toContain('/deployment?wizard=first-start&auto=1');
        expect(dashboard).toContain('deployment.first_start.snoozed_hint');
        expect(layout).toContain('firstStart:');
    });

    test('stylesheet stays flat and covers the wizard markup', () => {
        expect(css).toContain('.first-start-card');
        expect(css).toContain('.first-start-totp');
        expect(css).toContain('.first-start-qr');
        expect(css).not.toMatch(/gradient\s*\(/i);
        expect(css).not.toMatch(/backdrop-filter/i);
    });
});
