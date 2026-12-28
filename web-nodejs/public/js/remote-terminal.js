/**
 * BetterDesk — BDclient web terminal (CMD/shell) for BetterDesk/RustDesk peers.
 * Loads xterm on demand (same CDN source as mesh-terminal.js) and talks to
 * RDTerminalClient over the dedicated TERMINAL relay session.
 */
(function () {
    'use strict';

    var XTERM_VERSION = '5.5.0';
    var XTERM_FIT_VERSION = '0.10.0';
    var XTERM_CSS_URL = 'https://cdn.jsdelivr.net/npm/@xterm/xterm@' + XTERM_VERSION + '/css/xterm.min.css';
    var XTERM_JS_URL = 'https://cdn.jsdelivr.net/npm/@xterm/xterm@' + XTERM_VERSION + '/lib/xterm.min.js';
    var XTERM_FIT_URL = 'https://cdn.jsdelivr.net/npm/@xterm/addon-fit@' + XTERM_FIT_VERSION + '/lib/addon-fit.min.js';

    function t(key, fallback) {
        if (typeof window._ === 'function') {
            var val = window._(key);
            if (val && val !== key) return val;
        }
        return fallback !== undefined ? fallback : key;
    }

    var deviceId = String(window.__initialDeviceId || '');
    var deviceName = String(window.__initialDeviceName || '');
    var state = {
        client: null,
        term: null,
        fitAddon: null,
        decoder: null,
        resizeObserver: null,
        xtermLoaded: false,
        xtermLoading: null,
        resizeTimer: null,
        leaving: false,
        terminalClosed: false,
    };

    var els = {};

    function cacheEls() {
        els = {
            host: document.getElementById('rd-terminal-host'),
            status: document.getElementById('rd-terminal-status'),
            statusText: document.getElementById('rd-terminal-status-text'),
            stateOverlay: document.getElementById('rd-terminal-state-overlay'),
            stateIcon: document.getElementById('rd-terminal-state-icon'),
            stateTitle: document.getElementById('rd-terminal-state-title'),
            stateMessage: document.getElementById('rd-terminal-state-message'),
            retryBtn: document.getElementById('rd-terminal-retry-btn'),
            reconnectBtn: document.getElementById('rd-terminal-reconnect'),
            passwordOverlay: document.getElementById('rd-terminal-password-overlay'),
            passwordForm: document.getElementById('rd-terminal-password-form'),
            passwordDevice: document.getElementById('rd-terminal-password-device'),
            passwordInput: document.getElementById('rd-terminal-password-input'),
            passwordError: document.getElementById('rd-terminal-password-error'),
            twoFaOverlay: document.getElementById('rd-terminal-2fa-overlay'),
            twoFaForm: document.getElementById('rd-terminal-2fa-form'),
            twoFaInput: document.getElementById('rd-terminal-2fa-input'),
            twoFaError: document.getElementById('rd-terminal-2fa-error'),
        };
    }

    function setStatus(text, stateName) {
        if (els.statusText) els.statusText.textContent = text;
        if (els.status) els.status.dataset.state = stateName || '';
    }

    function showStateOverlay(title, message, icon, showActions) {
        if (!els.stateOverlay) return;
        els.stateOverlay.hidden = false;
        if (els.stateTitle) els.stateTitle.textContent = title || '';
        if (els.stateMessage) els.stateMessage.textContent = message || '';
        if (els.stateIcon && icon) els.stateIcon.textContent = icon;
        if (els.retryBtn) els.retryBtn.hidden = !showActions;
        var back = els.stateOverlay.querySelector('a.btn');
        if (back) back.hidden = !showActions;
    }

    function hideStateOverlay() {
        if (els.stateOverlay) els.stateOverlay.hidden = true;
    }

    function hideAuthOverlays() {
        if (els.passwordOverlay) els.passwordOverlay.hidden = true;
        if (els.twoFaOverlay) els.twoFaOverlay.hidden = true;
    }

    function showPasswordOverlay(message) {
        hideStateOverlay();
        if (els.twoFaOverlay) els.twoFaOverlay.hidden = true;
        if (els.passwordOverlay) els.passwordOverlay.hidden = false;
        if (els.passwordDevice) els.passwordDevice.textContent = deviceId;
        if (els.passwordError) {
            els.passwordError.textContent = message || '';
            els.passwordError.hidden = !message;
        }
        if (els.passwordInput) {
            els.passwordInput.value = '';
            setTimeout(function () { els.passwordInput?.focus(); }, 30);
        }
    }

    function showTwoFaOverlay(message) {
        hideStateOverlay();
        if (els.passwordOverlay) els.passwordOverlay.hidden = true;
        if (els.twoFaOverlay) els.twoFaOverlay.hidden = false;
        if (els.twoFaError) {
            els.twoFaError.textContent = message || '';
            els.twoFaError.hidden = !message;
        }
        if (els.twoFaInput) {
            els.twoFaInput.value = '';
            setTimeout(function () { els.twoFaInput?.focus(); }, 30);
        }
    }

    function loadXterm() {
        if (state.xtermLoaded) return Promise.resolve();
        if (state.xtermLoading) return state.xtermLoading;
        state.xtermLoading = new Promise(function (resolve, reject) {
            var link = document.createElement('link');
            link.rel = 'stylesheet';
            link.href = XTERM_CSS_URL;
            document.head.appendChild(link);
            var script = document.createElement('script');
            script.src = XTERM_JS_URL;
            script.onload = function () {
                var fitScript = document.createElement('script');
                fitScript.src = XTERM_FIT_URL;
                fitScript.onload = function () { state.xtermLoaded = true; resolve(); };
                fitScript.onerror = function () { reject(new Error('xterm-addon-fit load failed')); };
                document.head.appendChild(fitScript);
            };
            script.onerror = function () { reject(new Error('xterm load failed')); };
            document.head.appendChild(script);
        });
        return state.xtermLoading;
    }

    function createTerminal() {
        if (state.term) return true;
        var Terminal = window.Terminal;
        var FitAddon = window.FitAddon && window.FitAddon.FitAddon;
        if (!Terminal || !FitAddon || !els.host) return false;

        var fitAddon = new FitAddon();
        var term = new Terminal({
            cursorBlink: true,
            fontSize: 14,
            fontFamily: "'Cascadia Code', 'JetBrains Mono', 'Consolas', monospace",
            theme: {
                background: '#0d1117',
                foreground: '#e6edf3',
                cursor: '#58a6ff',
                selectionBackground: 'rgba(88, 166, 255, 0.30)',
            },
            scrollback: 5000,
            convertEol: false,
        });
        term.loadAddon(fitAddon);
        term.open(els.host);
        term.onData(function (data) {
            if (state.client && state.client.state === 'terminal') {
                state.client.sendInput(data);
            }
        });
        state.term = term;
        state.fitAddon = fitAddon;
        state.decoder = new TextDecoder('utf-8');

        fitTerminal();
        if (typeof ResizeObserver === 'function') {
            state.resizeObserver = new ResizeObserver(function () {
                scheduleResize();
            });
            state.resizeObserver.observe(els.host);
        }
        window.addEventListener('resize', scheduleResize);
        return true;
    }

    function fitTerminal() {
        if (!state.fitAddon || !state.term) return;
        try { state.fitAddon.fit(); } catch (_) { /* ignore */ }
        sendDimensions();
    }

    function sendDimensions() {
        if (!state.term || !state.client) return;
        var rows = state.term.rows || 24;
        var cols = state.term.cols || 80;
        if (typeof state.client.setDimensions === 'function') {
            state.client.setDimensions(rows, cols);
        }
    }

    function scheduleResize() {
        clearTimeout(state.resizeTimer);
        state.resizeTimer = setTimeout(function () {
            if (!state.fitAddon || !state.term) return;
            try { state.fitAddon.fit(); } catch (_) { /* ignore */ }
            sendDimensions();
        }, 80);
    }

    function writeLocal(text) {
        if (state.term && text) state.term.write(text);
    }

    function teardownClient() {
        var old = state.client;
        state.client = null;
        if (!old) return;
        try { old.disconnect(); } catch (_) { /* ignore */ }
    }

    function wireClient(client) {
        function active() { return state.client === client; }
        client.on('state', function (next) {
            if (!active()) return;
            if (next === 'connecting') setStatus(t('remote.terminal_connecting', 'Connecting…'), 'connecting');
            else if (next === 'waiting_password') setStatus(t('remote.password_required', 'Password required'), 'connecting');
            else if (next === 'waiting_2fa') setStatus(t('remote.2fa_required', '2FA Verification'), 'connecting');
            else if (next === 'authenticating') setStatus(t('remote.connecting', 'Connecting…'), 'connecting');
            else if (next === 'connected') setStatus(t('remote.terminal_connecting', 'Connecting…'), 'connecting');
            else if (next === 'terminal') setStatus(t('remote.terminal_connected', 'Connected'), 'online');
            else if (next === 'error') setStatus(t('remote.error', 'Error'), 'error');
            else if (next === 'disconnected') setStatus(t('remote.terminal_disconnected', 'Disconnected'), 'error');
            else if (next === 'terminal_closed') setStatus(t('remote.terminal_session_ended', 'Session ended'), 'error');
        });

        client.on('password_required', function () {
            if (!active()) return;
            setStatus(t('remote.password_required', 'Password required'), 'connecting');
            showPasswordOverlay();
        });
        client.on('login_error', function (message) {
            if (!active()) return;
            showPasswordOverlay(message || t('remote.wrong_password', 'Wrong password'));
        });
        client.on('2fa_required', function () {
            if (!active()) return;
            setStatus(t('remote.2fa_required', '2FA Verification'), 'connecting');
            showTwoFaOverlay();
        });
        client.on('2fa_error', function (message) {
            if (!active()) return;
            showTwoFaOverlay(message || t('remote.2fa_invalid', 'Invalid verification code'));
        });
        client.on('login_success', function () {
            if (!active()) return;
            hideAuthOverlays();
            setStatus(t('remote.terminal_connecting', 'Connecting…'), 'connecting');
        });
        client.on('terminal_opened', function () {
            if (!active()) return;
            state.terminalClosed = false;
            hideStateOverlay();
            hideAuthOverlays();
            setStatus(t('remote.terminal_connected', 'Connected'), 'online');
            var term = state.term;
            if (term) {
                try { term.reset(); } catch (_) { /* ignore */ }
                state.decoder = new TextDecoder('utf-8');
            }
            fitTerminal();
            setTimeout(function () {
                fitTerminal();
                term?.focus();
            }, 60);
        });
        client.on('terminal_data', function (bytes) {
            if (!active() || !state.term) return;
            try {
                var text = state.decoder
                    ? state.decoder.decode(bytes, { stream: true })
                    : new TextDecoder('utf-8').decode(bytes);
                state.term.write(text);
            } catch (_) { /* ignore malformed output */ }
        });
        client.on('terminal_closed', function (closed) {
            if (!active()) return;
            state.terminalClosed = true;
            setStatus(t('remote.terminal_session_ended', 'Session ended'), 'error');
            var code = closed && closed.exitCode !== undefined ? closed.exitCode : '';
            var msg = code !== ''
                ? t('remote.terminal_exit_code', 'Exit code: {code}').replace('{code}', String(code))
                : t('remote.terminal_session_ended', 'Session ended');
            showStateOverlay(t('remote.terminal_session_ended', 'Session ended'), msg, 'terminal', true);
        });
        client.on('terminal_error', function (message) {
            if (!active()) return;
            var text = message || t('remote.terminal_error', 'Terminal error');
            setStatus(t('remote.error', 'Error'), 'error');
            showStateOverlay(t('remote.terminal_error_title', 'Terminal error'), text, 'error', true);
            if (window.Notifications && typeof window.Notifications.show === 'function') {
                window.Notifications.show({ type: 'error', message: text });
            }
        });
        client.on('error', function (message) {
            if (!active()) return;
            var text = message || t('remote.error', 'Connection failed');
            showStateOverlay(t('remote.error_title', 'Connection failed'), text, 'error', true);
        });
        client.on('disconnected', function (reason) {
            if (!active() || state.leaving || state.terminalClosed) return;
            showStateOverlay(t('remote.terminal_disconnected', 'Disconnected'), reason || '', 'link_off', true);
        });
        client.on('signature_warning', function (message) {
            if (!active()) return;
            if (window.Notifications && typeof window.Notifications.show === 'function') {
                window.Notifications.show({ type: 'warning', message: message });
            }
        });
    }

    function connect() {
        state.leaving = false;
        state.terminalClosed = false;
        teardownClient();
        hideAuthOverlays();
        showStateOverlay(t('remote.terminal_connecting', 'Connecting…'), deviceId, 'terminal', false);
        setStatus(t('remote.terminal_connecting', 'Connecting…'), 'connecting');
        if (!state.term) createTerminal();

        if (typeof window.RDTerminalClient !== 'function') {
            showStateOverlay(t('remote.terminal_error_title', 'Terminal error'), 'RDTerminalClient unavailable', 'error', true);
            return;
        }
        var client = new window.RDTerminalClient({
            deviceId: deviceId,
            serverPubKey: (window.BetterDesk && window.BetterDesk.serverPubKey) || '',
            connection: (window.BetterDesk && window.BetterDesk.connection) || null,
            rows: state.term ? state.term.rows : 24,
            cols: state.term ? state.term.cols : 80,
            myName: 'BetterDesk Web',
        });
        state.client = client;
        wireClient(client);
        client.connect().catch(function (err) {
            if (state.client !== client) return;
            var message = err && err.message ? err.message : String(err || 'Connection failed');
            showStateOverlay(t('remote.error_title', 'Connection failed'), message, 'error', true);
        });
    }

    function bindUi() {
        if (els.passwordDevice) els.passwordDevice.textContent = deviceId;
        var titleDevice = document.querySelector('.rd-terminal-device-id');
        if (titleDevice) titleDevice.textContent = deviceId;
        var titleName = document.querySelector('.rd-terminal-device-name');
        if (titleName) titleName.textContent = deviceName;

        els.passwordForm?.addEventListener('submit', function (event) {
            event.preventDefault();
            var pw = els.passwordInput ? els.passwordInput.value : '';
            if (!pw) {
                if (els.passwordError) {
                    els.passwordError.textContent = t('remote.password_required', 'Password required');
                    els.passwordError.hidden = false;
                }
                els.passwordInput?.focus();
                return;
            }
            if (els.passwordError) els.passwordError.hidden = true;
            if (state.client) state.client.authenticate(pw);
            if (els.passwordOverlay) els.passwordOverlay.hidden = true;
        });

        els.twoFaForm?.addEventListener('submit', function (event) {
            event.preventDefault();
            var code = els.twoFaInput ? els.twoFaInput.value.trim() : '';
            if (!/^\d{6}$/.test(code)) {
                if (els.twoFaError) {
                    els.twoFaError.textContent = t('remote.2fa_hint', 'Enter the 6-digit code from your authenticator app');
                    els.twoFaError.hidden = false;
                }
                els.twoFaInput?.focus();
                return;
            }
            if (els.twoFaError) els.twoFaError.hidden = true;
            if (state.client) state.client.submit2FA(code);
            if (els.twoFaOverlay) els.twoFaOverlay.hidden = true;
        });

        els.retryBtn?.addEventListener('click', connect);
        els.reconnectBtn?.addEventListener('click', connect);

        window.addEventListener('pagehide', function () {
            state.leaving = true;
            teardownClient();
        });
        window.addEventListener('beforeunload', function () {
            state.leaving = true;
            teardownClient();
        });
    }

    async function init() {
        cacheEls();
        if (!deviceId) {
            showStateOverlay(t('remote.error_title', 'Connection failed'), 'Missing device id', 'error', false);
            return;
        }
        bindUi();
        try {
            await loadXterm();
        } catch (err) {
            var message = err && err.message ? err.message : 'Terminal library unavailable';
            showStateOverlay(t('remote.terminal_error_title', 'Terminal error'), message, 'error', true);
            setStatus(t('remote.error', 'Error'), 'error');
            return;
        }
        if (!createTerminal()) {
            showStateOverlay(t('remote.terminal_error_title', 'Terminal error'), 'Terminal library unavailable', 'error', true);
            return;
        }
        connect();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
