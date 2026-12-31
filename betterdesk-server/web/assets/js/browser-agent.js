/**
 * BetterDesk — Browser Support Agent
 *
 * Runs on the public /browser-agent page. Redeems a one-time enrollment link,
 * authenticates to the Go CDAP gateway with the bound device token, shares the
 * screen through WebRTC after explicit user consent, and subscribes to Web Push.
 */

(function () {
    'use strict';

    var I18N = {};
    try {
        var i18nEl = document.getElementById('browser-agent-i18n');
        if (i18nEl) I18N = JSON.parse(i18nEl.textContent || '{}') || {};
    } catch (_) { I18N = {}; }
    function m(key, fallback) {
        if (typeof I18N[key] === 'string' && I18N[key]) return I18N[key];
        return fallback !== undefined ? fallback : key;
    }

    var STORAGE_KEY = 'betterdesk.browserAgent.v1';
    var HEARTBEAT_MS = 15000;
    var PENDING_POLL_MS = 8000;

    function $(id) { return document.getElementById(id); }

    var state = {
        credential: loadCredential(),
        ws: null,
        authOk: false,
        registered: false,
        fatal: false,
        reconnectAttempts: 0,
        reconnectTimer: null,
        heartbeatTimer: null,
        pendingTimer: null,
        pendingInFlight: false,
        pendingRequestId: '',
        swRegistration: null,
        pushSubscribed: false,
        pendingStart: null,
        latestOffer: null,
        latestIce: [],
        activeSession: null,
    };

    function loadCredential() {
        try {
            var raw = window.localStorage.getItem(STORAGE_KEY);
            if (!raw) return null;
            var data = JSON.parse(raw);
            if (!data || !data.device_id || !data.device_token) return null;
            return {
                device_id: String(data.device_id),
                device_token: String(data.device_token),
                name: data.name ? String(data.name) : m('default_credential_name', 'Browser support agent'),
            };
        } catch (_) {
            return null;
        }
    }

    function saveCredential(cred) {
        state.credential = cred;
        try { window.localStorage.setItem(STORAGE_KEY, JSON.stringify(cred)); } catch (_) { /* storage may be unavailable */ }
    }

    function clearCredential() {
        state.credential = null;
        try { window.localStorage.removeItem(STORAGE_KEY); } catch (_) { /* ignore */ }
    }

    function apiPost(path, body) {
        return window.fetch(path, {
            method: 'POST',
            credentials: 'same-origin',
            headers: {
                'Content-Type': 'application/json',
                'Accept': 'application/json',
            },
            body: JSON.stringify(body || {}),
        }).then(function (res) {
            return res.text().then(function (text) {
                var data = {};
                try { data = text ? JSON.parse(text) : {}; } catch (_) { data = { error: text || 'Request failed' }; }
                if (!res.ok) {
                    var err = new Error(data.error || data.message || ('Request failed (' + res.status + ')'));
                    err.status = res.status;
                    throw err;
                }
                return data;
            });
        });
    }

    function base64UrlToUint8Array(value) {
        var s = String(value || '').replace(/-/g, '+').replace(/_/g, '/');
        while (s.length % 4) s += '=';
        var raw = window.atob(s);
        var out = new Uint8Array(raw.length);
        for (var i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
        return out;
    }

    // ── UI helpers ────────────────────────────────────────────────────────

    function setConnectionStatus(kind, text) {
        var dot = $('ba-status-dot');
        var label = $('ba-status-text');
        if (dot) dot.className = 'ba-dot' + (kind ? ' ' + kind : '');
        if (label) label.textContent = text;
    }

    function setStreamState(text) {
        var el = $('ba-stream-state');
        if (el) el.textContent = text;
    }

    function showCredentialSections(visible) {
        ['ba-credential-section', 'ba-notify-section', 'ba-danger-section'].forEach(function (id) {
            var el = $(id);
            if (el) el.hidden = !visible;
        });
        if (!visible) {
            var share = $('ba-share-section');
            if (share) share.hidden = true;
        }
    }

    function renderCredential() {
        if (!state.credential) {
            showCredentialSections(false);
            var card = $('ba-no-credential');
            if (card) {
                card.hidden = false;
                var title = card.querySelector('.ba-title');
                var hint = card.querySelector('.ba-muted');
                if (title) title.textContent = m('enrollment_required_title', 'Enrollment link required');
                if (hint) hint.textContent = m('enrollment_required_hint', 'Open the one-time support link from your support operator in this browser to register it.');
            }
            return;
        }
        var nc = $('ba-no-credential');
        if (nc) nc.hidden = true;
        showCredentialSections(true);
        var nameEl = $('ba-device-name');
        var idEl = $('ba-device-id');
        if (nameEl) nameEl.textContent = state.credential.name || m('default_credential_name', 'Browser support agent');
        if (idEl) idEl.textContent = state.credential.device_id;
    }

    function showEnrollmentError(message) {
        showCredentialSections(false);
        var card = $('ba-no-credential');
        if (!card) return;
        card.hidden = false;
        var title = card.querySelector('.ba-title');
        var hint = card.querySelector('.ba-muted');
        if (title) title.textContent = m('enrollment_failed_title', 'Enrollment failed');
        if (hint) hint.textContent = message || m('enrollment_failed_hint', 'This enrollment link is invalid or has already been used. Ask your support operator for a fresh link.');
    }

    function showConsent(start) {
        var modal = $('ba-consent');
        if (!modal) return;
        var msg = $('ba-consent-message');
        var op = $('ba-consent-operator');
        if (msg) msg.textContent = m('consent_session_message', 'A support operator wants to view your screen in a view-only session.');
        if (op) op.textContent = start.operatorName ? m('operator_label', 'Operator: {name}').replace('{name}', String(start.operatorName)) : '';
        modal.hidden = false;
        var accept = $('ba-accept');
        if (accept) accept.focus();
    }

    function hideConsent() {
        var modal = $('ba-consent');
        if (modal) modal.hidden = true;
    }

    // ── CDAP WebSocket ────────────────────────────────────────────────────

    function sendEnvelope(type, payload, id) {
        var ws = state.ws;
        if (!ws || ws.readyState !== WebSocket.OPEN) return false;
        ws.send(JSON.stringify({
            type: type,
            id: id || undefined,
            timestamp: new Date().toISOString(),
            payload: payload || {},
        }));
        return true;
    }

    function wsUrl() {
        var proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        return proto + '//' + window.location.host + '/ws/browser-agent';
    }

    function connect() {
        if (!state.credential || state.fatal) return;
        if (state.ws && (state.ws.readyState === WebSocket.OPEN || state.ws.readyState === WebSocket.CONNECTING)) return;
        if (state.reconnectTimer) {
            window.clearTimeout(state.reconnectTimer);
            state.reconnectTimer = null;
        }
        state.authOk = false;
        state.registered = false;
        setConnectionStatus('connecting', m('connecting', 'Connecting…'));

        var ws;
        try {
            ws = new WebSocket(wsUrl());
        } catch (err) {
            setConnectionStatus('error', m('connection_failed', 'Connection failed'));
            scheduleReconnect();
            return;
        }
        state.ws = ws;

        ws.addEventListener('open', function () {
            if (state.ws !== ws) return;
            setConnectionStatus('connecting', m('authenticating', 'Authenticating…'));
            sendEnvelope('auth', {
                method: 'device_token',
                token: state.credential.device_token,
                device_id: state.credential.device_id,
                client_version: 'browser-agent/1.0',
            });
        });

        ws.addEventListener('message', function (event) {
            if (state.ws !== ws) return;
            handleSocketMessage(event.data);
        });

        ws.addEventListener('close', function () {
            if (state.ws !== ws) return;
            state.ws = null;
            state.authOk = false;
            state.registered = false;
            stopHeartbeat();
            teardownSession(false);
            cancelPendingStart();
            if (state.fatal || !state.credential) {
                setConnectionStatus('error', m('disconnected', 'Disconnected'));
                return;
            }
            setConnectionStatus('connecting', m('offline_reconnecting', 'Offline — reconnecting…'));
            scheduleReconnect();
        });

        ws.addEventListener('error', function () {
            // onclose handles reconnect state
        });
    }

    function handleSocketMessage(raw) {
        if (typeof raw !== 'string') return;
        var msg;
        try { msg = JSON.parse(raw); } catch (_) { return; }
        if (!msg || typeof msg.type !== 'string') return;

        switch (msg.type) {
            case 'auth_result':
                handleAuthResult(msg.payload || {});
                break;
            case 'registered':
                state.registered = true;
                state.reconnectAttempts = 0;
                setConnectionStatus('online', m('online', 'Online'));
                setStreamState(state.activeSession ? m('sharing', 'Sharing') : m('not_sharing', 'Not sharing'));
                startHeartbeat();
                pollPending();
                break;
            case 'desktop_start':
                handleDesktopStart(msg.payload || {});
                break;
            case 'webrtc_offer':
                handleIncomingOffer(msg.payload || {});
                break;
            case 'webrtc_ice':
                handleIncomingIce(msg.payload || {});
                break;
            case 'webrtc_end':
                handleRemoteEnd(msg.payload || {});
                break;
            case 'desktop_end':
                handleRemoteEnd(msg.payload || {});
                break;
            case 'error':
                handleServerError(msg.payload || {});
                break;
            default:
                break;
        }
    }

    function handleAuthResult(payload) {
        if (!payload.success) {
            invalidateCredential(payload.error || m('auth_failed', 'Authentication failed'));
            return;
        }
        state.authOk = true;
        setConnectionStatus('connecting', m('registering', 'Registering…'));
        sendEnvelope('register', {
            manifest: {
                manifest_version: '1.0',
                device: {
                    name: state.credential.name || m('default_credential_name', 'Browser support agent'),
                    type: 'browser_agent',
                    vendor: 'BetterDesk',
                    model: 'Browser',
                },
                bridge: {
                    name: 'Browser Support Agent',
                    version: 'web',
                    protocol: 'browser',
                },
                capabilities: ['remote_desktop', 'webrtc_media'],
                heartbeat_interval: 15,
            },
        });
    }

    function handleServerError(payload) {
        var code = Number(payload.code) || 0;
        var message = payload.message || m('server_error', 'Server error');
        if (code === 1001) {
            invalidateCredential(message);
            return;
        }
        if (code === 2001) {
            setConnectionStatus('error', message);
            return;
        }
        if (code === 1006) {
            // Unknown message type — keep the connection alive.
            return;
        }
        setConnectionStatus('error', message);
    }

    function invalidateCredential(reason) {
        state.fatal = true;
        stopHeartbeat();
        stopPendingPoll();
        teardownSession(false);
        cancelPendingStart();
        clearCredential();
        if (state.ws) {
            try { state.ws.close(); } catch (_) { /* ignore */ }
            state.ws = null;
        }
        setConnectionStatus('error', m('revoked', 'Revoked'));
        showEnrollmentError(m('revoked_hint', 'This browser credential was revoked or is no longer valid. Ask your support operator for a new enrollment link.'));
    }

    function scheduleReconnect() {
        if (state.fatal || !state.credential) return;
        if (state.reconnectTimer) return;
        var attempt = Math.min(state.reconnectAttempts, 4);
        var delay = Math.min(30000, 2000 * Math.pow(2, attempt));
        state.reconnectAttempts++;
        state.reconnectTimer = window.setTimeout(function () {
            state.reconnectTimer = null;
            connect();
        }, delay);
    }

    function startHeartbeat() {
        stopHeartbeat();
        state.heartbeatTimer = window.setInterval(function () {
            if (state.registered) sendEnvelope('heartbeat', {});
        }, HEARTBEAT_MS);
    }

    function stopHeartbeat() {
        if (state.heartbeatTimer) {
            window.clearInterval(state.heartbeatTimer);
            state.heartbeatTimer = null;
        }
    }

    // ── Desktop session / consent / WebRTC ────────────────────────────────

    function normalizeIceServers(list) {
        if (!Array.isArray(list)) return [];
        var out = [];
        list.forEach(function (entry) {
            if (!entry) return;
            var urls = entry.urls;
            if (typeof urls === 'string') urls = [urls];
            if (!Array.isArray(urls)) return;
            urls = urls.filter(function (u) { return typeof u === 'string' && u; });
            if (!urls.length) return;
            var server = { urls: urls };
            if (entry.username) server.username = String(entry.username);
            if (entry.credential) server.credential = String(entry.credential);
            out.push(server);
        });
        return out;
    }

    function handleDesktopStart(payload) {
        var sessionId = String(payload.session_id || payload.sessionId || '');
        if (!sessionId) return;
        if (state.activeSession && state.activeSession.sessionId === sessionId) return;
        if (state.activeSession) teardownSession(false);
        cancelPendingStart();

        state.pendingStart = {
            sessionId: sessionId,
            operatorName: String(payload.operator_name || payload.operatorName || ''),
            iceServers: normalizeIceServers(payload.ice_servers || payload.iceServers),
            viewOnly: payload.view_only !== false,
        };
        setStreamState(m('request_waiting', 'Support is requesting access — waiting for your approval'));
        showConsent(state.pendingStart);
    }

    function cancelPendingStart() {
        state.pendingStart = null;
        hideConsent();
    }

    function acceptPendingStart() {
        var start = state.pendingStart;
        state.pendingStart = null;
        hideConsent();
        if (!start) return;
        if (!navigator.mediaDevices || typeof navigator.mediaDevices.getDisplayMedia !== 'function') {
            setStreamState(m('stream_unsupported', 'Screen sharing is not supported in this browser'));
            sendEnvelope('desktop_consent_denied', { session_id: start.sessionId, reason: 'unsupported' });
            return;
        }
        setStreamState(m('stream_choose', 'Choose what to share in the browser prompt…'));
        requestDisplayMedia().then(function (stream) {
            beginSession(start, stream);
        }).catch(function (err) {
            setStreamState(m('stream_declined', 'Screen sharing declined or unavailable'));
            sendEnvelope('desktop_consent_denied', {
                session_id: start.sessionId,
                reason: (err && err.name) ? String(err.name) : 'consent_denied',
            });
        });
    }

    function requestDisplayMedia() {
        var attempts = [
            { video: { cursor: 'always' }, audio: false },
            { video: true, audio: false },
        ];
        function tryNext(index) {
            if (index >= attempts.length) return Promise.reject(new Error('getDisplayMedia unavailable'));
            return navigator.mediaDevices.getDisplayMedia(attempts[index]).catch(function (err) {
                if (err && (err.name === 'NotAllowedError' || err.name === 'AbortError' || err.name === 'NotFoundError')) {
                    throw err;
                }
                return tryNext(index + 1);
            });
        }
        return tryNext(0);
    }

    function beginSession(start, stream) {
        var session = {
            sessionId: start.sessionId,
            operatorName: start.operatorName,
            iceServers: start.iceServers,
            localStream: stream,
            pc: null,
            pendingRemoteIce: [],
            answerSent: false,
            remoteDescriptionSet: false,
        };
        state.activeSession = session;

        var preview = $('ba-preview');
        if (preview) {
            preview.srcObject = stream;
            preview.muted = true;
            var section = $('ba-share-section');
            if (section) section.hidden = false;
            preview.style.display = 'block';
            try { preview.play().catch(function () {}); } catch (_) { /* ignore */ }
        }
        var stopBtn = $('ba-stop-share');
        if (stopBtn) stopBtn.hidden = false;
        setStreamState(m('stream_waiting', 'Waiting for the operator to connect…'));

        stream.getVideoTracks().forEach(function (track) {
            track.addEventListener('ended', function () {
                if (state.activeSession === session) endActiveSharing(session, 'user_stopped');
            });
        });

        ensurePeerConnection(session);
        applyQueuedOffer(session);
        applyQueuedIce(session);
    }

    function ensurePeerConnection(session) {
        if (session.pc) return session.pc;
        if (typeof RTCPeerConnection === 'undefined') {
            setStreamState(m('stream_webrtc_unsupported', 'WebRTC is not supported in this browser'));
            sendEnvelope('desktop_end', { session_id: session.sessionId, reason: 'webrtc_unsupported' });
            teardownSession(false);
            return null;
        }
        var iceServers = session.iceServers && session.iceServers.length
            ? session.iceServers
            : [{ urls: 'stun:stun.l.google.com:19302' }];
        var pc;
        try {
            pc = new RTCPeerConnection({ iceServers: iceServers });
        } catch (err) {
            setStreamState(m('stream_webrtc_init_failed', 'Failed to initialize WebRTC'));
            sendEnvelope('desktop_end', { session_id: session.sessionId, reason: 'webrtc_init_failed' });
            teardownSession(false);
            return null;
        }
        session.pc = pc;

        session.localStream.getTracks().forEach(function (track) {
            try { pc.addTrack(track, session.localStream); } catch (_) { /* ignore */ }
        });

        pc.onicecandidate = function (ev) {
            if (state.activeSession !== session) return;
            if (!ev.candidate) return;
            sendEnvelope('webrtc_ice', {
                session_id: session.sessionId,
                candidate: ev.candidate.toJSON ? ev.candidate.toJSON() : ev.candidate,
            });
        };
        pc.onconnectionstatechange = function () {
            if (state.activeSession !== session) return;
            var st = pc.connectionState;
            if (st === 'connected') {
                setStreamState(m('stream_connected', 'Sharing with support (view-only)'));
            } else if (st === 'failed') {
                setStreamState(m('stream_webrtc_failed', 'WebRTC connection failed'));
            } else if (st === 'disconnected') {
                setStreamState(m('stream_webrtc_reconnecting', 'Reconnecting media…'));
            }
        };
        return pc;
    }

    function normalizeSdp(payload, fallbackType) {
        var sdp = payload && payload.sdp;
        if (sdp && typeof sdp === 'object') {
            if (typeof sdp.sdp === 'string') {
                return { type: sdp.type || fallbackType, sdp: sdp.sdp };
            }
            return null;
        }
        if (typeof sdp === 'string') {
            return { type: (payload && payload.sdp_type) || fallbackType, sdp: sdp };
        }
        return null;
    }

    function handleIncomingOffer(payload) {
        var sessionId = String(payload.session_id || payload.sessionId || '');
        if (!sessionId) return;
        var description = normalizeSdp(payload, 'offer');
        if (!description) return;
        state.latestOffer = { sessionId: sessionId, description: description };

        var session = state.activeSession;
        if (session && session.sessionId === sessionId) {
            applyOffer(session, description);
        } else if (state.pendingStart && state.pendingStart.sessionId === sessionId) {
            // Held until the user approves the consent prompt.
        }
    }

    function applyQueuedOffer(session) {
        if (!state.latestOffer || state.latestOffer.sessionId !== session.sessionId) return;
        applyOffer(session, state.latestOffer.description);
    }

    function applyOffer(session, description) {
        if (!session || session.answerSent) return;
        var pc = ensurePeerConnection(session);
        if (!pc) return;
        var offer = { type: 'offer', sdp: description.sdp || description };
        pc.setRemoteDescription(offer).then(function () {
            if (state.activeSession !== session) return;
            session.remoteDescriptionSet = true;
            flushRemoteIce(session);
            return pc.createAnswer();
        }).then(function (answer) {
            if (!answer || state.activeSession !== session) return;
            return pc.setLocalDescription(answer);
        }).then(function () {
            if (state.activeSession !== session || !pc.localDescription) return;
            session.answerSent = true;
            sendEnvelope('webrtc_answer', {
                session_id: session.sessionId,
                sdp: { type: pc.localDescription.type, sdp: pc.localDescription.sdp },
            });
        }).catch(function () {
            if (state.activeSession === session) setStreamState(m('stream_negotiation_failed', 'Failed to negotiate WebRTC'));
        });
    }

    function handleIncomingIce(payload) {
        var sessionId = String(payload.session_id || payload.sessionId || '');
        if (!sessionId) return;
        var candidate = payload.candidate;
        if (!candidate) return;
        var session = state.activeSession;
        if (session && session.sessionId === sessionId) {
            if (!session.pc || !session.remoteDescriptionSet) {
                session.pendingRemoteIce.push(candidate);
            } else {
                session.pc.addIceCandidate(candidate).catch(function () { /* ignore */ });
            }
            return;
        }
        state.latestIce.push({ sessionId: sessionId, candidate: candidate });
        if (state.latestIce.length > 64) state.latestIce.shift();
    }

    function applyQueuedIce(session) {
        if (!state.latestIce.length) return;
        var remaining = [];
        state.latestIce.forEach(function (item) {
            if (item.sessionId === session.sessionId) {
                session.pendingRemoteIce.push(item.candidate);
            } else {
                remaining.push(item);
            }
        });
        state.latestIce = remaining;
    }

    function flushRemoteIce(session) {
        var list = session.pendingRemoteIce.splice(0);
        list.forEach(function (candidate) {
            if (session.pc && session.pc.remoteDescription) {
                session.pc.addIceCandidate(candidate).catch(function () { /* ignore */ });
            }
        });
    }

    function declinePendingStart() {
        var start = state.pendingStart;
        state.pendingStart = null;
        hideConsent();
        if (!start) return;
        sendEnvelope('desktop_consent_denied', { session_id: start.sessionId, reason: 'declined' });
        clearSessionQueues(start.sessionId);
        setStreamState(m('request_declined', 'Request declined'));
    }

    function clearSessionQueues(sessionId) {
        if (state.latestOffer && state.latestOffer.sessionId === sessionId) state.latestOffer = null;
        state.latestIce = state.latestIce.filter(function (item) { return item.sessionId !== sessionId; });
    }

    function endActiveSharing(session, reason) {
        if (!session) return;
        sendEnvelope('desktop_end', { session_id: session.sessionId, reason: reason || 'user_stopped' });
        teardownSession(false);
        setStreamState(m('not_sharing', 'Not sharing'));
    }

    function handleRemoteEnd(payload) {
        var sessionId = String(payload.session_id || payload.sessionId || '');
        if (state.pendingStart && (!sessionId || state.pendingStart.sessionId === sessionId)) {
            cancelPendingStart();
            clearSessionQueues(sessionId);
            setStreamState(m('request_cancelled', 'Request cancelled'));
            return;
        }
        var session = state.activeSession;
        if (session && (!sessionId || session.sessionId === sessionId)) {
            teardownSession(false);
            clearSessionQueues(sessionId);
            setStreamState(payload.reason === 'consent_denied'
                ? m('session_declined', 'Session declined')
                : m('session_ended', 'Session ended'));
        }
    }

    function teardownSession(notifyEnd) {
        var session = state.activeSession;
        if (!session) return;
        state.activeSession = null;
        if (notifyEnd) {
            sendEnvelope('desktop_end', { session_id: session.sessionId, reason: 'user_stopped' });
        }
        clearSessionQueues(session.sessionId);
        if (session.pc) {
            try { session.pc.onicecandidate = null; session.pc.ontrack = null; session.pc.close(); } catch (_) { /* ignore */ }
        }
        if (session.localStream) {
            try { session.localStream.getTracks().forEach(function (t) { t.stop(); }); } catch (_) { /* ignore */ }
        }
        var preview = $('ba-preview');
        if (preview) {
            try { preview.pause(); } catch (_) { /* ignore */ }
            preview.srcObject = null;
            preview.style.display = 'none';
        }
        var section = $('ba-share-section');
        if (section) section.hidden = true;
        var stopBtn = $('ba-stop-share');
        if (stopBtn) stopBtn.hidden = true;
        hideConsent();
    }

    // ── Pending operator requests ─────────────────────────────────────────

    function startPendingPoll() {
        stopPendingPoll();
        if (!state.credential) return;
        pollPending();
        state.pendingTimer = window.setInterval(pollPending, PENDING_POLL_MS);
    }

    function stopPendingPoll() {
        if (state.pendingTimer) {
            window.clearInterval(state.pendingTimer);
            state.pendingTimer = null;
        }
    }

    function pollPending() {
        if (!state.credential || state.pendingInFlight) return;
        var cred = state.credential;
        state.pendingInFlight = true;
        apiPost('/api/browser-agents/pending', {
            device_id: cred.device_id,
            device_token: cred.device_token,
        }).then(function (data) {
            var pending = Array.isArray(data.pending) ? data.pending : [];
            if (pending.length) {
                renderPendingRequest(pending[0]);
            } else if (state.pendingRequestId === '') {
                hidePendingBanner();
            }
        }).catch(function (err) {
            if (err && err.status === 403) {
                invalidateCredential('invalid device token');
            }
        }).finally(function () {
            state.pendingInFlight = false;
        });
    }

    function renderPendingRequest(request) {
        if (!request || !request.id) return;
        state.pendingRequestId = String(request.id);
        var banner = $('ba-request-banner');
        var text = $('ba-request-text');
        if (text) {
            var parts = [];
            parts.push(request.message || m('request_default', 'An operator is requesting a screen sharing session.'));
            if (request.requested_by) parts.push(m('requested_by', 'Requested by: {name}').replace('{name}', String(request.requested_by)));
            var expires = request.expires_at ? new Date(request.expires_at) : null;
            if (expires && !isNaN(expires.getTime())) {
                parts.push(m('valid_until', 'Valid until {time}').replace('{time}', expires.toLocaleTimeString()));
            }
            text.textContent = parts.join(' · ');
        }
        if (banner) banner.hidden = false;
    }

    function hidePendingBanner() {
        var banner = $('ba-request-banner');
        if (banner) banner.hidden = true;
    }

    function acknowledgePending() {
        if (!state.credential) return;
        var cred = state.credential;
        var requestId = state.pendingRequestId;
        if (!requestId) {
            // Poll once more in case the banner was opened from a push link.
            pollPending();
            return;
        }
        apiPost('/api/browser-agents/pending/ack', {
            device_id: cred.device_id,
            device_token: cred.device_token,
            request_id: requestId,
        }).then(function () {
            state.pendingRequestId = '';
            hidePendingBanner();
            setStreamState(m('ack_ready', 'You are ready — keep this page open while support connects.'));
        }).catch(function (err) {
            setStreamState(err && err.message ? err.message : m('ack_failed', 'Could not acknowledge request'));
        });
    }

    // ── Web Push ──────────────────────────────────────────────────────────

    function pushSupported() {
        return ('serviceWorker' in navigator) && ('PushManager' in window) && ('Notification' in window);
    }

    function setPushUi(subscribed, message) {
        state.pushSubscribed = !!subscribed;
        var enable = $('ba-push-enable');
        var disable = $('ba-push-disable');
        var status = $('ba-push-status');
        if (enable) enable.hidden = !!subscribed;
        if (disable) disable.hidden = !subscribed;
        if (status) status.textContent = message || '';
    }

    function initPush() {
        var enable = $('ba-push-enable');
        var disable = $('ba-push-disable');
        var status = $('ba-push-status');
        if (!state.credential) return;
        if (!pushSupported()) {
            if (enable) enable.disabled = true;
            if (status) status.textContent = m('push_unsupported', 'Push notifications are not supported in this browser.');
            return;
        }
        if (!window.isSecureContext) {
            if (enable) enable.disabled = true;
            if (status) status.textContent = m('push_https', 'Notifications require HTTPS or localhost.');
            return;
        }
        if (Notification.permission === 'denied') {
            if (enable) enable.disabled = true;
            if (status) status.textContent = m('push_blocked', 'Notifications are blocked in browser settings.');
            return;
        }
        navigator.serviceWorker.register('/browser-agent-sw.js').then(function (reg) {
            state.swRegistration = reg;
            return reg.pushManager.getSubscription();
        }).then(function (sub) {
            if (!sub) {
                setPushUi(false, '');
                return;
            }
            setPushUi(true, m('push_enabled', 'Notifications are enabled.'));
            syncExistingSubscription(sub);
        }).catch(function () {
            if (enable) enable.disabled = true;
            if (status) status.textContent = m('push_init_failed', 'Notifications could not be initialized.');
        });
    }

    function syncExistingSubscription(sub) {
        if (!state.credential || !sub) return;
        var cred = state.credential;
        var json;
        try { json = sub.toJSON ? sub.toJSON() : sub; } catch (_) { return; }
        apiPost('/api/browser-agents/push/subscribe', {
            device_id: cred.device_id,
            device_token: cred.device_token,
            subscription: json,
        }).catch(function (err) {
            if (err && err.status === 403) invalidateCredential('invalid device token');
        });
    }

    function enablePush() {
        if (!state.credential) return;
        if (!pushSupported() || !window.isSecureContext) {
            initPush();
            return;
        }
        var enable = $('ba-push-enable');
        if (enable) enable.disabled = true;
        Notification.requestPermission().then(function (permission) {
            if (permission !== 'granted') {
                setPushUi(false, m('push_permission_denied', 'Notification permission was not granted.'));
                if (enable) enable.disabled = false;
                return;
            }
            var regPromise = state.swRegistration
                ? Promise.resolve(state.swRegistration)
                : navigator.serviceWorker.register('/browser-agent-sw.js');
            return regPromise.then(function (reg) {
                state.swRegistration = reg;
                return window.fetch('/api/browser-agents/push/key', {
                    credentials: 'same-origin',
                    headers: { 'Accept': 'application/json' },
                }).then(function (res) {
                    if (!res.ok) throw new Error(m('push_key_unavailable', 'Push key unavailable'));
                    return res.json();
                }).then(function (data) {
                    if (!data.public_key) throw new Error(m('push_key_unavailable', 'Push key unavailable'));
                    return reg.pushManager.subscribe({
                        userVisibleOnly: true,
                        applicationServerKey: base64UrlToUint8Array(data.public_key),
                    });
                });
            }).then(function (sub) {
                var cred = state.credential;
                return apiPost('/api/browser-agents/push/subscribe', {
                    device_id: cred.device_id,
                    device_token: cred.device_token,
                    subscription: sub.toJSON ? sub.toJSON() : sub,
                });
            }).then(function () {
                setPushUi(true, m('push_enabled', 'Notifications are enabled.'));
            });
        }).catch(function (err) {
            if (err && err.status === 403) {
                invalidateCredential('invalid device token');
                return;
            }
            setPushUi(false, err && err.message ? err.message : m('push_enable_failed', 'Could not enable notifications.'));
            var btn = $('ba-push-enable');
            if (btn) btn.disabled = false;
        });
    }

    function disablePush() {
        var disable = $('ba-push-disable');
        if (disable) disable.disabled = true;
        var cred = state.credential;
        var regPromise = state.swRegistration
            ? Promise.resolve(state.swRegistration)
            : navigator.serviceWorker.getRegistration();
        regPromise.then(function (reg) {
            return reg ? reg.pushManager.getSubscription() : null;
        }).then(function (sub) {
            if (sub) return sub.unsubscribe();
            return null;
        }).then(function () {
            if (cred) {
                return apiPost('/api/browser-agents/push/unsubscribe', {
                    device_id: cred.device_id,
                    device_token: cred.device_token,
                });
            }
            return null;
        }).then(function () {
            setPushUi(false, m('push_disabled', 'Notifications are disabled.'));
        }).catch(function (err) {
            if (err && err.status === 403) {
                invalidateCredential('invalid device token');
                return;
            }
            setPushUi(state.pushSubscribed, err && err.message ? err.message : m('push_disable_failed', 'Could not disable notifications.'));
        }).finally(function () {
            if (disable) disable.disabled = false;
        });
    }

    // ── Enrollment & lifecycle ────────────────────────────────────────────

    function redeemEnrollment(token) {
        showCredentialSections(false);
        var card = $('ba-no-credential');
        if (card) {
            card.hidden = false;
            var title = card.querySelector('.ba-title');
            var hint = card.querySelector('.ba-muted');
            if (title) title.textContent = m('enrolling_title', 'Enrolling this browser…');
            if (hint) hint.textContent = m('enrolling_hint', 'Please wait while your browser is registered with support.');
        }
        var label = '';
        try {
            var ua = navigator.userAgent || '';
            if (/edg\//i.test(ua)) label = 'Edge';
            else if (/chrome\//i.test(ua)) label = 'Chrome';
            else if (/firefox\//i.test(ua)) label = 'Firefox';
            else if (/safari\//i.test(ua)) label = 'Safari';
        } catch (_) { /* ignore */ }

        return apiPost('/api/browser-agents/enroll', { token: token, label: label }).then(function (data) {
            if (!data.device_id || !data.device_token) throw new Error(m('invalid_enrollment_response', 'Invalid enrollment response'));
            var cred = {
                device_id: String(data.device_id),
                device_token: String(data.device_token),
                name: data.name ? String(data.name) : m('default_credential_name', 'Browser support agent'),
            };
            saveCredential(cred);
            state.fatal = false;
            state.reconnectAttempts = 0;
            removeQueryParams(['enroll']);
            renderCredential();
            startConnection();
            return true;
        }).catch(function (err) {
            removeQueryParams(['enroll']);
            if (state.credential) {
                state.fatal = false;
                renderCredential();
                setStreamState(m('enroll_saved_fallback', 'Enrollment link was invalid or already used; using the saved browser credential.'));
                startConnection();
                return false;
            }
            showEnrollmentError(err && err.message
                ? (err.message + m('enroll_failed_suffix', '. Ask your support operator for a fresh enrollment link.'))
                : m('enroll_invalid_expired', 'This enrollment link is invalid or expired. Ask your support operator for a fresh link.'));
            return false;
        });
    }

    function removeQueryParams(names) {
        try {
            var url = new URL(window.location.href);
            var changed = false;
            names.forEach(function (name) {
                if (url.searchParams.has(name)) {
                    url.searchParams.delete(name);
                    changed = true;
                }
            });
            if (changed) window.history.replaceState({}, '', url.pathname + (url.search || '') + url.hash);
        } catch (_) { /* ignore */ }
    }

    function startConnection() {
        if (!state.credential) return;
        state.fatal = false;
        renderCredential();
        connect();
        startPendingPoll();
        initPush();
    }

    function forgetBrowser() {
        var cred = state.credential;
        state.fatal = true;
        if (state.reconnectTimer) {
            window.clearTimeout(state.reconnectTimer);
            state.reconnectTimer = null;
        }
        stopHeartbeat();
        stopPendingPoll();
        if (state.activeSession) endActiveSharing(state.activeSession, 'forgotten');
        cancelPendingStart();
        if (cred && pushSupported()) {
            var regPromise = state.swRegistration
                ? Promise.resolve(state.swRegistration)
                : navigator.serviceWorker.getRegistration();
            regPromise.then(function (reg) {
                return reg ? reg.pushManager.getSubscription() : null;
            }).then(function (sub) {
                if (sub) return sub.unsubscribe();
                return null;
            }).then(function () {
                return apiPost('/api/browser-agents/push/unsubscribe', {
                    device_id: cred.device_id,
                    device_token: cred.device_token,
                });
            }).catch(function () { /* best effort */ });
        }
        if (state.ws) {
            try { state.ws.close(); } catch (_) { /* ignore */ }
            state.ws = null;
        }
        clearCredential();
        state.pendingRequestId = '';
        hidePendingBanner();
        setPushUi(false, '');
        setConnectionStatus('', m('not_enrolled', 'Not enrolled'));
        setStreamState(m('not_sharing', 'Not sharing'));
        renderCredential();
    }

    function bindUi() {
        var accept = $('ba-accept');
        var deny = $('ba-deny');
        var stop = $('ba-stop-share');
        var ack = $('ba-request-ack');
        var pushEnable = $('ba-push-enable');
        var pushDisable = $('ba-push-disable');
        var forget = $('ba-forget');
        if (accept) accept.addEventListener('click', acceptPendingStart);
        if (deny) deny.addEventListener('click', declinePendingStart);
        if (stop) stop.addEventListener('click', function () {
            if (state.activeSession) endActiveSharing(state.activeSession, 'user_stopped');
        });
        if (ack) ack.addEventListener('click', acknowledgePending);
        if (pushEnable) pushEnable.addEventListener('click', enablePush);
        if (pushDisable) pushDisable.addEventListener('click', disablePush);
        if (forget) forget.addEventListener('click', forgetBrowser);

        document.addEventListener('visibilitychange', function () {
            if (document.visibilityState !== 'visible') return;
            if (state.credential && !state.fatal) {
                if (state.ws && state.ws.readyState === WebSocket.CLOSED) {
                    if (state.reconnectTimer) {
                        window.clearTimeout(state.reconnectTimer);
                        state.reconnectTimer = null;
                    }
                    connect();
                }
                pollPending();
            }
        });
    }

    function init() {
        bindUi();
        var params = new URLSearchParams(window.location.search);
        var enrollToken = params.get('enroll') || '';
        var fromPending = params.get('pending') === '1' || params.has('pending');

        if (enrollToken) {
            redeemEnrollment(enrollToken).then(function (ok) {
                if (ok && fromPending) removeQueryParams(['pending']);
            });
            return;
        }
        if (!state.credential) {
            setConnectionStatus('', m('not_enrolled', 'Not enrolled'));
            renderCredential();
            return;
        }
        if (fromPending) {
            removeQueryParams(['pending']);
            pollPending();
        }
        startConnection();
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', init);
    } else {
        init();
    }
})();
