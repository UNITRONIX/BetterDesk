/* BetterDesk Go console — First start onboarding wizard.
 *
 * Four steps (branding, administrator account, server address & keys, basic
 * enrollment) followed by the shared summary diff step. Every read and write
 * goes through an existing server endpoint (see ENDPOINTS); the wizard adds no
 * configuration path of its own. Draft autosave, the summary step and the
 * critical-change re-auth prompt come from window.BetterDeskWizard.
 *
 * Pure helpers are exported for the Node/Jest tests: `module.exports = api`
 * when running outside a browser.
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined' ? window : {};

    var SNOOZE_KEY = 'first_start_snooze';

    var ENDPOINTS = {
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
    };

    var SUMMARY_FIELDS = [
        'branding_company_name',
        'branding_accent',
        'branding_sidebar',
        'branding_topbar',
        'branding_background',
        'branding_footer',
        '_branding_logo_state',
        'admin_totp_enabled',
        'require_totp_admins',
        'admin_password',
        'connection_mode',
        'enrollment_mode'
    ];

    var SUMMARY_LABEL_KEYS = {
        branding_company_name: 'deployment.first_start.fields.name',
        branding_accent: 'deployment.first_start.fields.color_accent',
        branding_sidebar: 'deployment.first_start.fields.color_sidebar',
        branding_topbar: 'deployment.first_start.fields.color_topbar',
        branding_background: 'deployment.first_start.fields.color_background',
        branding_footer: 'deployment.first_start.fields.footer',
        _branding_logo_state: 'deployment.first_start.fields.logo',
        admin_totp_enabled: 'deployment.first_start.account_totp',
        require_totp_admins: 'deployment.first_start.fields.require_totp_admins',
        admin_password: 'deployment.first_start.fields.admin_password',
        connection_mode: 'deployment.first_start.fields.connection_mode',
        enrollment_mode: 'deployment.first_start.steps.enrollment'
    };

    var HEX_COLOR = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/;
    var MAX_LOGO_BYTES = 256 * 1024;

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

    function normalizeColor(value) {
        return String(value == null ? '' : value).trim().toLowerCase();
    }

    function isHexColor(value) {
        var normalized = normalizeColor(value);
        if (!normalized) return true;
        return HEX_COLOR.test(normalized);
    }

    function parseLogoDataUrl(dataUrl) {
        var raw = String(dataUrl || '');
        if (raw.indexOf('data:') !== 0) return null;
        var semi = raw.indexOf(';');
        var comma = raw.indexOf(',');
        if (semi <= 5 || comma <= semi) return null;
        var mime = raw.slice(5, semi).toLowerCase();
        if (['image/png', 'image/jpeg', 'image/jpg', 'image/webp'].indexOf(mime) === -1) return null;
        if (raw.slice(semi, comma).toLowerCase().indexOf('base64') === -1) return null;
        var base64 = raw.slice(comma + 1).replace(/\s+/g, '');
        if (!base64 || !/^[A-Za-z0-9+/=]+$/.test(base64)) return null;
        var estimatedBytes = Math.floor(base64.length * 3 / 4);
        if (estimatedBytes <= 0 || estimatedBytes > MAX_LOGO_BYTES) return null;
        return { mime: mime === 'image/jpg' ? 'image/jpeg' : mime, data_base64: base64 };
    }

    function textChanged(initial, current) {
        return String(initial == null ? '' : initial).trim() !== String(current == null ? '' : current).trim();
    }

    function colorsChanged(initial, current) {
        var keys = ['branding_accent', 'branding_sidebar', 'branding_topbar', 'branding_background'];
        for (var i = 0; i < keys.length; i++) {
            if (normalizeColor(initial[keys[i]]) !== normalizeColor(current[keys[i]])) return true;
        }
        return false;
    }

    function validateBrandingState(state) {
        var fields = ['branding_accent', 'branding_sidebar', 'branding_topbar', 'branding_background'];
        for (var i = 0; i < fields.length; i++) {
            if (!isHexColor(state[fields[i]])) {
                return translate('deployment.first_start.fields.color_invalid', 'Use a hex colour such as #123456.');
            }
        }
        return '';
    }

    function hasPasswordChange(state) {
        return !!(state && String(state.admin_password || '').length > 0);
    }

    function validateAdminFields(state) {
        if (!hasPasswordChange(state)) return '';
        if (!String(state.admin_current_password || '').trim()) {
            return translate('deployment.first_start.password_required_current', 'Enter the current password to set a new one.');
        }
        if (String(state.admin_password || '').length < 8) {
            return translate('deployment.first_start.password_too_short', 'Password must be at least 8 characters.');
        }
        var confirm = state._admin_password_confirm;
        if (confirm !== undefined && String(confirm) !== String(state.admin_password)) {
            return translate('deployment.first_start.password_mismatch', 'The new passwords do not match.');
        }
        return '';
    }

    function validateServerState(state) {
        var mode = String(state.connection_mode || '');
        if (mode !== 'p2p_first' && mode !== 'relay_only') {
            return translate('deployment.first_start.field_required', '{field} is required', {
                field: translate('deployment.first_start.fields.connection_mode', 'Connection mode')
            });
        }
        return '';
    }

    function validateEnrollmentState(state) {
        var mode = String(state.enrollment_mode || '');
        if (['open', 'managed', 'locked'].indexOf(mode) === -1) {
            return translate('deployment.first_start.field_required', '{field} is required', {
                field: translate('deployment.first_start.steps.enrollment', 'Device enrollment')
            });
        }
        return '';
    }

    function isCriticalChange(initial, current) {
        if (hasPasswordChange(current)) return true;
        return Boolean(current && current.require_totp_admins) !== Boolean(initial && initial.require_totp_admins);
    }

    function buildConsoleBrandingBody(initial, current, context) {
        context = context || {};
        var originalTexts = (context.consoleBranding && context.consoleBranding.texts) || {};
        var body = {};
        var any = false;
        if (colorsChanged(initial, current)) {
            body.colors = {
                accent: normalizeColor(current.branding_accent),
                sidebar: normalizeColor(current.branding_sidebar),
                topbar: normalizeColor(current.branding_topbar),
                background: normalizeColor(current.branding_background)
            };
            any = true;
        }
        if (textChanged(initial.branding_footer, current.branding_footer)) {
            body.texts = {
                powered_by: String(originalTexts.powered_by || ''),
                login_tagline: String(originalTexts.login_tagline || ''),
                login_footer: String(current.branding_footer || '').trim()
            };
            any = true;
        }
        if (current._branding_logo_state === 'cleared' || current._branding_logo_clear === true) {
            body.clear_logo = true;
            any = true;
        } else if (current._branding_logo_data) {
            var logo = parseLogoDataUrl(current._branding_logo_data);
            if (logo) {
                body.logo = logo;
                any = true;
            }
        }
        return any ? body : null;
    }

    function buildClientBrandingBody(initial, current, context) {
        if (context && context.canEditClientBranding === false) return null;
        if (!textChanged(initial.branding_company_name, current.branding_company_name)) return null;
        return { company_name: String(current.branding_company_name || '').trim() };
    }

    function buildConnectionBody(initial, current, context) {
        if (String(initial.connection_mode || '') === String(current.connection_mode || '')) return null;
        var connection = (context && context.connection) || {};
        var body = {
            mode: String(current.connection_mode || ''),
            p2p_fallback_ms: Number.isFinite(Number(connection.p2p_fallback_ms)) ? Number(connection.p2p_fallback_ms) : 0
        };
        ['same_nat_relay', 'allow_shared_nat_initiator', 'logged_in_only_initiator', 'operator_only_outbound'].forEach(function (key) {
            if (connection[key] !== undefined) body[key] = !!connection[key];
        });
        return body;
    }

    /**
     * Builds the ordered list of write operations for "Apply settings". Every
     * operation targets an existing endpoint. Unchanged settings produce no
     * write. The completion call runs before the optional password change
     * because a password change revokes the current session.
     */
    function buildApplyPlan(initial, current, context) {
        context = context || {};
        var operations = [];

        var consoleBody = buildConsoleBrandingBody(initial, current, context);
        if (consoleBody) {
            operations.push({ id: 'console_branding', method: 'PUT', url: ENDPOINTS.consoleBranding, body: consoleBody });
        }
        var clientBody = buildClientBrandingBody(initial, current, context);
        if (clientBody) {
            operations.push({ id: 'client_branding', method: 'POST', url: ENDPOINTS.clientBranding, body: clientBody });
        }
        if (Boolean(current.require_totp_admins) !== Boolean(initial.require_totp_admins)) {
            operations.push({
                id: 'security_policy',
                method: 'PUT',
                url: ENDPOINTS.security,
                body: { require_totp_admins: !!current.require_totp_admins }
            });
        }
        var connectionBody = buildConnectionBody(initial, current, context);
        if (connectionBody) {
            operations.push({ id: 'connection', method: 'PUT', url: ENDPOINTS.connection, body: connectionBody });
        }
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

        operations.push({ id: 'complete', method: 'POST', url: ENDPOINTS.complete, body: {} });

        var password = hasPasswordChange(current);
        if (password) {
            operations.push({
                id: 'admin_password',
                method: 'POST',
                url: ENDPOINTS.accountPassword,
                body: {
                    current_password: String(current.admin_current_password || ''),
                    new_password: String(current.admin_password || '')
                }
            });
        }

        return {
            needsPasswordVerify: password,
            hasPassword: password,
            operations: operations
        };
    }

    function stripWizardQuery(search) {
        var raw = String(search || '').replace(/^\?/, '');
        if (!raw) return '';
        var kept = raw.split('&').filter(function (part) {
            if (!part) return false;
            var name = part.split('=')[0];
            return name !== 'wizard' && name !== 'auto';
        });
        return kept.length ? '?' + kept.join('&') : '';
    }

    function shouldAutoOpen(info) {
        return !!(info && info.auto_open === true && info.completed !== true);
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

    function showStepError(body, message) {
        var el = body && body.querySelector ? body.querySelector('[data-first-start-step-error]') : null;
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    }

    function inputValue(html, state) {
        return esc(state == null ? '' : state);
    }

    /* ── Context loading ────────────────────────────────────────────────── */

    function loadContext(meta) {
        var enrollmentPromise = loadJSON(ENDPOINTS.enrollment).then(function (data) {
            if (data && typeof data.mode === 'string') return { data: data, viaSettings: false };
            return null;
        }).then(function (result) {
            if (result) return result;
            return loadJSON(ENDPOINTS.enrollmentSetting).then(function (setting) {
                if (setting && typeof setting.value === 'string') {
                    return { data: { mode: setting.value }, viaSettings: true };
                }
                return { data: { mode: 'managed' }, viaSettings: false };
            });
        });

        return Promise.all([
            loadJSON(ENDPOINTS.state),
            loadJSON(ENDPOINTS.consoleBranding),
            loadJSON(ENDPOINTS.clientBranding),
            loadJSON(ENDPOINTS.account),
            loadJSON(ENDPOINTS.keys),
            loadJSON(ENDPOINTS.connection),
            loadJSON(ENDPOINTS.security),
            enrollmentPromise
        ]).then(function (results) {
            var stateData = results[0];
            var consoleRaw = results[1];
            var clientRaw = results[2];
            var accountRaw = results[3];
            var keysRaw = results[4];
            var connectionRaw = results[5];
            var securityRaw = results[6];
            var enrollmentResult = results[7] || { data: { mode: 'managed' }, viaSettings: false };

            var metaFromState = null;
            var wizards = stateData && Array.isArray(stateData.wizards) ? stateData.wizards : [];
            for (var i = 0; i < wizards.length; i++) {
                if (wizards[i] && wizards[i].id === 'first-start') { metaFromState = wizards[i]; break; }
            }
            var consoleBranding = (consoleRaw && consoleRaw.branding) || {};
            var colors = consoleBranding.colors || {};
            var texts = consoleBranding.texts || {};
            var logo = consoleBranding.logo || null;
            var clientBranding = clientRaw && typeof clientRaw === 'object' ? clientRaw : null;
            var account = accountRaw && typeof accountRaw === 'object' ? accountRaw : {};
            var keys = keysRaw && typeof keysRaw === 'object' ? keysRaw : {};
            var connection = connectionRaw && typeof connectionRaw === 'object' ? connectionRaw : {};
            var security = securityRaw && typeof securityRaw === 'object' ? securityRaw : {};
            var enrollment = enrollmentResult.data || { mode: 'managed' };

            var initial = {
                branding_company_name: clientBranding ? String(clientBranding.company_name || '') : '',
                branding_accent: String(colors.accent || ''),
                branding_sidebar: String(colors.sidebar || ''),
                branding_topbar: String(colors.topbar || ''),
                branding_background: String(colors.background || ''),
                branding_footer: String(texts.login_footer || ''),
                admin_totp_enabled: !!account.totp_enabled,
                require_totp_admins: !!security.require_totp_admins,
                admin_password: '',
                admin_current_password: '',
                connection_mode: connection.mode === 'relay_only' ? 'relay_only' : 'p2p_first',
                enrollment_mode: ['open', 'managed', 'locked'].indexOf(enrollment.mode) !== -1 ? enrollment.mode : 'managed',
                _admin_password_confirm: '',
                _branding_logo_state: '',
                _branding_logo_data: '',
                _branding_logo_clear: false
            };

            return {
                meta: Object.assign({}, metaFromState || {}, meta || {}),
                stateData: stateData || {},
                initial: initial,
                consoleBranding: { colors: colors, texts: texts, logoUrl: logo && logo.url ? String(logo.url) : '' },
                clientBranding: clientBranding,
                canEditClientBranding: !!clientBranding,
                account: account,
                keys: keys,
                connection: connection,
                security: security,
                enrollmentViaSettings: enrollmentResult.viaSettings === true
            };
        });
    }

    /* ── Steps ──────────────────────────────────────────────────────────── */

    function logoPreviewHtml(state, ctx) {
        if (state._branding_logo_data) {
            return '<img src="' + esc(state._branding_logo_data) + '" alt="">';
        }
        if (state._branding_logo_state === 'cleared') {
            return '<span>—</span>';
        }
        if (ctx.consoleBranding && ctx.consoleBranding.logoUrl) {
            return '<img src="' + esc(ctx.consoleBranding.logoUrl) + '" alt="">';
        }
        return '<span>—</span>';
    }

    function colorFieldHtml(state, name, labelKey, fallback) {
        return '<div class="form-group">' +
            '<label class="form-label" for="fs-' + esc(name) + '">' + esc(translate(labelKey, fallback)) + '</label>' +
            '<input class="form-input" id="fs-' + esc(name) + '" name="' + esc(name) + '" type="text" maxlength="7" placeholder="#123456" value="' + inputValue(null, state[name]) + '">' +
            '</div>';
    }

    function brandingStep(ctx) {
        return {
            id: 'branding',
            title: translate('deployment.first_start.steps.branding', 'Branding'),
            render: function (state) {
                var html = '<p class="wizard-desc">' + esc(translate('deployment.first_start.branding_desc',
                    'Set the name, logo, console colours and footer shown to operators and clients.')) + '</p>';
                html += '<div class="wizard-fields">';
                if (ctx.canEditClientBranding) {
                    html += '<div class="form-group">' +
                        '<label class="form-label" for="fs-company-name">' + esc(translate('deployment.first_start.fields.name', 'Display name')) + '</label>' +
                        '<input class="form-input" id="fs-company-name" name="branding_company_name" type="text" maxlength="256" value="' + inputValue(null, state.branding_company_name) + '">' +
                        '</div>';
                }
                html += '<div class="form-group">' +
                    '<span class="form-label">' + esc(translate('deployment.first_start.fields.logo', 'Logo')) + '</span>' +
                    '<div class="first-start-logo-row">' +
                    '<div class="first-start-logo-preview" data-first-start-logo-preview>' + logoPreviewHtml(state, ctx) + '</div>' +
                    '<div class="wizard-inline-actions">' +
                    '<input class="form-input" id="fs-logo-file" name="_branding_logo_file" type="file" accept="image/png,image/jpeg,image/webp">' +
                    '<button type="button" class="btn btn-ghost btn-sm" data-first-start-logo-clear>' + esc(translate('deployment.first_start.fields.logo_remove', 'Remove logo')) + '</button>' +
                    '</div></div>' +
                    '</div>';
                html += '<div class="form-group">' +
                    '<span class="form-label">' + esc(translate('deployment.first_start.fields.colors', 'Console colours')) + '</span>' +
                    '<div class="first-start-color-grid">' +
                    colorFieldHtml(state, 'branding_accent', 'deployment.first_start.fields.color_accent', 'Accent') +
                    colorFieldHtml(state, 'branding_sidebar', 'deployment.first_start.fields.color_sidebar', 'Sidebar') +
                    colorFieldHtml(state, 'branding_topbar', 'deployment.first_start.fields.color_topbar', 'Top bar') +
                    colorFieldHtml(state, 'branding_background', 'deployment.first_start.fields.color_background', 'Background') +
                    '</div>' +
                    '</div>';
                html += '<div class="form-group">' +
                    '<label class="form-label" for="fs-footer">' + esc(translate('deployment.first_start.fields.footer', 'Footer text')) + '</label>' +
                    '<input class="form-input" id="fs-footer" name="branding_footer" type="text" maxlength="200" value="' + inputValue(null, state.branding_footer) + '">' +
                    '</div>';
                html += '</div>';
                html += '<p class="form-error first-start-step-error" data-first-start-step-error role="alert" hidden></p>';
                html += '<div class="first-start-skip">' +
                    '<button type="button" class="btn btn-ghost btn-sm" data-first-start-skip>' + esc(translate('deployment.first_start.skip', 'Skip for now')) + '</button>' +
                    '<span class="form-hint">' + esc(translate('deployment.first_start.skip_hint', 'Skipping disables the automatic prompt for your account; the card and Deployment Center item stay until you finish.')) + '</span>' +
                    '</div>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, [
                    'branding_company_name', 'branding_accent', 'branding_sidebar',
                    'branding_topbar', 'branding_background', 'branding_footer'
                ]);
                var preview = body.querySelector('[data-first-start-logo-preview]');
                var refreshPreview = function () {
                    if (preview) preview.innerHTML = logoPreviewHtml(state, ctx);
                };
                var fileInput = body.querySelector('input[name="_branding_logo_file"]');
                if (fileInput) {
                    fileInput.addEventListener('change', function () {
                        showStepError(body, '');
                        var file = fileInput.files && fileInput.files[0];
                        if (!file) return;
                        if (!/^image\/(png|jpeg|webp)$/.test(file.type) || file.size > MAX_LOGO_BYTES) {
                            showStepError(body, translate('deployment.first_start.fields.logo_invalid', 'Choose a PNG, JPEG or WebP image up to 256 KB.'));
                            fileInput.value = '';
                            return;
                        }
                        var reader = new FileReader();
                        reader.onload = function () {
                            var dataUrl = String(reader.result || '');
                            if (!parseLogoDataUrl(dataUrl)) {
                                showStepError(body, translate('deployment.first_start.fields.logo_invalid', 'Choose a PNG, JPEG or WebP image up to 256 KB.'));
                                return;
                            }
                            state._branding_logo_data = dataUrl;
                            state._branding_logo_clear = false;
                            state._branding_logo_state = 'new';
                            refreshPreview();
                            if (wizard && typeof wizard.updateSummary === 'function') wizard.updateSummary();
                        };
                        reader.onerror = function () {
                            showStepError(body, translate('deployment.first_start.fields.logo_invalid', 'Choose a PNG, JPEG or WebP image up to 256 KB.'));
                        };
                        reader.readAsDataURL(file);
                    });
                }
                var clearBtn = body.querySelector('[data-first-start-logo-clear]');
                if (clearBtn) {
                    clearBtn.addEventListener('click', function () {
                        state._branding_logo_data = '';
                        state._branding_logo_clear = true;
                        state._branding_logo_state = 'cleared';
                        refreshPreview();
                        if (wizard && typeof wizard.updateSummary === 'function') wizard.updateSummary();
                    });
                }
                var skipBtn = body.querySelector('[data-first-start-skip]');
                if (skipBtn) {
                    skipBtn.addEventListener('click', function () {
                        skipFirstStart(wizard, ctx);
                    });
                }
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, [
                    'branding_company_name', 'branding_accent', 'branding_sidebar',
                    'branding_topbar', 'branding_background', 'branding_footer'
                ]);
            },
            validate: function (state) {
                return validateBrandingState(state);
            }
        };
    }

    function adminStep(ctx) {
        return {
            id: 'admin',
            title: translate('deployment.first_start.steps.admin', 'Administrator account'),
            render: function (state) {
                var account = ctx.account || {};
                var totpEnabled = state.admin_totp_enabled === true;
                var canChange = account.can_change_password !== false;
                var html = '<p class="wizard-desc">' + esc(translate('deployment.first_start.admin_desc',
                    'Review your administrator account, change the starting password if needed and optionally enable two-factor authentication.')) + '</p>';
                html += '<div class="first-start-status"><div class="summary-list">' +
                    '<div class="summary-list-item"><span class="summary-list-label">' + esc(translate('deployment.first_start.account_username', 'Account')) + '</span>' +
                    '<span class="summary-list-value">' + esc(account.username || '—') + '</span></div>' +
                    '<div class="summary-list-item"><span class="summary-list-label">' + esc(translate('deployment.first_start.account_role', 'Role')) + '</span>' +
                    '<span class="summary-list-value">' + esc(account.role || '—') + '</span></div>' +
                    '<div class="summary-list-item"><span class="summary-list-label">' + esc(translate('deployment.first_start.account_totp', 'Authenticator')) + '</span>' +
                    '<span class="summary-list-value" data-first-start-totp-badge>' + esc(totpEnabled
                        ? translate('deployment.first_start.account_totp_enabled', 'Enabled')
                        : translate('deployment.first_start.account_totp_disabled', 'Not enabled')) + '</span></div>' +
                    '<div class="summary-list-item"><span class="summary-list-label">' + esc(translate('deployment.first_start.account_recovery', 'Recovery codes')) + '</span>' +
                    '<span class="summary-list-value">' + esc(account.has_recovery_codes
                        ? translate('deployment.first_start.account_recovery_yes', 'Generated')
                        : translate('deployment.first_start.account_recovery_no', 'Not generated')) + '</span></div>' +
                    '</div></div>';

                if (canChange) {
                    html += '<div class="first-start-section">' +
                        '<h3 class="first-start-section-title">' + esc(translate('deployment.first_start.password_section', 'Change password')) + '</h3>' +
                        '<div class="wizard-fields">' +
                        '<div class="form-group"><label class="form-label" for="fs-current-password">' + esc(translate('deployment.first_start.fields.admin_current_password', 'Current password')) + '</label>' +
                        '<input class="form-input" id="fs-current-password" name="admin_current_password" type="password" autocomplete="current-password"></div>' +
                        '<div class="form-group"><label class="form-label" for="fs-new-password">' + esc(translate('deployment.first_start.fields.admin_password', 'New password')) + '</label>' +
                        '<input class="form-input" id="fs-new-password" name="admin_password" type="password" autocomplete="new-password"></div>' +
                        '<div class="form-group"><label class="form-label" for="fs-confirm-password">' + esc(translate('deployment.first_start.fields.admin_password_confirm', 'Confirm new password')) + '</label>' +
                        '<input class="form-input" id="fs-confirm-password" name="_admin_password_confirm" type="password" autocomplete="new-password"></div>' +
                        '</div>' +
                        '<p class="form-hint">' + esc(translate('deployment.first_start.password_hint', 'Leave empty to keep the current password. Changing the password signs you out after applying.')) + '</p>' +
                        '</div>';
                } else {
                    html += '<p class="form-hint">' + esc(translate('deployment.first_start.password_unavailable', 'This account signs in through an external provider; change the password with that provider.')) + '</p>';
                }

                html += '<div class="first-start-section">' +
                    '<h3 class="first-start-section-title">' + esc(translate('deployment.first_start.totp_section', 'Two-factor authentication (TOTP)')) + '</h3>';
                if (totpEnabled) {
                    html += '<p class="form-hint">' + esc(translate('deployment.first_start.totp_enabled_note', 'Two-factor authentication is enabled for this account.')) + '</p>';
                } else {
                    html += '<div class="wizard-inline-actions">' +
                        '<button type="button" class="btn btn-secondary btn-sm" data-first-start-totp-setup>' + esc(translate('deployment.first_start.totp_setup', 'Set up authenticator')) + '</button>' +
                        '</div>' +
                        '<div class="first-start-totp" data-first-start-totp-host hidden></div>';
                }
                html += '<p class="form-error first-start-step-error" data-first-start-totp-message role="alert" hidden></p>';
                html += '</div>';

                html += '<div class="first-start-section">' +
                    '<label class="form-check"><input type="checkbox" name="require_totp_admins"' + (state.require_totp_admins ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('deployment.first_start.fields.require_totp_admins', 'Require two-factor authentication for all administrators')) + '</span></label>' +
                    '</div>';
                html += '<p class="form-error first-start-step-error" data-first-start-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['admin_current_password', 'admin_password', 'require_totp_admins']);
                var messageEl = body.querySelector('[data-first-start-totp-message]');
                var setMessage = function (message, isOk) {
                    if (!messageEl) return;
                    messageEl.textContent = message || '';
                    messageEl.hidden = !message;
                    if (messageEl.classList) {
                        messageEl.classList.toggle('is-ok', !!isOk);
                        messageEl.classList.toggle('wizard-test-result', !!isOk);
                    }
                };
                var setupBtn = body.querySelector('[data-first-start-totp-setup]');
                var totpHost = body.querySelector('[data-first-start-totp-host]');
                var enableHandler = function () {
                    var codeInput = totpHost ? totpHost.querySelector('[data-first-start-totp-code]') : null;
                    var code = codeInput ? String(codeInput.value || '').trim() : '';
                    if (!code) {
                        setMessage(translate('wizard.error_required', 'This field is required.'));
                        if (codeInput) codeInput.focus();
                        return;
                    }
                    setMessage('');
                    var enableBtn = totpHost.querySelector('[data-first-start-totp-enable]');
                    if (enableBtn) enableBtn.disabled = true;
                    requestJSON(ENDPOINTS.totpEnable, { method: 'POST', body: { code: code } }).then(function (data) {
                        state.admin_totp_enabled = true;
                        var badge = body.querySelector('[data-first-start-totp-badge]');
                        if (badge) badge.textContent = translate('deployment.first_start.account_totp_enabled', 'Enabled');
                        if (setupBtn) setupBtn.hidden = true;
                        var codes = data && Array.isArray(data.recovery_codes) ? data.recovery_codes : [];
                        var html = '<p class="wizard-test-result is-ok">' + esc(translate('deployment.first_start.totp_enabled_note', 'Two-factor authentication is enabled for this account.')) + '</p>';
                        if (codes.length) {
                            html += '<p class="form-hint">' + esc(translate('deployment.first_start.totp_recovery_hint', 'Save these recovery codes somewhere safe. They are shown only once.')) + '</p>' +
                                '<pre class="first-start-recovery" data-first-start-recovery-codes>' + esc(codes.join('\n')) + '</pre>';
                        }
                        if (totpHost) totpHost.innerHTML = html;
                        if (wizard && typeof wizard.updateSummary === 'function') wizard.updateSummary();
                        if (wizard && wizard.autosaver) wizard.autosaver.schedule(wizard.state);
                    }).catch(function (err) {
                        if (enableBtn) enableBtn.disabled = false;
                        setMessage((err && err.message) ? err.message : translate('deployment.first_start.totp_failed', 'Could not verify the code.'));
                    });
                };
                if (setupBtn && totpHost) {
                    setupBtn.addEventListener('click', function () {
                        setupBtn.disabled = true;
                        setMessage('');
                        requestJSON(ENDPOINTS.totpSetup, { method: 'POST', body: {} }).then(function (data) {
                            var setup = data || {};
                            totpHost.hidden = false;
                            totpHost.innerHTML =
                                '<div class="form-group"><span class="form-label">' + esc(translate('deployment.first_start.totp_secret', 'Secret key')) + '</span>' +
                                '<code class="first-start-totp-code" data-first-start-totp-secret>' + esc(setup.secret || '') + '</code></div>' +
                                '<div class="form-group"><span class="form-label">' + esc(translate('deployment.first_start.totp_uri', 'Authenticator link')) + '</span>' +
                                '<code class="first-start-totp-code" data-first-start-totp-uri>' + esc(setup.uri || '') + '</code></div>' +
                                '<div class="form-group"><label class="form-label" for="fs-totp-code">' + esc(translate('deployment.first_start.totp_code', '6-digit code')) + '</label>' +
                                '<input class="form-input" id="fs-totp-code" data-first-start-totp-code type="text" inputmode="numeric" autocomplete="one-time-code"></div>' +
                                '<div class="wizard-inline-actions"><button type="button" class="btn btn-primary btn-sm" data-first-start-totp-enable>' + esc(translate('deployment.first_start.totp_enable', 'Verify and enable')) + '</button></div>';
                            var enableBtn = totpHost.querySelector('[data-first-start-totp-enable]');
                            if (enableBtn) enableBtn.addEventListener('click', enableHandler);
                        }).catch(function (err) {
                            setMessage((err && err.message) ? err.message : translate('deployment.first_start.totp_failed', 'Could not start the authenticator setup.'));
                        }).then(function () {
                            setupBtn.disabled = false;
                        });
                    });
                }
            },
            onEnter: function (body, wizard, state) {
                state.admin_password = '';
                state.admin_current_password = '';
                state._admin_password_confirm = '';
                if (wizard && typeof wizard.updateSummary === 'function') wizard.updateSummary();
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, ['admin_current_password', 'admin_password', 'require_totp_admins']);
                var confirm = body.querySelector('[name="_admin_password_confirm"]');
                state._admin_password_confirm = confirm ? confirm.value : '';
            },
            validate: function (state) {
                return validateAdminFields(state);
            }
        };
    }

    function serverStep(ctx) {
        return {
            id: 'server',
            title: translate('deployment.first_start.steps.server', 'Server address & keys'),
            render: function (state) {
                var clientConfig = (ctx.keys && ctx.keys.client_config) || {};
                var publicKey = ctx.keys && ctx.keys.public_key ? String(ctx.keys.public_key) : '';
                var row = function (labelKey, fallback, value) {
                    return '<div class="summary-list-item"><span class="summary-list-label">' + esc(translate(labelKey, fallback)) + '</span>' +
                        '<span class="summary-list-value">' + esc(value || '—') + '</span></div>';
                };
                var html = '<p class="wizard-desc">' + esc(translate('deployment.first_start.server_desc',
                    'Clients use these addresses and the public key to reach this server. Share the configuration link or QR code.')) + '</p>';
                html += '<div class="first-start-summary-grid">' +
                    '<div class="summary-list">' +
                    row('deployment.first_start.server_address', 'Client address', clientConfig.host || '') +
                    row('deployment.first_start.server_relay', 'Relay server', clientConfig.relay_server || '') +
                    row('deployment.first_start.server_api', 'API address', clientConfig.api_url || '') +
                    '</div>' +
                    '<div class="first-start-qr">' +
                    '<img src="' + esc(ENDPOINTS.keysQr) + '" width="160" height="160" alt="' + esc(translate('deployment.first_start.server_qr_alt', 'Server configuration QR code')) + '">' +
                    '<div class="wizard-inline-actions">' +
                    '<a class="btn btn-ghost btn-sm" href="' + esc(ENDPOINTS.keysQr) + '" download="betterdesk-rustdesk-config.png">' + esc(translate('deployment.first_start.server_qr_download', 'Download PNG')) + '</a>' +
                    '<a class="btn btn-ghost btn-sm" href="/keys">' + esc(translate('nav.keys', 'Server keys')) + '</a>' +
                    '</div>' +
                    '</div>' +
                    '</div>';
                html += '<div class="form-group">' +
                    '<span class="form-label">' + esc(translate('deployment.first_start.server_key', 'Public key')) + '</span>' +
                    '<code class="first-start-totp-code" data-first-start-public-key>' + esc(publicKey || '—') + '</code>' +
                    '</div>';
                html += '<p class="form-hint">' + esc(translate('deployment.first_start.server_address_hint',
                    'The public address is derived from the server environment (PUBLIC_SERVER_ID, PUBLIC_API_URL) or the request host. Change public endpoints in the host configuration or the managed-instance wizard.')) + '</p>';
                html += '<div class="wizard-fields">' +
                    '<div class="form-group">' +
                    '<label class="form-label" for="fs-connection-mode">' + esc(translate('deployment.first_start.fields.connection_mode', 'Connection mode')) + '</label>' +
                    '<select class="form-select" id="fs-connection-mode" name="connection_mode">' +
                    '<option value="p2p_first"' + (state.connection_mode === 'p2p_first' ? ' selected' : '') + '>' + esc(translate('deployment.first_start.connection_p2p', 'Direct P2P with relay fallback')) + '</option>' +
                    '<option value="relay_only"' + (state.connection_mode === 'relay_only' ? ' selected' : '') + '>' + esc(translate('deployment.first_start.connection_relay', 'Relay only')) + '</option>' +
                    '</select>' +
                    '</div>' +
                    '</div>';
                html += '<p class="form-error first-start-step-error" data-first-start-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['connection_mode']);
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, ['connection_mode']);
            },
            validate: function (state) {
                return validateServerState(state);
            }
        };
    }

    function enrollmentStep() {
        return {
            id: 'enrollment',
            title: translate('deployment.first_start.steps.enrollment', 'Device enrollment'),
            render: function (state) {
                var options = [
                    { value: 'managed', title: translate('deployment.first_start.enrollment_managed_title', 'Approval required'), desc: translate('deployment.first_start.enrollment_managed_desc', 'New devices wait for operator approval before they can connect.') },
                    { value: 'open', title: translate('deployment.first_start.enrollment_open_title', 'Open registration'), desc: translate('deployment.first_start.enrollment_open_desc', 'Any client that knows the address can register immediately.') },
                    { value: 'locked', title: translate('deployment.first_start.enrollment_locked_title', 'Token required'), desc: translate('deployment.first_start.enrollment_locked_desc', 'Only devices with a valid enrollment token can register.') }
                ];
                var html = '<p class="wizard-desc">' + esc(translate('deployment.first_start.enrollment_desc',
                    'Choose how new devices may join this server. You can change this later in Settings.')) + '</p>';
                html += '<div class="choice-card-grid">' + options.map(function (opt) {
                    var checked = state.enrollment_mode === opt.value;
                    return '<label class="choice-card' + (checked ? ' is-selected' : '') + '">' +
                        '<input type="radio" name="enrollment_mode" value="' + esc(opt.value) + '"' + (checked ? ' checked' : '') + '>' +
                        '<span class="choice-card-body">' +
                        '<span class="choice-card-title">' + esc(opt.title) + '</span>' +
                        '<span class="choice-card-desc">' + esc(opt.desc) + '</span>' +
                        '</span></label>';
                }).join('') + '</div>';
                html += '<p class="form-error first-start-step-error" data-first-start-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['enrollment_mode']);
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
                collectStandardInputs(body, state, ['enrollment_mode']);
            },
            validate: function (state) {
                return validateEnrollmentState(state);
            }
        };
    }

    /* ── Summary labels / values ────────────────────────────────────────── */

    function summaryLabel(key) {
        var labelKey = SUMMARY_LABEL_KEYS[key];
        if (labelKey) {
            return translate(labelKey, key);
        }
        return key;
    }

    function summaryValue(value, spec) {
        var key = spec && spec.key;
        if (key === 'require_totp_admins' || key === 'admin_totp_enabled') {
            return value === true
                ? translate('deployment.first_start.yes', 'Yes')
                : translate('deployment.first_start.no', 'No');
        }
        if (key === 'connection_mode') {
            if (value === 'relay_only') return translate('deployment.first_start.connection_relay', 'Relay only');
            if (value === 'p2p_first') return translate('deployment.first_start.connection_p2p', 'Direct P2P with relay fallback');
        }
        if (key === 'enrollment_mode') {
            if (value === 'open') return translate('deployment.first_start.enrollment_open_title', 'Open registration');
            if (value === 'managed') return translate('deployment.first_start.enrollment_managed_title', 'Approval required');
            if (value === 'locked') return translate('deployment.first_start.enrollment_locked_title', 'Token required');
        }
        if (key === '_branding_logo_state') {
            if (value === 'new') return translate('deployment.first_start.logo_updated', 'Updated');
            if (value === 'cleared') return translate('deployment.first_start.logo_removed', 'Removed');
        }        return value === undefined || value === null ? '' : String(value);
    }

    /* ── Apply / skip ───────────────────────────────────────────────────── */

    function applyFirstStart(ctx, state, wizard) {
        var plan = buildApplyPlan(ctx.initial, state, ctx);
        var chain = Promise.resolve();
        if (plan.needsPasswordVerify) {
            chain = chain.then(function () {
                if (!String(state.admin_current_password || '').trim()) {
                    throw new Error(translate('deployment.first_start.password_required_current', 'Enter the current password to set a new one.'));
                }
                return requestJSON(ENDPOINTS.reauth, {
                    method: 'POST',
                    body: { password: state.admin_current_password }
                }).catch(function () {
                    throw new Error(translate('deployment.first_start.password_wrong', 'The current password is incorrect.'));
                });
            });
        }
        plan.operations.forEach(function (op) {
            chain = chain.then(function () {
                return requestJSON(op.url, { method: op.method, body: op.body });
            });
        });
        return chain.then(function () {
            var doneText = plan.hasPassword
                ? translate('deployment.first_start.done_password_text', 'Settings saved. You were signed out after the password change; sign in with the new password.')
                : translate('wizard.done_text', 'Settings applied.');
            return {
                doneTitle: translate('wizard.done_title', 'Done'),
                doneText: doneText
            };
        });
    }

    function reloadPage() {
        if (rootWindow.location && typeof rootWindow.location.reload === 'function') {
            rootWindow.location.reload();
        }
    }

    function skipFirstStart(wizard, ctx) {
        if (wizard && wizard.busy) return Promise.resolve(false);
        return requestJSON(ENDPOINTS.snoozeAck, { method: 'POST', body: {} }).then(function () {
            if (rootWindow.BetterDesk && rootWindow.BetterDesk.firstStart) {
                rootWindow.BetterDesk.firstStart.auto_open = false;
                rootWindow.BetterDesk.firstStart.snoozed = true;
            }
            if (wizard) {
                if (wizard.autosaver && typeof wizard.autosaver.destroy === 'function') wizard.autosaver.destroy();
                wizard.dirty = false;
                if (typeof wizard._requestClose === 'function') wizard._requestClose('skip');
                else if (typeof wizard.close === 'function') wizard.close('skip');
            }
            if (rootWindow.location) {
                var currentSearch = rootWindow.location.search || '';
                var stripped = stripWizardQuery(currentSearch);
                if (stripped !== currentSearch && rootWindow.history && typeof rootWindow.history.replaceState === 'function') {
                    try {
                        rootWindow.history.replaceState(null, '', (rootWindow.location.pathname || '/') + stripped);
                    } catch (_) { /* history may be blocked in embeds */ }
                }
            }
            reloadPage();
            return true;
        }).catch(function (err) {
            if (wizard && typeof wizard.showError === 'function') {
                wizard.showError((err && err.message) ? err.message : String(err));
            }
            return false;
        });
    }

    /* ── Modal wiring ───────────────────────────────────────────────────── */

    function buildModalConfig(ctx) {
        var meta = ctx.meta || {};
        var titleKey = meta.title_key || 'deployment.wizards.first_start.title';
        return {
            title: translate(titleKey, translate('deployment.wizards.first_start.title', 'First start')),
            wizardId: 'first-start',
            initialState: ctx.initial,
            secretFields: ['admin_password', 'admin_current_password'],
            steps: [
                brandingStep(ctx),
                adminStep(ctx),
                serverStep(ctx),
                enrollmentStep(ctx)
            ],
            summaryFields: SUMMARY_FIELDS,
            summaryStep: {
                description: translate('wizard.review_changes', 'Review the changes before applying them.'),
                editLabel: translate('deployment.first_start.summary_edit', 'Edit'),
                sectionEmptyLabel: translate('deployment.first_start.summary_section_empty', 'No changes in this section.'),
                sections: [
                    {
                        stepId: 'branding',
                        title: translate('deployment.first_start.steps.branding', 'Branding'),
                        fields: ['branding_company_name', 'branding_accent', 'branding_sidebar', 'branding_topbar', 'branding_background', 'branding_footer', '_branding_logo_state']
                    },
                    {
                        stepId: 'admin',
                        title: translate('deployment.first_start.steps.admin', 'Administrator account'),
                        fields: ['admin_totp_enabled', 'require_totp_admins', 'admin_password']
                    },
                    {
                        stepId: 'server',
                        title: translate('deployment.first_start.steps.server', 'Server address & keys'),
                        fields: ['connection_mode']
                    },
                    {
                        stepId: 'enrollment',
                        title: translate('deployment.first_start.steps.enrollment', 'Device enrollment'),
                        fields: ['enrollment_mode']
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
            apply: function (state, wizard) {
                return applyFirstStart(ctx, state, wizard);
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

    function openFirstStart(meta) {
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
        dep.registerWizard('first-start', function (meta) {
            return openFirstStart(meta).catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('first-start wizard:', err);
            });
        });
    }

    function bindCardOpeners() {
        if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
        document.addEventListener('click', function (event) {
            var target = event.target;
            if (!target || typeof target.closest !== 'function') return;
            var trigger = target.closest('[data-first-start-open]');
            if (!trigger) return;
            event.preventDefault();
            openFirstStart().catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('first-start wizard:', err);
            });
        });
    }

    function maybeAutoOpen() {
        if (typeof document === 'undefined' || typeof document.getElementById !== 'function') return;
        var card = document.getElementById('first-start-card');
        if (!card) return;
        var info = rootWindow.BetterDesk && rootWindow.BetterDesk.firstStart;
        if (!shouldAutoOpen(info)) return;
        if (typeof document.querySelector === 'function' && document.querySelector('.wizard-overlay')) return;
        openFirstStart().catch(function (err) {
            if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('first-start auto-open:', err);
        });
    }

    function init() {
        if (typeof document === 'undefined') return;
        registerOpener();
        bindCardOpeners();
        maybeAutoOpen();
    }

    var exported = {
        ENDPOINTS: ENDPOINTS,
        SUMMARY_FIELDS: SUMMARY_FIELDS,
        SNOOZE_KEY: SNOOZE_KEY,
        normalizeColor: normalizeColor,
        isHexColor: isHexColor,
        parseLogoDataUrl: parseLogoDataUrl,
        validateBrandingState: validateBrandingState,
        validateAdminFields: validateAdminFields,
        validateServerState: validateServerState,
        validateEnrollmentState: validateEnrollmentState,
        hasPasswordChange: hasPasswordChange,
        isCriticalChange: isCriticalChange,
        buildConsoleBrandingBody: buildConsoleBrandingBody,
        buildClientBrandingBody: buildClientBrandingBody,
        buildConnectionBody: buildConnectionBody,
        buildApplyPlan: buildApplyPlan,
        stripWizardQuery: stripWizardQuery,
        shouldAutoOpen: shouldAutoOpen,
        summaryLabel: summaryLabel,
        summaryValue: summaryValue,
        openFirstStart: openFirstStart
    };
    if (typeof window !== 'undefined') window.BetterDeskFirstStart = exported;
    if (typeof module !== 'undefined' && module.exports) module.exports = exported;

    if (typeof document !== 'undefined') {
        if (typeof document.readyState === 'string' && document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', init);
        } else {
            init();
        }
    }
})();
