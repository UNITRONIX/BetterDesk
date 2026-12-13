/**
 * BetterDesk Client — operator login (/remote/login)
 * Ported from the Node RdClient login; signs in through the Go panel session
 * endpoints so the browser client and the console share one session.
 */

(function () {
    'use strict';

    var DEFAULT_GRADIENT =
        'linear-gradient(145deg, var(--bg) 0%, var(--bg-subtle) 55%, color-mix(in srgb, var(--accent) 18%, var(--bg)) 100%)';

    function state() {
        return window.BetterDesk || {};
    }

    function msg(key, fallback) {
        var messages = state().messages || {};
        return messages[key] || fallback;
    }

    function returnUrl() {
        var u = state().returnUrl || '/remote';
        if (typeof u !== 'string' || !u.startsWith('/remote')) return '/remote';
        return u;
    }

    function redirectAfterLogin() {
        window.location.href = returnUrl();
    }

    function showError(el, textEl, text) {
        if (el) el.classList.remove('hidden');
        if (textEl) textEl.textContent = text;
    }

    function hideError(el) {
        if (el) el.classList.add('hidden');
    }

    function preloadWallpaper() {
        var el = document.getElementById('rdclient-wallpaper');
        if (!el) return;
        /* Branding.css may paint body.rdclient-login-page::before; keep a
           token-based fallback when no operator wallpaper is configured. */
        if (!el.style.background && !el.style.backgroundImage) {
            el.style.background = DEFAULT_GRADIENT;
        }
    }

    async function prefillCredentials() {
        var store = window.RdClientSecureStore;
        if (!store) return;
        var usernameInput = document.getElementById('rdclient-username');
        var passwordInput = document.getElementById('rdclient-password');
        var rememberInput = document.getElementById('rdclient-remember');
        if (!usernameInput || !passwordInput) return;

        try {
            var creds = await store.loadCredentials();
            if (creds.username) usernameInput.value = creds.username;
            if (creds.password) {
                passwordInput.value = creds.password;
                if (rememberInput) rememberInput.checked = true;
            } else if (rememberInput) {
                rememberInput.checked = await store.hasStoredPassword();
            }
        } catch (_) { /* ignore */ }
    }

    function checkSessionExpired() {
        if (!state().sessionExpired) return;
        showError(
            document.getElementById('rdclient-error'),
            document.getElementById('rdclient-error-text'),
            msg('sessionExpired', 'Session expired. Please sign in again.')
        );
    }

    function setLangMenuOpen(open) {
        var btn = document.getElementById('rdclient-lang-btn');
        var dropdown = document.getElementById('rdclient-lang-dropdown');
        if (!btn || !dropdown) return;
        dropdown.classList.toggle('open', open);
        if (open) {
            dropdown.removeAttribute('hidden');
        } else {
            dropdown.setAttribute('hidden', '');
        }
        btn.setAttribute('aria-expanded', String(open));
    }

    function changeLanguage(code) {
        if (!code) return;
        try { localStorage.setItem('betterdesk_lang', code); } catch (_) {}
        var url = '/remote/login?lang=' + encodeURIComponent(code) +
            '&return=' + encodeURIComponent(returnUrl());
        window.location.assign(url);
    }

    function bindLanguageMenu() {
        var btn = document.getElementById('rdclient-lang-btn');
        var dropdown = document.getElementById('rdclient-lang-dropdown');
        var selector = document.querySelector('.rdclient-login-lang');
        if (!btn || !dropdown || !selector) return;

        btn.addEventListener('click', function (e) {
            e.stopPropagation();
            var willOpen = !dropdown.classList.contains('open');
            setLangMenuOpen(willOpen);
        });

        dropdown.querySelectorAll('.lang-option').forEach(function (option) {
            option.addEventListener('click', function (e) {
                e.stopPropagation();
                changeLanguage(option.getAttribute('data-lang'));
            });
            option.addEventListener('keydown', function (e) {
                if (e.key !== 'Enter' && e.key !== ' ') return;
                e.preventDefault();
                changeLanguage(option.getAttribute('data-lang'));
            });
        });

        document.addEventListener('click', function (e) {
            if (!selector.contains(e.target)) setLangMenuOpen(false);
        });

        document.addEventListener('keydown', function (e) {
            if (e.key === 'Escape') setLangMenuOpen(false);
        });
    }

    async function postJSON(url, payload) {
        var response = await fetch(url, {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
            body: JSON.stringify(payload)
        });
        var body = {};
        try { body = await response.json(); } catch (_) { body = {}; }
        return { response: response, body: body };
    }

    function bindLoginForm() {
        var form = document.getElementById('rdclient-login-form');
        var submitBtn = document.getElementById('rdclient-submit-btn');
        var errorEl = document.getElementById('rdclient-error');
        var errorText = document.getElementById('rdclient-error-text');
        var passwordToggle = document.getElementById('rdclient-password-toggle');
        var passwordInput = document.getElementById('rdclient-password');

        if (passwordToggle && passwordInput) {
            passwordToggle.addEventListener('click', function () {
                var isPassword = passwordInput.type === 'password';
                passwordInput.type = isPassword ? 'text' : 'password';
                passwordToggle.querySelector('.material-icons').textContent =
                    isPassword ? 'visibility_off' : 'visibility';
            });
        }

        if (!form) return;

        form.addEventListener('submit', async function (e) {
            e.preventDefault();
            var username = (document.getElementById('rdclient-username').value || '').trim();
            var password = document.getElementById('rdclient-password').value || '';
            var remember = document.getElementById('rdclient-remember');
            var rememberChecked = remember ? remember.checked : false;

            if (!username || !password) {
                showError(errorEl, errorText, msg('fillAllFields', 'Please fill in all fields'));
                return;
            }

            submitBtn.classList.add('loading');
            submitBtn.disabled = true;
            hideError(errorEl);

            try {
                var result = await postJSON('/api/panel/session', {
                    username: username,
                    password: password
                });
                submitBtn.classList.remove('loading');
                submitBtn.disabled = false;

                if (result.response.ok) {
                    if (result.body.totp_setup_required) {
                        window.location.replace('/account?setup=totp');
                        return;
                    }
                    if (result.body.requires_2fa) {
                        pendingToken = result.body.pending_token || '';
                        showTotpForm();
                        return;
                    }
                    var store = window.RdClientSecureStore;
                    if (store) {
                        store.saveCredentials(username, password, rememberChecked)
                            .finally(redirectAfterLogin);
                    } else {
                        redirectAfterLogin();
                    }
                    return;
                }

                if (result.response.status === 401) {
                    showError(errorEl, errorText, msg('invalid', 'Invalid credentials'));
                } else if (result.response.status === 429) {
                    showError(errorEl, errorText, msg('tooMany', 'Too many login attempts'));
                } else {
                    showError(errorEl, errorText, result.body.error || msg('invalid', 'Invalid credentials'));
                }
            } catch (_) {
                submitBtn.classList.remove('loading');
                submitBtn.disabled = false;
                showError(errorEl, errorText, msg('network', 'Network error'));
            }
        });
    }

    var pendingToken = '';

    function showTotpForm() {
        document.getElementById('rdclient-login-form').classList.add('hidden');
        var totpForm = document.getElementById('rdclient-totp-form');
        if (totpForm) {
            totpForm.classList.remove('hidden');
            var first = totpForm.querySelector('.rdclient-totp-digit[data-idx="0"]');
            if (first) setTimeout(function () { first.focus(); }, 100);
        }
    }

    function hideTotpForm() {
        document.getElementById('rdclient-login-form').classList.remove('hidden');
        document.getElementById('rdclient-totp-form').classList.add('hidden');
        document.querySelectorAll('#rdclient-totp-form .rdclient-totp-digit').forEach(function (d) { d.value = ''; });
    }

    function getTotpCode() {
        var code = '';
        document.querySelectorAll('#rdclient-totp-form .rdclient-totp-digit').forEach(function (d) { code += d.value; });
        return code;
    }

    function bindTotpForm() {
        var form = document.getElementById('rdclient-totp-form');
        var submitBtn = document.getElementById('rdclient-totp-submit');
        var errorEl = document.getElementById('rdclient-totp-error');
        var errorText = document.getElementById('rdclient-totp-error-text');
        var backLink = document.getElementById('rdclient-totp-back-link');

        if (!form) return;

        var digits = form.querySelectorAll('.rdclient-totp-digit');
        digits.forEach(function (digit, idx) {
            digit.addEventListener('input', function () {
                var val = digit.value.replace(/\D/g, '');
                digit.value = val.substring(0, 1);
                if (val && idx < 5) digits[idx + 1].focus();
                if (getTotpCode().length === 6) submitTotp();
            });
            digit.addEventListener('keydown', function (e) {
                if (e.key === 'Backspace' && !digit.value && idx > 0) {
                    digits[idx - 1].focus();
                    digits[idx - 1].value = '';
                }
            });
        });

        form.addEventListener('submit', function (e) {
            e.preventDefault();
            submitTotp();
        });

        async function submitTotp() {
            var code = getTotpCode();
            if (code.length !== 6) {
                showError(errorEl, errorText, msg('enter6', 'Enter all 6 digits'));
                return;
            }
            submitBtn.classList.add('loading');
            submitBtn.disabled = true;
            hideError(errorEl);

            try {
                var result = await postJSON('/api/panel/session/totp', {
                    pending_token: pendingToken,
                    code: code
                });
                submitBtn.classList.remove('loading');
                submitBtn.disabled = false;
                if (result.response.ok) {
                    redirectAfterLogin();
                    return;
                }
                if (result.response.status === 401) {
                    showError(errorEl, errorText, msg('totpExpired', 'Login expired, sign in again'));
                } else if (result.response.status === 429) {
                    showError(errorEl, errorText, msg('tooMany', 'Too many login attempts'));
                } else {
                    showError(errorEl, errorText, result.body.error || msg('invalidCode', 'Invalid code'));
                }
                digits.forEach(function (d) { d.value = ''; });
                if (digits[0]) digits[0].focus();
            } catch (_) {
                submitBtn.classList.remove('loading');
                submitBtn.disabled = false;
                showError(errorEl, errorText, msg('network', 'Network error'));
            }
        }

        if (backLink) {
            backLink.addEventListener('click', function (e) {
                e.preventDefault();
                pendingToken = '';
                hideTotpForm();
                hideError(errorEl);
            });
        }
    }

    function init() {
        preloadWallpaper();
        prefillCredentials();
        checkSessionExpired();
        bindLanguageMenu();
        bindLoginForm();
        bindTotpForm();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
