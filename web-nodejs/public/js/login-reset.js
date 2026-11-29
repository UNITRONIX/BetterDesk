/**
 * BetterDesk Console — invite / password-reset page
 *
 * Submits the new password for the token handed out by the mail. The token is
 * single use; the server re-validates it and answers 400 when it is stale.
 */
(function () {
    'use strict';

    const data = window.BetterDeskReset || {};
    const form = document.getElementById('reset-form');
    const errorBox = document.getElementById('reset-error');
    const errorMessage = document.getElementById('reset-error-message');
    const submitBtn = document.getElementById('reset-btn');
    const passwordInput = document.getElementById('reset-password');
    const confirmInput = document.getElementById('reset-password-confirm');
    const toggleBtn = document.getElementById('reset-password-toggle');

    function t(key, fallback) {
        if (typeof window._ === 'function') {
            const value = window._(key);
            if (value && value !== key) return value;
        }
        const translations = (window.BetterDesk && window.BetterDesk.translations) || {};
        const parts = String(key).split('.');
        let node = translations;
        for (const part of parts) {
            if (!node || typeof node !== 'object') return fallback || key;
            node = node[part];
        }
        return typeof node === 'string' ? node : (fallback || key);
    }

    function showError(message) {
        if (!errorBox || !errorMessage) return;
        errorMessage.textContent = message;
        errorBox.classList.remove('hidden');
    }

    function hideError() {
        errorBox?.classList.add('hidden');
    }

    function csrfHeaders() {
        const token = (window.BetterDesk && window.BetterDesk.csrfToken) || '';
        return token ? { 'X-CSRF-Token': token } : {};
    }

    toggleBtn?.addEventListener('click', () => {
        const isPassword = passwordInput.type === 'password';
        passwordInput.type = isPassword ? 'text' : 'password';
        toggleBtn.querySelector('.material-icons').textContent = isPassword ? 'visibility_off' : 'visibility';
    });

    form?.addEventListener('submit', async (event) => {
        event.preventDefault();
        hideError();

        const password = passwordInput.value;
        const confirmation = confirmInput.value;
        if (password.length < 8) {
            showError(t('auth.password_too_short', 'Use at least 8 characters.'));
            return;
        }
        if (password !== confirmation) {
            showError(t('auth.passwords_mismatch', 'The passwords do not match.'));
            return;
        }

        submitBtn.classList.add('loading');
        submitBtn.disabled = true;
        try {
            const response = await fetch('/api/auth/reset-password', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
                body: JSON.stringify({
                    token: data.token,
                    kind: data.kind,
                    password,
                    confirmPassword: confirmation,
                }),
            });
            const result = await response.json().catch(() => ({}));
            if (!response.ok || !result.success) {
                throw new Error(result.error || t('auth.reset_invalid', 'This link is no longer valid.'));
            }
            window.location.href = result.redirect || '/login';
        } catch (err) {
            showError(err.message || t('errors.server_error', 'Something went wrong.'));
            submitBtn.classList.remove('loading');
            submitBtn.disabled = false;
        }
    });
})();
