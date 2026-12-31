/* BetterDesk Go console — Access security wizard (Deployment Center).
 *
 * Steps: device enrollment (mode, rich approve, tag picker), account protection
 * (TOTP status/enable, administrator policy) and client sessions (expiry,
 * sliding, maximum days), followed by the shared summary diff step. Every read
 * and write goes through an existing server endpoint (see ENDPOINTS); the wizard
 * adds no configuration path of its own. The TOTP enable call runs during apply
 * after the shared re-auth prompt, and neither the TOTP secret nor the one-time
 * code can reach the draft table (server schema drops secret fields).
 *
 * Pure helpers are exported for the Node/Jest tests: `module.exports = api`
 * when running outside a browser.
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined' ? window : {};

    var ENDPOINTS = {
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
    };

    var SUMMARY_FIELDS = [
        'enrollment_mode',
        'enrollment_rich_approve',
        'enrollment_tag_picker',
        'admin_totp_enabled',
        'require_totp_admins',
        'client_session_expiry_days',
        'client_session_sliding',
        'client_session_max_days'
    ];

    var SUMMARY_LABEL_KEYS = {
        enrollment_mode: 'deployment.first_start.steps.enrollment',
        enrollment_rich_approve: 'settings.enrollment_rich_approve',
        enrollment_tag_picker: 'settings.enrollment_tag_picker',
        admin_totp_enabled: 'deployment.first_start.account_totp',
        require_totp_admins: 'deployment.first_start.fields.require_totp_admins',
        client_session_expiry_days: 'settings.client_sessions_expiry_days',
        client_session_sliding: 'settings.client_sessions_sliding',
        client_session_max_days: 'settings.client_sessions_max_days'
    };

    var ENROLLMENT_MODES = ['open', 'managed', 'locked'];
    var MIN_SESSION_DAYS = 1;
    var MAX_SESSION_DAYS = 365;
    var TOTP_CODE_RE = /^\d{6}$/;

    function shell() {
        if (rootWindow.BetterDeskWizard) return rootWindow.BetterDeskWizard;
        if (typeof globalThis !== 'undefined' && globalThis.BetterDeskWizard) return globalThis.BetterDeskWizard;
        return null;
    }

    function translate(key, fallback, vars) {
        var api = shell();
        if (api && typeof api.t === 'function') {
            var value = api.t(key, fallback, vars);
            if (value) return value;
        }
        return fallback || key;
    }

    function esc(value) {
        var api = shell();
        if (api && typeof api.esc === 'function') return api.esc(value);
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;')
            .replace(/</g, '&lt;')
            .replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }

    function requestJSON(url, options) {
        options = options || {};
        var api = shell();
        if (api && typeof api.request === 'function') return api.request(url, options);
        return Promise.reject(new Error('request helper unavailable'));
    }

    function loadJSON(url) {
        return requestJSON(url, { method: 'GET' }).catch(function () { return null; });
    }

    /* ── Pure helpers (exported for Node tests) ─────────────────────────── */

    function parseBool(value, fallback) {
        if (typeof value === 'boolean') return value;
        if (typeof value === 'number') return value !== 0;
        var raw = String(value == null ? '' : value).trim().toLowerCase();
        if (!raw) return fallback;
        if (raw === 'true' || raw === '1' || raw === 'yes' || raw === 'on') return true;
        if (raw === 'false' || raw === '0' || raw === 'no' || raw === 'off') return false;
        return fallback;
    }

    function settingValue(raw, fallback) {
        var value = '';
        if (raw && typeof raw === 'object') {
            if (raw.value !== undefined && raw.value !== null && String(raw.value).trim() !== '') {
                value = String(raw.value).trim();
            } else if (raw.default !== undefined && raw.default !== null && String(raw.default).trim() !== '') {
                value = String(raw.default).trim();
            }
        }
        return value !== '' ? value : fallback;
    }

    function readBoolSetting(raw, fallback) {
        return parseBool(settingValue(raw, ''), fallback);
    }

    function readIntSetting(raw, fallback, min, max) {
        var parsed = Number(settingValue(raw, ''));
        if (!Number.isInteger(parsed)) return fallback;
        if (Number.isInteger(min) && parsed < min) return fallback;
        if (Number.isInteger(max) && parsed > max) return fallback;
        return parsed;
    }

    function normalizeEnrollmentMode(value, fallback) {
        var mode = String(value == null ? '' : value).trim();
        return ENROLLMENT_MODES.indexOf(mode) !== -1 ? mode : fallback;
    }

    function validDays(value) {
        var parsed = Number(value);
        return Number.isInteger(parsed) && parsed >= MIN_SESSION_DAYS && parsed <= MAX_SESSION_DAYS;
    }

    function validateEnrollmentState(state) {
        var mode = normalizeEnrollmentMode(state && state.enrollment_mode, '');
        if (!mode) {
            return translate('deployment.first_start.field_required', '{field} is required', {
                field: translate('deployment.first_start.steps.enrollment', 'Device enrollment')
            });
        }
        return '';
    }

    function validateSessionState(state) {
        state = state || {};
        if (!validDays(state.client_session_expiry_days) || !validDays(state.client_session_max_days)) {
            return translate('deployment.security.session_days_invalid', 'Enter a whole number of days between 1 and 365.');
        }
        return '';
    }

    function totpCode(state) {
        return String(state && state.totp_code != null ? state.totp_code : '').trim();
    }

    function hasTotpPending(state, initial) {
        if (initial && initial.admin_totp_enabled) return false;
        return totpCode(state) !== '';
    }

    function validateTotpState(state, initial) {
        state = state || {};
        if (initial && initial.admin_totp_enabled) return '';
        var code = totpCode(state);
        if (!code) return '';
        if (!TOTP_CODE_RE.test(code)) {
            return translate('deployment.security.totp_code_invalid', 'Enter the 6-digit code from your authenticator app.');
        }
        return '';
    }

    function isCriticalChange(initial, current) {
        initial = initial || {};
        current = current || {};
        if (String(initial.enrollment_mode || '') !== String(current.enrollment_mode || '')) return true;
        if (Boolean(initial.enrollment_rich_approve) !== Boolean(current.enrollment_rich_approve)) return true;
        if (Boolean(initial.enrollment_tag_picker) !== Boolean(current.enrollment_tag_picker)) return true;
        if (Boolean(initial.require_totp_admins) !== Boolean(current.require_totp_admins)) return true;
        if (Number(initial.client_session_expiry_days) !== Number(current.client_session_expiry_days)) return true;
        if (Boolean(initial.client_session_sliding) !== Boolean(current.client_session_sliding)) return true;
        if (Number(initial.client_session_max_days) !== Number(current.client_session_max_days)) return true;
        if (!initial.admin_totp_enabled && hasTotpPending(current, initial)) return true;
        return false;
    }

    function boolSettingValue(value) {
        return value ? 'true' : 'false';
    }

    /**
     * Builds the ordered list of write operations for "Apply settings". Every
     * operation targets an existing endpoint; unchanged settings produce no
     * write. Completion is part of the plan so the wizard deletes the draft
     * only after every setting write succeeded.
     */
    function buildApplyPlan(initial, current, context) {
        initial = initial || {};
        current = current || {};
        context = context || {};
        var operations = [];

        if (String(initial.enrollment_mode || '') !== String(current.enrollment_mode || '')) {
            operations.push({
                id: 'enrollment_mode',
                method: 'PUT',
                url: context.enrollmentViaSettings ? ENDPOINTS.enrollmentSetting : ENDPOINTS.enrollment,
                body: context.enrollmentViaSettings
                    ? { value: String(current.enrollment_mode || '') }
                    : { mode: String(current.enrollment_mode || '') }
            });
        }
        if (Boolean(initial.enrollment_rich_approve) !== Boolean(current.enrollment_rich_approve)) {
            operations.push({
                id: 'enrollment_rich_approve',
                method: 'PUT',
                url: ENDPOINTS.richApproveSetting,
                body: { value: boolSettingValue(current.enrollment_rich_approve) }
            });
        }
        if (Boolean(initial.enrollment_tag_picker) !== Boolean(current.enrollment_tag_picker)) {
            operations.push({
                id: 'enrollment_tag_picker',
                method: 'PUT',
                url: ENDPOINTS.tagPickerSetting,
                body: { value: boolSettingValue(current.enrollment_tag_picker) }
            });
        }
        if (Number(initial.client_session_expiry_days) !== Number(current.client_session_expiry_days)) {
            operations.push({
                id: 'client_session_expiry_days',
                method: 'PUT',
                url: ENDPOINTS.sessionExpirySetting,
                body: { value: String(Number(current.client_session_expiry_days)) }
            });
        }
        if (Boolean(initial.client_session_sliding) !== Boolean(current.client_session_sliding)) {
            operations.push({
                id: 'client_session_sliding',
                method: 'PUT',
                url: ENDPOINTS.sessionSlidingSetting,
                body: { value: boolSettingValue(current.client_session_sliding) }
            });
        }
        if (Number(initial.client_session_max_days) !== Number(current.client_session_max_days)) {
            operations.push({
                id: 'client_session_max_days',
                method: 'PUT',
                url: ENDPOINTS.sessionMaxSetting,
                body: { value: String(Number(current.client_session_max_days)) }
            });
        }
        if (Boolean(initial.require_totp_admins) !== Boolean(current.require_totp_admins)) {
            operations.push({
                id: 'security_policy',
                method: 'PUT',
                url: ENDPOINTS.security,
                body: { require_totp_admins: !!current.require_totp_admins }
            });
        }
        if (hasTotpPending(current, initial)) {
            operations.push({
                id: 'totp_enable',
                method: 'POST',
                url: ENDPOINTS.totpEnable,
                body: { code: totpCode(current) }
            });
        }

        operations.push({ id: 'complete', method: 'POST', url: ENDPOINTS.complete, body: {} });

        return {
            enablesTotp: hasTotpPending(current, initial),
            operations: operations
        };
    }

    function summaryLabel(key) {
        var labelKey = SUMMARY_LABEL_KEYS[key];
        if (labelKey) return translate(labelKey, key);
        return key;
    }

    function summaryValue(value, spec) {
        var key = spec && spec.key;
        if (key === 'enrollment_mode') {
            if (value === 'open') return translate('deployment.first_start.enrollment_open_title', 'Open registration');
            if (value === 'managed') return translate('deployment.first_start.enrollment_managed_title', 'Approval required');
            if (value === 'locked') return translate('deployment.first_start.enrollment_locked_title', 'Token required');
        }
        if (key === 'enrollment_rich_approve' || key === 'enrollment_tag_picker' ||
            key === 'admin_totp_enabled' || key === 'require_totp_admins' ||
            key === 'client_session_sliding') {
            return value === true
                ? translate('deployment.first_start.yes', 'Yes')
                : translate('deployment.first_start.no', 'No');
        }
        if (key === 'client_session_expiry_days' || key === 'client_session_max_days') {
            if (value === undefined || value === null || String(value) === '') return '';
            return String(value) + ' ' + translate('wizard.security.days_short', 'days');
        }
        return value === undefined || value === null ? '' : String(value);
    }

    function recoveryHtml(codes) {
        if (!codes || !codes.length) return '';
        return '<section class="security-recovery" data-security-recovery-codes>' +
            '<h3 class="wizard-heading">' +
            esc(translate('deployment.first_start.account_recovery', 'Recovery codes')) +
            '</h3>' +
            '<p class="form-hint">' +
            esc(translate('deployment.first_start.totp_recovery_hint', 'Save these recovery codes somewhere safe. They are shown only once.')) +
            '</p>' +
            '<pre class="security-recovery-list">' + esc(codes.join('\n')) + '</pre>' +
            '</section>';
    }

    /* ── Shared form helpers ────────────────────────────────────────────── */

    function bindStandardInputs(body, state, fieldNames) {
        var names = {};
        (fieldNames || []).forEach(function (name) { names[name] = true; });
        var handler = function (event) {
            var target = event.target;
            if (!target || !target.name) return;
            if (String(target.name).charAt(0) === '_') {
                if (target.type === 'checkbox') state[target.name] = !!target.checked;
                else state[target.name] = target.value;
                return;
            }
            if (!names[target.name]) return;
            if (target.type === 'checkbox') state[target.name] = !!target.checked;
            else if (target.type === 'radio') {
                if (target.checked) state[target.name] = target.value;
            } else {
                state[target.name] = target.value;
            }
        };
        body.addEventListener('input', handler);
        body.addEventListener('change', handler);
    }

    function collectStandardInputs(body, state, fieldNames) {
        (fieldNames || []).forEach(function (name) {
            var fields = body.querySelectorAll('[name="' + name + '"]');
            if (!fields.length) return;
            var first = fields[0];
            if (first.type === 'checkbox') {
                state[name] = !!first.checked;
            } else if (first.type === 'radio') {
                Array.prototype.forEach.call(fields, function (input) {
                    if (input.checked) state[name] = input.value;
                });
            } else {
                state[name] = first.value;
            }
        });
    }

    function parseInputDays(raw) {
        var text = String(raw == null ? '' : raw).trim();
        if (!text) return NaN;
        var parsed = Number(text);
        return Number.isInteger(parsed) ? parsed : NaN;
    }

    function inputValue(state, name) {
        var value = state ? state[name] : '';
        return value === undefined || value === null || (typeof value === 'number' && !Number.isFinite(value))
            ? ''
            : String(value);
    }

    function showStepError(body, selector, message) {
        var el = body && body.querySelector ? body.querySelector(selector) : null;
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    }

    /* ── Context loading ────────────────────────────────────────────────── */

    function createInitialState(loaded) {
        loaded = loaded || {};
        var enrollment = loaded.enrollment || {};
        var account = loaded.account || {};
        var security = loaded.security || {};
        var mode = normalizeEnrollmentMode(enrollment.mode, 'open');
        return {
            enrollment_mode: mode,
            enrollment_rich_approve: readBoolSetting(loaded.richApprove, true),
            enrollment_tag_picker: readBoolSetting(loaded.tagPicker, true),
            client_session_expiry_days: readIntSetting(loaded.sessionExpiry, 7, MIN_SESSION_DAYS, MAX_SESSION_DAYS),
            client_session_sliding: readBoolSetting(loaded.sessionSliding, true),
            client_session_max_days: readIntSetting(loaded.sessionMax, 30, MIN_SESSION_DAYS, MAX_SESSION_DAYS),
            admin_totp_enabled: !!account.totp_enabled,
            require_totp_admins: !!security.require_totp_admins,
            totp_code: '',
            _has_recovery_codes: !!account.has_recovery_codes,
            _username: account.username || '',
            _totp_secret: '',
            _totp_uri: '',
            _totp_setup_started: false
        };
    }

    function loadContext(meta) {
        var enrollmentPromise = loadJSON(ENDPOINTS.enrollment).then(function (data) {
            if (data && typeof data.mode === 'string') return { data: data, viaSettings: false };
            return null;
        }).then(function (result) {
            if (result) return result;
            return loadJSON(ENDPOINTS.enrollmentSetting).then(function (setting) {
                var value = settingValue(setting, '');
                if (value) return { data: { mode: value }, viaSettings: true };
                return { data: { mode: 'open' }, viaSettings: false };
            });
        });

        return Promise.all([
            loadJSON(ENDPOINTS.state),
            loadJSON(ENDPOINTS.account),
            loadJSON(ENDPOINTS.security),
            enrollmentPromise,
            loadJSON(ENDPOINTS.richApproveSetting),
            loadJSON(ENDPOINTS.tagPickerSetting),
            loadJSON(ENDPOINTS.sessionExpirySetting),
            loadJSON(ENDPOINTS.sessionSlidingSetting),
            loadJSON(ENDPOINTS.sessionMaxSetting)
        ]).then(function (results) {
            var stateData = results[0] && typeof results[0] === 'object' ? results[0] : {};
            var account = results[1] && typeof results[1] === 'object' ? results[1] : {};
            var security = results[2] && typeof results[2] === 'object' ? results[2] : {};
            var enrollmentResult = results[3] || { data: { mode: 'open' }, viaSettings: false };

            var metaFromState = null;
            var wizards = Array.isArray(stateData.wizards) ? stateData.wizards : [];
            for (var i = 0; i < wizards.length; i++) {
                if (wizards[i] && wizards[i].id === 'security') { metaFromState = wizards[i]; break; }
            }

            var initial = createInitialState({
                enrollment: enrollmentResult.data || { mode: 'open' },
                account: account,
                security: security,
                richApprove: results[4],
                tagPicker: results[5],
                sessionExpiry: results[6],
                sessionSliding: results[7],
                sessionMax: results[8]
            });

            return {
                meta: Object.assign({}, metaFromState || {}, meta || {}),
                stateData: stateData,
                initial: initial,
                account: account,
                security: security,
                enrollmentViaSettings: enrollmentResult.viaSettings === true
            };
        });
    }

    /* ── Steps ──────────────────────────────────────────────────────────── */

    function enrollmentStep(ctx) {
        return {
            id: 'enrollment',
            title: translate('wizard.security.step1_title', 'Adding devices'),
            render: function (state) {
                var options = [
                    {
                        value: 'managed',
                        title: translate('deployment.first_start.enrollment_managed_title', 'Approval required'),
                        desc: translate('deployment.first_start.enrollment_managed_desc', 'New devices wait for operator approval before they can connect.')
                    },
                    {
                        value: 'open',
                        title: translate('deployment.first_start.enrollment_open_title', 'Open registration'),
                        desc: translate('deployment.first_start.enrollment_open_desc', 'Any client that knows the address can register immediately.')
                    },
                    {
                        value: 'locked',
                        title: translate('deployment.first_start.enrollment_locked_title', 'Token required'),
                        desc: translate('deployment.first_start.enrollment_locked_desc', 'Only devices with a valid enrollment token can register.')
                    }
                ];
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.security.step1_desc', 'Choose how new devices may register on this server.')) +
                    '</p>';
                html += '<div class="choice-card-grid">' + options.map(function (opt) {
                    var checked = state.enrollment_mode === opt.value;
                    return '<label class="choice-card' + (checked ? ' is-selected' : '') + '">' +
                        '<input type="radio" name="enrollment_mode" value="' + esc(opt.value) + '"' + (checked ? ' checked' : '') + '>' +
                        '<span class="choice-card-body">' +
                        '<span class="choice-card-title">' + esc(opt.title) + '</span>' +
                        '<span class="choice-card-desc">' + esc(opt.desc) + '</span>' +
                        '</span></label>';
                }).join('') + '</div>';
                html += '<fieldset class="security-options">' +
                    '<legend class="form-label">' + esc(translate('deployment.security.approval_options', 'Approval options')) + '</legend>' +
                    '<label class="form-check"><input type="checkbox" name="enrollment_rich_approve"' +
                    (state.enrollment_rich_approve ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('settings.enrollment_rich_approve', 'Full approval form (name, folder, groups, tags)')) + '</span></label>' +
                    '<p class="form-hint">' + esc(translate('settings.enrollment_rich_approve_hint', 'Shows a detailed dialog when approving enrollment or LAN registration requests.')) + '</p>' +
                    '<label class="form-check"><input type="checkbox" name="enrollment_tag_picker"' +
                    (state.enrollment_tag_picker ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('settings.enrollment_tag_picker', 'Pick tags from existing device tags')) + '</span></label>' +
                    '<p class="form-hint">' + esc(translate('settings.enrollment_tag_picker_hint', 'Lets operators select tags from the list used on the Devices page instead of typing only.')) + '</p>' +
                    '</fieldset>';
                html += '<p class="form-error security-step-error" data-security-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['enrollment_mode', 'enrollment_rich_approve', 'enrollment_tag_picker']);
                body.addEventListener('change', function (event) {
                    if (!event.target || event.target.name !== 'enrollment_mode') return;
                    var cards = body.querySelectorAll('.choice-card');
                    Array.prototype.forEach.call(cards, function (card) {
                        var input = card.querySelector('input[name="enrollment_mode"]');
                        if (card.classList) card.classList.toggle('is-selected', !!(input && input.checked));
                    });
                });
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, ['enrollment_mode', 'enrollment_rich_approve', 'enrollment_tag_picker']);
            },
            validate: function (state) {
                return validateEnrollmentState(state);
            }
        };
    }

    function totpSetupHtml(state) {
        return '<div class="form-group"><span class="form-label">' +
            esc(translate('deployment.first_start.totp_secret', 'Secret key')) + '</span>' +
            '<code class="security-secret-code" data-security-totp-secret>' + esc(state._totp_secret || '') + '</code></div>' +
            '<div class="form-group"><span class="form-label">' +
            esc(translate('deployment.first_start.totp_uri', 'Authenticator link')) + '</span>' +
            '<code class="security-secret-code" data-security-totp-uri>' + esc(state._totp_uri || '') + '</code></div>' +
            '<div class="form-group"><label class="form-label" for="security-totp-code">' +
            esc(translate('deployment.first_start.totp_code', '6-digit code')) + '</label>' +
            '<input class="form-input" id="security-totp-code" name="totp_code" type="text" inputmode="numeric" maxlength="6" autocomplete="one-time-code" value="' +
            esc(inputValue(state, 'totp_code')) + '"></div>';
    }

    function totpStep(ctx) {
        return {
            id: 'totp',
            title: translate('wizard.security.step2_title', 'Account protection'),
            render: function (state) {
                var account = ctx.account || {};
                var enabled = ctx.initial.admin_totp_enabled === true;
                var recovery = ctx.initial._has_recovery_codes === true;
                var row = function (labelKey, fallback, value) {
                    return '<div class="summary-list-item"><span class="summary-list-label">' +
                        esc(translate(labelKey, fallback)) + '</span><span class="summary-list-value">' +
                        esc(value) + '</span></div>';
                };
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.security.step2_desc', 'Check the administrator account before opening access.')) +
                    '</p>';
                html += '<div class="security-status"><div class="summary-list">' +
                    row('deployment.first_start.account_username', 'Account', state._username || account.username || '—') +
                    row('deployment.first_start.account_totp', 'Authenticator',
                        enabled ? translate('deployment.first_start.account_totp_enabled', 'Enabled')
                            : translate('deployment.first_start.account_totp_disabled', 'Not enabled')) +
                    row('deployment.first_start.account_recovery', 'Recovery codes',
                        recovery ? translate('deployment.first_start.account_recovery_yes', 'Generated')
                            : translate('deployment.first_start.account_recovery_no', 'Not generated')) +
                    '</div></div>';

                html += '<div class="security-section"><h3 class="security-section-title">' +
                    esc(translate('deployment.first_start.totp_section', 'Two-factor authentication (TOTP)')) + '</h3>';
                if (enabled) {
                    html += '<p class="form-hint">' +
                        esc(translate('deployment.first_start.totp_enabled_note', 'Two-factor authentication is enabled for this account.')) +
                        '</p>';
                    html += '<div class="wizard-inline-actions"><a class="btn btn-ghost btn-sm" href="/account">' +
                        esc(translate('wizard.security.open_2fa', 'Open 2FA settings')) + '</a></div>';
                } else {
                    html += '<p class="form-hint">' +
                        esc(translate('deployment.security.totp_setup_hint',
                            'Scan the secret in your authenticator app, then enter the 6-digit code. Two-factor authentication is enabled only after you apply and confirm your identity; the secret and code are never saved in the draft.')) +
                        '</p>';
                    html += '<div class="wizard-inline-actions">' +
                        '<button type="button" class="btn btn-secondary btn-sm" data-security-totp-setup>' +
                        esc(translate('deployment.first_start.totp_setup', 'Set up authenticator')) +
                        '</button></div>';
                    html += '<div class="security-totp" data-security-totp-host' + (state._totp_setup_started ? '' : ' hidden') + '>' +
                        (state._totp_setup_started ? totpSetupHtml(state) : '') + '</div>';
                    html += '<p class="form-hint security-totp-pending" data-security-totp-pending' +
                        (totpCode(state) && TOTP_CODE_RE.test(totpCode(state)) ? '' : ' hidden') + '>' +
                        esc(translate('deployment.security.totp_pending', 'Enabled when you apply settings')) + '</p>';
                }
                html += '<p class="form-error security-step-error" data-security-totp-message role="alert" hidden></p>';
                html += '</div>';

                html += '<div class="security-section">' +
                    '<label class="form-check"><input type="checkbox" name="require_totp_admins"' +
                    (state.require_totp_admins ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('deployment.first_start.fields.require_totp_admins',
                        'Require two-factor authentication for all administrators')) + '</span></label>' +
                    '</div>';
                html += '<p class="form-error security-step-error" data-security-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['require_totp_admins', 'totp_code']);
                var messageEl = body.querySelector('[data-security-totp-message]');
                var setMessage = function (message) {
                    if (!messageEl) return;
                    messageEl.textContent = message || '';
                    messageEl.hidden = !message;
                };
                var refreshPending = function () {
                    var pending = body.querySelector('[data-security-totp-pending]');
                    if (pending) pending.hidden = !TOTP_CODE_RE.test(totpCode(state));
                    if (!ctx.initial.admin_totp_enabled) {
                        state.admin_totp_enabled = totpCode(state) !== '';
                    }
                };
                body.addEventListener('input', function (event) {
                    if (!event.target) return;
                    if (event.target.name === 'totp_code') {
                        state.totp_code = event.target.value;
                        refreshPending();
                    }
                });
                var setupBtn = body.querySelector('[data-security-totp-setup]');
                var totpHost = body.querySelector('[data-security-totp-host]');
                if (setupBtn && totpHost) {
                    setupBtn.addEventListener('click', function () {
                        setupBtn.disabled = true;
                        setMessage('');
                        requestJSON(ENDPOINTS.totpSetup, { method: 'POST', body: {} }).then(function (data) {
                            var setup = data || {};
                            state._totp_secret = setup.secret || '';
                            state._totp_uri = setup.uri || '';
                            state._totp_setup_started = true;
                            totpHost.hidden = false;
                            totpHost.innerHTML = totpSetupHtml(state);
                            setupBtn.hidden = true;
                            var codeInput = totpHost.querySelector('input[name="totp_code"]');
                            if (codeInput && typeof codeInput.focus === 'function') codeInput.focus();
                        }).catch(function (err) {
                            setMessage((err && err.message) ? err.message
                                : translate('deployment.first_start.totp_failed', 'Could not verify the code.'));
                        }).then(function () {
                            setupBtn.disabled = false;
                        });
                    });
                }
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, ['require_totp_admins', 'totp_code']);
                if (!ctx.initial.admin_totp_enabled) {
                    state.admin_totp_enabled = totpCode(state) !== '';
                }
            },
            validate: function (state) {
                return validateTotpState(state, ctx.initial);
            }
        };
    }

    function sessionsStep() {
        return {
            id: 'sessions',
            title: translate('wizard.security.step3_title', 'Client sessions'),
            render: function (state) {
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.security.step3_desc', 'How long may a signed-in RustDesk client keep its session?')) +
                    '</p>';
                html += '<div class="wizard-fields">' +
                    '<div class="form-group"><label class="form-label" for="security-session-expiry">' +
                    esc(translate('settings.client_sessions_expiry_days', 'Session duration (days)')) + '</label>' +
                    '<input class="form-input" id="security-session-expiry" name="client_session_expiry_days" type="number" min="1" max="365" step="1" value="' +
                    esc(inputValue(state, 'client_session_expiry_days')) + '">' +
                    '<p class="form-hint">' + esc(translate('settings.client_sessions_expiry_hint',
                        'Default is 7 days. When sliding renewal is off, clients must sign in again after this period.')) + '</p></div>' +
                    '<label class="form-check"><input type="checkbox" name="client_session_sliding"' +
                    (state.client_session_sliding ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('wizard.security.sliding', 'Extend the session while the client is active')) + '</span></label>' +
                    '<p class="form-hint">' + esc(translate('settings.client_sessions_sliding_hint',
                        'While a client is in use, its session is renewed until the maximum lifetime below.')) + '</p>' +
                    '<div class="form-group"><label class="form-label" for="security-session-max">' +
                    esc(translate('settings.client_sessions_max_days', 'Maximum session lifetime (days)')) + '</label>' +
                    '<input class="form-input" id="security-session-max" name="client_session_max_days" type="number" min="1" max="365" step="1" value="' +
                    esc(inputValue(state, 'client_session_max_days')) + '">' +
                    '<p class="form-hint">' + esc(translate('settings.client_sessions_max_days_hint',
                        'Upper limit for sliding renewal from first login (default 30 days).')) + '</p></div>' +
                    '</div>';
                html += '<p class="form-hint">' + esc(translate('wizard.security.restart_note',
                    'Session changes apply to new client sessions.')) + '</p>';
                html += '<p class="form-error security-step-error" data-security-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['client_session_sliding']);
                var syncDays = function (event) {
                    var target = event.target;
                    if (!target ||
                        (target.name !== 'client_session_expiry_days' && target.name !== 'client_session_max_days')) return;
                    state[target.name] = parseInputDays(target.value);
                };
                body.addEventListener('input', syncDays);
                body.addEventListener('change', syncDays);
            },
            collect: function (body, state) {
                var expiry = body.querySelector('[name="client_session_expiry_days"]');
                var max = body.querySelector('[name="client_session_max_days"]');
                var sliding = body.querySelector('[name="client_session_sliding"]');
                if (expiry) state.client_session_expiry_days = parseInputDays(expiry.value);
                if (max) state.client_session_max_days = parseInputDays(max.value);
                if (sliding) state.client_session_sliding = !!sliding.checked;
            },
            validate: function (state) {
                return validateSessionState(state);
            }
        };
    }

    /* ── Apply ──────────────────────────────────────────────────────────── */

    function applySecurity(ctx, state) {
        var plan = buildApplyPlan(ctx.initial, state, ctx);
        var recoveryCodes = [];
        var chain = Promise.resolve();
        plan.operations.forEach(function (op) {
            chain = chain.then(function () {
                return requestJSON(op.url, { method: op.method, body: op.body }).then(function (data) {
                    if (op.id === 'totp_enable' && data && Array.isArray(data.recovery_codes)) {
                        recoveryCodes = data.recovery_codes.slice();
                    }
                    return data;
                });
            });
        });
        return chain.then(function () {
            return {
                doneTitle: translate('wizard.security.done_title', 'Access security updated'),
                doneText: translate('wizard.security.done_text', 'Enrollment and client session rules are saved.'),
                html: recoveryCodes.length ? recoveryHtml(recoveryCodes) : ''
            };
        });
    }

    function reloadPage() {
        if (rootWindow.location && typeof rootWindow.location.reload === 'function') {
            rootWindow.location.reload();
        }
    }

    /* ── Modal wiring ───────────────────────────────────────────────────── */

    function buildModalConfig(ctx) {
        var meta = ctx.meta || {};
        var titleKey = meta.title_key || 'deployment.wizards.security.title';
        var step1 = translate('wizard.security.step1_title', 'Adding devices');
        var step2 = translate('wizard.security.step2_title', 'Account protection');
        var step3 = translate('wizard.security.step3_title', 'Client sessions');
        return {
            title: translate(titleKey, translate('deployment.wizards.security.title', 'Access security')),
            wizardId: 'security',
            initialState: ctx.initial,
            secretFields: ['totp_code', 'totp_secret', 'admin_password'],
            steps: [
                enrollmentStep(ctx),
                totpStep(ctx),
                sessionsStep()
            ],
            summaryFields: SUMMARY_FIELDS,
            summaryStep: {
                description: translate('wizard.review_changes', 'Review the changes before applying them.'),
                editLabel: translate('deployment.first_start.summary_edit', 'Edit'),
                sectionEmptyLabel: translate('deployment.first_start.summary_section_empty', 'No changes in this section.'),
                sections: [
                    {
                        stepId: 'enrollment',
                        title: step1,
                        fields: ['enrollment_mode', 'enrollment_rich_approve', 'enrollment_tag_picker']
                    },
                    {
                        stepId: 'totp',
                        title: step2,
                        fields: ['admin_totp_enabled', 'require_totp_admins']
                    },
                    {
                        stepId: 'sessions',
                        title: step3,
                        fields: ['client_session_expiry_days', 'client_session_sliding', 'client_session_max_days']
                    }
                ]
            },
            labelFor: summaryLabel,
            formatValue: summaryValue,
            critical: function (state) {
                return isCriticalChange(ctx.initial, state);
            },
            complete: false,
            applyLabel: translate('wizard.apply', 'Apply settings'),
            apply: function (state) {
                return applySecurity(ctx, state);
            },
            doneActions: function () {
                return [{
                    label: translate('wizard.close', 'Close'),
                    primary: true,
                    onClick: function () { reloadPage(); }
                }];
            }
        };
    }

    function openSecurity(meta) {
        var api = shell();
        if (!api || typeof api.openModal !== 'function') {
            return Promise.reject(new Error('wizard shell unavailable'));
        }
        return loadContext(meta).then(function (ctx) {
            return api.openModal(buildModalConfig(ctx));
        });
    }

    function registerOpener() {
        var dep = rootWindow.BetterDeskDeployment;
        if (!dep || typeof dep.registerWizard !== 'function') return;
        dep.registerWizard('security', function (meta) {
            return openSecurity(meta).catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('security wizard:', err);
            });
        });
    }

    function bindOpeners() {
        if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
        document.addEventListener('click', function (event) {
            var target = event.target;
            if (!target || typeof target.closest !== 'function') return;
            var trigger = target.closest('[data-open-deployment-wizard="security"]');
            if (!trigger) return;
            event.preventDefault();
            openSecurity().catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('security wizard:', err);
            });
        });
    }

    function init() {
        if (typeof document === 'undefined') return;
        registerOpener();
        bindOpeners();
    }

    var exported = {
        ENDPOINTS: ENDPOINTS,
        SUMMARY_FIELDS: SUMMARY_FIELDS,
        parseBool: parseBool,
        settingValue: settingValue,
        readBoolSetting: readBoolSetting,
        readIntSetting: readIntSetting,
        normalizeEnrollmentMode: normalizeEnrollmentMode,
        validateEnrollmentState: validateEnrollmentState,
        validateSessionState: validateSessionState,
        validateTotpState: validateTotpState,
        hasTotpPending: hasTotpPending,
        isCriticalChange: isCriticalChange,
        buildApplyPlan: buildApplyPlan,
        summaryLabel: summaryLabel,
        summaryValue: summaryValue,
        recoveryHtml: recoveryHtml,
        createInitialState: createInitialState,
        openSecurity: openSecurity
    };
    if (typeof window !== 'undefined') window.BetterDeskSecurityWizard = exported;
    if (typeof module !== 'undefined' && module.exports) module.exports = exported;

    if (typeof document !== 'undefined') {
        if (typeof document.readyState === 'string' && document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', init);
        } else {
            init();
        }
    }
})();
