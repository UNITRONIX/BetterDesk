'use strict';

const fs = require('fs');
const path = require('path');

const goWeb = path.join(__dirname, '..', '..', 'betterdesk-server', 'web');
const S = require(path.join(goWeb, 'assets', 'js', 'security_wizard.js'));

function baseState(overrides) {
    return Object.assign({
        enrollment_mode: 'open',
        enrollment_rich_approve: true,
        enrollment_tag_picker: true,
        client_session_expiry_days: 7,
        client_session_sliding: true,
        client_session_max_days: 30,
        admin_totp_enabled: false,
        require_totp_admins: false,
        totp_code: '',
        _has_recovery_codes: false,
        _username: 'admin',
        _totp_secret: '',
        _totp_uri: '',
        _totp_setup_started: false
    }, overrides || {});
}

describe('Go console access security wizard — pure helpers', () => {
    test('parses booleans, setting values and day ranges', () => {
        expect(S.parseBool(true, false)).toBe(true);
        expect(S.parseBool('false', true)).toBe(false);
        expect(S.parseBool('0', true)).toBe(false);
        expect(S.parseBool('yes', false)).toBe(true);
        expect(S.parseBool('', true)).toBe(true);
        expect(S.parseBool('unexpected', false)).toBe(false);

        expect(S.settingValue({ value: ' 14 ' }, '7')).toBe('14');
        expect(S.settingValue({ value: '', default: 'true' }, 'x')).toBe('true');
        expect(S.settingValue(null, 'fallback')).toBe('fallback');
        expect(S.readBoolSetting({ value: '', default: 'false' }, true)).toBe(false);
        expect(S.readBoolSetting(null, true)).toBe(true);
        expect(S.readIntSetting({ value: '14' }, 7, 1, 365)).toBe(14);
        expect(S.readIntSetting({ value: '0' }, 7, 1, 365)).toBe(7);
        expect(S.readIntSetting({ value: 'nope' }, 7, 1, 365)).toBe(7);
        expect(S.readIntSetting({ value: '', default: '30' }, 7, 1, 365)).toBe(30);
    });

    test('normalizes enrollment modes and builds initial state', () => {
        expect(S.normalizeEnrollmentMode('managed', 'open')).toBe('managed');
        expect(S.normalizeEnrollmentMode('locked', 'open')).toBe('locked');
        expect(S.normalizeEnrollmentMode('bogus', 'open')).toBe('open');
        expect(S.normalizeEnrollmentMode(undefined, 'open')).toBe('open');

        const initial = S.createInitialState({
            enrollment: { mode: 'managed' },
            account: { username: 'admin', totp_enabled: true, has_recovery_codes: true },
            security: { require_totp_admins: true },
            richApprove: { value: 'false' },
            tagPicker: { default: 'false' },
            sessionExpiry: { value: '14' },
            sessionSliding: { value: 'false' },
            sessionMax: { value: '60' }
        });
        expect(initial.enrollment_mode).toBe('managed');
        expect(initial.enrollment_rich_approve).toBe(false);
        expect(initial.enrollment_tag_picker).toBe(false);
        expect(initial.client_session_expiry_days).toBe(14);
        expect(initial.client_session_sliding).toBe(false);
        expect(initial.client_session_max_days).toBe(60);
        expect(initial.admin_totp_enabled).toBe(true);
        expect(initial.require_totp_admins).toBe(true);
        expect(initial.totp_code).toBe('');
        expect(initial._has_recovery_codes).toBe(true);

        const defaults = S.createInitialState({});
        expect(defaults.enrollment_mode).toBe('open');
        expect(defaults.enrollment_rich_approve).toBe(true);
        expect(defaults.enrollment_tag_picker).toBe(true);
        expect(defaults.client_session_expiry_days).toBe(7);
        expect(defaults.client_session_sliding).toBe(true);
        expect(defaults.client_session_max_days).toBe(30);
        expect(defaults.admin_totp_enabled).toBe(false);
    });

    test('validates step state', () => {
        expect(S.validateEnrollmentState(baseState())).toBe('');
        expect(S.validateEnrollmentState(baseState({ enrollment_mode: 'managed' }))).toBe('');
        expect(S.validateEnrollmentState(baseState({ enrollment_mode: 'bogus' }))).not.toBe('');
        expect(S.validateSessionState(baseState())).toBe('');
        expect(S.validateSessionState(baseState({ client_session_expiry_days: 14, client_session_max_days: 60 }))).toBe('');
        expect(S.validateSessionState(baseState({ client_session_expiry_days: 0 }))).not.toBe('');
        expect(S.validateSessionState(baseState({ client_session_expiry_days: 366 }))).not.toBe('');
        expect(S.validateSessionState(baseState({ client_session_max_days: NaN }))).not.toBe('');
        expect(S.validateSessionState(baseState({ client_session_max_days: 1.5 }))).not.toBe('');

        const initial = baseState();
        expect(S.validateTotpState(baseState(), initial)).toBe('');
        expect(S.validateTotpState(baseState({ totp_code: '123456' }), initial)).toBe('');
        expect(S.validateTotpState(baseState({ totp_code: '12ab56' }), initial)).not.toBe('');
        expect(S.validateTotpState(baseState({ totp_code: '12345' }), initial)).not.toBe('');
        // Already enabled accounts keep their status; no code is accepted or needed.
        expect(S.validateTotpState(baseState({ totp_code: 'bad' }), baseState({ admin_totp_enabled: true }))).toBe('');
        expect(S.hasTotpPending(baseState({ totp_code: '123456' }), initial)).toBe(true);
        expect(S.hasTotpPending(baseState(), initial)).toBe(false);
        expect(S.hasTotpPending(baseState({ totp_code: '123456' }), baseState({ admin_totp_enabled: true }))).toBe(false);
    });

    test('flags critical changes for every security field and TOTP enablement', () => {
        const initial = baseState();
        expect(S.isCriticalChange(initial, baseState())).toBe(false);
        const changes = [
            { enrollment_mode: 'managed' },
            { enrollment_rich_approve: false },
            { enrollment_tag_picker: false },
            { client_session_expiry_days: 14 },
            { client_session_sliding: false },
            { client_session_max_days: 60 },
            { require_totp_admins: true },
            { totp_code: '123456' }
        ];
        changes.forEach((change) => {
            expect(S.isCriticalChange(initial, baseState(change))).toBe(true);
        });
        expect(S.isCriticalChange(baseState({ admin_totp_enabled: true }), baseState({ admin_totp_enabled: true }))).toBe(false);
    });

    test('builds an ordered apply plan over existing endpoints only', () => {
        const initial = baseState();
        const unchanged = S.buildApplyPlan(initial, baseState(), {});
        expect(unchanged.enablesTotp).toBe(false);
        expect(unchanged.operations).toEqual([
            { id: 'complete', method: 'POST', url: '/api/panel/deployment/wizards/security/complete', body: {} }
        ]);

        const enrollment = S.buildApplyPlan(initial, baseState({ enrollment_mode: 'managed' }), {});
        expect(enrollment.operations[0]).toEqual({
            id: 'enrollment_mode', method: 'PUT', url: '/api/enrollment/mode', body: { mode: 'managed' }
        });
        const viaSettings = S.buildApplyPlan(initial, baseState({ enrollment_mode: 'locked' }), { enrollmentViaSettings: true });
        expect(viaSettings.operations[0]).toEqual({
            id: 'enrollment_mode', method: 'PUT', url: '/api/settings/enrollment_mode', body: { value: 'locked' }
        });

        const rich = S.buildApplyPlan(initial, baseState({ enrollment_rich_approve: false }), {});
        expect(rich.operations[0]).toEqual({
            id: 'enrollment_rich_approve', method: 'PUT', url: '/api/settings/enrollment_rich_approve', body: { value: 'false' }
        });
        const tags = S.buildApplyPlan(initial, baseState({ enrollment_tag_picker: false }), {});
        expect(tags.operations[0]).toEqual({
            id: 'enrollment_tag_picker', method: 'PUT', url: '/api/settings/enrollment_tag_picker', body: { value: 'false' }
        });

        const sessions = S.buildApplyPlan(initial, baseState({
            client_session_expiry_days: 14,
            client_session_sliding: false,
            client_session_max_days: 60
        }), {});
        expect(sessions.operations.map((op) => op.id)).toEqual([
            'client_session_expiry_days', 'client_session_sliding', 'client_session_max_days', 'complete'
        ]);
        expect(sessions.operations[0]).toEqual({
            id: 'client_session_expiry_days', method: 'PUT', url: '/api/settings/client_session_expiry_days', body: { value: '14' }
        });
        expect(sessions.operations[1]).toEqual({
            id: 'client_session_sliding', method: 'PUT', url: '/api/settings/client_session_sliding', body: { value: 'false' }
        });
        expect(sessions.operations[2]).toEqual({
            id: 'client_session_max_days', method: 'PUT', url: '/api/settings/client_session_max_days', body: { value: '60' }
        });

        const policy = S.buildApplyPlan(initial, baseState({ require_totp_admins: true }), {});
        expect(policy.operations[0]).toEqual({
            id: 'security_policy', method: 'PUT', url: '/api/panel/settings/security', body: { require_totp_admins: true }
        });

        const everything = S.buildApplyPlan(initial, baseState({
            enrollment_mode: 'managed',
            enrollment_rich_approve: false,
            enrollment_tag_picker: false,
            client_session_expiry_days: 14,
            client_session_sliding: false,
            client_session_max_days: 60,
            require_totp_admins: true,
            totp_code: ' 123456 '
        }), {});
        expect(everything.enablesTotp).toBe(true);
        expect(everything.operations.map((op) => op.id)).toEqual([
            'enrollment_mode', 'enrollment_rich_approve', 'enrollment_tag_picker',
            'client_session_expiry_days', 'client_session_sliding', 'client_session_max_days',
            'security_policy', 'totp_enable', 'complete'
        ]);
        expect(everything.operations.find((op) => op.id === 'totp_enable')).toEqual({
            id: 'totp_enable', method: 'POST', url: '/api/panel/account/totp/enable', body: { code: '123456' }
        });
        const known = new Set(Object.values(S.ENDPOINTS));
        everything.operations.forEach((op) => {
            expect(known.has(op.url)).toBe(true);
            expect(op.url.startsWith('/api/')).toBe(true);
        });
        // Completion always runs last, after every write succeeded.
        expect(everything.operations[everything.operations.length - 1].id).toBe('complete');
    });

    test('formats summary labels/values and recovery codes', () => {
        const previous = globalThis.BetterDeskWizard;
        globalThis.BetterDeskWizard = {
            t: (key, fallback) => ({
                'settings.client_sessions_expiry_days': 'Session duration (days)',
                'settings.enrollment_rich_approve': 'Full approval form (name, folder, groups, tags)'
            }[key] || fallback)
        };
        try {
            expect(S.summaryLabel('client_session_expiry_days')).toBe('Session duration (days)');
            expect(S.summaryLabel('enrollment_rich_approve')).toBe('Full approval form (name, folder, groups, tags)');
            expect(S.summaryLabel('unknown_field')).toBe('unknown_field');
        } finally {
            if (previous === undefined) delete globalThis.BetterDeskWizard;
            else globalThis.BetterDeskWizard = previous;
        }
        expect(S.summaryValue('open', { key: 'enrollment_mode' })).toBe('Open registration');
        expect(S.summaryValue('managed', { key: 'enrollment_mode' })).toBe('Approval required');
        expect(S.summaryValue('locked', { key: 'enrollment_mode' })).toBe('Token required');
        expect(S.summaryValue(true, { key: 'enrollment_rich_approve' })).toBe('Yes');
        expect(S.summaryValue(false, { key: 'admin_totp_enabled' })).toBe('No');
        expect(S.summaryValue(14, { key: 'client_session_expiry_days' })).toBe('14 days');
        expect(S.summaryValue(30, { key: 'client_session_max_days' })).toBe('30 days');
        expect(S.summaryValue(null, { key: 'client_session_max_days' })).toBe('');

        const html = S.recoveryHtml(['ABCD-1234', '<script>']);
        expect(html).toContain('data-security-recovery-codes');
        expect(html).toContain('ABCD-1234');
        expect(html).toContain('&lt;script&gt;');
        expect(html).not.toContain('<script>');
        expect(S.recoveryHtml([])).toBe('');
    });

    test('pins the endpoint table to existing routes', () => {
        expect(S.ENDPOINTS).toEqual({
            state: '/api/panel/deployment/state',
            draft: '/api/panel/deployment/wizards/security/draft',
            complete: '/api/panel/deployment/wizards/security/complete',
            reauth: '/api/panel/session/reauth',
            enrollment: '/api/enrollment/mode',
            enrollmentSetting: '/api/settings/enrollment_mode',
            richApproveSetting: '/api/settings/enrollment_rich_approve',
            tagPickerSetting: '/api/settings/enrollment_tag_picker',
            sessionExpirySetting: '/api/settings/client_session_expiry_days',
            sessionSlidingSetting: '/api/settings/client_session_sliding',
            sessionMaxSetting: '/api/settings/client_session_max_days',
            account: '/api/panel/account',
            totpSetup: '/api/panel/account/totp/setup',
            totpEnable: '/api/panel/account/totp/enable',
            security: '/api/panel/settings/security'
        });
        Object.values(S.ENDPOINTS).forEach((url) => {
            expect(url).not.toBe('/api/settings/enrollment');
            expect(url).not.toContain('/api/settings/client-sessions');
        });
    });
});

describe('Go console access security wizard — markup contracts', () => {
    const js = fs.readFileSync(path.join(goWeb, 'assets', 'js', 'security_wizard.js'), 'utf8');
    const css = fs.readFileSync(path.join(goWeb, 'assets', 'css', 'security_wizard.css'), 'utf8');
    const settings = fs.readFileSync(path.join(goWeb, 'templates', 'pages', 'settings.html'), 'utf8');
    const pages = fs.readFileSync(path.join(goWeb, 'pages.go'), 'utf8');

    test('registers with the shared wizard shell and wires the Settings card', () => {
        expect(js).toContain("registerWizard('security'");
        expect(js).toContain('data-open-deployment-wizard');
        expect(js).toContain('complete: false');
        expect(js).toContain("secretFields: ['totp_code', 'totp_secret', 'admin_password']");
        expect(js).not.toContain('modal-overlay');
        expect(js).not.toMatch(/createElement\('div'\)/);
        expect(settings).toContain('data-open-deployment-wizard="security"');
        expect(settings).toContain('id="settings-security-card"');
        expect(settings).toContain('deployment.security.open_wizard');
        expect(pages).toContain('"security_wizard"');
    });

    test('stylesheet stays flat and covers the wizard markup', () => {
        expect(css).toContain('.security-options');
        expect(css).toContain('.security-secret-code');
        expect(css).toContain('.security-recovery-list');
        expect(css).not.toMatch(/gradient\s*\(/i);
        expect(css).not.toMatch(/backdrop-filter/i);
    });
});
