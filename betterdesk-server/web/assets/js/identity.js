/* BetterDesk Go console — public identity pages (forgot, reset, invite). */
(function () {
    'use strict';

    var body = document.body;
    var kind = body ? body.getAttribute('data-identity') : '';
    if (!kind) return;

    var messages = {};
    try {
        var raw = document.getElementById('identity-i18n');
        if (raw) messages = JSON.parse(raw.textContent || '{}');
    } catch (_) { messages = {}; }
    function msg (key, fallback) {
        return messages[key] || fallback || '';
    }

    var errorBox = document.getElementById('identity-error');
    var errorText = document.getElementById('identity-error-text');
    var successBox = document.getElementById('identity-success');
    var successText = document.getElementById('identity-success-text');

    function showError (text) {
        if (!errorBox) return;
        if (errorText) errorText.textContent = text;
        errorBox.classList.remove('hidden');
    }
    function hideError () {
        if (errorBox) errorBox.classList.add('hidden');
    }
    function showSuccess (text) {
        if (successText) successText.textContent = text;
        if (successBox) successBox.classList.remove('hidden');
    }

    function postJSON (url, payload) {
        return fetch(url, {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/json', 'Accept': 'application/json' },
            body: JSON.stringify(payload)
        }).then(function (response) {
            return response.text().then(function (rawText) {
                var data = null;
                try { data = rawText ? JSON.parse(rawText) : null; } catch (_) { data = null; }
                return { response: response, body: data || {} };
            });
        });
    }

    function setBusy (button, busy) {
        if (button) button.disabled = busy;
    }

    function readPasswordPair () {
        var password = document.getElementById('new-password');
        var confirm = document.getElementById('confirm-password');
        var value = password ? password.value : '';
        var again = confirm ? confirm.value : '';
        if (!value || !again) {
            showError(msg('fill', 'Please fill in all fields'));
            return null;
        }
        if (value.length < 8) {
            showError(msg('too_short', 'Use at least 8 characters.'));
            return null;
        }
        if (value !== again) {
            showError(msg('mismatch', 'Passwords do not match'));
            return null;
        }
        return value;
    }

    if (kind === 'forgot') {
        var forgotForm = document.getElementById('forgot-form');
        var forgotBtn = document.getElementById('forgot-btn');
        if (!forgotForm) return;
        forgotForm.addEventListener('submit', function (event) {
            event.preventDefault();
            hideError();
            var input = document.getElementById('identifier');
            var identifier = input ? input.value.trim() : '';
            if (!identifier) {
                showError(msg('fill', 'Please fill in all fields'));
                return;
            }
            setBusy(forgotBtn, true);
            postJSON('/api/panel/auth/forgot', { identifier: identifier })
                .then(function (result) {
                    if (result.response.ok) {
                        forgotForm.classList.add('hidden');
                        if (successBox) successBox.classList.remove('hidden');
                        return;
                    }
                    if (result.response.status === 503) {
                        showError(msg('unavailable', result.body.error || ''));
                        return;
                    }
                    showError(result.body.error || msg('error', 'Error'));
                })
                .catch(function () { showError(msg('error', 'Error')); })
                .then(function () { setBusy(forgotBtn, false); });
        });
        return;
    }

    if (kind === 'reset') {
        var resetForm = document.getElementById('reset-form');
        var resetBtn = document.getElementById('reset-btn');
        var token = new URLSearchParams(window.location.search).get('token') || '';
        if (!resetForm) return;
        if (!token) {
            resetForm.classList.add('hidden');
            showError(msg('invalid', 'This link is invalid, already used or expired.'));
            return;
        }
        resetForm.addEventListener('submit', function (event) {
            event.preventDefault();
            hideError();
            var password = readPasswordPair();
            if (!password) return;
            setBusy(resetBtn, true);
            postJSON('/api/panel/auth/reset', { token: token, password: password })
                .then(function (result) {
                    if (result.response.ok) {
                        resetForm.classList.add('hidden');
                        showSuccess(msg('saved', 'Saved') + ' · ');
                        var link = document.createElement('a');
                        link.href = '/login';
                        link.textContent = msg('login', 'Login');
                        if (successText) successText.appendChild(link);
                        return;
                    }
                    if (result.response.status === 400) {
                        showError(result.body.error || msg('invalid', ''));
                        return;
                    }
                    showError(result.body.error || msg('error', 'Error'));
                })
                .catch(function () { showError(msg('error', 'Error')); })
                .then(function () { setBusy(resetBtn, false); });
        });
        return;
    }

    if (kind === 'invite') {
        var inviteForm = document.getElementById('invite-form');
        var inviteBtn = document.getElementById('invite-btn');
        var accountLine = document.getElementById('invite-account');
        var inviteToken = new URLSearchParams(window.location.search).get('token') || '';
        if (!inviteForm) return;
        if (!inviteToken) {
            showError(msg('invalid', 'This link is invalid, already used or expired.'));
            return;
        }
        fetch('/api/panel/auth/invite-preview?token=' + encodeURIComponent(inviteToken), {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        }).then(function (response) {
            return response.json().catch(function () { return {}; });
        }).then(function (data) {
            if (!data || !data.valid) {
                showError(msg('invalid', 'This link is invalid, already used or expired.'));
                return;
            }
            if (accountLine) {
                accountLine.textContent = data.username + (data.email ? ' · ' + data.email : '');
                accountLine.classList.remove('hidden');
            }
            inviteForm.classList.remove('hidden');
            var first = document.getElementById('new-password');
            if (first) first.focus();
        }).catch(function () { showError(msg('error', 'Error')); });

        inviteForm.addEventListener('submit', function (event) {
            event.preventDefault();
            hideError();
            var password = readPasswordPair();
            if (!password) return;
            setBusy(inviteBtn, true);
            postJSON('/api/panel/auth/accept-invite', { token: inviteToken, password: password })
                .then(function (result) {
                    if (result.response.ok) {
                        inviteForm.classList.add('hidden');
                        showSuccess(msg('created', 'Account created'));
                        window.setTimeout(function () { window.location.replace('/login'); }, 1600);
                        return;
                    }
                    showError(result.body.error || msg('error', 'Error'));
                })
                .catch(function () { showError(msg('error', 'Error')); })
                .then(function () { setBusy(inviteBtn, false); });
        });
    }
})();
