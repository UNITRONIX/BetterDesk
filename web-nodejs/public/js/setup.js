/**
 * BetterDesk Console — "Quick start" deployment wizard (/setup).
 * Uses only BetterDeskWizard and console-kit.css controls.
 */
(function () {
    'use strict';

    function boot() {
        const host = document.getElementById('setup-wizard');
        if (!host || !window.BetterDeskWizard) return;

        const t = window.BetterDeskWizard.t;
        const esc = window.BetterDeskWizard.esc;
        const data = (window.BetterDesk && window.BetterDesk.setupData) || {};
        const endpoints = data.endpoints || {};
        const suggestedHost = data.suggestedHost || '';
        const suggestedRelay = suggestedHost ? (suggestedHost + ':21117') : '';

        const state = {
            locationMode: 'lan',
            public_server_id: endpoints.public_server_id || suggestedHost || '',
            public_relay_server: endpoints.public_relay_server || suggestedRelay || '',
            public_api_url: endpoints.public_api_url || (suggestedHost ? ('http://' + suggestedHost + ':21114') : ''),
            enrollmentMode: data.enrollmentMode || 'managed',
            method: 'pairing',
            pairingLabel: '',
        };

        async function api(url, options) {
            const opts = Object.assign({ credentials: 'same-origin' }, options || {});
            opts.headers = Object.assign({
                'Content-Type': 'application/json',
                'X-CSRF-Token': (window.BetterDesk && window.BetterDesk.csrfToken) || ''
            }, opts.headers || {});
            const res = await fetch(url, opts);
            let json = null;
            try { json = await res.json(); } catch (_) { /* ignore */ }
            if (!res.ok || (json && json.success === false)) {
                throw new Error((json && (json.error || json.message)) || t('errors.server_error', 'Request failed'));
            }
            return json;
        }

        function choiceCards(name, current, options) {
            return `<div class="choice-card-grid">${options.map((opt) => `
                <label class="choice-card${current === opt.value ? ' is-selected' : ''}">
                    <input type="radio" name="${name}" value="${opt.value}"${current === opt.value ? ' checked' : ''}>
                    <span class="choice-card-body">
                        <span class="choice-card-title">${esc(opt.title)}${opt.recommended ? ` <span class="badge">${esc(t('wizard.recommended', 'Recommended'))}</span>` : ''}</span>
                        <span class="choice-card-desc">${esc(opt.desc || '')}</span>
                    </span>
                </label>`).join('')}</div>`;
        }

        function markChoice(root, name) {
            root.querySelectorAll(`input[name="${name}"]`).forEach((input) => {
                const card = input.closest('.choice-card');
                if (card) card.classList.toggle('is-selected', input.checked);
            });
        }

        const wizard = window.BetterDeskWizard.create(host, {
            title: t('setup.title', 'Deployment wizard'),
            applyLabel: t('setup.apply_show_code', 'Apply and show code'),
            initialState: state,
            steps: [
                {
                    id: 'location',
                    title: t('setup.step1_title', 'Where does BetterDesk run?'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('setup.step1_desc', 'Choose how clients will reach this server.'))}</p>
                            ${choiceCards('location_mode', s.locationMode, [
                                { value: 'lan', title: t('setup.location_lan', 'Company network only'), desc: t('setup.location_lan_desc', 'Clients use the LAN address of this server.'), recommended: true },
                                { value: 'public', title: t('setup.location_public', 'Public address'), desc: t('setup.location_public_desc', 'A domain name with HTTPS and forwarded ports.') },
                                { value: 'proxy', title: t('setup.location_proxy', 'Behind a reverse proxy'), desc: t('setup.location_proxy_desc', 'The proxy terminates TLS and forwards to BetterDesk.') }
                            ])}
                            <div class="wizard-fields" style="margin-top:16px;">
                                <div class="form-group">
                                    <label class="form-label" for="setup-server-id">${esc(t('setup.field_server_id', 'Server ID / public address'))}</label>
                                    <input class="form-input" id="setup-server-id" name="public_server_id" type="text" autocomplete="off" value="${esc(s.public_server_id)}" placeholder="desk.example.com">
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="setup-relay">${esc(t('setup.field_relay', 'Relay server'))}</label>
                                    <input class="form-input" id="setup-relay" name="public_relay_server" type="text" autocomplete="off" value="${esc(s.public_relay_server)}" placeholder="desk.example.com:21117">
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="setup-api">${esc(t('setup.field_api', 'API server'))}</label>
                                    <input class="form-input" id="setup-api" name="public_api_url" type="text" autocomplete="off" value="${esc(s.public_api_url)}" placeholder="https://desk.example.com">
                                </div>
                                ${suggestedHost ? `<div class="wizard-inline-actions">
                                    <button type="button" class="btn btn-secondary btn-sm" data-use-host>${esc(t('setup.use_this_address', 'Use this address'))} (${esc(suggestedHost)})</button>
                                    <span class="wizard-help">${esc(t('setup.addresses_help', 'Clients will receive these addresses.'))}</span>
                                </div>` : ''}
                            </div>`;
                    },
                    bind(root, w, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'location_mode') {
                                s.locationMode = event.target.value;
                                markChoice(root, 'location_mode');
                            }
                            if (['public_server_id', 'public_relay_server', 'public_api_url'].includes(event.target.name)) {
                                s[event.target.name] = event.target.value.trim();
                            }
                        });
                        root.addEventListener('input', (event) => {
                            if (['public_server_id', 'public_relay_server', 'public_api_url'].includes(event.target.name)) {
                                s[event.target.name] = event.target.value.trim();
                            }
                        });
                        root.querySelector('[data-use-host]')?.addEventListener('click', () => {
                            s.public_server_id = suggestedHost;
                            s.public_relay_server = suggestedRelay;
                            s.public_api_url = suggestedHost ? ('http://' + suggestedHost + ':21114') : '';
                            root.querySelector('#setup-server-id').value = s.public_server_id;
                            root.querySelector('#setup-relay').value = s.public_relay_server;
                            root.querySelector('#setup-api').value = s.public_api_url;
                            w.updateSummary();
                        });
                    },
                    collect(root, s) {
                        s.public_server_id = (root.querySelector('#setup-server-id')?.value || '').trim();
                        s.public_relay_server = (root.querySelector('#setup-relay')?.value || '').trim();
                        s.public_api_url = (root.querySelector('#setup-api')?.value || '').trim();
                    },
                    validate(s) {
                        if (!s.public_server_id) return t('setup.error_server_id', 'Enter the server address clients should connect to.');
                        if (/\s|\//.test(s.public_server_id)) return t('setup.error_server_id_format', 'Enter only a host name or IP address, for example desk.example.com.');
                        if (s.public_api_url && !/^https?:\/\/[^\s]+$/i.test(s.public_api_url)) return t('setup.error_api_url', 'The API address must start with http:// or https://.');
                        return null;
                    }
                },
                {
                    id: 'security',
                    title: t('setup.step2_title', 'First security settings'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('setup.step2_desc', 'Decide which new devices may join the server.'))}</p>
                            ${choiceCards('enrollment_mode', s.enrollmentMode, [
                                { value: 'managed', title: t('setup.enrollment_managed', 'New devices require approval'), desc: t('setup.enrollment_managed_desc', 'You approve each device before it can connect.'), recommended: true },
                                { value: 'open', title: t('setup.enrollment_open', 'Any device can connect immediately'), desc: t('setup.enrollment_open_desc', 'Faster setup; every client that knows the address can register.') },
                                { value: 'locked', title: t('setup.enrollment_locked', 'Only devices with a token'), desc: t('setup.enrollment_locked_desc', 'Registration is blocked until you create an enrollment token.') }
                            ])}
                            <div class="wizard-fields" style="margin-top:16px;">
                                <div class="inline-note">
                                    <span class="material-icons" aria-hidden="true">security</span>
                                    <span>${esc(t('setup.step2_account_note', 'Protect your administrator account before inviting users:'))}</span>
                                </div>
                                <div class="wizard-check-list">
                                    <div class="wizard-check-item"><span>${esc(t('setup.account_2fa', 'Enable two-factor authentication (TOTP)'))}</span><a class="btn-link" href="/settings#auth" target="_blank" rel="noopener">${esc(t('setup.open_settings', 'Open settings'))}</a></div>
                                    <div class="wizard-check-item"><span>${esc(t('setup.account_password', 'Change the starting administrator password'))}</span><a class="btn-link" href="/settings#general" target="_blank" rel="noopener">${esc(t('setup.change_password', 'Change password'))}</a></div>
                                    <div class="wizard-check-item"><span>${esc(t('setup.account_admins', 'Review administrator accounts'))}</span><a class="btn-link" href="/users" target="_blank" rel="noopener">${esc(t('setup.review_users', 'Open users'))}</a></div>
                                </div>
                            </div>`;
                    },
                    bind(root, w, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'enrollment_mode') {
                                s.enrollmentMode = event.target.value;
                                markChoice(root, 'enrollment_mode');
                            }
                        });
                    }
                },
                {
                    id: 'first-device',
                    title: t('setup.step3_title', 'Add the first computer'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('setup.step3_desc', 'Choose how you want to connect the first computer.'))}</p>
                            ${choiceCards('setup_method', s.method, [
                                { value: 'pairing', title: t('setup.method_pairing', 'Pairing code'), desc: t('setup.method_pairing_desc', 'Apply the settings and get a one-time code to type in the client.'), recommended: true },
                                { value: 'quick-support', title: t('setup.method_quick_support', 'Quick Support installer'), desc: t('setup.method_quick_support_desc', 'Prepare a ready-to-run support package for this computer.') },
                                { value: 'own-package', title: t('setup.method_own_package', 'I already have my own package'), desc: t('setup.method_own_package_desc', 'Open the client packages page after applying.') }
                            ])}
                            <div class="form-group" style="margin-top:16px;">
                                <label class="form-label" for="setup-pairing-label">${esc(t('setup.pairing_label', 'Device label (optional)'))}</label>
                                <input class="form-input" id="setup-pairing-label" name="pairingLabel" type="text" maxlength="64" value="${esc(s.pairingLabel)}" placeholder="${esc(t('pairing.label_placeholder', 'Office reception PC'))}">
                            </div>`;
                    },
                    bind(root, w, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'setup_method') {
                                s.method = event.target.value;
                                markChoice(root, 'setup_method');
                            }
                        });
                        root.querySelector('#setup-pairing-label')?.addEventListener('input', (event) => {
                            s.pairingLabel = event.target.value.trim();
                        });
                    }
                },
                {
                    id: 'summary',
                    title: t('setup.step4_title', 'Summary'),
                    render(s) {
                        const incomplete = !s.public_server_id || s.enrollmentMode === 'open';
                        return `
                            <p class="wizard-desc">${esc(t('setup.step4_desc', 'Review the changes. Nothing is saved until you confirm.'))}</p>
                            <div class="summary-list">
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('setup.summary_location', 'Server address'))}</span><span class="summary-list-value">${esc(s.public_server_id || '—')}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('setup.summary_enrollment', 'Device enrollment'))}</span><span class="summary-list-value">${esc(t('setup.enrollment_' + s.enrollmentMode, s.enrollmentMode))}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('setup.summary_method', 'First computer'))}</span><span class="summary-list-value">${esc(t('setup.method_' + s.method.replace(/-/g, '_'), s.method))}</span></div>
                            </div>
                            ${incomplete ? `<div class="inline-note inline-note-warning"><span class="material-icons" aria-hidden="true">warning</span><span>${esc(t('setup.incomplete_warning', 'Some values are missing or open enrollment is enabled. You can complete them later in Settings.'))}</span></div>` : ''}`;
                    },
                    validate() { return null; }
                }
            ],
            summary(s) {
                return [
                    { label: t('setup.summary_location', 'Server address'), value: s.public_server_id || '—' },
                    { label: t('setup.summary_enrollment', 'Enrollment'), value: t('setup.enrollment_' + s.enrollmentMode, s.enrollmentMode) },
                    { label: t('setup.summary_method', 'First computer'), value: t('setup.method_' + s.method.replace(/-/g, '_'), s.method) },
                ];
            },
            async apply(s) {
                await api('/api/settings/public-endpoints', {
                    method: 'PUT',
                    body: {
                        public_server_id: s.public_server_id,
                        public_relay_server: s.public_relay_server,
                        public_api_url: s.public_api_url
                    }
                });
                await api('/api/settings/enrollment', {
                    method: 'PUT',
                    body: { mode: s.enrollmentMode }
                });
                let pairing = null;
                let pairingError = '';
                if (s.method === 'pairing') {
                    try {
                        const res = await api('/api/panel/pairing/codes', {
                            method: 'POST',
                            body: { label: s.pairingLabel || '' }
                        });
                        pairing = res;
                    } catch (err) {
                        pairingError = err.message || String(err);
                    }
                }
                return { pairing, pairingError, method: s.method };
            },
            doneTitle: t('setup.done_title', 'Server is ready'),
            doneText: t('setup.done_text', 'The address and enrollment mode are saved.'),
            doneActions(result, s) {
                const actions = [{ label: t('setup.back_overview', 'Back to overview'), href: '/', primary: true }];
                if (s.method === 'pairing' && result.pairingError) {
                    actions.unshift({ label: t('setup.open_pairing', 'Open pairing page'), href: '/pairing', primary: true });
                }
                if (s.method === 'quick-support') actions.unshift({ label: t('setup.open_quick_support', 'Open Quick Support'), href: '/quick-support', primary: true });
                if (s.method === 'own-package') actions.unshift({ label: t('setup.open_client_builds', 'Open client packages'), href: '/client-builds', primary: true });
                return actions;
            },
            onApplied(result, s, w) {
                const hostEl = w.container.querySelector('.wizard-done');
                if (!hostEl) return;
                const card = document.createElement('div');
                card.className = 'wizard-result';
                if (s.method === 'pairing' && result.pairing && result.pairing.code) {
                    card.innerHTML = `
                        <div class="setup-code-card">
                            <span class="setup-code-value" id="setup-pairing-code">${esc(result.pairing.code)}</span>
                            <button type="button" class="btn btn-secondary" id="setup-copy-code">
                                <span class="material-icons" aria-hidden="true">content_copy</span>
                                ${esc(t('pairing.copy', 'Copy code'))}
                            </button>
                        </div>
                        <ol class="setup-next-steps" style="margin-top:12px;">
                            <li>${esc(t('setup.install_step1', 'Install the BetterDesk or RustDesk client on the computer.'))}</li>
                            <li>${esc(t('setup.install_step2', 'Enter the code shown above in the client pairing screen.'))}</li>
                            <li>${esc(t('setup.install_step3', 'The computer appears in Devices after pairing.'))}</li>
                        </ol>`;
                    card.querySelector('#setup-copy-code')?.addEventListener('click', async () => {
                        try {
                            await navigator.clipboard.writeText(result.pairing.code);
                            if (window.Toast && typeof window.Toast.success === 'function') window.Toast.success(t('pairing.copied', 'Code copied'));
                        } catch (_) { /* clipboard unavailable */ }
                    });
                } else if (s.method === 'pairing') {
                    card.innerHTML = `<div class="inline-note inline-note-warning"><span class="material-icons" aria-hidden="true">info</span><span>${esc(t('setup.pairing_unavailable', 'The pairing code could not be generated. Open the pairing page to try again.'))}</span></div>`;
                }
                const body = hostEl.querySelector('.wizard-done-body');
                if (body) body.appendChild(card);
            }
        });

        return wizard;
    }

    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
    else boot();
})();
