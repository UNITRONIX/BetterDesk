/* BetterDesk Go console — operator account and sign-in security. */
(function () {
    'use strict';

    var page = document.getElementById('account-page');
    if (!page) return;

    var messages = {};
    try {
        var raw = document.getElementById('account-i18n');
        if (raw) messages = JSON.parse(raw.textContent || '{}');
    } catch (_) { messages = {}; }
    function msg (key, fallback) { return messages[key] || fallback || ''; }

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (path, options) {
        options = options || {};
        var headers = { 'Accept': 'application/json' };
        if (options.body) headers['Content-Type'] = 'application/json';
        if (options.method && options.method !== 'GET') headers['X-CSRF-Token'] = csrf();
        return fetch(path, {
            method: options.method || 'GET',
            credentials: 'same-origin',
            headers: headers,
            body: options.body ? JSON.stringify(options.body) : undefined
        }).then(function (response) {
            return response.text().then(function (rawText) {
                var data = null;
                try { data = rawText ? JSON.parse(rawText) : null; } catch (_) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    error.body = data;
                    throw error;
                }
                return data;
            });
        });
    }

    function text (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function show (id, visible) {
        var node = document.getElementById(id);
        if (node) node.classList.toggle('hidden', !visible);
    }

    function statusMessage (id, message) {
        var node = document.getElementById(id);
        if (!node) return;
        node.textContent = message || '';
        node.classList.toggle('hidden', !message);
    }

    function formatDate (value) {
        if (!value) return msg('never', 'never');
        var date = new Date(value);
        if (isNaN(date.getTime())) return String(value);
        return date.toLocaleString();
    }

    var state = { canChangePassword: false };

    function renderTOTP (enabled, hasRecovery) {
        var badge = document.getElementById('account-totp-badge');
        if (badge) {
            badge.textContent = enabled ? msg('enabled', 'Enabled') : msg('disabled', 'Disabled');
            badge.classList.toggle('account-badge-on', enabled);
        }
        document.getElementById('account-totp-state-text').textContent =
            enabled ? (hasRecovery ? msg('onNote', '') : msg('onNote', '')) : msg('offNote', '');
        show('account-totp-begin', !enabled);
        show('account-totp-regenerate', enabled);
        show('account-totp-disable', enabled);
        if (!enabled) show('account-totp-setup', false);
    }

    function renderRecoveryCodes (codes) {
        var list = document.getElementById('account-recovery-list');
        var host = document.getElementById('account-recovery');
        if (!list || !host) return;
        list.innerHTML = '';
        (codes || []).forEach(function (code) {
            var item = document.createElement('li');
            item.textContent = code;
            list.appendChild(item);
        });
        host.classList.remove('hidden');
    }

    function loadAccount () {
        return api('/api/panel/account').then(function (data) {
            text('account-username', data.username);
            text('account-role', data.role);
            text('account-email', data.email);
            text('account-provider', data.auth_provider);
            text('account-created', formatDate(data.created_at));
            text('account-last-login', formatDate(data.last_login));
            state.canChangePassword = !!data.can_change_password;
            show('account-password-card', state.canChangePassword);
            renderTOTP(!!data.totp_enabled, !!data.has_recovery_codes);
            if (!data.totp_enabled && new URLSearchParams(window.location.search).get('setup') === 'totp') {
                var begin = document.getElementById('account-totp-begin');
                if (begin) begin.click();
                var card = document.querySelector('.account-totp-card');
                if (card) card.scrollIntoView({ block: 'start' });
            }
            return data;
        }).catch(function (error) {
            statusMessage('account-totp-status', error.message || msg('error', 'Error'));
        });
    }

    var passwordForm = document.getElementById('account-password-form');
    if (passwordForm) {
        passwordForm.addEventListener('submit', function (event) {
            event.preventDefault();
            var current = document.getElementById('account-current-password').value;
            var next = document.getElementById('account-new-password').value;
            var again = document.getElementById('account-confirm-password').value;
            statusMessage('account-password-status', '');
            if (!current || !next || !again) {
                statusMessage('account-password-status', msg('fill', 'Please fill in all fields'));
                return;
            }
            if (next.length < 8) {
                statusMessage('account-password-status', msg('tooShort', 'Use at least 8 characters.'));
                return;
            }
            if (next !== again) {
                statusMessage('account-password-status', msg('mismatch', 'Passwords do not match'));
                return;
            }
            var button = document.getElementById('account-password-submit');
            button.disabled = true;
            api('/api/panel/account/password', {
                method: 'POST',
                body: { current_password: current, new_password: next }
            }).then(function () {
                statusMessage('account-password-status', msg('passwordChanged', 'Password changed.'));
                window.setTimeout(function () { window.location.replace('/login'); }, 1500);
            }).catch(function (error) {
                statusMessage('account-password-status', error.message || msg('error', 'Error'));
            }).then(function () { button.disabled = false; });
        });
    }

    var beginButton = document.getElementById('account-totp-begin');
    if (beginButton) {
        beginButton.addEventListener('click', function () {
            beginButton.disabled = true;
            api('/api/panel/account/totp/setup', { method: 'POST', body: {} }).then(function (data) {
                text('account-totp-secret', data.secret);
                text('account-totp-uri', data.uri);
                show('account-totp-setup', true);
                show('account-totp-begin', false);
                document.getElementById('account-totp-code').focus();
            }).catch(function (error) {
                statusMessage('account-totp-status', error.message || msg('error', 'Error'));
            }).then(function () { beginButton.disabled = false; });
        });
    }

    var confirmButton = document.getElementById('account-totp-confirm');
    if (confirmButton) {
        confirmButton.addEventListener('click', function () {
            var code = (document.getElementById('account-totp-code').value || '').trim();
            if (!code) {
                statusMessage('account-totp-status', msg('totpInvalid', 'Invalid code'));
                return;
            }
            confirmButton.disabled = true;
            api('/api/panel/account/totp/enable', { method: 'POST', body: { code: code } }).then(function (data) {
                renderTOTP(true, true);
                renderRecoveryCodes(data.recovery_codes);
                statusMessage('account-totp-status', msg('enabled', 'Enabled'));
            }).catch(function (error) {
                statusMessage('account-totp-status', error.message || msg('error', 'Error'));
            }).then(function () { confirmButton.disabled = false; });
        });
    }

    var regenerateButton = document.getElementById('account-totp-regenerate');
    if (regenerateButton) {
        regenerateButton.addEventListener('click', function () {
            var code = window.prompt(msg('recoveryConfirm', 'Enter a current code'));
            if (!code) return;
            regenerateButton.disabled = true;
            api('/api/panel/account/recovery-codes', { method: 'POST', body: { code: code.trim() } }).then(function (data) {
                renderRecoveryCodes(data.recovery_codes);
                statusMessage('account-totp-status', msg('enabled', 'Enabled'));
            }).catch(function (error) {
                statusMessage('account-totp-status', error.message || msg('error', 'Error'));
            }).then(function () { regenerateButton.disabled = false; });
        });
    }

    var disableButton = document.getElementById('account-totp-disable');
    if (disableButton) {
        disableButton.addEventListener('click', function () {
            var label = state.canChangePassword ? msg('passwordLabel', 'Password') : msg('codeLabel', 'Code');
            var value = window.prompt(label);
            if (!value) return;
            var payload = state.canChangePassword ? { password: value } : { code: value.trim() };
            disableButton.disabled = true;
            api('/api/panel/account/totp/disable', { method: 'POST', body: payload }).then(function () {
                renderTOTP(false, false);
                show('account-recovery', false);
                statusMessage('account-totp-status', msg('disabledSuccess', 'Disabled'));
            }).catch(function (error) {
                statusMessage('account-totp-status', error.message || msg('error', 'Error'));
            }).then(function () { disableButton.disabled = false; });
        });
    }

    loadAccount();
})();
