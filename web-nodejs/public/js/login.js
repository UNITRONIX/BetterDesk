/**
 * BetterDesk Console - Login Page
 */

(function() {
    'use strict';
    
    document.addEventListener('DOMContentLoaded', init);
    
    function buildClientFingerprint() {
        try {
            var parts = [
                navigator.userAgent || '',
                navigator.language || '',
                String(screen.width || '') + 'x' + String(screen.height || ''),
                String(new Date().getTimezoneOffset()),
                String(navigator.hardwareConcurrency || ''),
                String(navigator.platform || '')
            ].join('|');
            var hash = 2166136261;
            for (var i = 0; i < parts.length; i++) {
                hash ^= parts.charCodeAt(i);
                hash = Math.imul(hash, 16777619);
            }
            return ('00000000' + (hash >>> 0).toString(16)).slice(-8) +
                ('00000000' + ((hash ^ parts.length) >>> 0).toString(16)).slice(-8);
        } catch (_) {
            return '';
        }
    }

    function init() {
        const loginForm = document.getElementById('login-form');
        const totpForm = document.getElementById('totp-form');
        const passwordToggle = document.getElementById('password-toggle');
        const passwordInput = document.getElementById('password');
        const loginBtn = document.getElementById('login-btn');
        const totpBtn = document.getElementById('totp-btn');
        const errorContainer = document.getElementById('login-error');
        const errorMessage = document.getElementById('error-message');
        const toggleRecovery = document.getElementById('toggle-recovery');
        const totpBack = document.getElementById('totp-back');
        const totpBackContainer = document.getElementById('totp-back-container');
        const totpSkip = document.getElementById('totp-skip');
        const totpRecommended = document.getElementById('totp-recommended');
        let oidc2faPending = false;

        // E-mail based steps
        const emailCodeForm = document.getElementById('email-code-form');
        const emailCodeBtn = document.getElementById('email-code-btn');
        const emailCodeSubtitle = document.getElementById('email-code-subtitle');
        const emailCodeResend = document.getElementById('email-code-resend');
        const emailCodeBack = document.getElementById('email-code-back');
        const forgotRow = document.getElementById('login-forgot-row');
        const forgotLink = document.getElementById('login-forgot-link');
        const forgotForm = document.getElementById('forgot-form');
        const forgotBtn = document.getElementById('forgot-btn');
        const forgotBack = document.getElementById('forgot-back');
        const forgotEmail = document.getElementById('forgot-email');

        if (!loginForm) return;
        
        const csrfToken = window.BetterDesk?.csrfToken || '';
        const clientFingerprint = buildClientFingerprint();

        // Check OIDC status, show the SSO button, and optionally launch SSO.
        checkOIDCStatus();

        // Show OIDC/SSO error from redirect query string (?error=oidc_*)
        showOidcLoginError();

        // Session expired / replaced elsewhere — toast on the right so the card stays compact
        showSessionExpiredNotice();

        initLoginPromoCarousel();

        // Reveal the "forgot password" link only when the server can send mail.
        checkEmailAuthPolicy();
        
        // Password visibility toggle
        passwordToggle?.addEventListener('click', () => {
            const isPassword = passwordInput.type === 'password';
            passwordInput.type = isPassword ? 'text' : 'password';
            passwordToggle.querySelector('.material-icons').textContent = 
                isPassword ? 'visibility_off' : 'visibility';
        });
        
        // Login form submission
        loginForm.addEventListener('submit', async (e) => {
            e.preventDefault();
            
            errorContainer.classList.add('hidden');
            
            const username = document.getElementById('username').value.trim();
            const password = document.getElementById('password').value;
            const remember = document.getElementById('remember').checked;
            
            if (!username || !password) {
                showError(_('auth.fill_all_fields'));
                return;
            }
            
            loginBtn.classList.add('loading');
            loginBtn.disabled = true;
            
            try {
                const response = await fetch('/api/auth/login', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken },
                    credentials: 'same-origin',
                    body: JSON.stringify({ username, password, remember, clientFingerprint })
                });
                
                // Safely parse response — server may return HTML on CSRF/middleware errors
                let data;
                const contentType = response.headers.get('content-type');
                if (contentType && contentType.includes('application/json')) {
                    data = await response.json();
                } else {
                    const text = await response.text();
                    try { data = JSON.parse(text); } catch (e) {
                        throw new Error(_('auth.login_failed'));
                    }
                }
                
                if (!response.ok) {
                    throw new Error(data.error || data.message || _('auth.login_failed'));
                }
                
                // Check if TOTP verification is required
                if (data.totpRequired) {
                    showTotpForm();
                    return;
                }

                // Mailbox verification comes before TOTP
                if (data.emailCodeRequired) {
                    showEmailCodeForm(data.emailHint, data.expiresInSeconds);
                    return;
                }
                
                // Success - redirect to dashboard
                window.location.href = data.redirect || '/';
                
            } catch (error) {
                showError(error.message);
            } finally {
                loginBtn.classList.remove('loading');
                loginBtn.disabled = false;
            }
        });
        
        // TOTP form submission
        totpForm?.addEventListener('submit', async (e) => {
            e.preventDefault();
            
            errorContainer.classList.add('hidden');
            
            const totpCode = document.getElementById('totp-code').value.trim();
            const recoveryCode = document.getElementById('recovery-code')?.value.trim();
            const recoveryGroup = document.getElementById('recovery-group');
            const useRecovery = recoveryGroup && !recoveryGroup.classList.contains('hidden');
            
            if (useRecovery) {
                if (!recoveryCode) {
                    showError(_('auth.totp_enter_recovery'));
                    return;
                }
            } else {
                if (!totpCode || totpCode.length !== 6) {
                    showError(_('auth.totp_enter_code'));
                    return;
                }
            }
            
            totpBtn.classList.add('loading');
            totpBtn.disabled = true;
            
            try {
                // OIDC sign-in: the code is optional and finished by a separate
                // endpoint (skip is offered). Password sign-in keeps the hard
                // /api/auth/totp/verify requirement.
                const endpoint = oidc2faPending ? '/api/auth/oidc/2fa' : '/api/auth/totp/verify';
                const body = oidc2faPending
                    ? { code: useRecovery ? recoveryCode : totpCode, clientFingerprint }
                    : (useRecovery
                        ? { recoveryCode, clientFingerprint }
                        : { code: totpCode, clientFingerprint });
                
                const response = await fetch(endpoint, {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken },
                    credentials: 'same-origin',
                    body: JSON.stringify(body)
                });
                
                // Safely parse response
                let data;
                const contentType = response.headers.get('content-type');
                if (contentType && contentType.includes('application/json')) {
                    data = await response.json();
                } else {
                    const text = await response.text();
                    try { data = JSON.parse(text); } catch (e) {
                        throw new Error(_('auth.totp_invalid_code'));
                    }
                }
                
                if (!response.ok) {
                    throw new Error(data.error || _('auth.totp_invalid_code'));
                }
                
                window.location.href = data.redirect || '/';
                
            } catch (error) {
                showError(error.message);
            } finally {
                totpBtn.classList.remove('loading');
                totpBtn.disabled = false;
            }
        });
        
        // Toggle recovery code input
        toggleRecovery?.addEventListener('click', (e) => {
            e.preventDefault();
            const recoveryGroup = document.getElementById('recovery-group');
            const codeGroup = document.getElementById('totp-code-group');
            
            if (recoveryGroup.classList.contains('hidden')) {
                recoveryGroup.classList.remove('hidden');
                codeGroup.classList.add('hidden');
                document.getElementById('totp-code').removeAttribute('required');
                toggleRecovery.textContent = _('auth.totp_use_code');
            } else {
                recoveryGroup.classList.add('hidden');
                codeGroup.classList.remove('hidden');
                document.getElementById('totp-code').setAttribute('required', '');
                toggleRecovery.textContent = _('auth.totp_use_recovery');
            }
        });
        
        // Back to login from TOTP
        totpBack?.addEventListener('click', (e) => {
            e.preventDefault();
            hideTotpForm();
        });
        
        // Filter TOTP input to digits only
        document.getElementById('totp-code')?.addEventListener('input', (e) => {
            e.target.value = e.target.value.replace(/[^0-9]/g, '');
        });

        // OIDC optional second factor: continue without the code.
        totpSkip?.addEventListener('click', async () => {
            errorContainer.classList.add('hidden');
            totpSkip.classList.add('loading');
            totpSkip.disabled = true;
            try {
                const data = await postJson('/api/auth/oidc/2fa', { skip: true, clientFingerprint });
                window.location.href = data.redirect || '/';
            } catch (err) {
                showError(err.message);
                if (/expired|sign in again/i.test(String(err.message || ''))) {
                    setTimeout(() => { window.location.href = '/login'; }, 1400);
                }
            } finally {
                totpSkip.classList.remove('loading');
                totpSkip.disabled = false;
            }
        });

        // An SSO sign-in with an optional second factor lands here.
        const loginParams = new URLSearchParams(window.location.search || '');
        if (loginParams.get('oidc_2fa') === '1') {
            showTotpForm({ recommended: true });
            loginParams.delete('oidc_2fa');
            const cleanQuery = loginParams.toString();
            window.history.replaceState(
                {},
                document.title,
                window.location.pathname + (cleanQuery ? `?${cleanQuery}` : '')
            );
        }

        // ---------------------------------------------------------------
        // E-mail sign-in code
        // ---------------------------------------------------------------

        emailCodeForm?.addEventListener('submit', async (e) => {
            e.preventDefault();
            errorContainer.classList.add('hidden');

            const input = document.getElementById('email-code');
            const code = (input?.value || '').replace(/[^0-9]/g, '');
            if (code.length !== 6) {
                showError(_('auth.email_code_enter'));
                return;
            }

            emailCodeBtn.classList.add('loading');
            emailCodeBtn.disabled = true;
            try {
                const data = await postJson('/api/auth/email/verify', { code, clientFingerprint });
                if (data.totpRequired) {
                    showTotpForm();
                    return;
                }
                window.location.href = data.redirect || '/';
            } catch (err) {
                showError(err.message);
                if (input) input.value = '';
            } finally {
                emailCodeBtn.classList.remove('loading');
                emailCodeBtn.disabled = false;
            }
        });

        document.getElementById('email-code')?.addEventListener('input', (e) => {
            e.target.value = e.target.value.replace(/[^0-9]/g, '');
        });

        emailCodeResend?.addEventListener('click', async (e) => {
            e.preventDefault();
            errorContainer.classList.add('hidden');
            try {
                const data = await postJson('/api/auth/email/resend', { clientFingerprint });
                if (emailCodeSubtitle) {
                    emailCodeSubtitle.textContent = _('auth.email_code_sent_to', { email: data.emailHint || '' })
                        || 'A new code was sent.';
                }
            } catch (err) {
                showError(err.message);
            }
        });

        emailCodeBack?.addEventListener('click', (e) => {
            e.preventDefault();
            hideEmailCodeForm();
        });

        // ---------------------------------------------------------------
        // Forgot password
        // ---------------------------------------------------------------

        forgotLink?.addEventListener('click', (e) => {
            e.preventDefault();
            errorContainer.classList.add('hidden');
            loginForm.classList.add('hidden');
            forgotForm?.classList.remove('hidden');
            // Shrink the modal to a single panel and keep the URL in sync so
            // a hard reload or browser Back/Forward still lands on recovery.
            const container = document.querySelector('.login-container');
            container?.classList.add('recovery-mode');
            if (window.history && history.pushState) {
                try { history.pushState({ identity: 'forgot' }, '', '/forgot-password'); } catch (_) {}
            }
            const hint = document.getElementById('username')?.value.trim();
            if (forgotEmail && hint && hint.includes('@')) forgotEmail.value = hint;
            forgotEmail?.focus();
        });

        forgotBack?.addEventListener('click', (e) => {
            e.preventDefault();
            forgotForm?.classList.add('hidden');
            loginForm.classList.remove('hidden');
            errorContainer.classList.add('hidden');
            const container = document.querySelector('.login-container');
            container?.classList.remove('recovery-mode');
            if (window.history && history.pushState) {
                try { history.pushState({ identity: 'login' }, '', '/login'); } catch (_) {}
            }
        });

        // Browser Back/Forward: re-enter the matching mode without pushing a
        // new history entry, so the modal width and the visible form track the
        // URL after a popstate event.
        window.addEventListener('popstate', () => {
            const path = window.location.pathname;
            const container = document.querySelector('.login-container');
            if (path === '/forgot-password') {
                loginForm.classList.add('hidden');
                forgotForm?.classList.remove('hidden');
                container?.classList.add('recovery-mode');
            } else {
                forgotForm?.classList.add('hidden');
                loginForm.classList.remove('hidden');
                container?.classList.remove('recovery-mode');
            }
            errorContainer.classList.add('hidden');
        });

        forgotForm?.addEventListener('submit', async (e) => {
            e.preventDefault();
            errorContainer.classList.add('hidden');
            const email = (forgotEmail?.value || '').trim();
            if (!email) {
                showError(_('auth.fill_all_fields'));
                return;
            }

            forgotBtn.classList.add('loading');
            forgotBtn.disabled = true;
            try {
                const data = await postJson('/api/auth/forgot-password', { email });
                // The server answers the same way for known and unknown
                // addresses; show that as an informational notice.
                if (window.Notifications && typeof Notifications.success === 'function') {
                    Notifications.success(data.message || _('auth.forgot_sent'));
                } else {
                    showError(data.message || _('auth.forgot_sent'));
                }
                forgotForm.classList.add('hidden');
                loginForm.classList.remove('hidden');
            } catch (err) {
                showError(err.message);
            } finally {
                forgotBtn.classList.remove('loading');
                forgotBtn.disabled = false;
            }
        });

        function showEmailCodeForm(emailHint, expiresInSeconds) {
            loginForm.classList.add('hidden');
            totpForm?.classList.add('hidden');
            forgotForm?.classList.add('hidden');
            emailCodeForm?.classList.remove('hidden');
            errorContainer.classList.add('hidden');
            if (emailCodeSubtitle) {
                const minutes = Math.max(1, Math.round((Number(expiresInSeconds) || 600) / 60));
                emailCodeSubtitle.textContent = _('auth.email_code_sent_to', { email: emailHint || '' })
                    || `A code was sent to ${emailHint || 'your mailbox'}. It expires in ${minutes} minutes.`;
            }
            document.getElementById('email-code')?.focus();
        }

        function hideEmailCodeForm() {
            emailCodeForm?.classList.add('hidden');
            loginForm.classList.remove('hidden');
            errorContainer.classList.add('hidden');
            const input = document.getElementById('email-code');
            if (input) input.value = '';
        }

        /**
         * JSON POST with CSRF header and uniform error extraction.
         * Keeps the three e-mail steps from repeating fetch plumbing.
         */
        async function postJson(url, body) {
            const response = await fetch(url, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrfToken },
                credentials: 'same-origin',
                body: JSON.stringify(body || {}),
            });
            const contentType = response.headers.get('content-type') || '';
            const data = contentType.includes('application/json')
                ? await response.json()
                : {};
            if (!response.ok || data.success === false) {
                throw new Error(data.error || _('auth.login_failed'));
            }
            return data;
        }

        async function checkEmailAuthPolicy() {
            try {
                const response = await fetch('/api/auth/email-policy', { credentials: 'same-origin' });
                if (!response.ok) return;
                const data = await response.json();
                if (data?.data?.forgotPassword && forgotRow) {
                    forgotRow.hidden = false;
                }
            } catch (_) { /* the link stays hidden */ }
        }
        
        function showTotpForm(options) {
            const recommended = !!(options && options.recommended);
            oidc2faPending = recommended;
            loginForm.classList.add('hidden');
            document.getElementById('sso-section')?.classList.add('hidden');
            totpForm.classList.remove('hidden');
            totpRecommended?.classList.toggle('hidden', !recommended);
            totpSkip?.classList.toggle('hidden', !recommended);
            totpBackContainer?.classList.toggle('hidden', recommended);
            errorContainer.classList.add('hidden');
            document.getElementById('totp-code').focus();
        }
        
        function hideTotpForm() {
            oidc2faPending = false;
            totpForm.classList.add('hidden');
            loginForm.classList.remove('hidden');
            totpRecommended?.classList.add('hidden');
            totpSkip?.classList.add('hidden');
            totpBackContainer?.classList.remove('hidden');
            errorContainer.classList.add('hidden');
            document.getElementById('totp-code').value = '';
            const recoveryInput = document.getElementById('recovery-code');
            if (recoveryInput) recoveryInput.value = '';
        }
        
        function showError(message) {
            errorMessage.textContent = message;
            errorContainer.classList.remove('hidden');
            
            errorContainer.style.animation = 'shake 0.5s ease';
            setTimeout(() => {
                errorContainer.style.animation = '';
            }, 500);
        }

        function showSessionExpiredNotice() {
            try {
                const params = new URLSearchParams(window.location.search || '');
                if (params.get('expired') !== '1') return;

                const message = _('auth.session_expired') || 'Your session expired. Please sign in again.';
                if (window.Notifications && typeof Notifications.error === 'function') {
                    Notifications.error(message);
                } else {
                    showError(message);
                }

                params.delete('expired');
                const cleanQuery = params.toString();
                const cleanUrl = window.location.pathname + (cleanQuery ? `?${cleanQuery}` : '') + (window.location.hash || '');
                window.history.replaceState({}, document.title, cleanUrl);
            } catch (_) { /* ignore */ }
        }

        function initLoginPromoCarousel() {
            const root = document.getElementById('login-promo');
            const slides = root ? Array.from(root.querySelectorAll('.login-promo-slide')) : [];
            if (!root || slides.length < 2) return;

            const dots = Array.from(root.querySelectorAll('.login-promo-dot'));
            const prevBtn = document.getElementById('login-promo-prev');
            const nextBtn = document.getElementById('login-promo-next');
            let index = 0;
            let timer = null;
            const INTERVAL_MS = 7000;

            function goTo(next) {
                const total = slides.length;
                index = ((next % total) + total) % total;
                slides.forEach((slide, i) => {
                    const active = i === index;
                    slide.classList.toggle('is-active', active);
                    slide.setAttribute('aria-hidden', active ? 'false' : 'true');
                });
                dots.forEach((dot, i) => {
                    dot.classList.toggle('is-active', i === index);
                });
            }

            function next() { goTo(index + 1); }
            function prev() { goTo(index - 1); }

            function start() {
                stop();
                timer = window.setInterval(next, INTERVAL_MS);
            }

            function stop() {
                if (timer) {
                    window.clearInterval(timer);
                    timer = null;
                }
            }

            prevBtn?.addEventListener('click', () => { prev(); start(); });
            nextBtn?.addEventListener('click', () => { next(); start(); });
            dots.forEach((dot) => {
                dot.addEventListener('click', () => {
                    const to = Number(dot.getAttribute('data-slide-to'));
                    if (Number.isFinite(to)) {
                        goTo(to);
                        start();
                    }
                });
            });

            root.addEventListener('mouseenter', stop);
            root.addEventListener('mouseleave', start);
            root.addEventListener('focusin', stop);
            root.addEventListener('focusout', (e) => {
                if (!root.contains(e.relatedTarget)) start();
            });

            start();
        }
    }

    /**
     * Display OIDC login errors passed via ?error=oidc_* after IdP redirect.
     */
    function showOidcLoginError() {
        const errorContainer = document.getElementById('login-error');
        const errorMessage = document.getElementById('error-message');
        if (!errorContainer || !errorMessage) return;

        const params = new URLSearchParams(window.location.search);
        const errCode = params.get('error');
        if (!errCode || !errCode.startsWith('oidc_')) return;

        const i18nKey = `auth.${errCode}`;
        const message = (typeof _ === 'function' && _(i18nKey)) || errCode;
        errorMessage.textContent = message;
        errorContainer.classList.remove('hidden');

        // Clean the URL so refresh does not re-show the error
        params.delete('error');
        const cleanQuery = params.toString();
        const cleanUrl = window.location.pathname + (cleanQuery ? `?${cleanQuery}` : '');
        window.history.replaceState({}, document.title, cleanUrl);
    }

    /**
     * Check if OIDC/SSO is enabled and show the SSO button.
     */
    async function checkOIDCStatus() {
        try {
            const response = await fetch('/api/auth/oidc/status');
            if (!response.ok) return;
            const data = await response.json();
            if (data.enabled) {
                const ssoSection = document.getElementById('sso-section');
                const ssoBtnText = document.getElementById('sso-btn-text');
                const totpStepOpen = new URLSearchParams(window.location.search).get('oidc_2fa') === '1'
                    || !document.getElementById('totp-form')?.classList.contains('hidden');
                if (ssoSection && !totpStepOpen) {
                    ssoSection.classList.remove('hidden');
                }
                if (ssoBtnText && data.display_name) {
                    ssoBtnText.textContent = _('auth.login_sso_with', { provider: data.display_name }) || `Sign in with ${data.display_name}`;
                }

                const params = new URLSearchParams(window.location.search);
                const passwordBypass = params.get('autoLaunch') === '0';
                const hasOidcError = params.get('error')?.startsWith('oidc_');
                const oidc2fa = params.get('oidc_2fa') === '1';
                if (data.prefer_sso && !passwordBypass && !oidc2fa && !data.local_bypass && !hasOidcError) {
                    const loginForm = document.getElementById('login-form');
                    if (loginForm) loginForm.classList.add('hidden');
                    window.location.replace('/api/auth/oidc/authorize');
                }
            }
        } catch (e) {
            // Silently ignore — SSO button stays hidden
        }
    }
    
    // Add shake animation
    const style = document.createElement('style');
    style.textContent = `
        @keyframes shake {
            0%, 100% { transform: translateX(0); }
            10%, 30%, 50%, 70%, 90% { transform: translateX(-5px); }
            20%, 40%, 60%, 80% { transform: translateX(5px); }
        }
    `;
    document.head.appendChild(style);
    
})();
