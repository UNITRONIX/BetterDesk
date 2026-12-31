/* BetterDesk Go console — Managed-instance wizard (Deployment Center P10).
 *
 * Steps are driven by GET /api/panel/instance/capabilities:
 *   - bare metal with hostd: public address, ports, TLS (paths or PEM upload),
 *     managed config settings, service actions, preview and apply via
 *     POST /api/panel/instance/plan and POST /api/panel/instance/apply;
 *   - Docker container: hot settings stay on the existing settings APIs, a
 *     mounted config file opens the same config steps when present, and
 *     restart/pull only go through the configured host-side channel; without
 *     it the wizard shows the exact docker compose commands and marks the
 *     change "restart required".
 *
 * Drafts never store PEM material: both tls_cert_pem and tls_key_pem are in
 * secretFields and cleared after apply. Pure helpers are exported for the
 * Node/Jest tests via module.exports.
 */
(function () {
    'use strict';

    var rootWindow = typeof window !== 'undefined' ? window : {};

    var ENDPOINTS = {
        state: '/api/panel/deployment/state',
        draft: '/api/panel/deployment/wizards/managed-instance/draft',
        complete: '/api/panel/deployment/wizards/managed-instance/complete',
        reauth: '/api/panel/session/reauth',
        capabilities: '/api/panel/instance/capabilities',
        plan: '/api/panel/instance/plan',
        apply: '/api/panel/instance/apply'
    };

    var SECRET_FIELDS = ['tls_cert_pem', 'tls_key_pem'];

    var CONFIG_FIELDS = [
        { key: 'server_address', env: 'PUBLIC_SERVER_ID', step: 'address', type: 'text' },
        { key: 'relay_address', env: 'PUBLIC_RELAY_SERVER', step: 'address', type: 'text' },
        { key: 'api_url', env: 'PUBLIC_API_URL', step: 'address', type: 'text' },
        { key: 'panel_public_host', env: 'PANEL_PUBLIC_HOST', step: 'address', type: 'text' },
        { key: 'panel_public_url', env: 'PANEL_PUBLIC_URL', step: 'address', type: 'text' },
        { key: 'signal_port', env: 'SIGNAL_PORT', step: 'ports', type: 'port' },
        { key: 'relay_port', env: 'RELAY_PORT', step: 'ports', type: 'port' },
        { key: 'api_port', env: 'GO_API_PORT', altEnv: 'API_PORT', step: 'ports', type: 'port' },
        { key: 'console_port', env: 'PORT', step: 'ports', type: 'port' },
        { key: 'https_port', env: 'HTTPS_PORT', step: 'ports', type: 'port' },
        { key: 'tls_enabled', env: 'HTTPS_ENABLED', step: 'tls', type: 'bool' },
        { key: 'tls_cert_path', env: 'SSL_CERT_PATH', altEnv: 'TLS_CERT', step: 'tls', type: 'text' },
        { key: 'tls_key_path', env: 'SSL_KEY_PATH', altEnv: 'TLS_KEY', step: 'tls', type: 'text' },
        { key: 'http_redirect_https', env: 'HTTP_REDIRECT_HTTPS', step: 'config', type: 'bool' },
        { key: 'billing_timezone', env: 'BILLING_TIMEZONE', step: 'config', type: 'text' },
        { key: 'tz', env: 'TZ', step: 'config', type: 'text' }
    ];

    var PORT_FIELDS = ['signal_port', 'relay_port', 'api_port', 'console_port', 'https_port'];
    var DRAFT_FIELDS = [
        'environment', 'server_address', 'relay_address', 'api_url',
        'panel_public_host', 'panel_public_url', 'signal_port', 'relay_port',
        'api_port', 'console_port', 'https_port', 'tls_enabled', 'tls_cert_path',
        'tls_key_path', 'tls_cert_pem', 'tls_key_pem', 'http_redirect_https',
        'billing_timezone', 'tz', 'restart_after_apply', 'pull_image', 'config_profile'
    ];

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
        if (vars && fallback) {
            return String(fallback).replace(/\{(\w+)\}/g, function (match, name) {
                return Object.prototype.hasOwnProperty.call(vars, name) ? String(vars[name]) : match;
            });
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

    function reloadPage() {
        if (rootWindow.location && typeof rootWindow.location.reload === 'function') {
            rootWindow.location.reload();
        }
    }

    /* ── Pure helpers (exported for Node tests) ─────────────────────────── */

    function capabilityFlags(caps) {
        caps = caps && typeof caps === 'object' ? caps : {};
        var ops = caps.operations && typeof caps.operations === 'object' ? caps.operations : {};
        var docker = caps.docker && typeof caps.docker === 'object' ? caps.docker : null;
        var environment = caps.environment === 'docker' ? 'docker' : 'baremetal';
        var tls = caps.tls && typeof caps.tls === 'object' ? caps.tls : {};
        return {
            environment: environment,
            docker: environment === 'docker',
            writeConfig: ops.write_config === true,
            writeTls: ops.write_tls === true,
            restart: ops.restart === true,
            pull: ops.pull === true,
            tlsUpload: tls.supports_pem_upload === true,
            hotSettings: !!(docker && docker.hot_settings === true),
            restartChannel: !!(docker && docker.restart_channel === true),
            composeCommand: (docker && docker.compose_command) || 'docker compose pull && docker compose up -d',
            restartCommand: (docker && docker.restart_command) || 'docker compose up -d --force-recreate',
            hotSettingsURL: (docker && docker.hot_settings_url) || '/settings',
            mountedConfig: !!(caps.config && caps.config.path),
            configPath: caps.config && caps.config.path ? caps.config.path : ''
        };
    }

    function buildStepPlan(caps) {
        var flags = capabilityFlags(caps);
        if (!flags.writeConfig && !flags.writeTls) {
            return ['guidance'];
        }
        var ids = [];
        if (flags.writeConfig) ids.push('address');
        if (flags.writeConfig) ids.push('ports');
        if (flags.writeTls || flags.writeConfig) ids.push('tls');
        if (flags.writeConfig) ids.push('config');
        if (flags.writeConfig || flags.writeTls || flags.docker) ids.push('services');
        ids.push('preview');
        return ids;
    }

    function parseBool(value, fallback) {
        if (typeof value === 'boolean') return value;
        if (typeof value === 'number') return value !== 0;
        var raw = String(value == null ? '' : value).trim().toLowerCase();
        if (!raw) return fallback;
        if (raw === 'true' || raw === '1' || raw === 'yes' || raw === 'on') return true;
        if (raw === 'false' || raw === '0' || raw === 'no' || raw === 'off') return false;
        return fallback;
    }

    function parsePortInput(raw) {
        var text = String(raw == null ? '' : raw).trim();
        if (!text) return NaN;
        return /^\d+$/.test(text) ? Number(text) : text;
    }

    function portValue(raw) {
        var text = String(raw == null ? '' : raw).trim();
        if (!text) return NaN;
        return /^\d+$/.test(text) ? Number(text) : text;
    }

    function validPort(value) {
        if (typeof value === 'number') return Number.isInteger(value) && value >= 1 && value <= 65535;
        var text = String(value == null ? '' : value).trim();
        if (!/^\d+$/.test(text)) return false;
        var parsed = Number(text);
        return Number.isInteger(parsed) && parsed >= 1 && parsed <= 65535;
    }

    function envKeyFor(field, initial) {
        initial = initial || {};
        var altKey = '_' + field.key.replace(/_port$|_path$/, '');
        if (field.key === 'api_port') altKey = '_api_port_key';
        if (field.key === 'tls_cert_path') altKey = '_tls_cert_key';
        if (field.key === 'tls_key_path') altKey = '_tls_key_key';
        var chosen = initial[altKey];
        if (typeof chosen === 'string' && chosen) return chosen;
        return field.env;
    }

    function createInitialState(loaded) {
        loaded = loaded || {};
        var caps = loaded.capabilities && typeof loaded.capabilities === 'object' ? loaded.capabilities : {};
        var cfg = caps.config && typeof caps.config === 'object' ? caps.config : {};
        var values = cfg.values && typeof cfg.values === 'object' ? cfg.values : {};
        var tls = caps.tls && typeof caps.tls === 'object' ? caps.tls : {};
        var flags = capabilityFlags(caps);
        var apiPortKey = values.GO_API_PORT !== undefined && String(values.GO_API_PORT).trim() !== ''
            ? 'GO_API_PORT'
            : (String(values.API_PORT == null ? '' : values.API_PORT).trim() !== '' ? 'API_PORT' : 'GO_API_PORT');
        var certKey = String(values.SSL_CERT_PATH == null ? '' : values.SSL_CERT_PATH).trim() !== ''
            ? 'SSL_CERT_PATH'
            : (String(values.TLS_CERT == null ? '' : values.TLS_CERT).trim() !== '' ? 'TLS_CERT' : 'SSL_CERT_PATH');
        var keyKey = String(values.SSL_KEY_PATH == null ? '' : values.SSL_KEY_PATH).trim() !== ''
            ? 'SSL_KEY_PATH'
            : (String(values.TLS_KEY == null ? '' : values.TLS_KEY).trim() !== '' ? 'TLS_KEY' : 'SSL_KEY_PATH');
        return {
            environment: 'auto',
            server_address: values.PUBLIC_SERVER_ID || '',
            relay_address: values.PUBLIC_RELAY_SERVER || '',
            api_url: values.PUBLIC_API_URL || '',
            panel_public_host: values.PANEL_PUBLIC_HOST || '',
            panel_public_url: values.PANEL_PUBLIC_URL || '',
            signal_port: portValue(values.SIGNAL_PORT),
            relay_port: portValue(values.RELAY_PORT),
            api_port: portValue(values[apiPortKey]),
            console_port: portValue(values.PORT),
            https_port: portValue(values.HTTPS_PORT),
            tls_enabled: parseBool(values.HTTPS_ENABLED, false),
            tls_cert_path: values[certKey] || tls.cert_path || '',
            tls_key_path: values[keyKey] || tls.key_path || '',
            tls_cert_pem: '',
            tls_key_pem: '',
            http_redirect_https: parseBool(values.HTTP_REDIRECT_HTTPS, false),
            billing_timezone: values.BILLING_TIMEZONE || '',
            tz: values.TZ || '',
            restart_after_apply: true,
            pull_image: false,
            config_profile: '',
            _environment: flags.environment,
            _api_port_key: apiPortKey,
            _tls_cert_key: certKey,
            _tls_key_key: keyKey,
            _cert_file: '',
            _key_file: ''
        };
    }

    function normalizeConfigValue(field, value) {
        if (field.type === 'bool') return value ? 'true' : 'false';
        if (field.type === 'port') {
            var text = String(value == null ? '' : value).trim();
            return text;
        }
        return String(value == null ? '' : value);
    }

    function buildInstancePayload(state, initial, caps) {
        state = state || {};
        initial = initial || {};
        var flags = capabilityFlags(caps);
        var payload = { config: {}, restart: state.restart_after_apply !== false };
        if (flags.writeConfig) {
            CONFIG_FIELDS.forEach(function (field) {
                var current = normalizeConfigValue(field, state[field.key]);
                var before = normalizeConfigValue(field, initial[field.key]);
                if (current === before) return;
                var envKey = envKeyFor(field, initial);
                payload.config[envKey] = current;
            });
        }
        if (flags.writeTls) {
            var certPEM = String(state.tls_cert_pem == null ? '' : state.tls_cert_pem);
            var keyPEM = String(state.tls_key_pem == null ? '' : state.tls_key_pem);
            if (certPEM !== '' || keyPEM !== '') {
                payload.tls = { cert_pem: certPEM, key_pem: keyPEM };
            }
        }
        if (flags.docker && flags.pull && state.pull_image === true) {
            payload.pull = true;
        }
        return payload;
    }

    function hasStateChanges(state, initial, caps) {
        var payload = buildInstancePayload(state, initial, caps);
        return Object.keys(payload.config).length > 0 || !!payload.tls || payload.pull === true;
    }

    function isCriticalChange(initial, current, caps) {
        var flags = capabilityFlags(caps);
        if (!flags.writeConfig && !flags.writeTls) return false;
        return hasStateChanges(current, initial, caps);
    }

    function validateStepState(state, initial, caps) {
        state = state || {};
        initial = initial || {};
        var flags = capabilityFlags(caps);
        if (!flags.writeConfig && !flags.writeTls) return '';
        if (flags.writeConfig) {
            for (var i = 0; i < PORT_FIELDS.length; i++) {
                var key = PORT_FIELDS[i];
                var current = state[key];
                var before = initial[key];
                var currentEmpty = current === '' || current === null || current === undefined ||
                    (typeof current === 'number' && !Number.isFinite(current));
                var beforeEmpty = before === '' || before === null || before === undefined ||
                    (typeof before === 'number' && !Number.isFinite(before));
                if (currentEmpty && beforeEmpty) continue;
                if (currentEmpty || !validPort(current)) {
                    return translate('wizard.managed.port_invalid', 'Enter a port number between 1 and 65535.');
                }
            }
            var hosts = ['server_address', 'relay_address', 'panel_public_host'];
            for (var h = 0; h < hosts.length; h++) {
                var value = String(state[hosts[h]] == null ? '' : state[hosts[h]]);
                if (/\s/.test(value)) {
                    return translate('wizard.managed.address_invalid', 'Addresses must not contain spaces.');
                }
            }
            var urls = ['api_url', 'panel_public_url'];
            for (var u = 0; u < urls.length; u++) {
                var raw = String(state[urls[u]] == null ? '' : state[urls[u]]);
                if (raw && !/^https?:\/\//i.test(raw)) {
                    return translate('wizard.managed.url_invalid', 'URLs must start with http:// or https://.');
                }
            }
            var timezones = ['billing_timezone', 'tz'];
            for (var t = 0; t < timezones.length; t++) {
                var tz = String(state[timezones[t]] == null ? '' : state[timezones[t]]);
                if (tz && !/^[A-Za-z0-9_+-]+(\/[A-Za-z0-9_+-]+)*$/.test(tz)) {
                    return translate('wizard.managed.timezone_invalid', 'Enter an IANA timezone name, for example Europe/Warsaw or UTC.');
                }
            }
        }
        if (flags.writeTls) {
            var certPEM = String(state.tls_cert_pem == null ? '' : state.tls_cert_pem);
            var keyPEM = String(state.tls_key_pem == null ? '' : state.tls_key_pem);
            if ((certPEM !== '') !== (keyPEM !== '')) {
                return translate('wizard.managed.tls_pair_required', 'Upload both the certificate PEM and the private key PEM together.');
            }
        }
        return '';
    }

    function buildApplyFlow(initial, current, caps) {
        var payload = buildInstancePayload(current, initial, caps);
        return {
            payload: payload,
            plan: { id: 'plan', method: 'POST', url: ENDPOINTS.plan, body: payload },
            apply: { id: 'apply', method: 'POST', url: ENDPOINTS.apply, body: payload },
            complete: { id: 'complete', method: 'POST', url: ENDPOINTS.complete, body: {} }
        };
    }

    function dockerGuideCommands(caps) {
        var flags = capabilityFlags(caps);
        return {
            compose: flags.composeCommand,
            restart: flags.restartCommand
        };
    }

    /* ── Rendering helpers ──────────────────────────────────────────────── */

    function environmentBanner(caps) {
        var flags = capabilityFlags(caps);
        var label = flags.docker
            ? translate('wizard.managed.env_docker', 'Docker container environment')
            : translate('wizard.managed.env_baremetal', 'Bare-metal host environment');
        var html = '<p class="mi-env" data-mi-environment="' + esc(flags.environment) + '">' +
            '<span class="material-icons" aria-hidden="true">' + (flags.docker ? 'view_in_ar' : 'dns') + '</span>' +
            '<span>' + esc(label) + '</span></p>';
        if (flags.docker && flags.configPath) {
            html += '<p class="form-hint mi-config-path">' +
                esc(translate('wizard.managed.mounted_config', 'Mounted config file: {path}', { path: flags.configPath })) + '</p>';
        }
        return html;
    }

    function fieldInput(state, name, labelKey, fallback, options) {
        options = options || {};
        var rawValue = state && state[name] !== undefined && state[name] !== null ? state[name] : '';
        var value = typeof rawValue === 'number' && !Number.isFinite(rawValue) ? '' : String(rawValue);
        var html = '<div class="form-group">';
        html += '<label class="form-label" for="mi-' + esc(name) + '">' + esc(translate(labelKey, fallback)) + '</label>';
        html += '<input class="form-input" id="mi-' + esc(name) + '" name="' + esc(name) + '" type="' + (options.type || 'text') + '"' +
            (options.min ? ' min="' + esc(options.min) + '"' : '') +
            (options.max ? ' max="' + esc(options.max) + '"' : '') +
            (options.placeholder ? ' placeholder="' + esc(options.placeholder) + '"' : '') +
            ' autocomplete="off" value="' + esc(value) + '">';
        if (options.hintKey || options.hint) {
            html += '<p class="form-hint">' + esc(translate(options.hintKey || '', options.hint || '')) + '</p>';
        }
        html += '</div>';
        return html;
    }

    function boolCheckbox(state, name, labelKey, fallback) {
        var checked = state && state[name] === true;
        return '<label class="form-check"><input type="checkbox" name="' + esc(name) + '"' +
            (checked ? ' checked' : '') + '><span>' + esc(translate(labelKey, fallback)) + '</span></label>';
    }

    function setStepError(body, message) {
        var el = body && body.querySelector ? body.querySelector('[data-mi-step-error]') : null;
        if (!el) return;
        el.textContent = message || '';
        el.hidden = !message;
    }

    function bindFieldInputs(body, state, names) {
        var map = {};
        (names || []).forEach(function (name) { map[name] = true; });
        var handler = function (event) {
            var target = event.target;
            if (!target || !target.name || !map[target.name]) return;
            if (PORT_FIELDS.indexOf(target.name) !== -1) state[target.name] = parsePortInput(target.value);
            else if (target.type === 'checkbox') state[target.name] = !!target.checked;
            else state[target.name] = target.value;
        };
        body.addEventListener('input', handler);
        body.addEventListener('change', handler);
    }

    function bindFileInput(body, state, inputName, stateKey, labelAttr) {
        var input = body.querySelector('[name="' + inputName + '"]');
        if (!input) return;
        input.addEventListener('change', function () {
            var file = input.files && input.files[0] ? input.files[0] : null;
            var label = body.querySelector('[' + labelAttr + ']');
            if (!file) {
                state[stateKey] = '';
                if (label) label.textContent = translate('wizard.managed.pem_none', 'No file selected.');
                return;
            }
            if (typeof file.text === 'function') {
                file.text().then(function (text) {
                    state[stateKey] = text;
                    if (label) label.textContent = file.name;
                }).catch(function () { state[stateKey] = ''; });
                return;
            }
            if (typeof FileReader !== 'undefined') {
                var reader = new FileReader();
                reader.onload = function () {
                    state[stateKey] = String(reader.result || '');
                    if (label) label.textContent = file.name;
                };
                reader.onerror = function () { state[stateKey] = ''; };
                reader.readAsText(file);
            }
        });
    }

    /* ── Steps ──────────────────────────────────────────────────────────── */

    function addressStep(ctx) {
        return {
            id: 'address',
            title: translate('wizard.managed.step_address', 'Public address'),
            render: function (state) {
                var html = environmentBanner(ctx.capabilities);
                html += '<p class="wizard-desc">' + esc(translate('wizard.managed.address_desc', 'Advertised address and URLs used by clients and the console.')) + '</p>';
                html += '<div class="mi-fields">' +
                    fieldInput(state, 'server_address', 'wizard.managed.server_address', 'Public server address (PUBLIC_SERVER_ID)', { placeholder: 'desk.example.com' }) +
                    fieldInput(state, 'relay_address', 'wizard.managed.relay_address', 'Public relay server (PUBLIC_RELAY_SERVER)', { placeholder: 'desk.example.com:21117' }) +
                    fieldInput(state, 'api_url', 'wizard.managed.api_url', 'Public API URL (PUBLIC_API_URL)', { placeholder: 'https://desk.example.com/api' }) +
                    fieldInput(state, 'panel_public_host', 'wizard.managed.panel_public_host', 'Public panel host (PANEL_PUBLIC_HOST)', { placeholder: 'desk.example.com' }) +
                    fieldInput(state, 'panel_public_url', 'wizard.managed.panel_public_url', 'Public panel URL (PANEL_PUBLIC_URL)', { placeholder: 'https://desk.example.com' }) +
                    '</div>';
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindFieldInputs(body, state, ['server_address', 'relay_address', 'api_url', 'panel_public_host', 'panel_public_url']);
            },
            collect: function (body, state) {
                setStepError(body, '');
            },
            validate: function (state, wizard) {
                return validateStepState(state, wizard.initialState, ctx.capabilities);
            }
        };
    }

    function portsStep(ctx) {
        return {
            id: 'ports',
            title: translate('wizard.managed.step_ports', 'Ports'),
            render: function (state) {
                var html = environmentBanner(ctx.capabilities);
                html += '<p class="wizard-desc">' + esc(translate('wizard.managed.ports_desc', 'Listening ports for the console, API, signal and relay services. Changing a port may disconnect the current panel session.')) + '</p>';
                html += '<div class="mi-grid">' +
                    fieldInput(state, 'console_port', 'wizard.managed.console_port', 'Console port (PORT)', { type: 'number', min: 1, max: 65535 }) +
                    fieldInput(state, 'https_port', 'wizard.managed.https_port', 'HTTPS port (HTTPS_PORT)', { type: 'number', min: 1, max: 65535 }) +
                    fieldInput(state, 'api_port', 'wizard.managed.api_port', 'API port (GO_API_PORT)', { type: 'number', min: 1, max: 65535 }) +
                    fieldInput(state, 'signal_port', 'wizard.managed.signal_port', 'Signal port (SIGNAL_PORT)', { type: 'number', min: 1, max: 65535 }) +
                    fieldInput(state, 'relay_port', 'wizard.managed.relay_port', 'Relay port (RELAY_PORT)', { type: 'number', min: 1, max: 65535 }) +
                    '</div>';
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindFieldInputs(body, state, PORT_FIELDS);
            },
            collect: function (body, state) {
                setStepError(body, '');
            },
            validate: function (state, wizard) {
                return validateStepState(state, wizard.initialState, ctx.capabilities);
            }
        };
    }

    function tlsPEMHtml(state, flags) {
        if (!flags.tlsUpload) {
            return '<p class="form-hint mi-tls-note" data-mi-tls-upload-unavailable>' +
                esc(translate('wizard.managed.tls_upload_unavailable', 'PEM upload is not available in this environment. Mount the certificate pair on the host and reference its paths in the configuration.')) +
                '</p>';
        }
        return '<div class="mi-tls-upload" data-mi-tls-upload>' +
            '<h3 class="wizard-heading">' + esc(translate('wizard.managed.tls_upload_title', 'Upload certificate and key (PEM)')) + '</h3>' +
            '<p class="form-hint">' + esc(translate('wizard.managed.tls_upload_hint', 'PEM material is used only for this apply and is never saved in the wizard draft. Both files must form a matching pair.')) + '</p>' +
            '<div class="form-group"><label class="form-label" for="mi-cert-file">' +
            esc(translate('wizard.managed.tls_cert_file', 'Certificate PEM file')) + '</label>' +
            '<input class="form-input" id="mi-cert-file" name="mi_cert_file" type="file" accept=".pem,.crt,.cer,text/plain">' +
            '<span class="form-hint" data-mi-cert-filename>' + esc(translate('wizard.managed.pem_none', 'No file selected.')) + '</span></div>' +
            '<div class="form-group"><label class="form-label" for="mi-key-file">' +
            esc(translate('wizard.managed.tls_key_file', 'Private key PEM file')) + '</label>' +
            '<input class="form-input" id="mi-key-file" name="mi_key_file" type="file" accept=".pem,.key,text/plain">' +
            '<span class="form-hint" data-mi-key-filename>' + esc(translate('wizard.managed.pem_none', 'No file selected.')) + '</span></div>' +
            '</div>';
    }

    function tlsStep(ctx) {
        return {
            id: 'tls',
            title: translate('wizard.managed.step_tls', 'TLS'),
            render: function (state) {
                var flags = capabilityFlags(ctx.capabilities);
                var html = environmentBanner(ctx.capabilities);
                html += '<p class="wizard-desc">' + esc(translate('wizard.managed.tls_desc', 'Enable or disable HTTPS and point the services at a certificate and key.')) + '</p>';
                html += '<div class="mi-fields">' +
                    boolCheckbox(state, 'tls_enabled', 'wizard.managed.tls_enabled', 'Enable HTTPS (HTTPS_ENABLED)') +
                    boolCheckbox(state, 'http_redirect_https', 'wizard.managed.http_redirect_https', 'Redirect HTTP to HTTPS (HTTP_REDIRECT_HTTPS)') +
                    (flags.writeConfig ? fieldInput(state, 'tls_cert_path', 'wizard.managed.tls_cert_path', 'Certificate path (SSL_CERT_PATH / TLS_CERT)', { placeholder: '/opt/rustdesk/ssl/betterdesk.crt' }) : '') +
                    (flags.writeConfig ? fieldInput(state, 'tls_key_path', 'wizard.managed.tls_key_path', 'Private key path (SSL_KEY_PATH / TLS_KEY)', { placeholder: '/opt/rustdesk/ssl/betterdesk.key' }) : '') +
                    '</div>';
                html += tlsPEMHtml(state, flags);
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindFieldInputs(body, state, ['tls_enabled', 'http_redirect_https', 'tls_cert_path', 'tls_key_path']);
                bindFileInput(body, state, 'mi_cert_file', 'tls_cert_pem', 'data-mi-cert-filename');
                bindFileInput(body, state, 'mi_key_file', 'tls_key_pem', 'data-mi-key-filename');
            },
            collect: function (body, state) {
                setStepError(body, '');
            },
            validate: function (state, wizard) {
                return validateStepState(state, wizard.initialState, ctx.capabilities);
            }
        };
    }

    function configStep(ctx) {
        return {
            id: 'config',
            title: translate('wizard.managed.step_config', 'Managed settings'),
            render: function (state) {
                var html = environmentBanner(ctx.capabilities);
                html += '<p class="wizard-desc">' + esc(translate('wizard.managed.config_desc', 'Additional allow-listed settings managed by the host configuration. Secret values are never part of this form.')) + '</p>';
                html += '<div class="mi-fields">' +
                    boolCheckbox(state, 'http_redirect_https', 'wizard.managed.http_redirect_https', 'Redirect HTTP to HTTPS (HTTP_REDIRECT_HTTPS)') +
                    fieldInput(state, 'billing_timezone', 'wizard.managed.billing_timezone', 'Timezone for billing boundaries (BILLING_TIMEZONE)', { placeholder: 'Europe/Warsaw' }) +
                    fieldInput(state, 'tz', 'wizard.managed.tz', 'System timezone (TZ)', { placeholder: 'UTC' }) +
                    '</div>';
                html += '<p class="form-hint mi-config-hint">' + esc(translate('wizard.managed.config_hint', 'Only the allow-listed keys from the instance configuration schema are written; unrelated lines are preserved.')) + '</p>';
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindFieldInputs(body, state, ['http_redirect_https', 'billing_timezone', 'tz']);
            },
            collect: function (body, state) {
                setStepError(body, '');
            },
            validate: function (state, wizard) {
                return validateStepState(state, wizard.initialState, ctx.capabilities);
            }
        };
    }

    function servicesStep(ctx) {
        return {
            id: 'services',
            title: translate('wizard.managed.step_services', 'Service actions'),
            render: function (state) {
                var caps = ctx.capabilities || {};
                var flags = capabilityFlags(caps);
                var services = Array.isArray(caps.services) && caps.services.length ? caps.services.join(', ') : '—';
                var html = environmentBanner(caps);
                html += '<p class="wizard-desc">' + esc(translate('wizard.managed.services_desc', 'Choose how affected services restart after the configuration is written.')) + '</p>';
                html += '<div class="mi-fields">' +
                    boolCheckbox(state, 'restart_after_apply', 'wizard.managed.restart_after_apply', 'Restart affected services after apply') +
                    '</div>';
                if (flags.docker) {
                    html += '<div class="mi-docker-note" data-mi-docker-services>' +
                        '<h3 class="wizard-heading">' + esc(translate('wizard.managed.docker_services_title', 'Docker service actions')) + '</h3>';
                    if (flags.restartChannel) {
                        html += '<p class="form-hint">' + esc(translate('wizard.managed.docker_channel_configured', 'A host-side control channel is configured; apply can restart or recreate the compose stack.')) + '</p>';
                    } else {
                        html += '<p class="form-hint">' + esc(translate('wizard.managed.docker_channel_missing', 'No host-side control channel is configured and docker.sock is not used. After apply, run these commands on the Docker host:')) + '</p>' +
                            '<pre class="mi-command" data-mi-compose-command>' + esc(flags.composeCommand) + '</pre>' +
                            '<pre class="mi-command" data-mi-restart-command>' + esc(flags.restartCommand) + '</pre>' +
                            '<p class="form-hint">' + esc(translate('wizard.managed.docker_restart_required_note', 'The change is marked "restart required" until the containers are recreated.')) + '</p>';
                    }
                    if (flags.pull) {
                        html += boolCheckbox(state, 'pull_image', 'wizard.managed.pull_image', 'Pull the current image tag and recreate the containers');
                    } else {
                        html += '<p class="form-hint">' + esc(translate('wizard.managed.docker_pull_unavailable', 'Pulling images is only available through a configured host-side control channel; update BETTERDESK_IMAGE_TAG and run the compose command on the Docker host.')) + '</p>';
                    }
                    html += '</div>';
                } else {
                    html += '<p class="form-hint mi-services-list">' +
                        esc(translate('wizard.managed.services_list', 'Restart allow-list: {services}', { services: services })) + '</p>';
                }
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function (body, wizard, state) {
                bindFieldInputs(body, state, ['restart_after_apply', 'pull_image']);
            },
            collect: function (body, state) {
                setStepError(body, '');
            },
            validate: function () {
                return '';
            }
        };
    }

    function warningLabel(code) {
        switch (code) {
        case 'console_port_change': return translate('wizard.managed.warn_console_port', 'Console port change');
        case 'api_port_change': return translate('wizard.managed.warn_api_port', 'API port change');
        case 'signal_port_change': return translate('wizard.managed.warn_signal_port', 'Signal port change');
        case 'relay_port_change': return translate('wizard.managed.warn_relay_port', 'Relay port change');
        case 'public_address_change': return translate('wizard.managed.warn_public_address', 'Public address change');
        case 'tls_change': return translate('wizard.managed.warn_tls', 'TLS settings change');
        case 'restart_required': return translate('wizard.managed.warn_restart_required', 'Restart required');
        case 'restart_pending': return translate('wizard.managed.warn_restart_pending', 'Restart pending');
        default: return code || translate('wizard.managed.warn_generic', 'Notice');
        }
    }

    function renderPlanHtml(plan, caps) {
        plan = plan && typeof plan === 'object' ? plan : {};
        var diff = plan.diff && typeof plan.diff === 'object' ? plan.diff : {};
        var rows = Array.isArray(diff.config) ? diff.config : [];
        var warnings = Array.isArray(plan.warnings) ? plan.warnings : [];
        var html = '';
        if (plan.no_changes) {
            html += '<p class="mi-plan-empty" data-mi-plan-no-changes>' +
                esc(translate('wizard.managed.no_changes', 'No configuration changes: there is nothing to write.')) + '</p>';
        }
        if (rows.length) {
            html += '<h3 class="wizard-heading">' + esc(translate('wizard.managed.diff_title', 'Configuration diff')) + '</h3>';
            html += '<div class="mi-diff" data-mi-plan-diff>' + rows.map(function (row) {
                var oldText = row.old === '' || row.old === undefined ? '—' : String(row.old);
                var newText = row.new === '' || row.new === undefined ? '—' : String(row.new);
                return '<div class="mi-diff-row" data-diff-key="' + esc(row.key) + '">' +
                    '<span class="mi-diff-key">' + esc(row.key) + '</span>' +
                    '<span class="mi-diff-values"><span class="mi-diff-old">' + esc(oldText) + '</span>' +
                    '<span class="mi-diff-arrow" aria-hidden="true">→</span>' +
                    '<span class="mi-diff-new">' + esc(newText) + '</span></span></div>';
            }).join('') + '</div>';
        }
        if (diff.tls && diff.tls.action) {
            html += '<div class="mi-tls-plan" data-mi-plan-tls>' +
                '<h3 class="wizard-heading">' + esc(translate('wizard.managed.tls_plan_title', 'Certificate and key replacement')) + '</h3>' +
                '<p class="form-hint">' + esc(translate('wizard.managed.tls_plan_desc', 'The uploaded pair is written to the managed TLS paths; previous files are kept as timestamped backups.')) + '</p>' +
                '<ul class="mi-plan-list">' +
                '<li>' + esc(diff.tls.cert_path || '') + (diff.tls.cert_backup_path ? ' (' + esc(translate('wizard.managed.backup_path', 'Backup: {path}', { path: diff.tls.cert_backup_path })) + ')' : '') + '</li>' +
                '<li>' + esc(diff.tls.key_path || '') + (diff.tls.key_backup_path ? ' (' + esc(translate('wizard.managed.backup_path', 'Backup: {path}', { path: diff.tls.key_backup_path })) + ')' : '') + '</li>' +
                '</ul></div>';
        }
        if (warnings.length) {
            html += '<h3 class="wizard-heading">' + esc(translate('wizard.managed.warnings_title', 'Warnings and impact')) + '</h3>' +
                '<ul class="mi-warnings" data-mi-plan-warnings>' + warnings.map(function (w) {
                    var severity = w.severity === 'warning' ? 'warning' : 'info';
                    return '<li class="mi-warning mi-warning--' + esc(severity) + '" data-warning-code="' + esc(w.code || '') + '">' +
                        '<strong>' + esc(warningLabel(w.code)) + ':</strong> ' + esc(w.message || '') + '</li>';
                }).join('') + '</ul>';
        }
        var restarts = Array.isArray(plan.required_restarts) ? plan.required_restarts : [];
        if (restarts.length || plan.restart_required || plan.compose_command || plan.restart_command) {
            html += '<div class="mi-restart-impact" data-mi-plan-restart>' +
                '<h3 class="wizard-heading">' + esc(translate('wizard.managed.restart_impact_title', 'Restart impact')) + '</h3>';
            if (restarts.length) {
                html += '<p class="form-hint">' + esc(translate('wizard.managed.restart_services', 'Affected services: {services}', { services: restarts.join(', ') })) + '</p>';
            }
            if (plan.restart_required) {
                html += '<p class="mi-restart-required" data-mi-restart-required>' +
                    '<span class="material-icons" aria-hidden="true">restart_alt</span>' +
                    '<span>' + esc(translate('wizard.managed.restart_required', 'Restart required after apply')) + '</span></p>';
                if (plan.compose_command) {
                    html += '<p class="form-hint">' + esc(translate('wizard.managed.compose_command_label', 'Run on the Docker host:')) + '</p>' +
                        '<pre class="mi-command" data-mi-plan-compose>' + esc(plan.compose_command) + '</pre>';
                }
                if (plan.restart_command && plan.restart_command !== plan.compose_command) {
                    html += '<pre class="mi-command" data-mi-plan-restart-command>' + esc(plan.restart_command) + '</pre>';
                }
            } else if (plan.environment === 'docker' && plan.restart) {
                html += '<p class="form-hint">' + esc(translate('wizard.managed.restart_via_channel', 'The configured host-side channel restarts the compose stack after apply.')) + '</p>';
            } else if (plan.restart === false) {
                html += '<p class="form-hint">' + esc(translate('wizard.managed.restart_deferred', 'Services are not restarted automatically; restart them when convenient.')) + '</p>';
            }
            html += '</div>';
        }
        if (plan.backup_path) {
            html += '<p class="form-hint mi-backup-note" data-mi-plan-backup>' +
                esc(translate('wizard.managed.backup_planned', 'Backup of the current config: {path}', { path: plan.backup_path })) + '</p>';
        }
        return html;
    }

    function previewStep(ctx) {
        return {
            id: 'preview',
            title: translate('wizard.managed.step_preview', 'Preview and apply'),
            render: function (state) {
                var flags = capabilityFlags(ctx.capabilities);
                var html = environmentBanner(ctx.capabilities);
                html += '<p class="wizard-desc">' + esc(translate('wizard.managed.preview_desc', 'Review the dry-run plan before applying. Critical changes require re-authentication.')) + '</p>';
                if (flags.docker && !flags.restartChannel) {
                    html += '<div class="mi-docker-note" data-mi-preview-docker-guidance>' +
                        '<p class="form-hint">' + esc(translate('wizard.managed.docker_preview_note', 'No host-side control channel is configured. Apply writes the mounted config only and marks the change restart required; run the compose command on the Docker host afterwards.')) + '</p>' +
                        '<pre class="mi-command">' + esc(flags.restartCommand) + '</pre>' +
                        '</div>';
                }
                html += '<div class="mi-plan" data-mi-plan role="status" aria-live="polite">' +
                    '<p class="form-hint">' + esc(translate('wizard.managed.plan_loading', 'Building the dry-run plan…')) + '</p></div>';
                html += '<p class="form-hint mi-rollback-hint">' +
                    esc(translate('wizard.managed.rollback_explained', 'A backup of the configuration is written before any change; if a later step fails, BetterDesk restores the previous configuration automatically.')) + '</p>';
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function () {},
            collect: function (body, state) {
                setStepError(body, '');
            },
            onEnter: function (body, wizard, state) {
                var target = body && body.querySelector ? body.querySelector('[data-mi-plan]') : null;
                return refreshPlan(target, wizard, state, ctx);
            },
            validate: function (state, wizard) {
                return refreshPlan(null, wizard, state, ctx).then(function (err) { return err || ''; });
            }
        };
    }

    function refreshPlan(body, wizard, state, ctx) {
        var flags = capabilityFlags(ctx.capabilities);
        var initial = wizard && wizard.initialState ? wizard.initialState : ctx.initial;
        var payload = buildInstancePayload(state, initial, ctx.capabilities);
        var target = body || (typeof document !== 'undefined' ? document.querySelector('[data-mi-plan]') : null);
        if (!ctx.writeFlow()) {
            return Promise.resolve('');
        }
        if (target) {
            target.innerHTML = '<p class="form-hint">' + esc(translate('wizard.managed.plan_loading', 'Building the dry-run plan…')) + '</p>';
        }
        return requestJSON(ENDPOINTS.plan, { method: 'POST', body: payload }).then(function (plan) {
            ctx.lastPlan = plan || {};
            ctx.planError = '';
            if (target) target.innerHTML = renderPlanHtml(plan || {}, ctx.capabilities);
            return '';
        }).catch(function (err) {
            var message = err && err.message ? err.message : String(err);
            ctx.lastPlan = null;
            ctx.planError = message;
            if (target) {
                target.innerHTML = '<p class="form-error" data-mi-plan-error>' + esc(message) + '</p>';
            }
            return message;
        });
    }

    function guideHtml(caps) {
        var flags = capabilityFlags(caps);
        var html = '';
        if (flags.docker) {
            html += '<p class="wizard-desc">' + esc(translate('wizard.managed.guide_docker', 'This container cannot write the host configuration or restart itself without a configured channel. Use the exact commands below on the Docker host and the existing Settings page for runtime settings.')) + '</p>';
            html += '<div class="mi-docker-note" data-mi-guidance-docker>' +
                '<h3 class="wizard-heading">' + esc(translate('wizard.managed.docker_commands_title', 'Docker compose commands')) + '</h3>' +
                '<p class="form-hint">' + esc(translate('wizard.managed.docker_pull_guide', 'Update the image tag (for example BETTERDESK_IMAGE_TAG in .env) and pull/recreate:')) + '</p>' +
                '<pre class="mi-command" data-mi-compose-command>' + esc(flags.composeCommand) + '</pre>' +
                '<p class="form-hint">' + esc(translate('wizard.managed.docker_restart_guide', 'After changing environment values, recreate the containers:')) + '</p>' +
                '<pre class="mi-command" data-mi-restart-command>' + esc(flags.restartCommand) + '</pre>' +
                '<p class="form-hint">' + esc(translate('wizard.managed.docker_no_socket', 'No docker.sock mount is required or used. An optional host-side control channel can enable restart/pull from the panel.')) + '</p>' +
                '</div>';
            html += '<p class="form-hint mi-hot-settings">' +
                esc(translate('wizard.managed.hot_settings_note', 'Runtime settings stored in the database stay editable through the existing Go settings APIs.')) +
                ' <a class="btn-link" href="' + esc(flags.hotSettingsURL) + '" data-mi-settings-link>' +
                esc(translate('wizard.managed.open_settings', 'Open Settings')) + '</a></p>';
        } else {
            html += '<p class="wizard-desc">' + esc(translate('wizard.managed.guide_unavailable', 'Managed-instance changes are not available in this environment.')) + '</p>';
            var reasons = caps && caps.reasons && typeof caps.reasons === 'object' ? caps.reasons : {};
            var items = Object.keys(reasons).map(function (key) {
                return '<li><code>' + esc(key) + '</code> — ' + esc(reasons[key]) + '</li>';
            }).join('');
            if (items) html += '<ul class="mi-plan-list" data-mi-unavailable-reasons>' + items + '</ul>';
            html += '<p class="form-hint">' + esc(translate('wizard.managed.guide_baremetal_hint', 'Install the root host daemon (HOST_UPDATE_MODE=hostd) and configure its managed-instance allow-list, then reload this wizard.')) + '</p>';
        }
        return html;
    }

    function guidanceStep(ctx) {
        return {
            id: 'guidance',
            title: translate('wizard.managed.step_guidance', 'Deployment guidance'),
            nextLabel: translate('wizard.close', 'Close'),
            render: function () {
                var html = environmentBanner(ctx.capabilities);
                html += '<div class="mi-guidance" data-mi-guidance>' + guideHtml(ctx.capabilities) + '</div>';
                html += '<p class="form-error" data-mi-step-error role="alert" hidden></p>';
                return html;
            },
            bind: function () {},
            collect: function (body) {
                setStepError(body, '');
            },
            validate: function () { return ''; }
        };
    }

    /* ── Apply ──────────────────────────────────────────────────────────── */

    function applyResultHtml(data, caps) {
        data = data && typeof data === 'object' ? data : {};
        var flags = capabilityFlags(caps);
        var html = '';
        if (data.no_changes) {
            html += '<p>' + esc(translate('wizard.managed.no_changes', 'No configuration changes: there is nothing to write.')) + '</p>';
            return html;
        }
        var steps = Array.isArray(data.steps) ? data.steps : [];
        if (steps.length) {
            html += '<ul class="mi-plan-list" data-mi-apply-steps>' + steps.map(function (step) {
                var label = step.step || '';
                if (step.service) label += ' (' + step.service + ')';
                var stateText = step.ok ? translate('wizard.managed.step_ok', 'done') : (step.error || translate('wizard.managed.step_failed', 'failed'));
                return '<li>' + esc(label) + ' — ' + esc(stateText) + '</li>';
            }).join('') + '</ul>';
        }
        if (data.backup_path) {
            html += '<p class="form-hint" data-mi-apply-backup>' +
                esc(translate('wizard.managed.backup_created', 'Previous configuration backup: {path}', { path: data.backup_path })) + '</p>';
        }
        if (data.restart_required || (flags.docker && !flags.restartChannel && data.applied)) {
            html += '<div class="mi-restart-required" data-mi-apply-restart-required>' +
                '<p><span class="material-icons" aria-hidden="true">restart_alt</span>' +
                esc(translate('wizard.managed.restart_required', 'Restart required after apply')) + '</p>';
            if (data.compose_command) {
                html += '<p class="form-hint">' + esc(translate('wizard.managed.compose_command_label', 'Run on the Docker host:')) + '</p>' +
                    '<pre class="mi-command" data-mi-apply-compose>' + esc(data.compose_command) + '</pre>';
            }
            if (data.restart_command && data.restart_command !== data.compose_command) {
                html += '<pre class="mi-command">' + esc(data.restart_command) + '</pre>';
            }
            html += '</div>';
        }
        if (data.pulled) {
            html += '<p class="form-hint">' + esc(translate('wizard.managed.pulled', 'The host channel pulled and recreated the compose stack.')) + '</p>';
        }
        html += '<p class="form-hint mi-rollback-hint">' +
            esc(translate('wizard.managed.rollback_explained', 'A backup of the configuration is written before any change; if a later step fails, BetterDesk restores the previous configuration automatically.')) + '</p>';
        return html;
    }

    function applyManagedInstance(ctx, state) {
        var flags = capabilityFlags(ctx.capabilities);
        if (!flags.writeConfig && !flags.writeTls) {
            return Promise.resolve({
                doneTitle: translate('wizard.managed.guide_done_title', 'Deployment guidance'),
                doneText: flags.docker
                    ? translate('wizard.managed.guide_done_docker', 'Run the prepared compose commands on the Docker host and manage runtime settings in Settings.')
                    : translate('wizard.managed.guide_done_unavailable', 'Enable the host daemon managed-instance allow-list and open this wizard again.'),
                html: guideHtml(ctx.capabilities)
            });
        }
        var initial = ctx.initial;
        var payload = buildInstancePayload(state, initial, ctx.capabilities);
        return requestJSON(ENDPOINTS.plan, { method: 'POST', body: payload }).then(function (plan) {
            ctx.lastPlan = plan || {};
            if (plan && plan.no_changes) {
                return {
                    doneTitle: translate('wizard.managed.no_changes_title', 'No changes applied'),
                    doneText: translate('wizard.managed.no_changes', 'No configuration changes: there is nothing to write.'),
                    html: renderPlanHtml(plan, ctx.capabilities)
                };
            }
            return requestJSON(ENDPOINTS.apply, { method: 'POST', body: payload }).then(function (data) {
                state.tls_cert_pem = '';
                state.tls_key_pem = '';
                return requestJSON(ENDPOINTS.complete, { method: 'POST', body: {} }).then(function () {
                    var title = translate('wizard.managed.done_title', 'Instance configuration applied');
                    var text = data && data.restart_required
                        ? translate('wizard.managed.done_text_restart', 'The configuration was written. Restart the containers as shown to apply it.')
                        : translate('wizard.managed.done_text', 'The instance configuration was applied.');
                    return { doneTitle: title, doneText: text, html: applyResultHtml(data, ctx.capabilities) };
                }, function () {
                    return {
                        doneTitle: translate('wizard.managed.done_title', 'Instance configuration applied'),
                        doneText: translate('wizard.managed.done_text', 'The instance configuration was applied.'),
                        html: applyResultHtml(data, ctx.capabilities)
                    };
                });
            });
        }).catch(function (err) {
            var message = err && err.message ? err.message : String(err);
            var envelope = err && err.data && typeof err.data === 'object' ? err.data : null;
            var data = envelope && envelope.data && typeof envelope.data === 'object' ? envelope.data : null;
            if (data && data.rolled_back) {
                message += ' ' + translate('wizard.managed.rollback_done', 'The previous configuration was restored automatically from the backup.');
            } else if (data && data.backup_path) {
                message += ' ' + translate('wizard.managed.rollback_hint', 'Restore hint: the previous configuration is kept at {path}.', { path: data.backup_path });
            }
            throw new Error(message);
        });
    }

    /* ── Context and modal wiring ───────────────────────────────────────── */

    function loadContext(meta) {
        return Promise.all([
            loadJSON(ENDPOINTS.state),
            loadJSON(ENDPOINTS.capabilities)
        ]).then(function (results) {
            var stateData = results[0] && typeof results[0] === 'object' ? results[0] : {};
            var caps = results[1] && typeof results[1] === 'object' ? results[1] : { environment: 'baremetal', operations: {}, reasons: {} };
            var metaFromState = null;
            var wizards = Array.isArray(stateData.wizards) ? stateData.wizards : [];
            for (var i = 0; i < wizards.length; i++) {
                if (wizards[i] && wizards[i].id === 'managed-instance') { metaFromState = wizards[i]; break; }
            }
            var initial = createInitialState({ capabilities: caps });
            var ctx = {
                meta: Object.assign({}, metaFromState || {}, meta || {}),
                stateData: stateData,
                capabilities: caps,
                initial: initial,
                lastPlan: null,
                planError: '',
                writeFlow: function () {
                    var flags = capabilityFlags(caps);
                    return flags.writeConfig || flags.writeTls;
                }
            };
            return ctx;
        });
    }

    function buildSteps(ctx) {
        var plan = buildStepPlan(ctx.capabilities);
        var map = {
            address: addressStep,
            ports: portsStep,
            tls: tlsStep,
            config: configStep,
            services: servicesStep,
            preview: previewStep,
            guidance: guidanceStep
        };
        return plan.map(function (id) {
            return map[id] ? map[id](ctx) : null;
        }).filter(function (step) { return !!step; });
    }

    function buildModalConfig(ctx) {
        var meta = ctx.meta || {};
        var titleKey = meta.title_key || 'deployment.wizards.managed_instance.title';
        return {
            title: translate(titleKey, translate('deployment.wizards.managed_instance.title', 'Managed instance')),
            wizardId: 'managed-instance',
            initialState: ctx.initial,
            secretFields: SECRET_FIELDS.slice(),
            steps: buildSteps(ctx),
            summaryStep: null,
            critical: function (state, wizard) {
                var initial = wizard && wizard.initialState ? wizard.initialState : ctx.initial;
                return isCriticalChange(initial, state, ctx.capabilities);
            },
            complete: false,
            applyLabel: translate('wizard.managed.apply', 'Apply configuration'),
            apply: function (state) {
                return applyManagedInstance(ctx, state);
            },
            doneActions: function (result) {
                var actions = [{
                    label: translate('wizard.close', 'Close'),
                    primary: true,
                    onClick: function () { reloadPage(); }
                }];
                return actions;
            }
        };
    }

    function openManagedInstance(meta) {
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
        dep.registerWizard('managed-instance', function (meta) {
            return openManagedInstance(meta).catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('managed-instance wizard:', err);
            });
        });
    }

    function bindOpeners() {
        if (typeof document === 'undefined' || typeof document.addEventListener !== 'function') return;
        document.addEventListener('click', function (event) {
            var target = event.target;
            if (!target || typeof target.closest !== 'function') return;
            var trigger = target.closest('[data-open-deployment-wizard="managed-instance"]');
            if (!trigger) return;
            event.preventDefault();
            openManagedInstance().catch(function (err) {
                if (rootWindow.console && rootWindow.console.error) rootWindow.console.error('managed-instance wizard:', err);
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
        SECRET_FIELDS: SECRET_FIELDS,
        DRAFT_FIELDS: DRAFT_FIELDS,
        CONFIG_FIELDS: CONFIG_FIELDS,
        capabilityFlags: capabilityFlags,
        buildStepPlan: buildStepPlan,
        parseBool: parseBool,
        validPort: validPort,
        createInitialState: createInitialState,
        buildInstancePayload: buildInstancePayload,
        hasStateChanges: hasStateChanges,
        isCriticalChange: isCriticalChange,
        validateStepState: validateStepState,
        buildApplyFlow: buildApplyFlow,
        dockerGuideCommands: dockerGuideCommands,
        renderPlanHtml: renderPlanHtml,
        guideHtml: guideHtml,
        applyResultHtml: applyResultHtml,
        openManagedInstance: openManagedInstance
    };
    if (typeof window !== 'undefined') window.BetterDeskManagedInstanceWizard = exported;
    if (typeof module !== 'undefined' && module.exports) module.exports = exported;

    if (typeof document !== 'undefined') {
        if (typeof document.readyState === 'string' && document.readyState === 'loading') {
            document.addEventListener('DOMContentLoaded', init);
        } else {
            init();
        }
    }
})();
