/**
 * BetterDesk Console — simple configurators and advanced wizards opened from
 * Settings / Client hub cards. All controls come from console-kit.css.
 */
(function () {
    'use strict';

    const W = () => window.BetterDeskWizard;

    function t(key, fallback) {
        return W() ? W().t(key, fallback) : (fallback || key);
    }

    function esc(value) {
        return W() ? W().esc(value) : String(value == null ? '' : value);
    }

    async function api(url, options) {
        return window.Utils.api(url, options || {});
    }

    function choiceCards(name, current, options) {
        return `<div class="choice-card-grid">${options.map((opt) => `
            <label class="choice-card${current === opt.value ? ' is-selected' : ''}">
                <input type="radio" name="${name}" value="${esc(opt.value)}"${current === opt.value ? ' checked' : ''}>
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

    function completionHtml(message, ok) {
        return `<p class="wizard-test-result ${ok ? 'is-ok' : 'is-error'}" role="status">${esc(message)}</p>`;
    }

    function noop() {}

    // ── Security & access wizard ───────────────────────────────────────────

    async function openSecurity() {
        const [enrollment, sessions, totp] = await Promise.all([
            api('/api/settings/enrollment').catch(() => null),
            api('/api/settings/client-sessions').catch(() => null),
            api('/api/auth/totp/status').catch(() => null),
        ]);
        const initial = {
            originalMode: (enrollment && enrollment.mode) || 'managed',
            mode: (enrollment && enrollment.mode) || 'managed',
            rich_approve: enrollment ? enrollment.rich_approve !== false : true,
            tag_picker: enrollment ? enrollment.tag_picker !== false : true,
            expiry_days: (sessions && sessions.expiry_days) || 7,
            sliding: sessions ? sessions.sliding !== false : true,
            max_days: (sessions && sessions.max_days) || 30,
            totpEnabled: !!(totp && (totp.enabled || totp.totpEnabled || totp.data && totp.data.enabled)),
        };
        const modeLabels = {
            managed: t('setup.enrollment_managed', 'Approval required'),
            open: t('setup.enrollment_open', 'Open'),
            locked: t('setup.enrollment_locked', 'Token only')
        };
        const w = W().openModal({
            title: t('wizard.security.title', 'Access security'),
            initialState: initial,
            steps: [
                {
                    id: 'enrollment',
                    title: t('wizard.security.step1_title', 'Adding devices'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.security.step1_desc', 'Choose how new devices may register on this server.'))}</p>
                            ${choiceCards('enrollment_mode', s.mode, [
                                { value: 'managed', title: t('setup.enrollment_managed', 'New devices require approval'), desc: t('setup.enrollment_managed_desc', 'You approve each device before it can connect.'), recommended: true },
                                { value: 'open', title: t('setup.enrollment_open', 'Any device can connect immediately'), desc: t('setup.enrollment_open_desc', 'Faster setup; every client that knows the address can register.') },
                                { value: 'locked', title: t('setup.enrollment_locked', 'Only devices with a token'), desc: t('setup.enrollment_locked_desc', 'Registration is blocked until you create an enrollment token.') }
                            ])}
                            <details class="wizard-help" style="margin-top:14px;">
                                <summary>${esc(t('wizard.more_options', 'More options'))}</summary>
                                <label class="form-check" style="margin-top:8px;"><input type="checkbox" name="rich_approve"${s.rich_approve ? ' checked' : ''}>${esc(t('wizard.security.rich_approve', 'Require full device details when approving'))}</label>
                                <label class="form-check" style="margin-top:6px;"><input type="checkbox" name="tag_picker"${s.tag_picker ? ' checked' : ''}>${esc(t('wizard.security.tag_picker', 'Let the approver assign a device tag'))}</label>
                            </details>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'enrollment_mode') { s.mode = event.target.value; markChoice(root, 'enrollment_mode'); }
                            if (event.target.name === 'rich_approve') s.rich_approve = event.target.checked;
                            if (event.target.name === 'tag_picker') s.tag_picker = event.target.checked;
                        });
                    }
                },
                {
                    id: 'account',
                    title: t('wizard.security.step2_title', 'Account protection'),
                    render(s) {
                        const totpLabel = s.totpEnabled
                            ? t('wizard.security.totp_on', 'Two-factor authentication is enabled')
                            : t('wizard.security.totp_off', 'Two-factor authentication is not enabled');
                        return `
                            <p class="wizard-desc">${esc(t('wizard.security.step2_desc', 'Check the administrator account before opening access.'))}</p>
                            <div class="wizard-check-list">
                                <div class="wizard-check-item"><span>${esc(totpLabel)}</span><a class="btn-link" href="/settings#auth">${esc(t('wizard.security.open_2fa', 'Open 2FA settings'))}</a></div>
                                <div class="wizard-check-item"><span>${esc(t('setup.account_password', 'Change the starting administrator password'))}</span><a class="btn-link" href="/settings#general">${esc(t('setup.change_password', 'Change password'))}</a></div>
                                <div class="wizard-check-item"><span>${esc(t('setup.account_admins', 'Review administrator accounts'))}</span><a class="btn-link" href="/users">${esc(t('setup.review_users', 'Open users'))}</a></div>
                            </div>`;
                    }
                },
                {
                    id: 'sessions',
                    title: t('wizard.security.step3_title', 'Client sessions'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.security.step3_desc', 'How long may a signed-in RustDesk client keep its session?'))}</p>
                            ${choiceCards('expiry_days', String(s.expiry_days), [
                                { value: '7', title: t('wizard.security.days7', '7 days'), desc: t('wizard.security.days7_desc', 'Recommended for most deployments.'), recommended: true },
                                { value: '14', title: t('wizard.security.days14', '14 days'), desc: t('wizard.security.days14_desc', 'Fewer sign-ins on trusted workstations.') },
                                { value: '30', title: t('wizard.security.days30', '30 days'), desc: t('wizard.security.days30_desc', 'Long-lived sessions; rotate access carefully.') }
                            ])}
                            <div class="wizard-fields" style="margin-top:14px;">
                                <label class="form-check"><input type="checkbox" name="sliding"${s.sliding ? ' checked' : ''}>${esc(t('wizard.security.sliding', 'Extend the session while the client is active'))}</label>
                                <div class="form-group">
                                    <label class="form-label" for="wiz-max-days">${esc(t('wizard.security.max_days', 'Maximum session length (days)'))}</label>
                                    <select class="form-select" id="wiz-max-days" name="max_days">
                                        ${[30, 60, 90].map((n) => `<option value="${n}"${Number(s.max_days) === n ? ' selected' : ''}>${n}</option>`).join('')}
                                    </select>
                                </div>
                            </div>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'expiry_days') { s.expiry_days = Number(event.target.value); markChoice(root, 'expiry_days'); }
                            if (event.target.name === 'sliding') s.sliding = event.target.checked;
                            if (event.target.name === 'max_days') s.max_days = Number(event.target.value);
                        });
                    }
                },
                {
                    id: 'summary',
                    title: t('wizard.security.step4_title', 'Summary'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.review_changes', 'Review the changes before applying them.'))}</p>
                            <div class="summary-list">
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.security.summary_mode', 'Device enrollment'))}</span><span class="summary-list-value">${esc(modeLabels[s.mode] || s.mode)}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.security.summary_sessions', 'Client sessions'))}</span><span class="summary-list-value">${esc(s.expiry_days)} ${esc(t('wizard.security.days_short', 'days'))}${s.sliding ? ', + ' + esc(t('wizard.security.sliding_short', 'extended')) : ''}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.security.summary_max', 'Maximum session'))}</span><span class="summary-list-value">${esc(s.max_days)} ${esc(t('wizard.security.days_short', 'days'))}</span></div>
                            </div>
                            <p class="wizard-help">${esc(t('wizard.security.restart_note', 'Session changes apply to new client sessions.'))}</p>`;
                    }
                }
            ],
            summary(s) {
                return [
                    { label: t('wizard.security.summary_mode', 'Device enrollment'), value: modeLabels[s.mode] || s.mode },
                    { label: t('wizard.security.summary_sessions', 'Client sessions'), value: `${s.expiry_days} d` },
                    { label: t('wizard.security.summary_max', 'Maximum session'), value: `${s.max_days} d` },
                ];
            },
            async apply(s) {
                await api('/api/settings/enrollment', {
                    method: 'PUT',
                    body: { mode: s.mode, rich_approve: !!s.rich_approve, tag_picker: !!s.tag_picker }
                });
                await api('/api/settings/client-sessions', {
                    method: 'PUT',
                    body: { expiry_days: Number(s.expiry_days), sliding: !!s.sliding, max_days: Number(s.max_days) }
                });
                return {};
            },
            doneTitle: t('wizard.security.done_title', 'Access security updated'),
            doneText: t('wizard.security.done_text', 'Enrollment and client session rules are saved.'),
            doneActions() {
                return [{ label: t('wizard.close', 'Close'), primary: true, onClick: () => w.close() }];
            }
        });
        return w;
    }

    // ── Email & notifications wizard ───────────────────────────────────────

    async function openEmail() {
        let smtp = {};
        let signIn = {};
        try { smtp = (await api('/api/settings/email/smtp')) || {}; } catch (_) { smtp = {}; }
        try { signIn = (await api('/api/settings/email/sign-in')) || {}; } catch (_) { signIn = {}; }
        const initial = {
            provider: 'smtp',
            host: smtp.host || '',
            port: smtp.port || 587,
            secure: !!smtp.secure,
            user: smtp.user || '',
            pass: '',
            from: smtp.from || '',
            passSaved: !!(smtp.configured && smtp.pass),
            alert_email: smtp.alert_email || '',
            emailLoginEnabled: !!signIn.emailLoginEnabled,
            emailLoginRequired: !!signIn.emailLoginRequired,
            testTo: smtp.alert_email || '',
            testStatus: ''
        };
        const presets = {
            smtp: { host: initial.host, port: initial.port || 587, secure: !!initial.secure },
            gmail: { host: 'smtp.gmail.com', port: 587, secure: false },
            m365: { host: 'smtp.office365.com', port: 587, secure: false },
            disabled: { host: '', port: 587, secure: false }
        };
        const w = W().openModal({
            title: t('wizard.email.title', 'Email & notifications'),
            initialState: initial,
            steps: [
                {
                    id: 'provider',
                    title: t('wizard.email.step1_title', 'Sending method'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.email.step1_desc', 'Where should BetterDesk send alerts and account e-mails?'))}</p>
                            ${choiceCards('email_provider', s.provider, [
                                { value: 'smtp', title: t('wizard.email.provider_smtp', 'Company SMTP server'), desc: t('wizard.email.provider_smtp_desc', 'Your own mail server or relay.'), recommended: true },
                                { value: 'gmail', title: 'Gmail / Google Workspace', desc: t('wizard.email.provider_gmail_desc', 'Use smtp.gmail.com with an app password.') },
                                { value: 'm365', title: 'Microsoft 365 / Outlook', desc: t('wizard.email.provider_m365_desc', 'Use smtp.office365.com with an app password.') },
                                { value: 'disabled', title: t('wizard.email.provider_disabled', 'Disabled — in-panel notifications only'), desc: t('wizard.email.provider_disabled_desc', 'No e-mail is sent; the notification bell still works.') }
                            ])}`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name !== 'email_provider') return;
                            s.provider = event.target.value;
                            markChoice(root, 'email_provider');
                            const preset = presets[s.provider];
                            if (preset && s.provider !== 'smtp') {
                                s.host = preset.host;
                                s.port = preset.port;
                                s.secure = preset.secure;
                            }
                        });
                    }
                },
                {
                    id: 'server',
                    title: t('wizard.email.step2_title', 'Server details'),
                    render(s) {
                        if (s.provider === 'disabled') {
                            return `<div class="inline-note"><span class="material-icons" aria-hidden="true">info</span><span>${esc(t('wizard.email.disabled_note', 'No SMTP server is needed. You can close the wizard and apply.'))}</span></div>`;
                        }
                        return `
                            <div class="wizard-fields">
                                <div class="form-row">
                                    <div class="form-group">
                                        <label class="form-label" for="wiz-smtp-host">${esc(t('settings.email.smtp_host'))}</label>
                                        <input class="form-input" id="wiz-smtp-host" name="smtp_host" type="text" autocomplete="off" value="${esc(s.host)}" placeholder="smtp.example.com">
                                    </div>
                                    <div class="form-group">
                                        <label class="form-label" for="wiz-smtp-port">${esc(t('settings.email.smtp_port'))}</label>
                                        <input class="form-input" id="wiz-smtp-port" name="smtp_port" type="number" min="1" max="65535" value="${esc(s.port)}">
                                    </div>
                                </div>
                                <label class="form-check"><input type="checkbox" name="smtp_secure"${s.secure ? ' checked' : ''}>${esc(t('settings.email.smtp_secure'))}</label>
                                <div class="form-row">
                                    <div class="form-group">
                                        <label class="form-label" for="wiz-smtp-user">${esc(t('settings.email.smtp_user'))}</label>
                                        <input class="form-input" id="wiz-smtp-user" name="smtp_user" type="text" autocomplete="off" value="${esc(s.user)}">
                                    </div>
                                    <div class="form-group">
                                        <label class="form-label" for="wiz-smtp-pass">${esc(t('settings.email.smtp_pass'))}</label>
                                        <input class="form-input" id="wiz-smtp-pass" name="smtp_pass" type="password" autocomplete="new-password" value="${esc(s.pass)}" placeholder="${esc(s.passSaved ? t('wizard.email.password_saved', 'Saved — leave empty to keep') : '')}">
                                    </div>
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="wiz-smtp-from">${esc(t('settings.email.smtp_from'))}</label>
                                    <input class="form-input" id="wiz-smtp-from" name="smtp_from" type="email" value="${esc(s.from)}" placeholder="alerts@example.com">
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="wiz-smtp-test-to">${esc(t('wizard.email.test_to', 'Send a test message to (optional)'))}</label>
                                    <div class="wizard-inline-actions">
                                        <input class="form-input" id="wiz-smtp-test-to" name="smtp_test_to" type="email" value="${esc(s.testTo)}" placeholder="ops@example.com" style="max-width:260px;">
                                        <button type="button" class="btn btn-secondary btn-sm" data-smtp-test>${esc(t('settings.email.smtp_test'))}</button>
                                    </div>
                                    <div data-smtp-test-result>${s.testStatus ? completionHtml(s.testStatus, s.testOk) : ''}</div>
                                </div>
                            </div>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            const map = { smtp_host: 'host', smtp_port: 'port', smtp_secure: 'secure', smtp_user: 'user', smtp_pass: 'pass', smtp_from: 'from', smtp_test_to: 'testTo' };
                            const key = map[event.target.name];
                            if (!key) return;
                            if (event.target.type === 'checkbox') s[key] = event.target.checked;
                            else if (key === 'port') s.port = parseInt(event.target.value, 10) || 587;
                            else s[key] = event.target.value.trim();
                        });
                        root.addEventListener('input', (event) => {
                            const map = { smtp_host: 'host', smtp_port: 'port', smtp_user: 'user', smtp_pass: 'pass', smtp_from: 'from', smtp_test_to: 'testTo' };
                            const key = map[event.target.name];
                            if (!key) return;
                            if (key === 'port') s.port = parseInt(event.target.value, 10) || 587;
                            else s[key] = event.target.value.trim();
                        });
                        root.querySelector('[data-smtp-test]')?.addEventListener('click', async (event) => {
                            const btn = event.currentTarget;
                            const out = root.querySelector('[data-smtp-test-result]');
                            s.pass = root.querySelector('[name="smtp_pass"]')?.value || '';
                            btn.disabled = true;
                            btn.setAttribute('aria-busy', 'true');
                            if (out) out.innerHTML = `<span class="form-hint">${esc(t('wizard.email.testing', 'Testing connection…'))}</span>`;
                            try {
                                const res = await api('/api/settings/email/smtp/test', {
                                    method: 'POST',
                                    body: {
                                        host: s.host, port: s.port, secure: !!s.secure, user: s.user, pass: s.pass,
                                        from: s.from, alert_email: s.alert_email, test_to: s.testTo
                                    }
                                });
                                const ok = !!(res && res.success);
                                s.testStatus = ok ? t('settings.email.smtp_test_success') : (res && res.error) || t('settings.email.smtp_test_failed');
                                s.testOk = ok;
                                if (out) out.innerHTML = completionHtml(s.testStatus, ok);
                            } catch (err) {
                                s.testStatus = err.message || t('settings.email.smtp_test_failed');
                                s.testOk = false;
                                if (out) out.innerHTML = completionHtml(s.testStatus, false);
                            } finally {
                                btn.disabled = false;
                                btn.removeAttribute('aria-busy');
                            }
                        });
                    },
                    collect(root, s) {
                        s.host = (root.querySelector('[name="smtp_host"]')?.value || '').trim();
                        s.port = parseInt(root.querySelector('[name="smtp_port"]')?.value, 10) || 587;
                        s.secure = !!root.querySelector('[name="smtp_secure"]')?.checked;
                        s.user = (root.querySelector('[name="smtp_user"]')?.value || '').trim();
                        s.pass = root.querySelector('[name="smtp_pass"]')?.value || '';
                        s.from = (root.querySelector('[name="smtp_from"]')?.value || '').trim();
                        s.testTo = (root.querySelector('[name="smtp_test_to"]')?.value || '').trim();
                    },
                    validate(s) {
                        if (s.provider === 'disabled') return null;
                        if (!s.host) return t('wizard.email.error_host', 'Enter the SMTP server address.');
                        if (!s.from) return t('wizard.email.error_from', 'Enter the sender address.');
                        return null;
                    }
                },
                {
                    id: 'notifications',
                    title: t('wizard.email.step3_title', 'Notifications'),
                    render(s) {
                        const disabled = s.provider === 'disabled';
                        return `
                            <div class="wizard-fields">
                                <div class="form-group">
                                    <label class="form-label" for="wiz-alert-email">${esc(t('settings.email.alert_email'))}</label>
                                    <input class="form-input" id="wiz-alert-email" name="alert_email" type="email" value="${esc(s.alert_email)}" placeholder="ops@example.com"${disabled ? ' disabled' : ''}>
                                    <span class="form-hint">${esc(t('settings.email.alert_email_hint'))}</span>
                                </div>
                                <label class="form-check"><input type="checkbox" name="email_login_enabled"${s.emailLoginEnabled ? ' checked' : ''}${disabled ? ' disabled' : ''}>${esc(t('settings.email.sign_in_enabled'))}</label>
                                <label class="form-check"><input type="checkbox" name="email_login_required"${s.emailLoginRequired ? ' checked' : ''}${disabled ? ' disabled' : ''}>${esc(t('settings.email.sign_in_required'))}</label>
                                <p class="wizard-help">${esc(t('wizard.email.panel_note', 'In-panel notifications are always available in the notification bell.'))}</p>
                            </div>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'alert_email') s.alert_email = event.target.value.trim();
                            if (event.target.name === 'email_login_enabled') {
                                s.emailLoginEnabled = event.target.checked;
                                if (!s.emailLoginEnabled) {
                                    s.emailLoginRequired = false;
                                    const req = root.querySelector('[name="email_login_required"]');
                                    if (req) req.checked = false;
                                }
                            }
                            if (event.target.name === 'email_login_required') {
                                s.emailLoginRequired = event.target.checked;
                                if (s.emailLoginRequired) {
                                    s.emailLoginEnabled = true;
                                    const en = root.querySelector('[name="email_login_enabled"]');
                                    if (en) en.checked = true;
                                }
                            }
                        });
                        root.addEventListener('input', (event) => {
                            if (event.target.name === 'alert_email') s.alert_email = event.target.value.trim();
                        });
                    }
                },
                {
                    id: 'summary',
                    title: t('wizard.email.step4_title', 'Summary'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.review_changes', 'Review the changes before applying them.'))}</p>
                            <div class="summary-list">
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.email.summary_provider', 'Sending method'))}</span><span class="summary-list-value">${esc(t('wizard.email.provider_' + s.provider, s.provider))}</span></div>
                                ${s.provider !== 'disabled' ? `<div class="summary-list-item"><span class="summary-list-label">${esc(t('settings.email.smtp_host'))}</span><span class="summary-list-value">${esc(s.host)}:${esc(s.port)}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.email.summary_login', 'E-mail sign-in'))}</span><span class="summary-list-value">${s.emailLoginRequired ? esc(t('wizard.email.login_required', 'Required')) : (s.emailLoginEnabled ? esc(t('wizard.email.login_optional', 'Enabled')) : esc(t('wizard.email.login_off', 'Disabled')))}</span></div>` : ''}
                            </div>
                            ${s.testStatus ? completionHtml(s.testStatus, s.testOk) : ''}`;
                    }
                }
            ],
            summary(s) {
                return [
                    { label: t('wizard.email.summary_provider', 'Sending method'), value: t('wizard.email.provider_' + s.provider, s.provider) },
                    { label: t('wizard.email.summary_login', 'E-mail sign-in'), value: s.emailLoginEnabled ? (s.emailLoginRequired ? t('wizard.email.login_required', 'Required') : t('wizard.email.login_optional', 'Enabled')) : t('wizard.email.login_off', 'Disabled') },
                ];
            },
            async apply(s) {
                if (s.provider === 'disabled') {
                    await api('/api/settings/email/sign-in', { method: 'PUT', body: { enabled: false } });
                    return {};
                }
                await api('/api/settings/email/smtp', {
                    method: 'PUT',
                    body: {
                        host: s.host, port: s.port, secure: !!s.secure, user: s.user, pass: s.pass,
                        from: s.from, alert_email: s.alert_email
                    }
                });
                await api('/api/settings/email/sign-in', {
                    method: 'PUT',
                    body: s.emailLoginRequired ? { required: true } : { enabled: !!s.emailLoginEnabled }
                });
                return {};
            },
            doneTitle: t('wizard.email.done_title', 'Email configured'),
            doneText: t('wizard.email.done_text', 'SMTP settings and notification choices are saved.'),
            doneActions() {
                return [{ label: t('wizard.close', 'Close'), primary: true, onClick: () => w.close() }];
            }
        });
        return w;
    }

    // ── Updates and backups wizard ─────────────────────────────────────────

    async function openUpdatesBackup() {
        let channelInfo = {};
        let scheduleInfo = {};
        let backupPref = { enabled: true };
        const results = await Promise.all([
            api('/api/settings/updates/channel').catch(() => null),
            api('/api/settings/backup/schedule').catch(() => null),
            api('/api/settings/updates/backup-before').catch(() => null),
        ]);
        channelInfo = results[0] || {};
        scheduleInfo = results[1] || {};
        backupPref = results[2] || { enabled: true };
        const schedule = scheduleInfo.schedule || {};
        const interval = Number(schedule.intervalHours || 24);
        const intervalChoice = !schedule.enabled ? 'off' : (interval === 12 ? '12' : (interval === 168 ? '168' : '24'));
        const initial = {
            channel: channelInfo.channel === 'development' ? 'development' : 'stable',
            intervalChoice,
            retentionCount: Number(schedule.retentionCount) || 7,
            backupBeforeUpdate: backupPref.enabled !== false,
            destinationType: schedule.destinationType || 'local',
            destinationPath: schedule.destinationPath || '',
            localPath: schedule.destinationType === 'local' ? (schedule.destinationPath || '') : ''
        };
        const channelText = (c) => (c === 'development' ? t('updates.channel_development') : t('updates.channel_stable'));
        const intervalText = (v) => ({
            '24': t('wizard.updates.interval_daily', 'Every 24 hours'),
            '12': t('wizard.updates.interval_12h', 'Every 12 hours'),
            '168': t('wizard.updates.interval_weekly', 'Weekly'),
            'off': t('wizard.updates.interval_off', 'Disabled')
        }[v] || v);
        let wizardRef = null;
        const w = W().openModal({
            title: t('wizard.updates.title', 'Updates & backups'),
            initialState: initial,
            steps: [
                {
                    id: 'updates',
                    title: t('wizard.updates.step1_title', 'Updates'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.updates.step1_desc', 'Choose which release channel this console follows.'))}</p>
                            ${choiceCards('update_channel', s.channel, [
                                { value: 'stable', title: t('updates.channel_stable', 'Stable'), desc: t('wizard.updates.stable_desc', 'Tested releases for production use.'), recommended: true },
                                { value: 'development', title: t('updates.channel_development', 'Development (dev)'), desc: t('wizard.updates.dev_desc', 'Newest changes; may contain unfinished features.') }
                            ])}
                            <p class="wizard-help">${esc(t('wizard.updates.current_version', 'Installed version'))}: <strong>${esc((window.BetterDesk && window.BetterDesk.appVersion) || '')}</strong></p>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'update_channel') { s.channel = event.target.value; markChoice(root, 'update_channel'); }
                        });
                    }
                },
                {
                    id: 'backup',
                    title: t('wizard.updates.step2_title', 'Backups'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.updates.step2_desc', 'Automatic local backups keep a recovery point before changes.'))}</p>
                            ${choiceCards('backup_interval', s.intervalChoice, [
                                { value: '24', title: t('wizard.updates.interval_daily', 'Every 24 hours'), desc: t('wizard.updates.interval_daily_desc', 'Recommended default; one backup per day.'), recommended: true },
                                { value: '12', title: t('wizard.updates.interval_12h', 'Every 12 hours'), desc: t('wizard.updates.interval_12h_desc', 'Two recovery points per day.') },
                                { value: '168', title: t('wizard.updates.interval_weekly', 'Weekly'), desc: t('wizard.updates.interval_weekly_desc', 'For rarely changed installations.') },
                                { value: 'off', title: t('wizard.updates.interval_off', 'Disabled'), desc: t('wizard.updates.interval_off_desc', 'Manual backups only.') }
                            ])}
                            <div class="wizard-fields" style="margin-top:14px;">
                                <label class="form-check"><input type="checkbox" name="backup_before_update"${s.backupBeforeUpdate ? ' checked' : ''}>${esc(t('wizard.updates.backup_before', 'Create a backup before every update'))}</label>
                                <div class="form-group" style="max-width:220px;">
                                    <label class="form-label" for="wiz-retention">${esc(t('wizard.updates.retention', 'How many backups to keep?'))}</label>
                                    <input class="form-input" id="wiz-retention" name="retention_count" type="number" min="1" max="100" value="${esc(s.retentionCount)}">
                                </div>
                                <p class="wizard-help">${esc(t('wizard.updates.local_note', 'Backups are stored in the local data directory.'))}</p>
                            </div>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'backup_interval') { s.intervalChoice = event.target.value; markChoice(root, 'backup_interval'); }
                            if (event.target.name === 'backup_before_update') s.backupBeforeUpdate = event.target.checked;
                            if (event.target.name === 'retention_count') s.retentionCount = Math.min(100, Math.max(1, parseInt(event.target.value, 10) || 7));
                        });
                        root.addEventListener('input', (event) => {
                            if (event.target.name === 'retention_count') s.retentionCount = Math.min(100, Math.max(1, parseInt(event.target.value, 10) || 7));
                        });
                    }
                },
                {
                    id: 'summary',
                    title: t('wizard.updates.step3_title', 'Summary'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.review_changes', 'Review the changes before applying them.'))}</p>
                            <div class="summary-list">
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.updates.summary_channel', 'Update channel'))}</span><span class="summary-list-value">${esc(channelText(s.channel))}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.updates.summary_backup', 'Automatic backup'))}</span><span class="summary-list-value">${esc(intervalText(s.intervalChoice))}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.updates.retention', 'Backups kept'))}</span><span class="summary-list-value">${esc(s.retentionCount)}</span></div>
                            </div>
                            <p class="wizard-help">${esc(t('wizard.updates.smb_note', 'SMB network destinations are not connected yet and live in Lab.'))} <a class="btn-link" href="/lab">${esc(t('nav.lab'))}</a></p>`;
                    }
                }
            ],
            summary(s) {
                return [
                    { label: t('wizard.updates.summary_channel', 'Update channel'), value: channelText(s.channel) },
                    { label: t('wizard.updates.summary_backup', 'Automatic backup'), value: intervalText(s.intervalChoice) },
                    { label: t('wizard.updates.retention', 'Backups kept'), value: String(s.retentionCount) },
                ];
            },
            async apply(s) {
                await api('/api/settings/updates/channel', { method: 'POST', body: { channel: s.channel } });
                const enabled = s.intervalChoice !== 'off';
                const intervalHours = s.intervalChoice === 'off' ? 24 : Number(s.intervalChoice);
                await api('/api/settings/backup/schedule', {
                    method: 'PUT',
                    body: {
                        enabled,
                        intervalHours,
                        retentionCount: Number(s.retentionCount),
                        destinationType: s.destinationType === 'path' ? 'path' : 'local',
                        destinationPath: s.destinationType === 'path' ? s.destinationPath : ''
                    }
                });
                await api('/api/settings/updates/backup-before', { method: 'PUT', body: { enabled: !!s.backupBeforeUpdate } });
                return {
                    html: `<div class="wizard-inline-actions">
                        <button type="button" class="btn btn-secondary btn-sm" data-done-check-updates>${esc(t('wizard.updates.action_check', 'Check for updates'))}</button>
                        <button type="button" class="btn btn-secondary btn-sm" data-done-backup-now>${esc(t('wizard.updates.action_backup', 'Create a backup now'))}</button>
                    </div><p class="form-hint" data-done-status></p>`
                };
            },
            doneTitle: t('wizard.updates.done_title', 'Update and backup settings saved'),
            doneText: t('wizard.updates.done_text', 'The update channel and backup schedule are active.'),
            doneActions() {
                return [{ label: t('wizard.close', 'Close'), primary: true, onClick: () => w.close() }];
            },
            onDoneRender(container) {
                const status = container.querySelector('[data-done-status]');
                const setStatus = (msg, ok) => {
                    if (!status) return;
                    status.textContent = msg;
                    status.style.color = ok ? 'var(--accent-green, #3fb950)' : 'var(--accent-red, #f85149)';
                };
                container.querySelector('[data-done-check-updates]')?.addEventListener('click', async (event) => {
                    const btn = event.currentTarget;
                    btn.disabled = true; btn.setAttribute('aria-busy', 'true');
                    setStatus(t('wizard.updates.checking', 'Checking for updates…'), true);
                    try {
                        const res = await api('/api/settings/updates/check');
                        const avail = res && (res.update_available || res.updateAvailable || res.has_update);
                        setStatus(avail ? t('wizard.updates.check_available', 'An update is available.') : t('wizard.updates.check_up_to_date', 'You are running the latest version.'), true);
                    } catch (err) {
                        setStatus(err.message || t('updates.check_failed', 'Update check failed'), false);
                    } finally {
                        btn.disabled = false; btn.removeAttribute('aria-busy');
                    }
                });
                container.querySelector('[data-done-backup-now]')?.addEventListener('click', async (event) => {
                    const btn = event.currentTarget;
                    btn.disabled = true; btn.setAttribute('aria-busy', 'true');
                    setStatus(t('wizard.updates.backing_up', 'Creating backup…'), true);
                    try {
                        const res = await api('/api/settings/backup/schedule/run', { method: 'POST', body: {} });
                        setStatus(t('wizard.updates.backup_created', 'Backup created') + (res && res.filename ? ': ' + res.filename : ''), true);
                    } catch (err) {
                        setStatus(err.message || t('errors.server_error', 'Request failed'), false);
                    } finally {
                        btn.disabled = false; btn.removeAttribute('aria-busy');
                    }
                });
            }
        });
        wizardRef = w;
        return w;
    }

    // ── Appearance (basic console branding) wizard ─────────────────────────

    async function openAppearance() {
        let branding = {};
        try { branding = (await api('/api/settings/branding')) || {}; } catch (_) { branding = {}; }
        const colors = Object.assign({}, branding.colors || {});
        const initial = {
            themeMode: branding.themeMode === 'light' ? 'light' : 'dark',
            accentBlue: colors.accentBlue || '#4f6ef7',
            appName: branding.appName || 'BetterDesk',
            logoUrl: branding.logoUrl || '',
            colors
        };
        const w = W().openModal({
            title: t('wizard.appearance.title', 'Console appearance'),
            initialState: initial,
            steps: [
                {
                    id: 'theme',
                    title: t('wizard.appearance.step1_title', 'Theme'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.appearance.step1_desc', 'Choose the console theme.'))}</p>
                            ${choiceCards('theme_mode', s.themeMode, [
                                { value: 'dark', title: t('wizard.appearance.theme_dark', 'Dark'), desc: t('wizard.appearance.theme_dark_desc', 'Low-light console theme.'), recommended: true },
                                { value: 'light', title: t('wizard.appearance.theme_light', 'Light'), desc: t('wizard.appearance.theme_light_desc', 'Bright console theme.') }
                            ])}`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'theme_mode') { s.themeMode = event.target.value; markChoice(root, 'theme_mode'); }
                        });
                    }
                },
                {
                    id: 'accent',
                    title: t('wizard.appearance.step2_title', 'Accent color'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.appearance.step2_desc', 'Used for primary actions and highlights.'))}</p>
                            ${choiceCards('accent_preset', s.accentBlue.toLowerCase(), [
                                { value: '#4f6ef7', title: t('wizard.appearance.accent_blue', 'Blue'), desc: '#4f6ef7', recommended: true },
                                { value: '#2ea44f', title: t('wizard.appearance.accent_green', 'Green'), desc: '#2ea44f' },
                                { value: '#4f5d6b', title: t('wizard.appearance.accent_slate', 'Slate'), desc: '#4f5d6b' }
                            ])}
                            <div class="form-group" style="margin-top:12px;max-width:240px;">
                                <label class="form-label" for="wiz-accent-custom">${esc(t('wizard.appearance.custom_color', 'Custom color (hex)'))}</label>
                                <input class="form-input" id="wiz-accent-custom" name="accent_custom" type="text" pattern="#[0-9A-Fa-f]{6}" value="${esc(s.accentBlue)}">
                            </div>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'accent_preset') {
                                s.accentBlue = event.target.value;
                                markChoice(root, 'accent_preset');
                                const custom = root.querySelector('[name="accent_custom"]');
                                if (custom) custom.value = s.accentBlue;
                            }
                            if (event.target.name === 'accent_custom' && /^#[0-9a-fA-F]{6}$/.test(event.target.value.trim())) {
                                s.accentBlue = event.target.value.trim();
                            }
                        });
                        root.addEventListener('input', (event) => {
                            if (event.target.name === 'accent_custom' && /^#[0-9a-fA-F]{6}$/.test(event.target.value.trim())) {
                                s.accentBlue = event.target.value.trim();
                            }
                        });
                    },
                    collect(root, s) {
                        const custom = root.querySelector('[name="accent_custom"]')?.value.trim();
                        if (custom) s.accentBlue = custom;
                    },
                    validate(s) {
                        if (!/^#[0-9a-fA-F]{6}$/.test(String(s.accentBlue || ''))) {
                            return t('wizard.appearance.error_color', 'Enter a color as #RRGGBB.');
                        }
                        return null;
                    }
                },
                {
                    id: 'identity',
                    title: t('wizard.appearance.step3_title', 'Name and logo'),
                    render(s) {
                        return `
                            <div class="wizard-fields">
                                <div class="form-group">
                                    <label class="form-label" for="wiz-app-name">${esc(t('branding.app_name'))}</label>
                                    <input class="form-input" id="wiz-app-name" name="app_name" type="text" maxlength="50" value="${esc(s.appName)}">
                                </div>
                                <div class="form-group">
                                    <label class="form-label" for="wiz-logo-url">${esc(t('branding.logo_url'))}</label>
                                    <input class="form-input" id="wiz-logo-url" name="logo_url" type="url" value="${esc(s.logoUrl)}" placeholder="https://example.com/logo.png">
                                    <span class="form-hint">${esc(t('wizard.appearance.logo_hint', 'Optional. Use an absolute http(s) URL; leave empty for the default logo.'))}</span>
                                </div>
                            </div>`;
                    },
                    bind(root, wz, s) {
                        root.addEventListener('change', (event) => {
                            if (event.target.name === 'app_name') s.appName = event.target.value.trim();
                            if (event.target.name === 'logo_url') s.logoUrl = event.target.value.trim();
                        });
                        root.addEventListener('input', (event) => {
                            if (event.target.name === 'app_name') s.appName = event.target.value.trim();
                            if (event.target.name === 'logo_url') s.logoUrl = event.target.value.trim();
                        });
                    },
                    collect(root, s) {
                        s.appName = (root.querySelector('[name="app_name"]')?.value || '').trim();
                        s.logoUrl = (root.querySelector('[name="logo_url"]')?.value || '').trim();
                    },
                    validate(s) {
                        if (!s.appName) return t('wizard.appearance.error_name', 'Enter the console name.');
                        return null;
                    }
                },
                {
                    id: 'summary',
                    title: t('wizard.appearance.step4_title', 'Summary'),
                    render(s) {
                        return `
                            <p class="wizard-desc">${esc(t('wizard.review_changes', 'Review the changes before applying them.'))}</p>
                            <div class="summary-list">
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.appearance.summary_theme', 'Theme'))}</span><span class="summary-list-value">${esc(s.themeMode)}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('wizard.appearance.summary_accent', 'Accent color'))}</span><span class="summary-list-value">${esc(s.accentBlue)}</span></div>
                                <div class="summary-list-item"><span class="summary-list-label">${esc(t('branding.app_name'))}</span><span class="summary-list-value">${esc(s.appName)}</span></div>
                            </div>
                            <p class="wizard-help">${esc(t('wizard.appearance.advanced_note', 'Fonts, backgrounds and login screens stay in the advanced appearance panel below.'))}</p>`;
                    }
                }
            ],
            summary(s) {
                return [
                    { label: t('wizard.appearance.summary_theme', 'Theme'), value: s.themeMode },
                    { label: t('wizard.appearance.summary_accent', 'Accent color'), value: s.accentBlue },
                    { label: t('branding.app_name'), value: s.appName },
                ];
            },
            async apply(s) {
                const colors = Object.assign({}, s.colors || {});
                colors.accentBlue = s.accentBlue;
                await api('/api/settings/branding', {
                    method: 'POST',
                    body: {
                        appName: s.appName,
                        themeMode: s.themeMode,
                        logoUrl: s.logoUrl,
                        logoType: s.logoUrl ? 'image' : undefined,
                        colors
                    }
                });
                return {};
            },
            doneTitle: t('wizard.appearance.done_title', 'Appearance updated'),
            doneText: t('wizard.appearance.done_text', 'Save is complete; reload the page to see the new theme.'),
            doneActions() {
                return [
                    { label: t('wizard.appearance.reload', 'Reload page'), primary: true, onClick: () => window.location.reload() },
                    { label: t('wizard.close', 'Close'), onClick: () => w.close() }
                ];
            }
        });
        return w;
    }

    // ── Dispatcher ─────────────────────────────────────────────────────────

    const openers = {
        security: openSecurity,
        email: openEmail,
        'updates-backup': openUpdatesBackup,
        appearance: openAppearance
    };

    function open(id) {
        const fn = openers[id];
        if (!fn || !window.BetterDeskWizard) return;
        Promise.resolve(fn()).catch((err) => {
            if (window.Notifications && typeof window.Notifications.error === 'function') {
                window.Notifications.error(err && err.message ? err.message : String(err));
            } else {
                console.error('[wizard]', err);
            }
        });
    }

    document.addEventListener('click', (event) => {
        const btn = event.target.closest && event.target.closest('[data-open-wizard]');
        if (!btn) return;
        event.preventDefault();
        open(btn.getAttribute('data-open-wizard'));
    });

    window.BetterDeskSettingsWizards = { open, openers };
})();
