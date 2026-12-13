/* BetterDesk Go console — keys page. */
(function () {
    'use strict';

    var KEY_MASK = '••••••••••••••••••••••••';
    var page = document.getElementById('keys-page');
    if (!page) return;

    var state = { key: '', visible: false };

    function api (path) {
        return fetch(path, {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        }).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return data;
            });
        });
    }

    function text (id, value) {
        var el = document.getElementById(id);
        if (el) el.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function toast (message) {
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-info';
        item.setAttribute('role', 'status');
        item.textContent = message;
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function copy (value) {
        if (navigator.clipboard && navigator.clipboard.writeText) {
            return navigator.clipboard.writeText(value);
        }
        var area = document.createElement('textarea');
        area.value = value;
        document.body.appendChild(area);
        area.select();
        try { document.execCommand('copy'); } finally { area.remove(); }
        return Promise.resolve();
    }

    function renderKey () {
        var el = document.getElementById('keys-public-key');
        if (!el) return;
        if (!state.key) {
            el.textContent = '-';
            el.classList.remove('is-masked');
            return;
        }
        el.dataset.raw = state.key;
        el.textContent = state.visible ? state.key : KEY_MASK;
        el.classList.toggle('is-masked', !state.visible);
        var reveal = document.getElementById('keys-reveal');
        if (reveal) {
            reveal.setAttribute('aria-pressed', state.visible ? 'true' : 'false');
            var icon = reveal.querySelector('.material-icons');
            if (icon) icon.textContent = state.visible ? 'visibility_off' : 'visibility';
        }
    }

    function loadKey () {
        api('/api/panel/keys').then(function (data) {
            state.key = ((data && data.public_key) || '').trim();
            var config = (data && data.client_config) || {};
            text('keys-server-id', config.server_id || config.host);
            text('keys-relay-server', config.relay_server);
            text('keys-api-url', config.api_url);
            renderKey();
        }).catch(function (error) {
            text('keys-server-id', '-');
            text('keys-relay-server', '-');
            text('keys-api-url', '-');
            var el = document.getElementById('keys-public-key');
            if (el) el.textContent = error.status === 403 ? 'No access' : 'Key unavailable';
        });
        api('/api/server-key/fingerprint').then(function (data) {
            text('keys-fingerprint', data && data.fingerprint);
        }).catch(function () {
            text('keys-fingerprint', '-');
        });
    }

    var reveal = document.getElementById('keys-reveal');
    if (reveal) {
        reveal.addEventListener('click', function () {
            if (!state.key) return;
            state.visible = !state.visible;
            renderKey();
        });
    }

    var copyButton = document.getElementById('keys-copy');
    if (copyButton) {
        copyButton.addEventListener('click', function () {
            if (!state.key) return;
            copy(state.key).then(function () { toast('Copied'); });
        });
    }

    var download = document.getElementById('keys-download');
    if (download) {
        download.addEventListener('click', function () {
            if (!state.key) return;
            var blob = new Blob([state.key + '\n'], { type: 'application/octet-stream' });
            var url = URL.createObjectURL(blob);
            var link = document.createElement('a');
            link.href = url;
            link.download = 'id_ed25519.pub';
            document.body.appendChild(link);
            link.click();
            link.remove();
            window.setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
        });
    }

    var qrButton = document.getElementById('keys-qr');
    if (qrButton) {
        var qrModal = document.getElementById('keys-qr-modal');
        var qrImage = document.getElementById('keys-qr-image');
        var qrError = document.getElementById('keys-qr-error');
        var closeQR = function () {
            if (!qrModal) return;
            qrModal.hidden = true;
            qrModal.classList.remove('open', 'is-open');
        };
        qrButton.addEventListener('click', function () {
            if (!qrModal || !qrImage) return;
            if (qrError) { qrError.hidden = true; qrError.textContent = ''; }
            qrImage.src = '/api/panel/keys/qr.png?ts=' + Date.now();
            qrModal.hidden = false;
            qrModal.classList.add('open', 'is-open');
        });
        if (qrImage) {
            qrImage.addEventListener('error', function () {
                if (qrError) {
                    qrError.textContent = 'Could not load the QR code. Refresh and try again.';
                    qrError.hidden = false;
                }
            });
        }
        ['keys-qr-close', 'keys-qr-close-btn'].forEach(function (id) {
            var button = document.getElementById(id);
            if (button) button.addEventListener('click', closeQR);
        });
        if (qrModal) {
            qrModal.addEventListener('click', function (event) {
                if (event.target === qrModal) closeQR();
            });
            document.addEventListener('keydown', function (event) {
                if (event.key === 'Escape' && !qrModal.hidden) closeQR();
            });
        }
    }

    loadKey();
})();
