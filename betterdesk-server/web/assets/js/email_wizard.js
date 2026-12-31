/* BetterDesk Go console — Email & notifications wizard (Deployment Center).
 *
 * Steps: notifications (enable/disable delivery, alert recipient) and SMTP
 * server (host, port, connection security mode, username/password/from, test
 * e-mail), followed by the shared summary diff step. Every read and write goes
 * through an existing server endpoint (see ENDPOINTS); the wizard adds no
 * configuration path of its own. The SMTP password never reaches the draft
 * table: the server schema marks smtp_password secret and the client autosaver
 * strips it, while an empty or masked value keeps the stored secret.
 *
 * Pure helpers are exported for the Node/Jest tests: `module.exports = api`
 * when running outside a browser.
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined' ? window : {};

    var ENDPOINTS = {
        state: '/api/panel/deployment/state',
        draft: '/api/panel/deployment/wizards/email/draft',
        complete: '/api/panel/deployment/wizards/email/complete',
        reauth: '/api/panel/session/reauth',
        mail: '/api/panel/settings/mail',
        mailTest: '/api/panel/settings/mail/test'
    };

    var SUMMARY_FIELDS = [
        'smtp_enabled',
        'smtp_host',
        'smtp_port',
        'smtp_security',
        'smtp_username',
        'smtp_password',
        'smtp_from',
        'smtp_alert_email',
        'smtp_tls_verify'
    ];

    var SUMMARY_LABEL_KEYS = {
        smtp_enabled: 'wizard.email.enabled',
        smtp_host: 'settings.email.smtp_host',
        smtp_port: 'settings.email.smtp_port',
        smtp_security: 'wizard.email.security',
        smtp_username: 'settings.email.smtp_user',
        smtp_password: 'settings.email.smtp_pass',
        smtp_from: 'settings.email.smtp_from',
        smtp_alert_email: 'settings.email.alert_email',
        smtp_tls_verify: 'wizard.email.tls_verify'
    };

    var SECURITY_MODES = ['none', 'starttls', 'tls'];
    var MIN_PORT = 1;
    var MAX_PORT = 65535;
    var PASSWORD_MASKS = ['\u2022\u2022\u2022\u2022\u2022\u2022\u2022\u2022', '********'];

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

    function isMaskedSecret(value) {
        var text = String(value == null ? '' : value).trim();
        return PASSWORD_MASKS.indexOf(text) !== -1;
    }

    function normalizeSecurityMode(value, fallback) {
        var mode = String(value == null ? '' : value).trim().toLowerCase();
        if (SECURITY_MODES.indexOf(mode) !== -1) return mode;
        return fallback || 'starttls';
    }

    function securityFromMailView(view) {
        var mode = String(view && view.security != null ? view.security : '').trim().toLowerCase();
        if (SECURITY_MODES.indexOf(mode) !== -1) return mode;
        return view && view.secure ? 'tls' : 'starttls';
    }

    function parsePortInput(raw) {
        var text = String(raw == null ? '' : raw).trim();
        if (!/^\d+$/.test(text)) return NaN;
        var parsed = Number(text);
        return Number.isInteger(parsed) ? parsed : NaN;
    }

    function validPort(value) {
        var parsed = Number(value);
        return Number.isInteger(parsed) && parsed >= MIN_PORT && parsed <= MAX_PORT;
    }

    function isValidFromAddress(value) {
        var text = String(value == null ? '' : value).trim();
        if (!text) return false;
        var angle = /<([^<>]+)>$/.exec(text);
        var address = angle ? angle[1].trim() : text;
        return /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(address);
    }

    function trimText(value) {
        return String(value == null ? '' : value).trim();
    }

    function effectivePassword(state) {
        var raw = state && state.smtp_password != null ? String(state.smtp_password) : '';
        if (!raw.trim()) return '';
        if (isMaskedSecret(raw)) return '';
        return raw;
    }

    function hasStoredPassword(initial, state) {
        if (state && state._has_password) return true;
        if (initial && initial._has_password) return true;
        return false;
    }

    function createInitialState(view) {
        view = view || {};
        var port = Number(view.port);
        if (!Number.isInteger(port) || port < MIN_PORT || port > MAX_PORT) port = 587;
        return {
            smtp_enabled: !!view.enabled,
            smtp_host: trimText(view.host),
            smtp_port: port,
            smtp_security: securityFromMailView(view),
            smtp_username: trimText(view.username),
            smtp_password: '',
            smtp_from: trimText(view.from),
            smtp_alert_email: trimText(view.alert_email),
            smtp_tls_verify: view.tls_verify !== false,
            _has_password: !!view.has_password,
            _configured: !!view.configured,
            _test_to: ''
        };
    }

    function mailConfigChanged(initial, current) {
        initial = initial || {};
        current = current || {};
        if (Boolean(initial.smtp_enabled) !== Boolean(current.smtp_enabled)) return true;
        if (trimText(initial.smtp_host) !== trimText(current.smtp_host)) return true;
        if (Number(initial.smtp_port) !== Number(current.smtp_port)) return true;
        if (normalizeSecurityMode(initial.smtp_security, 'starttls') !== normalizeSecurityMode(current.smtp_security, 'starttls')) return true;
        if (trimText(initial.smtp_username) !== trimText(current.smtp_username)) return true;
        if (effectivePassword(initial) !== effectivePassword(current)) return true;
        if (trimText(initial.smtp_from) !== trimText(current.smtp_from)) return true;
        if (trimText(initial.smtp_alert_email) !== trimText(current.smtp_alert_email)) return true;
        if ((initial.smtp_tls_verify !== false) !== (current.smtp_tls_verify !== false)) return true;
        return false;
    }

    function isCriticalChange(initial, current) {
        return mailConfigChanged(initial, current);
    }

    function buildMailPayload(state) {
        state = state || {};
        var security = normalizeSecurityMode(state.smtp_security, 'starttls');
        var port = Number(state.smtp_port);
        return {
            enabled: !!state.smtp_enabled,
            host: trimText(state.smtp_host),
            port: validPort(port) ? port : 0,
            username: trimText(state.smtp_username),
            // Empty or masked input keeps the stored secret server-side.
            password: effectivePassword(state),
            from: trimText(state.smtp_from),
            alert_email: trimText(state.smtp_alert_email),
            secure: security === 'tls',
            security: security,
            tls_verify: state.smtp_tls_verify !== false
        };
    }

    function validateState(state, initial) {
        state = state || {};
        if (!validPort(state.smtp_port)) {
            return translate('wizard.email.error_port', 'Enter a whole number between 1 and 65535.');
        }
        var mode = String(state.smtp_security == null ? '' : state.smtp_security).trim().toLowerCase();
        if (SECURITY_MODES.indexOf(mode) === -1) {
            return translate('wizard.email.error_security', 'Choose a connection security mode.');
        }
        if (state.smtp_enabled) {
            if (!trimText(state.smtp_host)) {
                return translate('wizard.email.error_host', 'Enter the SMTP server address.');
            }
            if (!isValidFromAddress(state.smtp_from)) {
                return translate('wizard.email.error_from', 'Enter a valid sender address.');
            }
            if (trimText(state.smtp_username) && !effectivePassword(state) && !hasStoredPassword(initial, state)) {
                return translate('wizard.email.error_password', 'Enter the SMTP password when a username is set.');
            }
        }
        return '';
    }

    function validateForTest(state, initial) {
        state = state || {};
        if (!state.smtp_enabled) {
            return translate('wizard.email.test_disabled', 'Enable email delivery and fill in the server details before sending a test message.');
        }
        return validateState(state, initial);
    }

    /**
     * Ordered operations for "Apply settings". The SMTP write uses the
     * existing panel mail endpoint; completion clears the draft only after the
     * write succeeded. Unchanged settings produce no write.
     */
    function buildApplyPlan(initial, current) {
        var operations = [];
        if (mailConfigChanged(initial, current)) {
            operations.push({
                id: 'mail_smtp',
                method: 'PUT',
                url: ENDPOINTS.mail,
                body: buildMailPayload(current)
            });
        }
        operations.push({ id: 'complete', method: 'POST', url: ENDPOINTS.complete, body: {} });
        return { operations: operations };
    }

    /**
     * Ordered operations for "Send test email". The test endpoint delivers
     * through the stored configuration, so unsaved SMTP changes are written
     * first through the same existing endpoint.
     */
    function buildTestPlan(initial, current, recipient) {
        var operations = [];
        if (mailConfigChanged(initial, current)) {
            operations.push({
                id: 'mail_smtp',
                method: 'PUT',
                url: ENDPOINTS.mail,
                body: buildMailPayload(current)
            });
        }
        operations.push({
            id: 'mail_test',
            method: 'POST',
            url: ENDPOINTS.mailTest,
            body: { to: trimText(recipient) }
        });
        return { operations: operations };
    }

    function markPasswordSaved(ctx, wizard, state, hasPassword) {
        var stored = hasPassword === undefined ? true : !!hasPassword;
        var targets = [ctx && ctx.initial, wizard && wizard.initialState, wizard && wizard.baseline];
        targets.forEach(function (target) {
            if (!target || typeof target !== 'object') return;
            target._has_password = stored;
            target._configured = true;
        });
        if (state && typeof state === 'object') {
            state._has_password = stored;
            state._configured = true;
        }
    }

    function summaryLabel(key) {
        var labelKey = SUMMARY_LABEL_KEYS[key];
        if (labelKey) return translate(labelKey, key);
        return key;
    }

    function summaryValue(value, spec) {
        var key = spec && spec.key;
        if (key === 'smtp_enabled' || key === 'smtp_tls_verify') {
            return value === true
                ? translate('deployment.first_start.yes', 'Yes')
                : translate('deployment.first_start.no', 'No');
        }
        if (key === 'smtp_security') {
            var mode = normalizeSecurityMode(value, 'starttls');
            if (mode === 'none') return translate('wizard.email.security_none', 'None');
            if (mode === 'tls') return translate('wizard.email.security_tls', 'TLS');
            return translate('wizard.email.security_starttls', 'StartTLS');
        }
        return value === undefined || value === null ? '' : String(value);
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
            } else if (target.name === 'smtp_password') {
                state.smtp_password = isMaskedSecret(target.value) ? '' : target.value;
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
            } else if (name === 'smtp_password') {
                state[name] = isMaskedSecret(first.value) ? '' : first.value;
            } else {
                state[name] = first.value;
            }
        });
    }

    function inputValue(state, name) {
        var value = state ? state[name] : '';
        return value === undefined || value === null || (typeof value === 'number' && !Number.isFinite(value))
            ? ''
            : String(value);
    }

    function setResult(body, message, kind) {
        var el = body && body.querySelector ? body.querySelector('[data-email-test-result]') : null;
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
        if (el.classList) {
            el.classList.toggle('is-ok', kind === 'ok');
            el.classList.toggle('is-error', kind === 'error');
        }
    }

    function collectServerFields(body, state) {
        var read = function (name) {
            var el = body.querySelector('[name="' + name + '"]');
            return el || null;
        };
        var host = read('smtp_host');
        var port = read('smtp_port');
        var security = read('smtp_security');
        var username = read('smtp_username');
        var password = read('smtp_password');
        var from = read('smtp_from');
        var tlsVerify = read('smtp_tls_verify');
        if (host) state.smtp_host = host.value;
        if (port) state.smtp_port = parsePortInput(port.value);
        if (security) state.smtp_security = normalizeSecurityMode(security.value, state.smtp_security);
        if (username) state.smtp_username = username.value;
        if (password) state.smtp_password = isMaskedSecret(password.value) ? '' : password.value;
        if (from) state.smtp_from = from.value;
        if (tlsVerify) state.smtp_tls_verify = !!tlsVerify.checked;
    }

    /* ── Context loading ────────────────────────────────────────────────── */

    function loadContext(meta) {
        return Promise.all([
            loadJSON(ENDPOINTS.state),
            loadJSON(ENDPOINTS.mail)
        ]).then(function (results) {
            var stateData = results[0] && typeof results[0] === 'object' ? results[0] : {};
            var mailView = results[1] && typeof results[1] === 'object' ? results[1] : {};

            var metaFromState = null;
            var wizards = Array.isArray(stateData.wizards) ? stateData.wizards : [];
            for (var i = 0; i < wizards.length; i++) {
                if (wizards[i] && wizards[i].id === 'email') { metaFromState = wizards[i]; break; }
            }

            return {
                meta: Object.assign({}, metaFromState || {}, meta || {}),
                stateData: stateData,
                mailView: mailView,
                initial: createInitialState(mailView)
            };
        });
    }

    /* ── Steps ──────────────────────────────────────────────────────────── */

    function notificationsStep() {
        return {
            id: 'notifications',
            title: translate('wizard.email.step1_title', 'Notifications'),
            render: function (state) {
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.email.step1_desc', 'Turn email notifications on or off and choose where system alerts are delivered.')) +
                    '</p>';
                html += '<label class="form-check"><input type="checkbox" name="smtp_enabled"' +
                    (state.smtp_enabled ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('wizard.email.enabled', 'Enable email delivery')) + '</span></label>';
                html += '<div class="email-fields">' +
                    '<div class="form-group"><label class="form-label" for="email-alert-email">' +
                    esc(translate('settings.email.alert_email', 'Alert email')) + '</label>' +
                    '<input class="form-input" id="email-alert-email" name="smtp_alert_email" type="email" maxlength="255" autocomplete="off" value="' +
                    esc(inputValue(state, 'smtp_alert_email')) + '">' +
                    '<p class="form-hint">' +
                    esc(translate('settings.email.alert_email_hint', 'Fallback address when no operator email is available, and for system warnings.')) +
                    '</p></div></div>';
                html += '<p class="form-error email-step-error" data-email-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, ['smtp_enabled', 'smtp_alert_email']);
            },
            collect: function (body, state) {
                collectStandardInputs(body, state, ['smtp_enabled', 'smtp_alert_email']);
            },
            validate: function () {
                return '';
            }
        };
    }

    function serverStep(ctx) {
        var step = {
            id: 'server',
            title: translate('wizard.email.step2_title', 'SMTP server'),
            render: function (state) {
                var security = normalizeSecurityMode(state.smtp_security, 'starttls');
                var option = function (value, labelKey, fallback) {
                    return '<option value="' + esc(value) + '"' + (security === value ? ' selected' : '') + '>' +
                        esc(translate(labelKey, fallback)) + '</option>';
                };
                var html = '<p class="wizard-desc">' +
                    esc(translate('wizard.email.step2_desc', 'Enter the mail server that delivers messages from BetterDesk.')) +
                    '</p>';
                html += '<div class="email-fields">' +
                    '<div class="email-grid">' +
                    '<div class="form-group"><label class="form-label" for="email-smtp-host">' +
                    esc(translate('settings.email.smtp_host', 'SMTP host')) + '</label>' +
                    '<input class="form-input" id="email-smtp-host" name="smtp_host" type="text" maxlength="255" autocomplete="off" placeholder="smtp.example.com" value="' +
                    esc(inputValue(state, 'smtp_host')) + '"></div>' +
                    '<div class="form-group"><label class="form-label" for="email-smtp-port">' +
                    esc(translate('settings.email.smtp_port', 'Port')) + '</label>' +
                    '<input class="form-input" id="email-smtp-port" name="smtp_port" type="number" min="1" max="65535" step="1" value="' +
                    esc(inputValue(state, 'smtp_port')) + '"></div>' +
                    '</div>';
                html += '<div class="form-group"><label class="form-label" for="email-smtp-security">' +
                    esc(translate('wizard.email.security', 'Connection security')) + '</label>' +
                    '<select class="form-select" id="email-smtp-security" name="smtp_security">' +
                    option('none', 'wizard.email.security_none', 'None') +
                    option('starttls', 'wizard.email.security_starttls', 'StartTLS') +
                    option('tls', 'wizard.email.security_tls', 'TLS') +
                    '</select><p class="form-hint">' +
                    esc(translate('wizard.email.security_hint', 'StartTLS usually uses port 587; TLS usually uses port 465.')) +
                    '</p></div>';
                html += '<div class="email-grid">' +
                    '<div class="form-group"><label class="form-label" for="email-smtp-username">' +
                    esc(translate('settings.email.smtp_user', 'Username')) + '</label>' +
                    '<input class="form-input" id="email-smtp-username" name="smtp_username" type="text" maxlength="255" autocomplete="off" value="' +
                    esc(inputValue(state, 'smtp_username')) + '"></div>' +
                    '<div class="form-group"><label class="form-label" for="email-smtp-password">' +
                    esc(translate('settings.email.smtp_pass', 'Password')) + '</label>' +
                    '<input class="form-input" id="email-smtp-password" name="smtp_password" type="password" maxlength="255" autocomplete="new-password" value="' +
                    esc(inputValue(state, 'smtp_password')) + '" placeholder="' +
                    (state._has_password ? esc(translate('wizard.email.password_saved', 'A password is stored. Leave this field empty to keep it.')) : '') + '">' +
                    '<p class="form-hint" data-email-password-saved' + (state._has_password ? '' : ' hidden') + '>' +
                    esc(translate('wizard.email.password_saved', 'A password is stored. Leave this field empty to keep it.')) +
                    '</p></div>' +
                    '</div>';
                html += '<div class="form-group"><label class="form-label" for="email-smtp-from">' +
                    esc(translate('settings.email.smtp_from', 'From address')) + '</label>' +
                    '<input class="form-input" id="email-smtp-from" name="smtp_from" type="text" maxlength="255" autocomplete="off" placeholder="BetterDesk &lt;betterdesk@example.com&gt;" value="' +
                    esc(inputValue(state, 'smtp_from')) + '">' +
                    '<p class="form-hint">' +
                    esc(translate('wizard.email.from_hint', 'Sender name and address shown in delivered messages.')) +
                    '</p></div>';
                html += '<label class="form-check"><input type="checkbox" name="smtp_tls_verify"' +
                    (state.smtp_tls_verify !== false ? ' checked' : '') + '>' +
                    '<span>' + esc(translate('wizard.email.tls_verify', 'Verify the relay certificate')) + '</span></label>';
                html += '</div>';

                html += '<div class="email-test" data-email-test>' +
                    '<h3 class="wizard-heading">' + esc(translate('wizard.email.test_title', 'Send test email')) + '</h3>' +
                    '<p class="form-hint">' +
                    esc(translate('wizard.email.test_hint', 'Sending a test saves these SMTP settings first, then sends a message through the configured relay.')) +
                    '</p>' +
                    '<div class="email-test-row">' +
                    '<input class="form-input" id="email-test-to" name="_test_to" type="email" maxlength="255" autocomplete="off" placeholder="' +
                    esc(translate('wizard.email.test_to', 'Recipient (optional)')) + '" value="' +
                    esc(inputValue(state, '_test_to') || inputValue(state, 'smtp_alert_email') || inputValue(state, 'smtp_from')) + '">' +
                    '<button type="button" class="btn btn-secondary btn-sm" data-email-test-send>' +
                    esc(translate('wizard.email.test_title', 'Send test email')) + '</button>' +
                    '</div>' +
                    '<p class="wizard-test-result" data-email-test-result role="status" hidden></p>' +
                    '</div>';
                html += '<p class="form-error email-step-error" data-email-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindStandardInputs(body, state, [
                    'smtp_host', 'smtp_security', 'smtp_username', 'smtp_password', 'smtp_from', 'smtp_tls_verify'
                ]);
                var syncPort = function (event) {
                    var target = event.target;
                    if (!target || target.name !== 'smtp_port') return;
                    state.smtp_port = parsePortInput(target.value);
                };
                body.addEventListener('input', syncPort);
                body.addEventListener('change', syncPort);
                var testBtn = body.querySelector('[data-email-test-send]');
                if (testBtn) {
                    testBtn.addEventListener('click', function () {
                        runEmailTest(ctx, wizard, body, state);
                    });
                }
            },
            collect: function (body, state) {
                collectServerFields(body, state);
            },
            validate: function (state) {
                return validateState(state, ctx.initial);
            }
        };
        return step;
    }

    /* ── Test e-mail action ─────────────────────────────────────────────── */

    function runEmailTest(ctx, wizard, body, state) {
        collectServerFields(body, state);
        var input = body.querySelector('[name="_test_to"]');
        var recipient = input ? trimText(input.value) : trimText(state._test_to);
        state._test_to = recipient;

        var error = validateForTest(state, ctx.initial);
        if (error) {
            setResult(body, error, 'error');
            return Promise.resolve(null);
        }

        var plan = buildTestPlan(ctx.initial, state, recipient);
        var needsSave = plan.operations.some(function (op) { return op.id === 'mail_smtp'; });
        var button = body.querySelector('[data-email-test-send]');
        var toLabel = recipient || trimText(state.smtp_alert_email) || trimText(state.smtp_from);

        var start = function () {
            if (button) button.disabled = true;
            setResult(body, translate('wizard.email.testing', 'Sending test email\u2026'), '');
            var chain = Promise.resolve();
            plan.operations.forEach(function (op) {
                chain = chain.then(function () {
                    return requestJSON(op.url, { method: op.method, body: op.body }).then(function (data) {
                        if (op.id === 'mail_smtp') {
                            markPasswordSaved(ctx, wizard, state, data && typeof data.has_password === 'boolean' ? data.has_password : undefined);
                            var savedHint = body.querySelector('[data-email-password-saved]');
                            if (savedHint) savedHint.hidden = !state._has_password;
                        } else if (op.id === 'mail_test') {
                            var sentTo = (data && data.to) || toLabel || recipient;
                            setResult(body, translate('wizard.email.test_sent', 'Test message sent to {to}.', { to: sentTo }), 'ok');
                        }
                        return data;
                    });
                });
            });
            return chain.catch(function (err) {
                setResult(body, (err && err.message) ? err.message : translate('wizard.email.test_failed', 'Could not send the test message.'), 'error');
                return null;
            }).then(function (result) {
                if (button) button.disabled = false;
                return result;
            });
        };

        var api = shell();
        var elevated = api && typeof api.isSessionElevated === 'function' ? api.isSessionElevated() : false;
        var saving = needsSave && isCriticalChange(ctx.initial, state);
        if (saving && !elevated && wizard && typeof wizard.promptReauth === 'function') {
            return wizard.promptReauth().then(function (ok) {
                if (!ok) return null;
                return start();
            });
        }
        return start();
    }

    /* ── Apply ──────────────────────────────────────────────────────────── */

    function applyEmail(ctx, state) {
        var plan = buildApplyPlan(ctx.initial, state);
        var chain = Promise.resolve();
        plan.operations.forEach(function (op) {
            chain = chain.then(function () {
                return requestJSON(op.url, { method: op.method, body: op.body });
            });
        });
        return chain.then(function () {
            return {
                doneTitle: translate('wizard.email.done_title', 'Email settings saved'),
                doneText: translate('wizard.email.done_text', 'The mail configuration has been updated.')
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
        var titleKey = meta.title_key || 'deployment.wizards.email.title';
        var sectionDelivery = translate('wizard.email.step1_title', 'Notifications');
        var sectionServer = translate('wizard.email.step2_title', 'SMTP server');
        return {
            title: translate(titleKey, translate('deployment.wizards.email.title', 'Email & notifications')),
            wizardId: 'email',
            initialState: ctx.initial,
            secretFields: ['smtp_password'],
            steps: [
                notificationsStep(),
                serverStep(ctx)
            ],
            summaryFields: SUMMARY_FIELDS,
            summaryStep: {
                description: translate('wizard.review_changes', 'Review the changes before applying them.'),
                editLabel: translate('deployment.first_start.summary_edit', 'Edit'),
                sectionEmptyLabel: translate('deployment.first_start.summary_section_empty', 'No changes in this section.'),
                sections: [
                    {
                        stepId: 'notifications',
                        title: sectionDelivery,
                        fields: ['smtp_enabled', 'smtp_alert_email']
                    },
                    {
                        stepId: 'server',
                        title: sectionServer,
                        fields: ['smtp_host', 'smtp_port', 'smtp_security', 'smtp_username', 'smtp_password', 'smtp_from', 'smtp_tls_verify']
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
                return applyEmail(ctx, state);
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

    function openEmail(meta) {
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
        dep.registerWizard('email', function (meta) {
            return openEmail(meta).catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('email wizard:', err);
            });
        });
    }

    function bindOpeners() {
        if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
        document.addEventListener('click', function (event) {
            var target = event.target;
            if (!target || typeof target.closest !== 'function') return;
            var trigger = target.closest('[data-open-deployment-wizard="email"]');
            if (!trigger) return;
            event.preventDefault();
            openEmail().catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('email wizard:', err);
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
        SECURITY_MODES: SECURITY_MODES,
        isMaskedSecret: isMaskedSecret,
        normalizeSecurityMode: normalizeSecurityMode,
        securityFromMailView: securityFromMailView,
        parsePortInput: parsePortInput,
        validPort: validPort,
        isValidFromAddress: isValidFromAddress,
        effectivePassword: effectivePassword,
        createInitialState: createInitialState,
        mailConfigChanged: mailConfigChanged,
        isCriticalChange: isCriticalChange,
        buildMailPayload: buildMailPayload,
        validateState: validateState,
        validateForTest: validateForTest,
        buildApplyPlan: buildApplyPlan,
        buildTestPlan: buildTestPlan,
        markPasswordSaved: markPasswordSaved,
        summaryLabel: summaryLabel,
        summaryValue: summaryValue,
        openEmail: openEmail
    };
    if (typeof window !== 'undefined') window.BetterDeskEmailWizard = exported;
    if (typeof module !== 'undefined' && module.exports) module.exports = exported;

    if (typeof document !== 'undefined') {
        if (typeof document.readyState === 'string' && document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', init);
        } else {
            init();
        }
    }
})();
