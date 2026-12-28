/**
 * BetterDesk Web Remote — dedicated TERMINAL (CMD/shell) relay connection.
 *
 * RustDesk/BetterDesk desktop peers only start the terminal service on
 * ConnType::TERMINAL + LoginRequest.terminal. BetterRDP and other remote-target
 * devices do not speak this protocol and must stay remote-desktop only.
 */

/* global RDConnection, RDProtocol, RDCrypto, RDPunchHoleResponse, RDConnectionParams */

// eslint-disable-next-line no-unused-vars
class RDTerminalClient {
    constructor(opts = {}) {
        if (!opts.deviceId) throw new Error('deviceId required');
        this.deviceId = opts.deviceId;
        this.opts = opts;
        this.conn = new RDConnection({ deviceId: this.deviceId });
        this.proto = opts.proto || new RDProtocol();
        this.crypto = new RDCrypto();
        this._state = 'idle';
        this._listeners = {};
        this._rendezvousDecoder = null;
        this._relayConfirmReceived = false;
        this._keyExchangePending = false;
        this._keyExchangeDone = false;
        this._peerEncryptionConfirmed = false;
        this._loginChallenge = '';
        this._loginSalt = '';
        this._peerSignedPk = null;
        this._peerInfo = null;
        this._terminalId = 0;
        this._rows = Number(opts.rows) > 0 ? Number(opts.rows) : 24;
        this._cols = Number(opts.cols) > 0 ? Number(opts.cols) : 80;
        this._pingTimer = null;
        this._compressionQueue = Promise.resolve();

        const timeoutResolver = (typeof RDConnectionParams !== 'undefined' && RDConnectionParams.resolveConnectTimeouts)
            ? RDConnectionParams.resolveConnectTimeouts
            : null;
        const resolvedTimeouts = timeoutResolver
            ? timeoutResolver(opts.connection)
            : { rendezvousMs: 30000, signalRelayMs: 15000 };
        this._rendezvousTimeoutMs = Number(opts.rendezvousTimeoutMs) > 0
            ? Number(opts.rendezvousTimeoutMs)
            : resolvedTimeouts.rendezvousMs;
        this._signalRelayTimeoutMs = Number(opts.signalRelayTimeoutMs) > 0
            ? Number(opts.signalRelayTimeoutMs)
            : resolvedTimeouts.signalRelayMs;
    }

    get state() { return this._state; }
    get peerInfo() { return this._peerInfo; }
    get terminalId() { return this._terminalId; }
    get rows() { return this._rows; }
    get cols() { return this._cols; }

    on(event, fn) {
        if (!this._listeners[event]) this._listeners[event] = [];
        this._listeners[event].push(fn);
        return this;
    }

    off(event, fn) {
        const arr = this._listeners[event];
        if (arr) this._listeners[event] = arr.filter(f => f !== fn);
        return this;
    }

    _emit(event, ...args) {
        const arr = this._listeners[event];
        if (arr) arr.forEach((fn) => {
            try { fn(...args); } catch (err) { console.error(err); }
        });
    }

    _setState(state) {
        if (this._state === state) return;
        const prev = this._state;
        this._state = state;
        this._emit('state', state, prev);
    }

    _connType() {
        const values = this.proto.enums && this.proto.enums.ConnType && this.proto.enums.ConnType.values;
        if (!values || values.TERMINAL == null) {
            throw new Error('ConnType.TERMINAL is unavailable in this client build');
        }
        return values.TERMINAL;
    }

    _randomUUID() {
        if (window.crypto && typeof window.crypto.randomUUID === 'function') {
            return window.crypto.randomUUID();
        }
        const bytes = new Uint8Array(16);
        if (window.crypto && window.crypto.getRandomValues) {
            window.crypto.getRandomValues(bytes);
        } else {
            for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
        }
        bytes[6] = (bytes[6] & 0x0f) | 0x40;
        bytes[8] = (bytes[8] & 0x3f) | 0x80;
        const hex = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
        return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`;
    }

    async connect() {
        try {
            if (this.conn) {
                try { this.conn.close(); } catch (_e) { /* ignore */ }
            }
            this.conn = new RDConnection({ deviceId: this.deviceId });
            this.crypto = new RDCrypto();
            this._setState('connecting');
            this._emit('log', 'Opening terminal session…');

            if (!this.proto.loaded) await this.proto.load();
            const ct = this._connType();

            this._rendezvousDecoder = this.proto.createStreamDecoder();
            this._relayConfirmReceived = false;
            this._keyExchangePending = false;
            this._keyExchangeDone = false;
            this._peerEncryptionConfirmed = false;
            this._loginChallenge = '';
            this._loginSalt = '';
            this._peerSignedPk = null;
            this._terminalId = 0;

            await this.conn.connectRendezvous();
            this._emit('log', `Requesting terminal on ${this.deviceId}…`);
            this.conn.sendRendezvous(this.proto.encodeRendezvous(
                this.proto.buildPunchHoleRequest(this.deviceId, this.opts.serverPubKey, ct)
            ));

            const rendezvousResponse = await this._waitForRendezvousResponse();
            if (rendezvousResponse.error) throw new Error(rendezvousResponse.error);
            this._peerSignedPk = rendezvousResponse.pk || null;

            let relayUUID = rendezvousResponse.uuid || '';
            let relayServer = rendezvousResponse.relayServer || '';

            if (!relayUUID) {
                relayUUID = this._randomUUID();
                this.conn.sendRendezvous(this.proto.encodeRendezvous(
                    this.proto.buildRequestRelay(
                        this.deviceId, relayUUID, relayServer, this.opts.serverPubKey, ct
                    )
                ));
                const relayConfirm = await this._waitForSignalRelayResponse();
                if (relayConfirm.error) throw new Error(relayConfirm.error);
                relayUUID = relayConfirm.uuid || relayUUID;
                relayServer = relayConfirm.relayServer || relayServer;
                if (relayConfirm.pk) this._peerSignedPk = relayConfirm.pk;
            }

            this.conn.closeRendezvous();
            await this.conn.connectRelay();

            this.conn.on('relay:message', (data) => this._handleRelayData(data));
            this.conn.on('relay:close', (code, wsReason) => {
                if (this._state !== 'disconnected' && this._state !== 'error') {
                    const suffix = code || wsReason
                        ? ` (WebSocket ${code || 0}${wsReason ? `: ${wsReason}` : ''})`
                        : '';
                    this._handleDisconnect('Terminal relay closed' + suffix);
                }
            });
            this.conn.on('relay:error', (e) => {
                if (this._state !== 'disconnected' && this._state !== 'error') {
                    this._handleDisconnect('Terminal relay error: ' + (e && e.message ? e.message : String(e)));
                }
            });

            this.conn.sendRelay(this.proto.serializeRendezvous(
                this.proto.buildRequestRelay(
                    this.deviceId, relayUUID, relayServer, this.opts.serverPubKey, ct
                )
            ));

            this._emit('log', 'Waiting for peer terminal handshake…');
            this._setState('waiting_password');
        } catch (err) {
            this._handleError(err);
            throw err;
        }
    }

    async authenticate(password) {
        try {
            if (!this.proto.loaded) await this.proto.load();
            this._setState('authenticating');
            const hash = await this.crypto.hashPassword(
                password != null ? String(password) : '',
                this._loginSalt || '',
                this._loginChallenge || ''
            );
            const loginReq = this.proto.buildTerminalLoginRequest(hash, {
                username: this.deviceId,
                myName: this.opts.myName || 'BetterDesk Web',
                serviceId: this.opts.serviceId || ''
            });
            this._sendPeerMessageRaw(loginReq);
        } catch (err) {
            this._handleError(err);
        }
    }

    submit2FA(code) {
        try {
            this._setState('authenticating');
            this._sendPeerMessageRaw(this.proto.buildAuth2FA(String(code || '').trim()));
        } catch (err) {
            this._handleError(err);
        }
    }

    setDimensions(rows, cols) {
        const nextRows = Number(rows) > 0 ? Math.floor(Number(rows)) : this._rows;
        const nextCols = Number(cols) > 0 ? Math.floor(Number(cols)) : this._cols;
        const changed = nextRows !== this._rows || nextCols !== this._cols;
        this._rows = nextRows;
        this._cols = nextCols;
        if (changed && this._state === 'terminal' && this.proto.loaded) {
            this._sendPeerMessageRaw(this.proto.buildResizeTerminal(this._terminalId, nextRows, nextCols));
        }
    }

    sendInput(data) {
        if (this._state !== 'terminal' || !this.proto.loaded) return false;
        let bytes;
        if (typeof data === 'string') {
            bytes = new TextEncoder().encode(data);
        } else if (data instanceof Uint8Array) {
            bytes = data;
        } else if (data instanceof ArrayBuffer) {
            bytes = new Uint8Array(data);
        } else if (Array.isArray(data)) {
            bytes = new Uint8Array(data);
        } else {
            return false;
        }
        if (!bytes.length) return true;
        this._sendPeerMessageRaw(this.proto.buildTerminalData(this._terminalId, bytes, false));
        return true;
    }

    disconnect() {
        if (this._state === 'terminal' && this.proto.loaded) {
            try {
                this._sendPeerMessageRaw(this.proto.buildCloseTerminal(this._terminalId));
            } catch (_e) { /* best effort */ }
        }
        this._cleanup();
        this._setState('disconnected');
        this._emit('disconnected', 'Disconnected');
    }

    // ---- Rendezvous ----

    _waitForRendezvousResponse() {
        return new Promise((resolve, reject) => {
            const waitMs = this._rendezvousTimeoutMs || 30000;
            const timeout = setTimeout(() => {
                this.conn.off('rendezvous:message', handler);
                reject(new Error(`Rendezvous response timeout (${Math.round(waitMs / 1000)}s) — target device may be offline`));
            }, waitMs);

            const handler = (rawData) => {
                const frames = this._rendezvousDecoder.feed(rawData);
                for (const frame of frames) {
                    try {
                        const msg = this.proto.decodeRendezvous(frame);
                        if (msg.keyExchange || msg.hc) continue;

                        if (msg.punchHoleResponse) {
                            clearTimeout(timeout);
                            this.conn.off('rendezvous:message', handler);
                            const resp = msg.punchHoleResponse;
                            const interpreted = (typeof RDPunchHoleResponse !== 'undefined'
                                && RDPunchHoleResponse.interpretPunchHoleResponse)
                                ? RDPunchHoleResponse.interpretPunchHoleResponse(resp)
                                : null;
                            if (interpreted) {
                                resolve(interpreted);
                                return;
                            }
                            const hasRelay = resp.relayServer && resp.relayServer.length > 0;
                            const hasSocket = resp.socketAddr && resp.socketAddr.length > 0;
                            const failure = Number(resp.failure) || 0;
                            if ((failure === 2 || failure === 3 || failure === 4 || resp.otherFailure)
                                || !(hasRelay || hasSocket)) {
                                const failureNames = {
                                    0: 'Device not found',
                                    2: 'Device offline',
                                    3: 'License mismatch',
                                    4: 'Too many connections'
                                };
                                resolve({
                                    error: resp.otherFailure || failureNames[failure] || 'Connection failed'
                                });
                            } else {
                                resolve({
                                    relayServer: resp.relayServer || '',
                                    uuid: resp.uuid || '',
                                    pk: resp.pk || null
                                });
                            }
                            return;
                        }

                        if (msg.relayResponse) {
                            clearTimeout(timeout);
                            this.conn.off('rendezvous:message', handler);
                            const rr = msg.relayResponse;
                            if (rr.refuseReason && rr.refuseReason.length > 0) {
                                resolve({ error: 'Relay refused: ' + rr.refuseReason });
                            } else {
                                resolve({
                                    relayServer: rr.relayServer || '',
                                    uuid: rr.uuid || '',
                                    pk: rr.pk || null
                                });
                            }
                            return;
                        }
                    } catch (err) {
                        console.warn('[RDTerminalClient] rendezvous decode:', err.message);
                    }
                }
            };
            this.conn.on('rendezvous:message', handler);
        });
    }

    _waitForSignalRelayResponse() {
        return new Promise((resolve, reject) => {
            const waitMs = this._signalRelayTimeoutMs || 15000;
            const timeout = setTimeout(() => {
                this.conn.off('rendezvous:message', handler);
                reject(new Error(`RelayResponse timeout (${Math.round(waitMs / 1000)}s)`));
            }, waitMs);

            const handler = (rawData) => {
                const frames = this._rendezvousDecoder.feed(rawData);
                for (const frame of frames) {
                    try {
                        const msg = this.proto.decodeRendezvous(frame);
                        if (msg.keyExchange || msg.hc) continue;
                        if (msg.relayResponse) {
                            clearTimeout(timeout);
                            this.conn.off('rendezvous:message', handler);
                            const rr = msg.relayResponse;
                            if (rr.refuseReason && rr.refuseReason.length > 0) {
                                resolve({ error: 'Relay refused: ' + rr.refuseReason });
                            } else {
                                resolve({
                                    relayServer: rr.relayServer || '',
                                    uuid: rr.uuid || '',
                                    pk: rr.pk || null
                                });
                            }
                            return;
                        }
                    } catch (err) {
                        console.warn('[RDTerminalClient] signal relay decode:', err.message);
                    }
                }
            };
            this.conn.on('rendezvous:message', handler);
        });
    }

    // ---- Relay / handshake ----

    _handleRelayData(rawData) {
        try {
            const payload = rawData instanceof ArrayBuffer
                ? new Uint8Array(rawData)
                : new Uint8Array(rawData);
            if (payload.length > 0) this._handleRelayMessage(payload);
        } catch (err) {
            console.warn('[RDTerminalClient] relay decode:', err.message);
        }
    }

    _handleRelayMessage(frameData) {
        if (!this._relayConfirmReceived) {
            this._relayConfirmReceived = true;
            try {
                const rdvMsg = this.proto.decodeRendezvous(frameData);
                if (rdvMsg.relayResponse) return;
            } catch (_e) {
                // First frame is a peer Message, not relay confirmation.
            }
        }

        let data = frameData;
        if (this._keyExchangePending && !this._keyExchangeDone) {
            let isPlaintext = false;
            try {
                const probe = this.proto.decodeMessage(frameData);
                const fields = Object.keys(probe).filter(k => probe[k] != null && k !== 'union');
                if (fields.length > 0) isPlaintext = true;
            } catch (_e) { /* encrypted */ }

            if (isPlaintext) {
                this._keyExchangePending = false;
                this._keyExchangeDone = false;
            } else {
                this._completeKeyExchange();
            }
        }

        if (this.crypto.secretKey && this._keyExchangeDone) {
            const spec = this.crypto.tryDecrypt(new Uint8Array(data));
            if (spec) {
                this.crypto.commitDecrypt(spec.seq);
                data = spec.plaintext;
                this._peerEncryptionConfirmed = true;
            } else if (this._peerEncryptionConfirmed) {
                return;
            }
        }

        const msg = this.proto.decodeMessage(data);
        this._dispatchMessage(msg);
    }

    _dispatchMessage(msg) {
        if (msg.signedId) {
            this._handleSignedId(msg.signedId);
            return;
        }
        if (msg.hash) {
            this._loginChallenge = msg.hash.challenge || '';
            this._loginSalt = msg.hash.salt || '';
            this._setState('waiting_password');
            this._emit('password_required');
            return;
        }
        if (msg.loginResponse) {
            this._handleLoginResponse(msg.loginResponse);
            return;
        }
        if (msg.terminalResponse) {
            this._handleTerminalResponse(msg.terminalResponse);
            return;
        }
        if (msg.testDelay) {
            this._handleTestDelay(msg.testDelay);
            return;
        }
        if (msg.peerInfo) {
            this._peerInfo = msg.peerInfo;
            this._emit('peer_info', msg.peerInfo);
            return;
        }
        if (msg.misc && msg.misc.closeReason) {
            this._handleDisconnect('Remote: ' + msg.misc.closeReason);
        }
    }

    _handleSignedId(signedId) {
        const idBytes = signedId.id;
        if (!idBytes || idBytes.length === 0) return;

        const parsed = this.crypto.parseSignedId(
            new Uint8Array(idBytes),
            this.proto.types.IdPk
        );
        if (!parsed) return;

        const serverPubKey = this.opts.serverPubKey || '';
        if (RDCrypto.hasDecodablePublicKey(serverPubKey) && this._peerSignedPk && this._peerSignedPk.length) {
            const peerIdentity = RDCrypto.verifyAndDecodeIdPk(
                this._peerSignedPk instanceof Uint8Array
                    ? this._peerSignedPk
                    : new Uint8Array(this._peerSignedPk),
                serverPubKey,
                this.proto.types.IdPk
            );
            if (peerIdentity) {
                const ok = RDCrypto.verifySignedId(parsed.signature, parsed.payload, peerIdentity.peerPk);
                if (!ok) {
                    this._emit('signature_warning', 'Ed25519 signature verification failed. Connection may be intercepted.');
                }
            }
        }

        this.crypto.generateKeyPair();
        this.crypto.generateSymmetricKey();
        this.crypto.setPeerPublicKey(parsed.peerPk);
        this._keyExchangePending = true;
        this._keyExchangeDone = false;
    }

    _completeKeyExchange() {
        if (this._keyExchangeDone || !this.crypto.peerPk) return;
        const keyMsg = this.crypto.createSymmetricKeyMsg(this.crypto.peerPk);
        const pkMsg = this.proto.buildPublicKey(keyMsg.asymmetricValue, keyMsg.symmetricValue);
        this._sendPeerMessageRaw(pkMsg);
        this.crypto.enabled = true;
        this.crypto._sendSeq = 0;
        this.crypto._recvSeq = 0;
        this._keyExchangePending = false;
        this._keyExchangeDone = true;
    }

    _sendPeerMessageRaw(msgObj) {
        if (!this.proto.loaded) return;
        let data = this.proto.serializeMessage(msgObj);
        if (this.crypto.enabled) data = this.crypto.processOutgoing(data);
        this.conn.sendRelay(data);
    }

    _is2faRequiredError(error) {
        const lower = String(error || '').toLowerCase();
        return lower.includes('2fa required') || lower.includes('totp') || lower.includes('verification code');
    }

    _is2faWrongError(error) {
        const lower = String(error || '').toLowerCase();
        return lower.includes('wrong 2fa') || lower.includes('invalid 2fa') || lower.includes('2fa code');
    }

    _handleLoginResponse(resp) {
        if (resp.error && resp.error.length > 0) {
            if (this._is2faWrongError(resp.error)) {
                this._setState('waiting_2fa');
                this._emit('2fa_error', resp.error);
                return;
            }
            if (this._is2faRequiredError(resp.error)) {
                this._setState('waiting_2fa');
                this._emit('2fa_required');
                return;
            }
            this._emit('login_error', resp.error);
            this._setState('waiting_password');
            return;
        }

        this._peerInfo = resp.peerInfo || this._peerInfo || null;
        this._emit('login_success', resp);
        if (this._peerInfo) this._emit('peer_info', this._peerInfo);
        this._setState('connected');
        this._emit('log', 'Terminal login accepted, opening shell…');
        this._sendPeerMessageRaw(this.proto.buildOpenTerminal(0, this._rows, this._cols));
        this._startPing();
    }

    _handleTerminalResponse(resp) {
        if (resp.opened) {
            const opened = resp.opened;
            if (!opened.success) {
                this._emit('terminal_error', opened.message || 'Terminal could not be opened');
                this._setState('error');
                return;
            }
            this._terminalId = opened.terminalId || 0;
            this._setState('terminal');
            this._emit('terminal_opened', opened);
            return;
        }
        if (resp.data) {
            this._queueTerminalData(resp.data);
            return;
        }
        if (resp.closed) {
            this._terminalId = 0;
            this._setState('terminal_closed');
            this._emit('terminal_closed', resp.closed);
            return;
        }
        if (resp.error) {
            this._emit('terminal_error', resp.error.message || 'Terminal error');
        }
    }

    _queueTerminalData(entry) {
        const raw = entry.data instanceof Uint8Array
            ? entry.data
            : new Uint8Array(entry.data || []);
        const compressed = !!entry.compressed;
        const finish = async () => {
            let bytes = raw;
            if (compressed) {
                if (typeof RDCompress === 'undefined' || typeof RDCompress.decompressZstd !== 'function') {
                    throw new Error('Zstandard decompression is unavailable');
                }
                bytes = await RDCompress.decompressZstd(raw, { force: true });
            }
            this._emit('terminal_data', bytes, {
                terminalId: entry.terminalId || 0,
                compressed,
                replay: false
            });
        };
        this._compressionQueue = this._compressionQueue
            .then(finish)
            .catch((err) => {
                this._emit('terminal_error', err && err.message ? err.message : String(err));
            });
    }

    _handleTestDelay(testDelay) {
        if (!testDelay.fromClient) {
            this._sendPeerMessageRaw({
                testDelay: {
                    time: testDelay.time,
                    fromClient: false,
                    lastDelay: testDelay.lastDelay || 0,
                    targetBitrate: testDelay.targetBitrate || 0
                }
            });
        } else {
            this._emit('latency', Date.now() - (testDelay.time || 0));
        }
    }

    _startPing() {
        if (this._pingTimer) return;
        this._pingTimer = setInterval(() => {
            if (this._state === 'connected' || this._state === 'terminal') {
                try { this._sendPeerMessageRaw(this.proto.buildTestDelay()); } catch (_e) { /* ignore */ }
            }
        }, 10000);
    }

    _cleanup() {
        if (this._pingTimer) {
            clearInterval(this._pingTimer);
            this._pingTimer = null;
        }
        try { this.conn.close(); } catch (_e) { /* ignore */ }
        if (this._rendezvousDecoder) this._rendezvousDecoder.reset();
    }

    _handleDisconnect(reason) {
        this._cleanup();
        this._setState('disconnected');
        this._emit('disconnected', String(reason || 'Disconnected'));
    }

    _handleError(err) {
        const message = err && err.message ? err.message : String(err);
        this._cleanup();
        this._setState('error');
        this._emit('error', message);
    }
}

if (typeof window !== 'undefined') {
    window.RDTerminalClient = RDTerminalClient;
}
