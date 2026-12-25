/**
 * BetterDesk Console - BetterRDP session adapter (transport "betterrdp").
 *
 * The browser talks to the paired BetterRDP host through the console WebSocket
 * bridge. Handshake uses ephemeral ECDH P-256 and a host-signed transcript
 * verified against the pinned host fingerprint; every frame afterwards is
 * AES-256-GCM encrypted with per-direction sequential nonces.
 */
(function () {
    'use strict';

    const PROTOCOL_VERSION = 1;
    const TYPE_CONTROL = 1;
    const TYPE_VIDEO = 2;
    const TYPE_INPUT = 3;
    const NONCE_SIZE = 16;
    const TRANSCRIPT_PREFIX = 'BetterRDP-E2E-v1';
    const KEY_INFO = 'BetterRDP-E2E-v1 keys';

    function bytesToBase64(bytes) {
        let binary = '';
        const view = bytes instanceof Uint8Array ? bytes : new Uint8Array(bytes);
        for (let i = 0; i < view.length; i++) binary += String.fromCharCode(view[i]);
        return btoa(binary);
    }

    function base64ToBytes(value) {
        const binary = atob(String(value || ''));
        const out = new Uint8Array(binary.length);
        for (let i = 0; i < binary.length; i++) out[i] = binary.charCodeAt(i);
        return out;
    }

    function concatBytes(...parts) {
        const total = parts.reduce((sum, p) => sum + p.length, 0);
        const out = new Uint8Array(total);
        let offset = 0;
        for (const part of parts) {
            out.set(part, offset);
            offset += part.length;
        }
        return out;
    }

    function hexOf(buffer) {
        return Array.from(new Uint8Array(buffer)).map((b) => b.toString(16).padStart(2, '0')).join('');
    }

    function seqBytes(seq) {
        const out = new Uint8Array(8);
        const view = new DataView(out.buffer);
        view.setBigUint64(0, BigInt(seq), false);
        return out;
    }

    function buildNonce(seq) {
        const nonce = new Uint8Array(12);
        nonce.set(seqBytes(seq), 4);
        return nonce;
    }

    function i18n(key, fallback) {
        if (typeof window.t === 'function') {
            const value = window.t(key);
            if (value && value !== key) return value;
        }
        return fallback;
    }

    class BetterRdpClient {
        constructor(canvas, opts = {}) {
            if (!canvas) throw new Error('Canvas element required');
            if (!opts.deviceId) throw new Error('deviceId required');
            this.canvas = canvas;
            this.ctx = canvas.getContext('2d');
            this.deviceId = opts.deviceId;
            this.opts = opts;
            this.viewOnly = false;
            this.renderer = {
                resize: () => {},
                canvas
            };

            this._listeners = {};
            this._state = 'idle';
            this._ws = null;
            this._closing = false;

            this._browserEphemeral = null;
            this._browserNonce = null;
            this._browserEpkBytes = null;
            this._sendKey = null;
            this._recvKey = null;
            this._sendSeq = 0;
            this._recvSeq = 0;
            this._handshakeDone = false;
            this._sendChain = Promise.resolve();

            this._remoteWidth = 0;
            this._remoteHeight = 0;
            this._decoder = null;
            this._decoderCodec = '';
            this._decoderWidth = 0;
            this._decoderHeight = 0;
            this._inputAttached = false;
            this._pointerDown = false;
            this._lastPointer = { x: 0, y: 0 };
            this._pressedKeys = new Set();
            this._pressedButtons = new Set();
            this._modifiers = { shift: false, ctrl: false, alt: false, meta: false };

            this._onKeyDown = (e) => this._handleKey(e, 'down');
            this._onKeyUp = (e) => this._handleKey(e, 'up');
            this._onPointerDown = (e) => this._handlePointer(e, 'down');
            this._onPointerMove = (e) => this._handlePointer(e, 'move');
            this._onPointerUp = (e) => this._handlePointer(e, 'up');
            this._onWheel = (e) => this._handleWheel(e);
            this._onContextMenu = (e) => e.preventDefault();
            this._onBlur = () => this._handleBlur();
        }

        get state() { return this._state; }

        on(event, fn) {
            if (!this._listeners[event]) this._listeners[event] = [];
            this._listeners[event].push(fn);
            return this;
        }

        off(event, fn) {
            const list = this._listeners[event];
            if (!list) return this;
            const index = list.indexOf(fn);
            if (index >= 0) list.splice(index, 1);
            return this;
        }

        _emit(event, ...args) {
            const list = this._listeners[event];
            if (!list) return;
            for (const fn of [...list]) {
                try { fn(...args); } catch (err) { console.error('[BetterRdpClient] listener error:', err); }
            }
        }

        _setState(state) {
            this._state = state;
            this._emit('state', state);
        }

        async connect() {
            this._closing = false;
            this._handshakeDone = false;
            this._sendSeq = 0;
            this._recvSeq = 0;
            this._setState('connecting');
            this._emit('log', i18n('remote.connecting', 'Connecting...'));

            if (!window.crypto || !window.crypto.subtle) {
                throw new Error('WebCrypto is required for BetterRDP sessions.');
            }
            this._browserEphemeral = await window.crypto.subtle.generateKey(
                { name: 'ECDH', namedCurve: 'P-256' }, false, ['deriveBits']);

            const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
            const url = `${proto}//${window.location.host}/ws/betterrdp/${encodeURIComponent(this.deviceId)}`;
            const ws = new WebSocket(url);
            ws.binaryType = 'arraybuffer';
            this._ws = ws;

            ws.onopen = () => {
                void this._sendHello().catch((err) => this._failHandshake(err));
            };
            ws.onmessage = (event) => {
                if (typeof event.data === 'string') {
                    void this._handleTextMessage(event.data).catch((err) => this._failHandshake(err));
                } else {
                    void this._handleBinaryMessage(event.data).catch((err) => {
                        console.error('[BetterRdpClient] frame error:', err);
                        this._emit('error', err && err.message ? err.message : 'Secure frame error');
                    });
                }
            };
            ws.onclose = (event) => {
                if (this._closing) return;
                const reason = event && event.reason ? event.reason : 'Connection closed';
                if (this._state === 'streaming' || this._state === 'waiting_password' || this._state === 'authenticating') {
                    this._setState('disconnected');
                    this._emit('disconnected', reason);
                } else {
                    this._setState('error');
                    this._emit('error', reason);
                }
            };
            ws.onerror = () => {
                if (!this._closing && this._state === 'connecting') {
                    this._emit('log', 'WebSocket error');
                }
            };
        }

        _sendRaw(data) {
            if (!this._ws || this._ws.readyState !== WebSocket.OPEN) return;
            this._ws.send(data);
        }

        async _sendHello() {
            const spki = await window.crypto.subtle.exportKey('spki', this._browserEphemeral.publicKey);
            this._browserEpkBytes = new Uint8Array(spki);
            this._browserNonce = window.crypto.getRandomValues(new Uint8Array(NONCE_SIZE));
            const hello = {
                type: 'hello',
                version: PROTOCOL_VERSION,
                epk: bytesToBase64(this._browserEpkBytes),
                nonce: bytesToBase64(this._browserNonce)
            };
            this._sendRaw(JSON.stringify(hello));
        }

        async _handleTextMessage(text) {
            let message;
            try {
                message = JSON.parse(text);
            } catch (_) {
                return;
            }
            if (!this._handshakeDone) {
                if (message && message.type === 'accept') {
                    await this._handleAccept(message);
                } else if (message && message.type === 'status' && message.state === 'error') {
                    this._handleStatusError(message);
                }
                return;
            }
            // Unexpected plaintext after handshake: ignore.
        }

        async _handleAccept(accept) {
            const caps = window.__capabilities || {};
            const pinned = String(caps.host_fingerprint || '').replace(/[:\s]/g, '').toLowerCase();
            if (!pinned) throw new Error('Host fingerprint is not pinned for this device.');

            const hostKeyDer = base64ToBytes(accept.hostKey);
            const hostEpkDer = base64ToBytes(accept.epk);
            const hostNonce = base64ToBytes(accept.nonce);
            const signature = base64ToBytes(accept.sig);
            if (hostNonce.length !== NONCE_SIZE) throw new Error('Invalid host nonce.');

            const digest = await window.crypto.subtle.digest('SHA-256', hostKeyDer);
            if (hexOf(digest) !== pinned) {
                throw new Error('Host identity does not match the pinned fingerprint.');
            }

            const verifyKey = await window.crypto.subtle.importKey(
                'spki', hostKeyDer, { name: 'ECDSA', namedCurve: 'P-256' }, false, ['verify']);
            const transcript = `${TRANSCRIPT_PREFIX}\n${bytesToBase64(this._browserEpkBytes)}\n${bytesToBase64(hostEpkDer)}\n${bytesToBase64(this._browserNonce)}\n${bytesToBase64(hostNonce)}`;
            const ok = await window.crypto.subtle.verify(
                { name: 'ECDSA', hash: 'SHA-256' },
                verifyKey,
                signature,
                new TextEncoder().encode(transcript));
            if (!ok) throw new Error('Host handshake signature is invalid.');

            const hostEpk = await window.crypto.subtle.importKey(
                'spki', hostEpkDer, { name: 'ECDH', namedCurve: 'P-256' }, false, []);
            const sharedBits = await window.crypto.subtle.deriveBits(
                { name: 'ECDH', public: hostEpk }, this._browserEphemeral.privateKey, 256);
            const hkdfKey = await window.crypto.subtle.importKey('raw', sharedBits, 'HKDF', false, ['deriveBits']);
            const salt = concatBytes(this._browserNonce, hostNonce);
            const material = new Uint8Array(await window.crypto.subtle.deriveBits(
                { name: 'HKDF', hash: 'SHA-256', salt, info: new TextEncoder().encode(KEY_INFO) },
                hkdfKey, 512));
            const c2h = material.slice(0, 32);
            const h2c = material.slice(32, 64);
            this._sendKey = await window.crypto.subtle.importKey('raw', c2h, { name: 'AES-GCM' }, false, ['encrypt']);
            this._recvKey = await window.crypto.subtle.importKey('raw', h2c, { name: 'AES-GCM' }, false, ['decrypt']);
            this._sendSeq = 0;
            this._recvSeq = 0;
            this._sendChain = Promise.resolve();
            this._handshakeDone = true;

            this._setState('waiting_password');
            this._emit('password_required');
        }

        _failHandshake(error) {
            const message = error && error.message ? error.message : String(error);
            this._closing = true;
            try { this._ws && this._ws.close(); } catch (_) { /* ignore */ }
            this._setState('error');
            this._emit('error', message);
        }

        async authenticate(password, username) {
            if (!this._handshakeDone || !this._sendKey) return;
            const user = String(username || '').trim();
            if (!user || !password) {
                this._emit('login_error', i18n('remote.betterrdp.credentials_required',
                    'Enter your Windows user name and password.'));
                return;
            }
            this._setState('authenticating');
            this._emit('log', i18n('remote.connecting', 'Connecting...'));
            const width = Math.max(640, this.canvas.clientWidth || 1280);
            const height = Math.max(480, this.canvas.clientHeight || 720);
            const payload = new TextEncoder().encode(JSON.stringify({
                type: 'login', username: user, password, width, height
            }));
            await this._sendEncrypted(TYPE_CONTROL, payload);
            // Password copy is intentionally not retained anywhere.
            payload.fill(0);
        }

        _sendEncrypted(type, plaintextBytes) {
            if (!this._sendKey || !this._ws || this._ws.readyState !== WebSocket.OPEN) return Promise.resolve();
            const task = this._sendChain.then(() => this._encryptAndSend(type, plaintextBytes));
            this._sendChain = task.catch(() => {});
            return task;
        }

        async _encryptAndSend(type, plaintextBytes) {
            if (!this._sendKey || !this._ws || this._ws.readyState !== WebSocket.OPEN) return;
            const seq = this._sendSeq;
            const header = new Uint8Array(10);
            header[0] = PROTOCOL_VERSION;
            header[1] = type;
            header.set(seqBytes(seq), 2);
            const iv = buildNonce(seq);
            const ciphertext = new Uint8Array(await window.crypto.subtle.encrypt(
                { name: 'AES-GCM', iv, additionalData: header },
                this._sendKey,
                plaintextBytes));
            this._sendSeq += 1;
            const frame = concatBytes(header, ciphertext);
            if (this._ws && this._ws.readyState === WebSocket.OPEN) {
                this._ws.send(frame.buffer);
            }
        }

        async _decryptFrame(buffer) {
            const frame = new Uint8Array(buffer);
            if (frame.length < 10 + 16) throw new Error('Secure frame is truncated.');
            if (frame[0] !== PROTOCOL_VERSION) throw new Error('Unsupported secure frame version.');
            const type = frame[1];
            const view = new DataView(frame.buffer, frame.byteOffset, frame.byteLength);
            const seq = Number(view.getBigUint64(2, false));
            if (seq !== this._recvSeq) throw new Error('Secure frame sequence is out of order.');
            this._recvSeq += 1;
            const header = frame.slice(0, 10);
            const iv = buildNonce(seq);
            const plaintext = await window.crypto.subtle.decrypt(
                { name: 'AES-GCM', iv, additionalData: header },
                this._recvKey,
                frame.slice(10));
            return { type, payload: new Uint8Array(plaintext) };
        }

        async _handleBinaryMessage(buffer) {
            if (!this._handshakeDone || !this._recvKey) return;
            const { type, payload } = await this._decryptFrame(buffer);
            if (type === TYPE_CONTROL) {
                let message;
                try { message = JSON.parse(new TextDecoder().decode(payload)); } catch (_) { return; }
                this._handleControl(message);
            } else if (type === TYPE_VIDEO) {
                await this._handleVideoPacket(payload);
            }
        }

        _handleControl(message) {
            if (!message || message.type !== 'status') return;
            if (message.state === 'starting') {
                this._emit('log', i18n('remote.connecting', 'Connecting...'));
                return;
            }
            if (message.state === 'ready') {
                this._remoteWidth = Number(message.width) || 1280;
                this._remoteHeight = Number(message.height) || 720;
                this._emit('login_success');
                this._emit('session_start');
                this._setState('streaming');
                this._attachInput();
                return;
            }
            if (message.state === 'error') {
                this._handleStatusError(message);
            }
        }

        _handleStatusError(message) {
            const code = String(message && message.code || 'session_failed');
            const key = `remote.betterrdp.errors.${code}`;
            const fallbacks = {
                invalid_credentials: 'Invalid Windows user name or password.',
                account_unavailable: 'This Windows account is locked, disabled, or cannot sign in.',
                engine_not_ready: 'The BetterRDP session engine is not ready on this host.',
                session_limit: 'The host reached its maximum number of remote sessions.',
                rdp_unavailable: 'Remote Desktop is not available on this host.',
                rate_limited: 'Too many failed sign-in attempts. Try again later.',
                session_failed: 'Could not open the RDP session.'
            };
            const fallback = fallbacks[code] || fallbacks.session_failed;
            const base = i18n(key, fallback);
            const detail = String(message && message.message || '').trim();
            const normalize = (value) => value.replace(/[.\s]+$/, '');
            const detailCore = normalize(detail);
            const text = detailCore && detailCore !== normalize(base) && detailCore !== normalize(fallback)
                ? `${base} — ${detail}`
                : base;
            if (this._state === 'authenticating' || this._state === 'waiting_password') {
                this._emit('login_error', text);
                if (this._state !== 'waiting_password') this._setState('waiting_password');
            } else {
                this._setState('error');
                this._emit('error', text);
            }
        }

        async _handleVideoPacket(payload) {
            if (payload.length < 7 || payload[0] !== 1) return;
            const flags = payload[1];
            const view = new DataView(payload.buffer, payload.byteOffset, payload.byteLength);
            const width = view.getUint16(2, false);
            const height = view.getUint16(4, false);
            const codecLen = payload[6];
            if (payload.length < 7 + codecLen + 1) return;
            const codec = new TextDecoder().decode(payload.slice(7, 7 + codecLen));
            const chunk = payload.slice(7 + codecLen);
            await this._ensureDecoder(codec, width, height);
            if (!this._decoder) return;
            try {
                this._decoder.decode(new EncodedVideoChunk({
                    type: (flags & 1) ? 'key' : 'delta',
                    timestamp: performance.now() * 1000,
                    data: chunk
                }));
            } catch (err) {
                console.warn('[BetterRdpClient] decode error:', err);
            }
        }

        async _ensureDecoder(codec, width, height) {
            if (this._decoder && this._decoderCodec === codec
                && this._decoderWidth === width && this._decoderHeight === height) return;
            if (this._decoder) {
                try { this._decoder.close(); } catch (_) { /* ignore */ }
                this._decoder = null;
            }
            if (typeof VideoDecoder === 'undefined') {
                this._emit('log', 'WebCodecs VideoDecoder is not supported in this browser.');
                return;
            }
            const decoder = new VideoDecoder({
                output: (frame) => this._drawVideoFrame(frame),
                error: (err) => {
                    console.warn('[BetterRdpClient] VideoDecoder error:', err);
                    if (this._decoder === decoder) {
                        this._decoder = null;
                        this._decoderCodec = '';
                        this._decoderWidth = 0;
                        this._decoderHeight = 0;
                    }
                    this._emit('log', 'Video decoder error');
                }
            });
            try {
                decoder.configure({ codec, optimizeForLatency: true });
                if (!codec || !decoder.state || decoder.state === 'closed') return;
                this._decoder = decoder;
                this._decoderCodec = codec;
                this._decoderWidth = width || 0;
                this._decoderHeight = height || 0;
                this._remoteWidth = width || this._remoteWidth;
                this._remoteHeight = height || this._remoteHeight;
            } catch (err) {
                try { decoder.close(); } catch (_) { /* ignore */ }
                this._emit('log', 'Video codec not supported: ' + codec);
            }
        }

        _drawVideoFrame(frame) {
            try {
                const w = frame.displayWidth || this._remoteWidth || frame.codedWidth;
                const h = frame.displayHeight || this._remoteHeight || frame.codedHeight;
                if (w > 0 && h > 0 && (this.canvas.width !== w || this.canvas.height !== h)) {
                    this.canvas.width = w;
                    this.canvas.height = h;
                }
                if (this.ctx) this.ctx.drawImage(frame, 0, 0, this.canvas.width, this.canvas.height);
            } finally {
                frame.close();
            }
        }

        _attachInput() {
            if (this._inputAttached) return;
            this._inputAttached = true;
            this.canvas.tabIndex = 0;
            this.canvas.addEventListener('pointerdown', this._onPointerDown);
            this.canvas.addEventListener('pointermove', this._onPointerMove);
            this.canvas.addEventListener('contextmenu', this._onContextMenu);
            window.addEventListener('pointerup', this._onPointerUp);
            this.canvas.addEventListener('wheel', this._onWheel, { passive: false });
            window.addEventListener('keydown', this._onKeyDown);
            window.addEventListener('keyup', this._onKeyUp);
            window.addEventListener('blur', this._onBlur);
        }

        _detachInput() {
            if (!this._inputAttached) return;
            this._inputAttached = false;
            this.canvas.removeEventListener('pointerdown', this._onPointerDown);
            this.canvas.removeEventListener('pointermove', this._onPointerMove);
            this.canvas.removeEventListener('contextmenu', this._onContextMenu);
            window.removeEventListener('pointerup', this._onPointerUp);
            this.canvas.removeEventListener('wheel', this._onWheel);
            window.removeEventListener('keydown', this._onKeyDown);
            window.removeEventListener('keyup', this._onKeyUp);
            window.removeEventListener('blur', this._onBlur);
        }

        _remotePoint(event) {
            const rect = this.canvas.getBoundingClientRect();
            const rx = this.canvas.width || this._remoteWidth || 1280;
            const ry = this.canvas.height || this._remoteHeight || 720;
            return {
                x: Math.round(((event.clientX - rect.left) / Math.max(1, rect.width)) * rx),
                y: Math.round(((event.clientY - rect.top) / Math.max(1, rect.height)) * ry)
            };
        }

        _sendInput(message) {
            if (this.viewOnly || this._state !== 'streaming') return;
            const bytes = new TextEncoder().encode(JSON.stringify(message));
            void this._sendEncrypted(TYPE_INPUT, bytes).catch(() => {});
        }

        _handlePointer(event, action) {
            if (this.viewOnly || this._state !== 'streaming') return;
            const point = this._remotePoint(event);
            this._lastPointer = point;
            if (action === 'down') {
                event.preventDefault();
                this._pointerDown = true;
                try { this.canvas.focus(); } catch (_) { /* ignore */ }
                this.canvas.setPointerCapture?.(event.pointerId);
                this._pressedButtons.add(event.button || 0);
            }
            if (action === 'move' && !this._pointerDown) {
                this._sendInput({
                    type: 'mouse', action: 'move',
                    x: point.x, y: point.y,
                    buttons: event.buttons || 0
                });
                return;
            }
            if (action === 'up') {
                this._pointerDown = false;
                this._pressedButtons.delete(event.button || 0);
            }
            this._sendInput({
                type: 'mouse', action,
                x: point.x, y: point.y,
                button: event.button || 0,
                buttons: event.buttons || 0
            });
        }

        _handleWheel(event) {
            if (this.viewOnly || this._state !== 'streaming') return;
            event.preventDefault();
            this._sendInput({
                type: 'mouse', action: 'wheel',
                delta: Math.sign(event.deltaY),
                deltaX: Math.sign(event.deltaX),
                modifiers: this._modifiers
            });
        }

        _handleKey(event, action) {
            if (this.viewOnly || this._state !== 'streaming') return;
            this._modifiers = {
                shift: event.shiftKey, ctrl: event.ctrlKey, alt: event.altKey, meta: event.metaKey
            };
            const target = event.target;
            if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')) return;
            if (action === 'down') event.preventDefault();
            if (action === 'down') this._pressedKeys.add(event.code);
            else this._pressedKeys.delete(event.code);
            this._sendInput({
                type: 'key', action,
                code: event.code,
                key: event.key,
                modifiers: this._modifiers
            });
        }

        _releaseAllInput() {
            if (this._state !== 'streaming') {
                this._pressedKeys.clear();
                this._pressedButtons.clear();
                return;
            }
            for (const code of Array.from(this._pressedKeys)) {
                this._sendInput({
                    type: 'key', action: 'up', code, key: '', modifiers: this._modifiers
                });
            }
            for (const button of Array.from(this._pressedButtons)) {
                this._sendInput({
                    type: 'mouse', action: 'up',
                    x: this._lastPointer.x, y: this._lastPointer.y,
                    button, buttons: 0
                });
            }
            this._pressedKeys.clear();
            this._pressedButtons.clear();
        }

        _handleBlur() {
            if (this._state !== 'streaming') return;
            this._pointerDown = false;
            this._releaseAllInput();
        }

        disconnect() {
            if (this._state === 'streaming') this._releaseAllInput();
            this._closing = true;
            this._detachInput();
            this._pressedKeys.clear();
            this._pressedButtons.clear();
            this._sendChain = Promise.resolve();
            if (this._decoder) {
                try { this._decoder.close(); } catch (_) { /* ignore */ }
                this._decoder = null;
                this._decoderCodec = '';
                this._decoderWidth = 0;
                this._decoderHeight = 0;
            }
            if (this._ws) {
                try { this._ws.close(1000, 'client disconnect'); } catch (_) { /* ignore */ }
                this._ws = null;
            }
            this._handshakeDone = false;
            this._setState('disconnected');
            this._emit('disconnected', 'Disconnected');
        }

        setViewOnly(value) { this.viewOnly = !!value; }

        // Transport-agnostic toolbar hooks used by remote.js.
        setQualityPreset() {}
        setFpsMode() {}
        setScaleMode() {}
        setCodec() {}
        setKeyboardMode() {}
        setBackgroundFps() {}
        setAudioMuted() {}
        setOverviewMode() {}
        submit2FA() {}
        getMonitors() { return []; }
    }

    window.BetterRdpClient = BetterRdpClient;
})();
