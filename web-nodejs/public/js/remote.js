/**
 * BetterDesk Console - Remote Desktop Session Manager
 * Multi-tab remote desktop viewer with shared toolbar
 * Supports multiple concurrent RDClient sessions
 */

/* global RDClient, RDVideo, CDAPSession, RemoteTargetSession, RDClipboard */

(function () {
    'use strict';

    // ---- i18n helper ----
    // window.t (from i18n-client.js) returns the key itself when missing;
    // wrap it so callers can provide an English fallback string.
    function t(key, fallback) {
        if (typeof window.t === 'function') {
            const val = window.t(key);
            if (val && val !== key) return val;
        }
        return fallback !== undefined ? fallback : key;
    }

    // ---- Transport selection (PR 2.3) ----
    // The unified web client picks the right transport per-device based
    // on `window.__capabilities.transport` (set server-side from the Go
    // peer record). RustDesk peers go through `RDClient`; OS-agent /
    // CDAP-connected peers use `CDAPSession`, which exposes the same
    // public surface so the rest of the session manager is transport-
    // agnostic.
    function getTransportName() {
        const caps = window.__capabilities || {};
        const t = String(caps.transport || 'rd').toLowerCase();
        if (t === 'mesh') return 'mesh';
        if (t === 'cdap') return 'cdap';
        if (t === 'betterrdp') return 'betterrdp';
        if (t === 'rdp' || t === 'vnc') return t;
        return 'rd';
    }

    function isWindowsCredentialMode() {
        const caps = window.__capabilities || {};
        return String(caps.credential_mode || '').toLowerCase() === 'windows';
    }

    function betterRdpCredentialUrl(deviceId) {
        return '/api/account/betterrdp-credentials/' + encodeURIComponent(deviceId);
    }

    function setBetterRdpRememberStatus(session, text, kind) {
        const el = session.rememberStatus;
        if (!el) return;
        if (!text) {
            el.textContent = '';
            el.hidden = true;
            el.style.display = 'none';
            delete el.dataset.kind;
            return;
        }
        el.textContent = text;
        el.dataset.kind = kind || 'info';
        el.hidden = false;
        el.style.display = 'block';
    }

    function applyWindowsCredentialUi(session, windowsMode) {
        if (session.usernameGroup) session.usernameGroup.style.display = windowsMode ? '' : 'none';
        const rememberLabel = session.rememberPeerCheckbox && session.rememberPeerCheckbox.closest('.session-remember-peer');
        if (rememberLabel) rememberLabel.style.display = '';
        if (session.rememberGeneric) session.rememberGeneric.style.display = windowsMode ? 'none' : '';
        if (session.rememberWindows) session.rememberWindows.style.display = windowsMode ? '' : 'none';
        if (session.rememberHint) {
            session.rememberHint.hidden = !windowsMode;
            session.rememberHint.style.display = windowsMode ? '' : 'none';
        }
        if (!windowsMode) {
            setBetterRdpRememberStatus(session, '', '');
            return;
        }
        if (session.usernameInput) {
            session.usernameInput.placeholder = t('remote.betterrdp.username_placeholder', 'Windows user name');
        }
        if (session.passwordInput) {
            session.passwordInput.placeholder = t('remote.betterrdp.password_placeholder', 'Windows password');
        }
    }

    function loadSavedWindowsCredential(session) {
        if (!isWindowsCredentialMode() || !session.deviceId || !window.Utils) return;
        const deviceId = session.deviceId;
        const seq = ++session.windowsCredentialLoadSeq;
        session.windowsCredentialSaved = false;
        setBetterRdpRememberStatus(session, t('remote.betterrdp.loading_saved', 'Checking saved credentials…'), 'info');
        window.Utils.api(betterRdpCredentialUrl(deviceId)).then(function (data) {
            if (seq !== session.windowsCredentialLoadSeq || session.deviceId !== deviceId) return;
            if (!data || !data.saved) {
                if (!session.winRememberDirty && session.rememberPeerCheckbox) session.rememberPeerCheckbox.checked = false;
                setBetterRdpRememberStatus(session, '', '');
                return;
            }
            session.windowsCredentialSaved = true;
            if (!session.winUsernameDirty && session.usernameInput && data.username) {
                session.usernameInput.value = String(data.username);
            }
            if (!session.winPasswordDirty && session.passwordInput && data.password) {
                session.passwordInput.value = String(data.password);
            }
            if (!session.winRememberDirty && session.rememberPeerCheckbox) session.rememberPeerCheckbox.checked = true;
            setBetterRdpRememberStatus(session,
                t('remote.betterrdp.saved_loaded', 'Saved credentials loaded from your BetterDesk vault.'), 'info');
        }).catch(function () {
            if (seq !== session.windowsCredentialLoadSeq || session.deviceId !== deviceId) return;
            session.windowsCredentialSaved = false;
            if (!session.winRememberDirty && session.rememberPeerCheckbox) session.rememberPeerCheckbox.checked = false;
            setBetterRdpRememberStatus(session,
                t('remote.betterrdp.load_error', 'Could not load saved credentials. You can still sign in.'), 'error');
        });
    }

    function isGuestAccessMode() {
        const caps = window.__capabilities || {};
        return !!(caps.guest_access || caps.mesh_share);
    }

    function isBrowserAgentMode() {
        const caps = window.__capabilities || {};
        return !!caps.browser_agent;
    }

    function isForcedViewOnlyMode() {
        const caps = window.__capabilities || {};
        return !!(caps.view_only || caps.browser_agent || caps.guest_view_only || caps.mesh_view_only);
    }

    function applyForcedViewOnlyLockdown() {
        if (!isForcedViewOnlyMode()) return;
        const hideIds = [
            'btn-cad', 'btn-lock', 'btn-restart-remote', 'btn-clipboard-paste',
            'btn-clipboard-send', 'btn-reset-keyboard', 'btn-block-input',
            'btn-type-text', 'btn-type-text-send', 'btn-show-cursor',
            'btn-lock-session', 'btn-privacy-mode', 'btn-disable-clipboard',
            'btn-chat', 'btn-file-transfer', 'btn-record', 'rd-mob-cad',
        ];
        hideIds.forEach((id) => {
            const el = document.getElementById(id);
            if (!el) return;
            el.disabled = true;
            el.classList.add('disabled');
            el.style.display = 'none';
            const item = el.closest('.dropdown-item, .toolbar-btn, .rd-mobile-btn');
            if (item && item !== el) {
                item.disabled = true;
                item.classList.add('disabled');
                item.style.display = 'none';
            }
        });
        const viewOnly = document.getElementById('btn-viewonly');
        if (viewOnly) {
            viewOnly.classList.add('active');
            viewOnly.disabled = true;
            viewOnly.title = t('remote.view_only', 'View only mode');
        }
    }

    function guestAllowedPeerIds() {
        const caps = window.__capabilities || {};
        if (Array.isArray(caps.guest_peer_ids) && caps.guest_peer_ids.length) {
            return caps.guest_peer_ids.map(String);
        }
        if (caps.mesh_share && window.__initialDeviceId) {
            return [String(window.__initialDeviceId)];
        }
        return [];
    }

    function isPeerAllowedForGuest(deviceId) {
        if (!isGuestAccessMode()) return true;
        const allowed = guestAllowedPeerIds();
        if (!allowed.length) return false;
        return allowed.includes(String(deviceId));
    }

    function applyGuestUiLockdown() {
        if (!isGuestAccessMode()) return;
        const hideIds = ['btn-add-session', 'session-picker-backdrop', 'session-picker-panel'];
        hideIds.forEach((id) => {
            const el = document.getElementById(id);
            if (el) {
                el.hidden = true;
                el.style.display = 'none';
            }
        });
        const back = document.getElementById('btn-back-devices');
        if (back) {
            back.title = t('guest_access.back_to_list', 'Back to guest devices');
            back.onclick = function (e) {
                e.preventDefault();
                e.stopPropagation();
                const token = new URLSearchParams(window.location.search).get('guest')
                    || new URLSearchParams(window.location.search).get('t')
                    || window.__guestToken
                    || '';
                window.location.href = token ? ('/remote/guest?t=' + encodeURIComponent(token)) : '/remote/guest';
            };
        }
        if (window.__capabilities && (window.__capabilities.guest_view_only || window.__capabilities.mesh_view_only)) {
            // View-only: leave transport adapters to enforce; hide file transfer / chat when present
            ['btn-file-transfer', 'btn-chat'].forEach((id) => {
                const el = document.getElementById(id);
                if (el) {
                    el.disabled = true;
                    el.classList.add('disabled');
                    el.style.display = 'none';
                }
            });
        }
    }
    function createTransportClient(canvas, opts) {
        const name = getTransportName();
        if (name === 'mesh' && typeof MeshSession === 'function') {
            return new MeshSession(canvas, opts);
        }
        if (name === 'cdap' && typeof CDAPSession === 'function') {
            return new CDAPSession(canvas, opts);
        }
        if (name === 'betterrdp' && typeof BetterRdpClient === 'function') {
            return new BetterRdpClient(canvas, opts);
        }
        if ((name === 'rdp' || name === 'vnc') && typeof RemoteTargetSession === 'function') {
            return new RemoteTargetSession(canvas, opts);
        }
        return new RDClient(canvas, opts);
    }

    // ---- Simple toast notification ----
    function showToast(message, type) {
        const toast = document.createElement('div');
        toast.className = 'rd-toast rd-toast-' + (type || 'info');
        toast.textContent = message;
        document.body.appendChild(toast);
        requestAnimationFrame(() => toast.classList.add('show'));
        setTimeout(() => {
            toast.classList.remove('show');
            setTimeout(() => toast.remove(), 300);
        }, 3500);
    }

    // ---- Session storage ----
    const sessions = new Map(); // deviceId → SessionInfo
    let activeSessionId = null;
    const clipboardHub = window.rdClipboardHub || null;
    let clipboardBridgeEnabled = window.localStorage.getItem('betterdesk.clipboardBridge') !== '0';

    // File transfer uses the same authenticated sessions as the viewer. Keep
    // this read-only bridge private to the current page so the modal can offer
    // every open connection without creating another transport.
    window.__rdGetTransferSessions = function () {
        return Array.from(sessions.values()).filter(function (session) {
            return !!(session && session.client && session.client.fileTransfer
                && session.state === 'streaming');
        }).map(function (session) {
            return {
                id: session.deviceId,
                name: session.deviceName || session.deviceId,
                deviceId: session.deviceId,
                deviceName: session.deviceName || '',
                client: session.client,
                session: session,
                ready: session.state === 'streaming'
            };
        });
    };

    const Prefs = window.RemoteViewerPrefs || {};
    const globalViewerPrefs = typeof Prefs.loadRemoteViewerPrefs === 'function'
        ? Prefs.loadRemoteViewerPrefs(window.BetterDesk?.user?.id)
        : { quality: 'Best', scale: 'fit', codec: 'Auto', fpsMode: 'adaptive', adaptiveQuality: true, backgroundFps: 1 };

    function cloneViewerPrefs(prefs) {
        return Object.assign({
            quality: 'Best',
            scale: 'fit',
            codec: 'Auto',
            fpsMode: 'adaptive',
            adaptiveQuality: true,
            backgroundFps: 1,
            keyboardMode: 'Auto',
        }, prefs || globalViewerPrefs);
    }

    function persistGlobalViewerPrefs(prefs) {
        Object.assign(globalViewerPrefs, prefs);
        if (typeof Prefs.saveRemoteViewerPrefs === 'function') {
            Prefs.saveRemoteViewerPrefs(window.BetterDesk?.user?.id, globalViewerPrefs);
        }
    }

    function buildClientOpts(session) {
        const prefs = session.viewerPrefs || globalViewerPrefs;
        const userName = (window.BetterDesk.user && (window.BetterDesk.user.display_name || window.BetterDesk.user.username)) || 'BetterDesk Web';
        const activeFps = typeof Prefs.getActiveFpsForMode === 'function'
            ? Prefs.getActiveFpsForMode(prefs.fpsMode, prefs.quality)
            : 60;
        return {
            deviceId: session.deviceId,
            serverPubKey: window.BetterDesk.serverPubKey || '',
            connection: window.BetterDesk.connection || null,
            myName: userName,
            scaleMode: prefs.scale || 'fit',
            fps: activeFps,
            fpsMode: prefs.fpsMode || 'adaptive',
            imageQuality: prefs.quality || 'Best',
            qualityPreset: typeof Prefs.getPresetForQuality === 'function'
                ? Prefs.getPresetForQuality(prefs.quality)
                : 'best',
            adaptiveQuality: prefs.fpsMode === 'adaptive' && prefs.adaptiveQuality !== false,
            preferCodec: prefs.codec || 'Auto',
            disableAudio: false,
            serverRecord: session.meshServerRecord || false,
            viewOnly: isForcedViewOnlyMode(),
            media: isBrowserAgentMode() ? 'webrtc' : 'auto',
        };
    }

    function applyViewerPrefsToClient(client, prefs) {
        if (!client || !prefs) return;
        if (typeof client.setBackgroundFps === 'function') {
            client.setBackgroundFps(prefs.backgroundFps || 1);
        }
        if (client._state === 'streaming' || client.state === 'streaming') {
            const preset = typeof Prefs.getPresetForQuality === 'function'
                ? Prefs.getPresetForQuality(prefs.quality)
                : ({ Best: 'best', Balanced: 'balanced', Low: 'speed' }[prefs.quality] || 'best');
            if (typeof client.setQualityPreset === 'function') {
                client.setQualityPreset(preset);
            }
            if (typeof client.setFpsMode === 'function') {
                client.setFpsMode(prefs.fpsMode || 'adaptive');
            }
            if (typeof client.setScaleMode === 'function') {
                client.setScaleMode(prefs.scale || 'fit');
            }
            if (prefs.codec && prefs.codec !== 'Auto' && typeof client.setCodec === 'function') {
                client.setCodec(prefs.codec);
            }
            if (typeof client.setKeyboardMode === 'function' && prefs.keyboardMode) {
                client.setKeyboardMode(prefs.keyboardMode);
            }
        }
    }

    function updateSessionViewerPref(session, patch) {
        if (!session) return;
        session.viewerPrefs = Object.assign({}, session.viewerPrefs || cloneViewerPrefs(), patch);
        persistGlobalViewerPrefs(session.viewerPrefs);
    }

    /**
     * Session info wrapper for a single remote connection
     */
    class SessionInfo {
        constructor(deviceId, deviceName, panel) {
            this.deviceId = deviceId;
            this.deviceName = deviceName || '';
            this.panel = panel;
            this.canvas = panel.querySelector('.session-canvas');
            this.connectionOverlay = panel.querySelector('.session-connection-overlay');
            this.passwordOverlay = panel.querySelector('.session-password-overlay');
            this.usernameGroup = panel.querySelector('.session-username-group');
            this.usernameInput = panel.querySelector('.session-username-input');
            this.passwordInput = panel.querySelector('.session-password-input');
            this.rememberPeerCheckbox = panel.querySelector('.session-remember-peer-checkbox');
            this.rememberGeneric = panel.querySelector('.session-remember-generic');
            this.rememberWindows = panel.querySelector('.session-remember-windows');
            this.rememberHint = panel.querySelector('.session-remember-hint');
            this.rememberStatus = panel.querySelector('.session-remember-status');
            this.loginError = panel.querySelector('.session-login-error');
            this.statusText = panel.querySelector('.session-status-text');
            this.overlayActions = panel.querySelector('.session-overlay-actions');
            this.chatPanel = panel.querySelector('.session-chat-panel');
            this.chatMessages = panel.querySelector('.session-chat-messages');
            this.chatInput = panel.querySelector('.session-chat-input');
            this.monitorOverviewPanel = panel.querySelector('.session-monitor-overview');
            this.monitorOverviewThumbs = panel.querySelector('.session-monitor-thumbs');
            this.monitorPickerBackdrop = panel.querySelector('.session-monitor-picker-backdrop');
            this.monitorPickerOpen = false;
            /** @type {Set<number>} Multi-select in the monitor picker */
            this.monitorSelection = new Set();
            this.monitorSelectAnchor = null;
            this.tfaOverlay = panel.querySelector('.session-2fa-overlay');
            this.tfaInput = panel.querySelector('.session-2fa-input');
            this.tfaError = panel.querySelector('.session-2fa-error');
            this.cdapFallbackBtn = panel.querySelector('.session-btn-cdap-fallback');
            this.client = null;
            this.state = 'idle';
            this.meshServerRecord = false;
            this.latency = 0;
            this.lastStats = null;
            this.lastTransportError = '';
            this.audioMuted = false;
            this.viewerPrefs = cloneViewerPrefs();
            this.mediaRecorder = null;
            this.recordedChunks = [];
            this.pendingWindowsCredential = null;
            this.windowsCredentialSaved = false;
            this.windowsCredentialLoadSeq = 0;
            this.winUsernameDirty = false;
            this.winPasswordDirty = false;
            this.winRememberDirty = false;
        }
    }

    // ---- DOM References (shared) ----
    const viewerContainer = document.getElementById('viewer-container');
    const viewerShell = document.getElementById('rd-viewer-shell');
    const toolbar = document.getElementById('viewer-toolbar');
    const toolbarHandle = document.getElementById('toolbar-handle');
    const toolbarNotchSlot = document.getElementById('toolbar-notch-slot');
    const toolbarStatus = document.getElementById('toolbar-status');
    const toolbarDeviceId = document.getElementById('toolbar-device-id');
    const tabBar = document.getElementById('session-tabs');

    // ---- Notch toolbar (integrated in session tab bar) ----
    // Compact handle pulls the action drawer open; fullscreen stays on the handle only.
    let toolbarPinned = false;
    let drawerPullTimer = null;

    function syncToolbarHandleAria(expanded) {
        if (!toolbarHandle) return;
        toolbarHandle.setAttribute('aria-expanded', expanded ? 'true' : 'false');
    }

    function setDrawerPulling(active) {
        toolbar?.classList.toggle('drawer-pulling', active);
        if (!active) {
            clearTimeout(drawerPullTimer);
            drawerPullTimer = null;
            return;
        }
        clearTimeout(drawerPullTimer);
        drawerPullTimer = setTimeout(() => toolbar?.classList.remove('drawer-pulling'), 440);
    }

    function syncExpandControlIcon(expanded) {
        const exp = document.getElementById('btn-toolbar-expand');
        if (!exp) return;
        exp.classList.toggle('active', expanded);
        const ic = exp.querySelector('.material-icons');
        if (ic) ic.textContent = expanded ? 'expand_less' : 'expand_more';
    }

    function expandToolbar() {
        if (toolbarNotchSlot?.classList.contains('toolbar-chrome-hidden')) return;
        toolbar.classList.remove('hover-preview');
        toolbar.classList.add('expanded');
        syncToolbarHandleAria(true);
        syncExpandControlIcon(true);
        setDrawerPulling(true);
    }

    function collapseToolbar() {
        if (toolbarPinned) return;
        if (document.querySelector('.toolbar-dropdown-menu.open')) return;
        setDrawerPulling(true);
        toolbar.classList.remove('expanded');
        toolbar.classList.remove('hover-preview');
        syncToolbarHandleAria(false);
        syncExpandControlIcon(false);
    }

    function toggleToolbar() {
        if (toolbar.classList.contains('expanded') || toolbar.classList.contains('pinned')) {
            toolbar.classList.remove('expanded', 'hover-preview');
            syncExpandControlIcon(false);
            syncToolbarHandleAria(false);
            setDrawerPulling(true);
            if (toolbarPinned) {
                toolbarPinned = false;
                toolbar.classList.remove('pinned');
                document.getElementById('btn-pin')?.classList.remove('active');
            }
        } else {
            expandToolbar();
        }
    }

    if (toolbarHandle && toolbar) {
        toolbarHandle.addEventListener('mouseenter', () => {
            if (!toolbar.classList.contains('expanded') && !toolbarPinned) {
                toolbar.classList.add('hover-preview');
            }
        });
        toolbarHandle.addEventListener('mouseleave', () => {
            if (!toolbar.classList.contains('expanded')) {
                toolbar.classList.remove('hover-preview');
            }
        });
        toolbarHandle.addEventListener('focusin', () => {
            if (!toolbar.classList.contains('expanded') && !toolbarPinned) {
                toolbar.classList.add('hover-preview');
            }
        });
        toolbarHandle.addEventListener('focusout', () => {
            if (!toolbar.classList.contains('expanded')) {
                toolbar.classList.remove('hover-preview');
            }
        });
        toolbarHandle.addEventListener('click', (e) => {
            if (toolbarNotchSlot?.classList.contains('toolbar-chrome-hidden')) return;
            if (e.target.closest('#btn-handle-fullscreen')) return;
            e.preventDefault();
            toggleToolbar();
        });
        toolbarHandle.addEventListener('keydown', (e) => {
            if (e.key !== 'Enter' && e.key !== ' ') return;
            if (e.target.closest('#btn-handle-fullscreen')) return;
            e.preventDefault();
            toggleToolbar();
        });
    }

    // Legacy compatibility shims — older code paths call these to surface the
    // status while overlays are visible. They now drive expand/collapse only,
    // never an auto-hide timer.
    function showToolbar() {
        if (toolbarNotchSlot?.classList.contains('toolbar-chrome-hidden')) return;
        expandToolbar();
    }

    let toolbarChromeExiting = false;

    function forceCollapseToolbar() {
        toolbarPinned = false;
        toolbar.classList.remove('expanded', 'pinned', 'hover-preview', 'drawer-pulling');
        document.getElementById('btn-pin')?.classList.remove('active');
        syncToolbarHandleAria(false);
        syncExpandControlIcon(false);
        clearTimeout(drawerPullTimer);
        drawerPullTimer = null;
    }

    function setToolbarChromeVisible(visible) {
        if (!toolbarNotchSlot) return;
        const wasHidden = toolbarNotchSlot.classList.contains('toolbar-chrome-hidden');

        if (!visible) {
            if (wasHidden || toolbarChromeExiting) return;
            const reducedMotion = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
            if (reducedMotion) {
                toolbarNotchSlot.classList.add('toolbar-chrome-hidden');
                forceCollapseToolbar();
                toolbarNotchSlot.classList.remove('toolbar-chrome-enter', 'toolbar-chrome-exit');
                return;
            }
            toolbarChromeExiting = true;
            playToolbarChromeExit(() => {
                toolbarNotchSlot.classList.add('toolbar-chrome-hidden');
                forceCollapseToolbar();
                toolbarNotchSlot.classList.remove('toolbar-chrome-enter', 'toolbar-chrome-exit');
                toolbarChromeExiting = false;
            });
            return;
        }

        toolbarChromeExiting = false;
        toolbarNotchSlot.classList.remove('toolbar-chrome-hidden', 'toolbar-chrome-exit');
        if (wasHidden) playToolbarChromeEnter();
    }

    function playToolbarChromeExit(done) {
        if (!toolbarNotchSlot) {
            done?.();
            return;
        }
        toolbarNotchSlot.classList.remove('toolbar-chrome-enter');
        void toolbarNotchSlot.offsetWidth;
        toolbarNotchSlot.classList.add('toolbar-chrome-exit');

        let finished = false;
        const finish = () => {
            if (finished) return;
            finished = true;
            toolbarNotchSlot.classList.remove('toolbar-chrome-exit');
            toolbarNotchSlot.removeEventListener('animationend', onEnd);
            clearTimeout(fallback);
            done?.();
        };

        const onEnd = (ev) => {
            if (ev.target !== toolbarNotchSlot) return;
            finish();
        };

        toolbarNotchSlot.addEventListener('animationend', onEnd);
        const fallback = setTimeout(finish, 420);
    }

    function playToolbarChromeEnter() {
        if (!toolbarNotchSlot) return;
        toolbarNotchSlot.classList.remove('toolbar-chrome-enter');
        void toolbarNotchSlot.offsetWidth;
        toolbarNotchSlot.classList.add('toolbar-chrome-enter');
        const onEnd = (ev) => {
            if (ev.target !== toolbarNotchSlot && !ev.target.classList.contains('toolbar-handle')) return;
            toolbarNotchSlot.classList.remove('toolbar-chrome-enter');
            toolbarNotchSlot.removeEventListener('animationend', onEnd);
        };
        toolbarNotchSlot.addEventListener('animationend', onEnd);
        setTimeout(() => toolbarNotchSlot.classList.remove('toolbar-chrome-enter'), 500);
    }

    /** Show notch only during active streaming; hidden on login/connect overlays. */
    function syncToolbarChrome(session) {
        if (!session || !isActive(session) || session.state !== 'streaming') {
            setToolbarChromeVisible(false);
            return;
        }
        setToolbarChromeVisible(true);
        if (!toolbarPinned) collapseToolbar();
    }

    // Keep toolbar chrome in sync when session ends (disconnect / error / idle).
    function hideToolbarChromeForSession(session) {
        if (!session || !isActive(session)) return;
        setToolbarChromeVisible(false);
    }

    function setToolbarAutoHide(enable) {
        if (enable) {
            syncToolbarChrome(getActiveSession());
        } else {
            setToolbarChromeVisible(false);
        }
    }

    // ---- Independent "back to devices" navigation ----
    // The rdclient page is opened as a script-launched tab (window.open) from
    // the web panel. Navigating THIS tab to /devices spawned duplicate panel
    // tabs that accumulated over time. Instead, close this tab and re-focus the
    // opener; only fall back to navigation when there is no opener (e.g. the
    // page was opened directly via URL).
    function isRdClientDesktop() {
        if (window.__BETTERDESK_RDCLIENT_DESKTOP__) return true;
        return !!(window.__TAURI__ && window.__TAURI__.core && typeof window.__TAURI__.core.invoke === 'function');
    }

    function returnToDevices() {
        if (isRdClientDesktop()) {
            const invoke = window.__TAURI__?.core?.invoke;
            if (invoke) {
                invoke('close_current_window').catch(() => {
                    window.__TAURI__?.window?.getCurrentWindow?.()?.close?.().catch(() => {});
                });
                return;
            }
            // Desktop shell injected flag but IPC not ready — never navigate to /devices.
            if (window.__BETTERDESK_RDCLIENT_DESKTOP__ && /\/remote\/[^/?#]+/.test(location.pathname)) {
                return;
            }
        }

        try {
            if (window.opener && !window.opener.closed) {
                try { window.opener.focus(); } catch { /* ignore */ }
                window.close();
                // If the browser blocked window.close() (not script-opened),
                // fall through to navigation after a short delay.
                setTimeout(() => {
                    if (!window.closed) window.location.href = '/devices';
                }, 150);
                return;
            }
        } catch { /* ignore */ }
        window.location.href = '/devices';
    }

    // ---- Shared clipboard bridge (local <-> all remote sessions) ----
    function clipboardStatus(message, type) {
        const el = document.getElementById('clipboard-sync-status');
        if (el) el.textContent = message;
        if (message && type) showToast(message, type);
    }

    function sendClipboardEntry(session, entry) {
        if (!session || !session.client || session.state !== 'streaming') return false;
        if (session.client.viewOnly || typeof session.client.sendClipboard !== 'function') return false;
        const supportsRichClipboard = session.client.proto &&
            typeof session.client.proto.buildMultiClipboards === 'function';
        const value = supportsRichClipboard && entry && (entry.html || entry.pngBlob)
            ? entry
            : (entry && entry.text) || '';
        try {
            session.client.sendClipboard(value);
            if (clipboardHub && entry.sequence) clipboardHub.markSent(session.deviceId, entry.sequence);
            return true;
        } catch (_) {
            return false;
        }
    }

    function sendLatestClipboardToSession(session, force) {
        if ((!clipboardBridgeEnabled && !force) || !clipboardHub || !session) return;
        const latest = clipboardHub.getLatest();
        if (latest && (force || clipboardHub.shouldSendTo(session.deviceId))) {
            if (sendClipboardEntry(session, latest)) {
                clipboardStatus(t('remote.clipboard_sent', 'Clipboard sent'));
            }
        }
    }

    function fanoutClipboard(entry) {
        if (!clipboardBridgeEnabled || !entry) return;
        let sent = 0;
        sessions.forEach((session) => {
            if (!clipboardHub || clipboardHub.shouldSendTo(session.deviceId)) {
                if (sendClipboardEntry(session, entry)) sent++;
            }
        });
        if (sent) clipboardStatus(t('remote.clipboard_sent', 'Clipboard sent'), 'success');
    }

    function renderClipboardPreview(entry) {
        const preview = document.getElementById('clipboard-preview');
        const image = document.getElementById('clipboard-image-indicator');
        if (preview) {
            const text = entry && (entry.text || entry.html);
            preview.textContent = text
                ? String(text).replace(/\s+/g, ' ').slice(0, 120)
                : (entry && entry.pngBlob ? t('remote.clipboard_image', 'Image') : t('remote.clipboard_empty', 'Clipboard is empty'));
        }
        if (image) image.hidden = !(entry && entry.pngBlob);
    }

    if (clipboardHub) {
        clipboardHub.subscribe((entry) => {
            renderClipboardPreview(entry);
            fanoutClipboard(entry);
        });
        renderClipboardPreview(clipboardHub.getLatest());
    }

    async function syncLocalClipboardToRemote() {
        if (!clipboardBridgeEnabled || !clipboardHub) return;
        const session = getActiveSession();
        if (!session || !session.client || session.state !== 'streaming') return;
        if (session.client.viewOnly || typeof RDClipboard === 'undefined') return;
        try {
            const entry = await RDClipboard.readLocalRich();
            if (entry && (entry.text || entry.html || entry.pngBlob)) {
                clipboardHub.setFromLocal(entry);
            }
        } catch {
            // Browser permission errors are expected outside a user gesture.
        }
    }
    window.addEventListener('focus', syncLocalClipboardToRemote);
    window.setInterval(() => {
        if (document.visibilityState === 'visible' && document.hasFocus()) {
            syncLocalClipboardToRemote();
        }
    }, 2500);
    if (viewerContainer) {
        viewerContainer.addEventListener('mousedown', syncLocalClipboardToRemote);
    }


    // ---- Tab Bar (slim + expandable cards) ----

    const sessionTabBarEl = document.getElementById('session-tab-bar');
    let expandedTabId = null;

    function collapseExpandedTabBarItems() {
        tabBar.querySelectorAll('.session-tab-card.is-expanded').forEach((t) => t.classList.remove('is-expanded'));
        document.getElementById('btn-back-devices')?.classList.remove('is-expanded');
        document.getElementById('btn-add-session')?.classList.remove('is-expanded');
        expandedTabId = null;
    }

    function tabStatusClass(state) {
        switch (state) {
        case 'streaming': return 'status-online';
        case 'connecting':
        case 'authenticating':
        case 'waiting_password': return 'status-connecting';
        case 'error': return 'status-error';
        default: return 'status-offline';
        }
    }

    function createTab(deviceId, deviceName, platform) {
        const tab = document.createElement('div');
        tab.className = 'session-tab session-tab-card status-offline';
        tab.dataset.sessionId = deviceId;

        const inner = document.createElement('div');
        inner.className = 'session-tab-card-inner';

        const osIcon = document.createElement('span');
        osIcon.className = 'session-tab-os material-icons';
        const iconName = (window.RemoteAddressBook && window.RemoteAddressBook.platformIcon)
            ? window.RemoteAddressBook.platformIcon(platform || '')
            : 'devices';
        osIcon.textContent = iconName;
        inner.appendChild(osIcon);

        const label = document.createElement('span');
        label.className = 'session-tab-label';
        label.textContent = deviceName || deviceId;
        label.title = deviceId;
        inner.appendChild(label);

        const dot = document.createElement('span');
        dot.className = 'session-tab-dot dot-offline';
        inner.appendChild(dot);

        const closeBtn = document.createElement('button');
        closeBtn.type = 'button';
        closeBtn.className = 'session-tab-close';
        closeBtn.innerHTML = '<span class="material-icons" style="font-size:14px">close</span>';
        closeBtn.title = t('actions.close', 'Close');
        closeBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            closeSession(deviceId);
        });
        inner.appendChild(closeBtn);

        tab.appendChild(inner);

        const glow = document.createElement('div');
        glow.className = 'session-tab-glow';
        glow.setAttribute('aria-hidden', 'true');
        tab.appendChild(glow);

        tab.addEventListener('click', (e) => {
            if (e.target.closest('.session-tab-close')) return;
            switchSession(deviceId);
            if (window.matchMedia('(hover: none)').matches) {
                collapseExpandedTabBarItems();
                tab.classList.add('is-expanded');
                expandedTabId = deviceId;
            }
        });

        tabBar.appendChild(tab);
    }

    function updateTabState(deviceId, state) {
        const tab = findTab(deviceId);
        if (!tab) return;
        tab.classList.remove('status-online', 'status-connecting', 'status-error', 'status-offline');
        tab.classList.add(tabStatusClass(state));
        const dot = tab.querySelector('.session-tab-dot');
        if (!dot) return;
        dot.className = 'session-tab-dot';
        switch (state) {
        case 'streaming': dot.classList.add('dot-online'); break;
        case 'connecting':
        case 'authenticating':
        case 'waiting_password': dot.classList.add('dot-connecting'); break;
        case 'error': dot.classList.add('dot-error'); break;
        default: dot.classList.add('dot-offline'); break;
        }
    }

    function setActiveTab(deviceId) {
        tabBar.querySelectorAll('.session-tab').forEach((t) => t.classList.remove('active'));
        const tab = findTab(deviceId);
        if (tab) tab.classList.add('active');
    }

    function findTab(deviceId) {
        return tabBar.querySelector('[data-session-id="' + CSS.escape(deviceId) + '"]');
    }

    function bindSlimTabBar() {
        if (!sessionTabBarEl) return;

        ['btn-back-devices', 'btn-add-session'].forEach((id) => {
            const btn = document.getElementById(id);
            if (!btn) return;
            btn.addEventListener('click', () => {
                if (window.matchMedia('(hover: none)').matches) {
                    collapseExpandedTabBarItems();
                    btn.classList.add('is-expanded');
                }
            }, { capture: true });
        });

        document.addEventListener('click', (e) => {
            if (!e.target.closest('#session-tab-bar')) {
                collapseExpandedTabBarItems();
            }
        });
    }

    // ---- Session Lifecycle ----

    function createSession(deviceId, deviceName, platform) {
        if (!isPeerAllowedForGuest(deviceId)) {
            console.warn('Guest access: refused session outside allowlist', deviceId);
            return;
        }
        if (sessions.has(deviceId)) {
            switchSession(deviceId);
            return;
        }

        // Clone template
        const template = document.getElementById('session-panel-template');
        const panel = template.content.firstElementChild.cloneNode(true);

        // Fill device labels
        panel.dataset.deviceId = deviceId;
        panel.querySelector('.session-device-label').textContent = deviceId;
        panel.querySelector('.session-device-name').textContent = deviceName || '';
        panel.querySelector('.session-password-label').textContent =
            (_('remote.enter_password_for') || 'Enter password for') + ' ' + deviceId;

        viewerContainer.appendChild(panel);

        const session = new SessionInfo(deviceId, deviceName, panel);

        // Show HTTP / WebCodecs warning once
        if (!RDVideo.isSupported()) {
            const isInsecure = window.location.protocol === 'http:' &&
                window.location.hostname !== 'localhost' &&
                window.location.hostname !== '127.0.0.1';
            if (isInsecure) showHttpWarningBanner();
        }

        // Create transport client from saved operator prefs (Best = 60fps).
        wireNewClient(session);
        sessions.set(deviceId, session);
        createTab(deviceId, deviceName, platform);
        switchSession(deviceId);

        session.client.renderer.resize();
        session.client.connect().catch(err => {
            session.lastTransportError = err && err.message
                ? err.message
                : String(err || _('remote.error'));
            setSessionStatus(session, 'error', session.lastTransportError);
            showSessionActions(session);
        });
    }

    function wireNewClient(session) {
        session.lastTransportError = '';
        session.client = createTransportClient(session.canvas, buildClientOpts(session));
        if (isForcedViewOnlyMode() && typeof session.client.setViewOnly === 'function') {
            session.client.setViewOnly(true);
        }
        if (typeof session.client.setBackgroundFps === 'function') {
            session.client.setBackgroundFps((session.viewerPrefs || globalViewerPrefs).backgroundFps || 1);
        }
        wireSessionEvents(session);
        wireSessionDomEvents(session);
        attachMobileTouch(session);
        applyForcedViewOnlyLockdown();
    }

    function switchSession(deviceId) {
        if (!sessions.has(deviceId)) return;
        activeSessionId = deviceId;
        const session = sessions.get(deviceId);

        // Hide all, show active
        viewerContainer.querySelectorAll('.session-panel').forEach(p => {
            p.style.display = 'none';
        });
        session.panel.style.display = '';

        setActiveTab(deviceId);
        toolbarDeviceId.textContent = deviceId;

        if (window.__fileTransferModal?.isOpen()) {
            window.__fileTransferModal.close();
        }

        // Sync toolbar state
        syncToolbarToSession(session);
        syncToolbarFromSession(session);

        if (session.state === 'streaming') {
            session.canvas.focus();
            session.client.renderer.resize();
            syncToolbarChrome(session);
        } else {
            syncToolbarChrome(session);
        }

        syncSessionMediaCapture();

        if (session.state === 'streaming' && session.client) {
            session.client.setAudioMuted(session.audioMuted);
            sendLatestClipboardToSession(session);
        }
        syncMobileTouchForActive();

        if (typeof window.BillingReport !== 'undefined') {
            window.BillingReport.refreshToolbarPackage(deviceId).catch(() => {});
        }
    }

    function closeSession(deviceId, options) {
        options = options || {};
        const session = sessions.get(deviceId);
        if (!session) {
            const tab = findTab(deviceId);
            if (tab) tab.remove();
            return;
        }

        try { if (session.client) session.client.disconnect(); } catch { /* ignore */ }
        if (window.__fileTransferModal?.isOpen() &&
            window.__fileTransferModal._session?.deviceId === deviceId) {
            window.__fileTransferModal.close();
        }
        if (session.mediaRecorder && session.mediaRecorder.state === 'recording') {
            try { session.mediaRecorder.stop(); } catch { /* ignore */ }
        }

        if (session.panel) session.panel.remove();
        const tab = findTab(deviceId);
        if (tab) tab.remove();
        sessions.delete(deviceId);

        if (expandedTabId === deviceId) expandedTabId = null;

        if (activeSessionId === deviceId) {
            activeSessionId = null;
            if (sessions.size > 0) {
                switchSession(sessions.keys().next().value);
            } else if (!options.suppressReturn) {
                returnToDevices();
            }
        } else {
            syncSessionMediaCapture();
        }
    }

    function closeAllSessions() {
        Array.from(sessions.keys()).forEach((id) => closeSession(id, { suppressReturn: true }));
    }

    function reconnectSession(session) {
        if (session.client) session.client.disconnect();
        session.connectionOverlay.style.display = 'flex';
        session.passwordOverlay.style.display = 'none';
        session.overlayActions.style.display = 'none';
        if (session.cdapFallbackBtn) session.cdapFallbackBtn.style.display = 'none';
        session.lastTransportError = '';
        if (typeof window.BillingReport !== 'undefined' && window.BillingReport.hideBillingPane) {
            window.BillingReport.hideBillingPane(session.panel);
        }
        const autoplay = session.panel.querySelector('.autoplay-overlay');
        if (autoplay) autoplay.style.display = 'none';
        const spinner = session.connectionOverlay.querySelector('.spinner');
        if (spinner) spinner.style.display = 'block';
        session.statusText.textContent = _('remote.connecting');

        wireNewClient(session);
        session.client.renderer.resize();
        session.client.connect().catch(err => {
            session.lastTransportError = err && err.message
                ? err.message
                : String(err || _('remote.error'));
            setSessionStatus(session, 'error', session.lastTransportError);
            showSessionActions(session);
        });
    }

    function getActiveSession() {
        return activeSessionId ? sessions.get(activeSessionId) : null;
    }

    // ---- Wire session events ----

    function wireSessionEvents(session) {
        const c = session.client;

        c.on('state', (state) => {
            session.state = state;
            updateTabState(session.deviceId, state);
            if (isActive(session)) {
                if (state !== 'streaming') hideToolbarChromeForSession(session);
                syncToolbarToSession(session);
                if (state === 'streaming') sendLatestClipboardToSession(session);
            }
            handleSessionState(session, state);
        });

        c.on('log', (msg) => {
            if (isActive(session) && (session.state === 'connecting' || session.state === 'authenticating')) {
                session.statusText.textContent = msg;
            }
        });

        c.on('error', (msg, meta) => {
            session.lastTransportError = msg || _('remote.error');
            setSessionStatus(session, 'error', session.lastTransportError);
            showSessionActions(session);
            if (meta && meta.cdapFallback) showCdapFallback(session);
            if (isActive(session)) setToolbarChromeVisible(false);
        });

        c.on('clipboard_status', (status) => {
            if (status && status.ok) {
                clipboardStatus(t('remote.clipboard_received', 'Clipboard received'));
            } else if (status && status.reason === 'clipboard_permission_denied') {
                clipboardStatus(t('remote.clipboard_copy_to_pc', 'Click Copy to my PC to copy it'), 'warning');
            } else if (status && status.reason === 'clipboard_image_too_large') {
                clipboardStatus(t('remote.clipboard_image_too_large', 'Image is too large for clipboard sync'), 'error');
            }
        });

        c.on('cdap_fallback_available', () => {
            showCdapFallback(session);
        });

        c.on('disconnected', (reason) => {
            session.pendingWindowsCredential = null;
            session.windowsCredentialLoadSeq = (session.windowsCredentialLoadSeq || 0) + 1;
            setSessionStatus(session, 'info', reason || _('remote.disconnected'));
            showSessionActions(session);
            if (isActive(session)) setToolbarChromeVisible(false);
            const autoplay = session.panel.querySelector('.autoplay-overlay');
            if (autoplay) autoplay.style.display = 'none';
            if (typeof window.BillingReport !== 'undefined') {
                window.BillingReport.promptAfterSession(session.deviceId, session.deviceName)
                    .then((submitted) => {
                        if (submitted) showToast(t('commercialization.report.saved', 'Work report saved'), 'success');
                    })
                    .catch(() => {});
            }
        });

        c.on('password_required', () => {
            session.connectionOverlay.style.display = 'none';
            session.passwordOverlay.style.display = 'flex';
            session.loginError.style.display = 'none';
            session.passwordInput.value = '';
            session.pendingWindowsCredential = null;
            session.windowsCredentialLoadSeq = (session.windowsCredentialLoadSeq || 0) + 1;
            const windowsMode = isWindowsCredentialMode();
            applyWindowsCredentialUi(session, windowsMode);
            if (windowsMode) {
                session.winUsernameDirty = false;
                session.winPasswordDirty = false;
                session.winRememberDirty = false;
                session.windowsCredentialSaved = false;
                if (session.rememberPeerCheckbox) session.rememberPeerCheckbox.checked = false;
                loadSavedWindowsCredential(session);
                if (isActive(session)) {
                    if (session.usernameInput && !session.usernameInput.value.trim()) {
                        session.usernameInput.focus();
                    } else {
                        session.passwordInput.focus();
                    }
                    setToolbarChromeVisible(false);
                }
                return;
            }
            var applySaved = function (saved) {
                if (saved) {
                    session.passwordInput.value = saved;
                    if (session.rememberPeerCheckbox) session.rememberPeerCheckbox.checked = true;
                }
                if (isActive(session)) session.passwordInput.focus();
            };
            var accountPromise = (session.deviceId && window.Utils)
                ? window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(session.deviceId))
                    .then(function (body) { return (body && body.password) ? String(body.password) : ''; })
                    .catch(function () { return ''; })
                : Promise.resolve('');
            var localPromise = (window.RdClientSecureStore && session.deviceId)
                ? window.RdClientSecureStore.loadPeerPassword(session.deviceId).catch(function () { return ''; })
                : Promise.resolve('');
            var orgPromise = session.deviceId
                ? fetch('/api/devices/' + encodeURIComponent(session.deviceId) + '/connect-password', {
                    credentials: 'same-origin',
                    headers: { 'Accept': 'application/json' }
                }).then(function (r) {
                    if (!r.ok) return '';
                    return r.json().then(function (body) {
                        return (body && body.password) ? String(body.password) : '';
                    });
                }).catch(function () { return ''; })
                : Promise.resolve('');
            Promise.all([accountPromise, orgPromise, localPromise]).then(function (triple) {
                var account = triple[0] || '';
                var org = triple[1] || '';
                var local = triple[2] || '';
                if (account && local && window.RdClientSecureStore) {
                    window.RdClientSecureStore.clearPeerPassword(session.deviceId).catch(function () { /* ignore */ });
                }
                if (!account && local && session.deviceId && window.Utils) {
                    window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(session.deviceId), {
                        method: 'PUT',
                        body: { password: local }
                    }).then(function () {
                        if (window.RdClientSecureStore) {
                            return window.RdClientSecureStore.clearPeerPassword(session.deviceId);
                        }
                    }).catch(function () { /* keep the browser copy until the server accepts it */ });
                }
                applySaved(account || local || org || '');
            });
            if (isActive(session)) setToolbarChromeVisible(false);
        });

        c.on('login_error', (error) => {
            if (session.state === 'waiting_2fa' || session.tfaOverlay.style.display === 'flex') {
                session.tfaError.textContent = error;
                session.tfaError.style.display = 'block';
                session.tfaInput.value = '';
                if (isActive(session)) session.tfaInput.focus();
                return;
            }
            session.loginError.textContent = error;
            session.loginError.style.display = 'block';
            session.pendingWindowsCredential = null;
            session.passwordInput.value = '';
            if (isActive(session)) session.passwordInput.focus();
        });

        c.on('certificate_required', async (details) => {
            const fingerprint = String(details?.fingerprint || '');
            if (!fingerprint) return;
            const accepted = window.confirm(
                t('remote.certificate_confirm',
                    'The remote certificate is not trusted. Trust fingerprint ' + fingerprint + '?')
            );
            if (!accepted) return;
            try {
                await Utils.api('/api/remote-targets/' + encodeURIComponent(session.deviceId) + '/certificate/accept', {
                    method: 'POST',
                    body: { fingerprint }
                });
                c.disconnect();
                c.connect();
            } catch (error) {
                setSessionStatus(session, 'error', error.message || 'Certificate was not trusted');
            }
        });

        c.on('2fa_error', (error) => {
            session.tfaSource = 'desktop';
            session.tfaError.textContent = error || (_('remote.2fa_invalid') || 'Invalid code');
            session.tfaError.style.display = 'block';
            session.tfaInput.value = '';
            session.tfaOverlay.style.display = 'flex';
            if (isActive(session)) session.tfaInput.focus();
            if (isActive(session)) setToolbarChromeVisible(false);
        });

        c.on('2fa_required', () => {
            session.tfaSource = 'desktop';
            session.passwordOverlay.style.display = 'none';
            session.connectionOverlay.style.display = 'none';
            session.tfaOverlay.style.display = 'flex';
            session.tfaError.style.display = 'none';
            session.tfaInput.value = '';
            if (isActive(session)) session.tfaInput.focus();
            if (isActive(session)) setToolbarChromeVisible(false);
        });

        // Reuse the input UI, but keep the file-transfer event/API separate.
        const showFile2FA = (error) => {
            session.tfaSource = 'filetransfer';
            session.tfaError.textContent = error || '';
            session.tfaError.style.display = error ? 'block' : 'none';
            session.tfaInput.value = '';
            session.tfaOverlay.style.display = 'flex';
            window.__fileTransferModal?.setAuthenticationPending(session, true);
            if (isActive(session)) {
                session.tfaInput.focus();
                setToolbarChromeVisible(false);
            }
        };
        const finishFile2FA = () => {
            if (session.tfaSource === 'filetransfer') {
                session.tfaOverlay.style.display = 'none';
                session.tfaInput.value = '';
                session.tfaSource = null;
            }
            window.__fileTransferModal?.setAuthenticationPending(session, false);
            if (isActive(session)) syncToolbarChrome(session);
        };
        c.on('2fa_required_filetransfer', () => showFile2FA());
        c.on('2fa_error_filetransfer', (error) => showFile2FA(error));
        c.on('2fa_success_filetransfer', finishFile2FA);
        c.on('2fa_cancelled_filetransfer', finishFile2FA);
        c.on('filetransfer_error', (error) => {
            if (isActive(session)) showToast(error, 'error');
        });

        c.on('login_success', () => {
            session.passwordOverlay.style.display = 'none';
            if (session.tfaSource !== 'filetransfer') {
                session.tfaOverlay.style.display = 'none';
                session.tfaSource = null;
            }
            session.passwordInput.blur();
            if (isWindowsCredentialMode()) {
                session.windowsCredentialLoadSeq = (session.windowsCredentialLoadSeq || 0) + 1;
                const pending = session.pendingWindowsCredential;
                const wasSaved = !!session.windowsCredentialSaved;
                session.pendingWindowsCredential = null;
                session.passwordInput.value = '';
                if (pending && session.deviceId && window.Utils) {
                    if (pending.remember) {
                        setBetterRdpRememberStatus(session, t('remote.betterrdp.saving', 'Saving credentials…'), 'info');
                        window.Utils.api(betterRdpCredentialUrl(session.deviceId), {
                            method: 'PUT',
                            body: { username: pending.username, password: pending.password }
                        }).then(function () {
                            session.windowsCredentialSaved = true;
                            const msg = t('remote.betterrdp.saved_ok', 'Credentials saved in your BetterDesk vault.');
                            setBetterRdpRememberStatus(session, msg, 'success');
                            showToast(msg, 'success');
                        }).catch(function () {
                            session.windowsCredentialSaved = wasSaved;
                            const msg = t('remote.betterrdp.save_error', 'Could not save credentials in the BetterDesk vault.');
                            setBetterRdpRememberStatus(session, msg, 'error');
                            showToast(msg, 'error');
                        });
                    } else if (wasSaved) {
                        window.Utils.api(betterRdpCredentialUrl(session.deviceId), {
                            method: 'DELETE'
                        }).then(function () {
                            session.windowsCredentialSaved = false;
                            const msg = t('remote.betterrdp.cleared_ok', 'Saved credentials removed.');
                            setBetterRdpRememberStatus(session, msg, 'success');
                            showToast(msg, 'success');
                        }).catch(function () {
                            const msg = t('remote.betterrdp.clear_error', 'Could not remove saved credentials.');
                            setBetterRdpRememberStatus(session, msg, 'error');
                            showToast(msg, 'error');
                        });
                    }
                }
                return;
            }
            if (session.rememberPeerCheckbox && session.deviceId && window.Utils) {
                var pw = session.passwordInput.value;
                var clearLocal = function () {
                    if (window.RdClientSecureStore) {
                        return window.RdClientSecureStore.clearPeerPassword(session.deviceId);
                    }
                };
                if (session.rememberPeerCheckbox.checked && pw) {
                    window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(session.deviceId), {
                        method: 'PUT',
                        body: { password: pw }
                    }).then(clearLocal).catch(function () { /* server rejected; do not keep a new browser copy */ });
                } else if (!session.rememberPeerCheckbox.checked) {
                    window.Utils.api('/api/account/peer-passwords/' + encodeURIComponent(session.deviceId), {
                        method: 'DELETE'
                    }).catch(function () { /* already empty */ });
                    if (window.RdClientSecureStore) {
                        window.RdClientSecureStore.clearPeerPassword(session.deviceId).catch(function () { /* ignore */ });
                    }
                }
            }
        });

        c.on('session_start', () => {
            session.connectionOverlay.style.display = 'none';
            session.passwordOverlay.style.display = 'none';
            if (isForcedViewOnlyMode() && typeof session.client.setViewOnly === 'function') {
                session.client.setViewOnly(true);
            }
            applyForcedViewOnlyLockdown();
            session.client.renderer.resize();
            if (isActive(session)) {
                applyViewerPrefsToClient(session.client, session.viewerPrefs);
            }
            syncSessionMediaCapture();
            if (isActive(session)) {
                session.canvas.focus();
                syncToolbarChrome(session);
                try { refreshMonitorButton(session); } catch { /* not ready */ }
            }
            if (session.client.video) {
                session.client.video.onAutoplayBlocked = () => {
                    if (isActive(session)) showAutoplayOverlay(session);
                };
            }
            if (window.__openFilePanelOnConnect && isActive(session)) {
                window.__openFilePanelOnConnect = false;
                window.__fileTransferModal?.open(session);
            }
        });

        c.on('stats', (stats) => {
            session.lastStats = stats;
        });

        c.on('diagnostics', (diagnostics) => {
            session.lastDiagnostics = diagnostics;
            if (window.BetterDesk && window.BetterDesk.debugRelay === true) {
                console.info('[Remote] Session diagnostics:', diagnostics);
            }
        });

        c.on('latency', (rtt) => { session.latency = rtt; });

        c.on('chat', (text) => addChatMessage(session, text, 'received'));

        // CDAP transport: agent emits `monitors` after `monitor_list`.
        c.on('monitors', () => {
            if (isActive(session)) {
                try { refreshMonitorButton(session); } catch { /* not ready */ }
            }
        });

        // Native RustDesk transport: peer_info after login.
        c.on('peer_info', () => {
            if (isActive(session)) {
                try { refreshMonitorButton(session); } catch { /* not ready */ }
                try { updateWindowsSessionMenu(session); } catch { /* not ready */ }
            }
        });
        c.on('display_switched', () => {
            if (isActive(session)) {
                try { refreshMonitorButton(session); } catch { /* not ready */ }
            }
        });
        c.on('overview_changed', () => {
            if (isActive(session)) {
                try { refreshMonitorButton(session); } catch { /* not ready */ }
            }
        });
        c.on('overview_unavailable', () => {
            if (isActive(session)) {
                showToast(t('remote.overview_webcodecs_required',
                    'Monitor overview requires WebCodecs (HTTPS).'), 'warning');
            }
        });
        c.on('virtual_display_toggled', () => {
            if (isActive(session) && session.monitorPickerOpen) {
                try { syncMonitorOverviewPanel(session); } catch { /* ignore */ }
            }
        });

        if (session.monitorPickerBackdrop) {
            session.monitorPickerBackdrop.addEventListener('click', (e) => {
                e.stopPropagation();
                closeMonitorPicker(session);
            });
        }

        // Security events: show warnings for E2E encryption issues
        c.on('signature_warning', (msg) => {
            console.warn('[Remote] Signature warning:', msg);
            showSecurityWarning(session, msg, 'warning');
        });
        c.on('encryption_warning', (msg) => {
            console.warn('[Remote] Encryption warning:', msg);
            showSecurityWarning(session, msg, 'error');
        });
    }

    /**
     * Show a security warning banner in the session panel
     */
    function showSecurityWarning(session, message, level) {
        let banner = session.panel.querySelector('.security-warning-banner');
        if (!banner) {
            banner = document.createElement('div');
            banner.className = 'security-warning-banner security-' + level;
            banner.innerHTML = '<span class="material-icons">'
                + (level === 'error' ? 'lock_open' : 'warning')
                + '</span> <span class="security-warning-text"></span>'
                + '<button class="security-warning-dismiss" title="Dismiss">&times;</button>';
            banner.querySelector('.security-warning-dismiss').addEventListener('click', () => banner.remove());
            session.panel.appendChild(banner);
        }
        banner.querySelector('.security-warning-text').textContent = message;
    }

    function wireSessionDomEvents(session) {
        session.panel.querySelector('.session-btn-reconnect')
            ?.addEventListener('click', () => reconnectSession(session));

        session.panel.querySelector('.session-btn-cdap-fallback')
            ?.addEventListener('click', () => {
                window.location.href = '/remote-cdap/' + encodeURIComponent(session.deviceId);
            });

        session.panel.querySelector('.session-btn-authenticate')
            ?.addEventListener('click', () => {
                const pw = session.passwordInput.value;
                const windowsMode = isWindowsCredentialMode();
                const username = windowsMode && session.usernameInput
                    ? session.usernameInput.value.trim()
                    : '';
                if (windowsMode && session.usernameInput && !username) {
                    if (session.loginError) {
                        session.loginError.textContent = t('remote.betterrdp.credentials_required',
                            'Enter your Windows user name and password.');
                        session.loginError.style.display = 'block';
                    }
                    session.usernameInput.focus();
                    return;
                }
                if (!pw) {
                    // Issue #514: this used to return silently, so clicking
                    // Connect with an empty field looked like a dead button.
                    if (session.loginError) {
                        session.loginError.textContent =
                            _('remote.password_empty_hint') || 'Please enter the device password.';
                        session.loginError.style.display = 'block';
                    }
                    session.passwordInput.focus();
                    return;
                }
                if (session.client) {
                    if (windowsMode) {
                        session.pendingWindowsCredential = {
                            username: username,
                            password: pw,
                            remember: !!(session.rememberPeerCheckbox && session.rememberPeerCheckbox.checked)
                        };
                    }
                    session.client.authenticate(pw, username);
                }
            });

        // Clear the hint as soon as the operator starts typing.
        session.passwordInput?.addEventListener('input', () => {
            if (session.loginError && session.loginError.style.display === 'block') {
                session.loginError.style.display = 'none';
            }
            if (isWindowsCredentialMode()) session.winPasswordDirty = true;
        });
        session.usernameInput?.addEventListener('input', () => {
            if (session.loginError && session.loginError.style.display === 'block') {
                session.loginError.style.display = 'none';
            }
            if (isWindowsCredentialMode()) session.winUsernameDirty = true;
        });
        session.rememberPeerCheckbox?.addEventListener('change', () => {
            if (isWindowsCredentialMode()) {
                session.winRememberDirty = true;
                setBetterRdpRememberStatus(session, '', '');
            }
        });

        session.passwordInput?.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                session.panel.querySelector('.session-btn-authenticate')?.click();
            }
        });
        session.usernameInput?.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                session.passwordInput?.focus();
            }
        });

        // 2FA verification
        session.panel.querySelector('.session-btn-verify-2fa')
            ?.addEventListener('click', () => {
                const code = session.tfaInput.value.replace(/\s/g, '');
                if (!code || code.length !== 6) {
                    session.tfaError.textContent = _('remote.2fa_invalid') || 'Enter a valid 6-digit code';
                    session.tfaError.style.display = 'block';
                    session.tfaInput.focus();
                    return;
                }
                session.tfaError.style.display = 'none';
                if (session.client) {
                    if (session.tfaSource === 'filetransfer') {
                        session.client.submitFileTransfer2FA(code);
                    } else {
                        session.client.submit2FA(code);
                    }
                }
            });

        session.tfaInput?.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                session.panel.querySelector('.session-btn-verify-2fa')?.click();
            }
        });

        // Only allow digits in 2FA input
        session.tfaInput?.addEventListener('input', () => {
            session.tfaInput.value = session.tfaInput.value.replace(/[^0-9]/g, '');
        });

        session.panel.querySelector('.session-btn-chat-close')
            ?.addEventListener('click', () => {
                session.chatPanel.style.display = 'none';
                document.getElementById('btn-chat')?.classList.remove('active');
            });

        session.panel.querySelector('.session-btn-chat-send')
            ?.addEventListener('click', () => sendChat(session));

        session.chatInput?.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') sendChat(session);
            e.stopPropagation();
        });
    }

    // ---- Session state helpers ----

    function isActive(session) {
        return session.deviceId === activeSessionId;
    }

    /**
     * Keep keyboard/mouse capture, inbound clipboard, and audio scoped to the
     * active streaming tab so background sessions cannot receive input.
     */
    function syncSessionMediaCapture() {
        if (typeof window.syncSessionMediaCapture === 'function') {
            window.syncSessionMediaCapture(sessions, activeSessionId);
        }
    }

    function handleSessionState(session, state) {
        switch (state) {
        case 'connecting':
            session.connectionOverlay.style.display = 'flex';
            session.passwordOverlay.style.display = 'none';
            setSessionStatus(session, 'loading', _('remote.connecting'));
            if (isActive(session)) setToolbarChromeVisible(false);
            break;
        case 'streaming':
            session.connectionOverlay.style.display = 'none';
            session.passwordOverlay.style.display = 'none';
            session.panel.classList.add('streaming');
            syncSessionMediaCapture();
            attachMobileTouch(session);
            syncMobileTouchForActive();
            if (isActive(session)) syncToolbarChrome(session);
            break;
        case 'disconnected':
        case 'error':
            session.panel.classList.remove('streaming');
            session.connectionOverlay.style.display = 'flex';
            setSessionStatus(session, state === 'error' ? 'error' : 'info',
                state === 'error'
                    ? (session.lastTransportError || _('remote.error'))
                    : _('remote.disconnected'));
            showSessionActions(session);
            if (isActive(session)) setToolbarChromeVisible(false);
            break;
        }
    }

    function setSessionStatus(session, type, text) {
        session.statusText.textContent = text;
        const statusEl = session.connectionOverlay.querySelector('.overlay-status');
        if (statusEl) statusEl.className = 'overlay-status ' + type;
    }

    function showSessionActions(session) {
        session.overlayActions.style.display = 'flex';
        const spinner = session.connectionOverlay.querySelector('.spinner');
        if (spinner) spinner.style.display = 'none';
    }

    function showCdapFallback(session) {
        if (session.cdapFallbackBtn) session.cdapFallbackBtn.style.display = 'inline-flex';
    }

    function syncToolbarToSession(session) {
        const isStreaming = session.state === 'streaming';
        toolbar.classList.toggle('toolbar-streaming', isStreaming);
        if (toolbarStatus) toolbarStatus.style.display = 'none';
        document.querySelector('.toolbar-status-sep')?.style.setProperty('display', 'none');

        if (isStreaming) {
            syncToolbarChrome(session);
        }

        // Audio icon
        const audioBtn = document.getElementById('btn-audio');
        if (audioBtn) {
            audioBtn.querySelector('.material-icons').textContent =
                session.audioMuted ? 'volume_off' : 'volume_up';
        }

        // Recording icon
        const recBtn = document.getElementById('btn-record');
        if (recBtn) {
            recBtn.classList.toggle('recording',
                session.mediaRecorder && session.mediaRecorder.state === 'recording');
        }
    }

    function syncToolbarFromSession(session) {
        if (!session || !session.viewerPrefs) return;
        const p = session.viewerPrefs;
        document.querySelectorAll('.quality-item').forEach(function (btn) {
            btn.classList.toggle('active', btn.dataset.quality === p.quality);
        });
        document.querySelectorAll('.fps-mode-item').forEach(function (btn) {
            btn.classList.toggle('active', btn.dataset.fpsMode === (p.fpsMode || 'adaptive'));
        });
        document.querySelectorAll('.scale-item').forEach(function (btn) {
            btn.classList.toggle('active', btn.dataset.scale === p.scale);
        });
        var zoomTrigger = document.getElementById('btn-scale-zoom-trigger');
        if (zoomTrigger) {
            zoomTrigger.classList.toggle('active', String(p.scale || '').indexOf('zoom') === 0);
        }
        document.querySelectorAll('.codec-item').forEach(function (btn) {
            btn.classList.toggle('active', btn.dataset.codec === p.codec);
        });
        document.querySelectorAll('.keyboard-mode-item').forEach(function (btn) {
            btn.classList.toggle('active', btn.dataset.keyboardMode === (p.keyboardMode || 'Auto'));
        });
    }

    // ---- Autoplay blocked overlay ----

    function showAutoplayOverlay(session) {
        let overlay = session.panel.querySelector('.autoplay-overlay');
        if (!overlay) {
            overlay = document.createElement('div');
            overlay.className = 'viewer-overlay autoplay-overlay';
            overlay.innerHTML = `
                <div class="overlay-card autoplay-card">
                    <div class="overlay-icon"><span class="material-icons">play_circle</span></div>
                    <h2 class="overlay-title">${_('remote.click_to_start') || 'Click to Start'}</h2>
                    <p class="overlay-hint">${_('remote.autoplay_blocked') || 'Browser requires user interaction to start video and audio playback.'}</p>
                    <button class="btn btn-primary btn-full autoplay-start-btn">
                        <span class="material-icons">play_arrow</span>
                        ${_('remote.start_playback') || 'Start Playback'}
                    </button>
                </div>`;
            session.panel.appendChild(overlay);
        }
        overlay.style.display = 'flex';
        const dismiss = () => {
            overlay.style.display = 'none';
            if (session.client && session.client.video) session.client.video.retryPlay();
            if (session.client && session.client.audio && session.client.audio.audioCtx &&
                session.client.audio.audioCtx.state === 'suspended') {
                session.client.audio.audioCtx.resume();
            }
        };
        overlay.querySelector('.autoplay-start-btn')?.addEventListener('click', dismiss, { once: true });
        overlay.addEventListener('click', (e) => { if (e.target === overlay) dismiss(); }, { once: true });
    }

    // ---- Chat ----

    function sendChat(session) {
        const text = session.chatInput?.value?.trim();
        if (!text || !session.client) return;
        session.client.sendChat(text);
        addChatMessage(session, text, 'sent');
        session.chatInput.value = '';
    }

    function addChatMessage(session, text, type) {
        const div = document.createElement('div');
        div.className = 'chat-msg ' + type;
        div.textContent = text;
        session.chatMessages?.appendChild(div);
        if (session.chatMessages) session.chatMessages.scrollTop = session.chatMessages.scrollHeight;
    }

    // ---- Shared Toolbar Handlers ----
    // All toolbar buttons delegate to the active session's client

    function withClient(fn) {
        const session = getActiveSession();
        if (session && session.client) fn(session.client, session);
    }

    function toggleViewerShellFullscreen() {
        const target = viewerShell || viewerContainer;
        if (!target) return;
        if (!document.fullscreenElement) {
            target.requestFullscreen().catch(function () { /* ignore */ });
            if (navigator.keyboard && navigator.keyboard.lock) {
                navigator.keyboard.lock().catch(function () { /* permission / unsupported */ });
            }
        } else {
            if (navigator.keyboard && navigator.keyboard.unlock) {
                navigator.keyboard.unlock();
            }
            document.exitFullscreen().catch(function () { /* ignore */ });
        }
    }

    function applyTransportCapabilities() {
        const fileBtn = document.getElementById('btn-file-transfer');
        if (fileBtn && getTransportName() === 'cdap') {
            // CDAP file transfer is wired via CDAPFileTransfer + /files WS.
            fileBtn.disabled = false;
            fileBtn.classList.remove('disabled');
            fileBtn.title = t('remote.file_transfer', 'File transfer');
        }
        applyGuestUiLockdown();
        applyForcedViewOnlyLockdown();
    }

    // Disconnect
    document.getElementById('btn-disconnect')?.addEventListener('click', () => {
        withClient(c => c.disconnect());
    });

    // Billing work-report intent (during session → disconnect overlay)
    document.getElementById('btn-billing-report')?.addEventListener('click', () => {
        const session = getActiveSession();
        if (!session || typeof window.BillingReport === 'undefined') return;
        window.BillingReport.markReportIntent(session.deviceId);
        showToast(
            t('commercialization.report.intent_hint', 'Report form will open when the session ends'),
            'info'
        );
    });

    // Audio toggle
    document.getElementById('btn-audio')?.addEventListener('click', function () {
        const session = getActiveSession();
        if (!session) return;
        session.audioMuted = !session.audioMuted;
        if (session.client) session.client.setAudioMuted(session.audioMuted);
        this.querySelector('.material-icons').textContent =
            session.audioMuted ? 'volume_off' : 'volume_up';
    });

    // Ctrl+Alt+Del
    document.getElementById('btn-cad')?.addEventListener('click', () => {
        withClient(c => c.sendCtrlAltDel());
        closeAllDropdowns();
    });

    // Lock Screen
    document.getElementById('btn-lock')?.addEventListener('click', () => {
        withClient(c => c.sendLockScreen());
        closeAllDropdowns();
    });

    // Restart Remote
    document.getElementById('btn-restart-remote')?.addEventListener('click', () => {
        withClient((c) => {
            if (confirm(_('remote.confirm_restart'))) c.sendRestartRemoteDevice();
        });
        closeAllDropdowns();
    });

    // Refresh Screen
    document.getElementById('btn-refresh-screen')?.addEventListener('click', () => {
        withClient(c => c.sendRefreshScreen());
        closeAllDropdowns();
    });

    // Reset keyboard (release stuck modifiers on remote)
    document.getElementById('btn-reset-keyboard')?.addEventListener('click', () => {
        withClient(c => {
            if (typeof c.resetKeyboard === 'function') {
                c.resetKeyboard();
            } else if (c.input && typeof c.input.resetKeyboard === 'function') {
                c.input.resetKeyboard();
            }
        });
        showToast(_('remote.reset_keyboard_done') || 'Keyboard state reset on remote', 'success');
        closeAllDropdowns();
    });

    // Clipboard Paste
    document.getElementById('btn-clipboard-paste')?.addEventListener('click', async () => {
        const session = getActiveSession();
        if (!session || !session.client) return;
        if (session.client.viewOnly) {
            showToast(_('remote.view_only') || 'View only mode', 'warning');
            closeAllDropdowns();
            return;
        }
        try {
            const entry = await RDClipboard.readLocalRich();
            if (entry && (entry.text || entry.html || entry.pngBlob)) {
                if (clipboardHub) {
                    clipboardHub.setFromLocal(entry);
                    sendLatestClipboardToSession(session, true);
                } else {
                    sendClipboardEntry(session, entry);
                }
            } else {
                showToast(_('remote.clipboard_empty') || 'Clipboard is empty', 'warning');
            }
        } catch {
            // Clipboard API requires HTTPS or user permission
            showToast(_('remote.clipboard_denied') || 'Clipboard access denied. HTTPS required or permission not granted.', 'error');
        }
        closeAllDropdowns();
    });

    document.getElementById('btn-clipboard-send')?.addEventListener('click', async () => {
        const session = getActiveSession();
        if (!session || !session.client) return;
        try {
            const entry = clipboardHub?.getLatest() || await RDClipboard.readLocalRich();
            if (!entry || (!entry.text && !entry.html && !entry.pngBlob)) {
                clipboardStatus(t('remote.clipboard_empty', 'Clipboard is empty'), 'warning');
            } else if (clipboardHub) {
                clipboardHub.setFromLocal(entry);
                sendLatestClipboardToSession(session, true);
            } else if (sendClipboardEntry(session, entry)) {
                clipboardStatus(t('remote.clipboard_sent', 'Clipboard sent'), 'success');
            }
        } catch {
            clipboardStatus(t('remote.clipboard_denied', 'Clipboard access denied'), 'error');
        }
    });

    document.getElementById('btn-clipboard-copy-local')?.addEventListener('click', async () => {
        const entry = clipboardHub?.getLatest();
        if (!entry) {
            clipboardStatus(t('remote.clipboard_empty', 'Clipboard is empty'), 'warning');
            return;
        }
        const status = await RDClipboard.writeLocalRich(entry);
        if (status.ok) {
            clipboardStatus(t('remote.clipboard_copied_local', 'Copied to local clipboard'), 'success');
        } else {
            clipboardStatus(t('remote.clipboard_denied', 'Clipboard access denied'), 'error');
        }
    });

    const clipboardToggle = document.getElementById('clipboard-bridge-toggle');
    if (clipboardToggle) {
        clipboardToggle.checked = clipboardBridgeEnabled;
        clipboardToggle.addEventListener('change', () => {
            clipboardBridgeEnabled = clipboardToggle.checked;
            window.localStorage.setItem('betterdesk.clipboardBridge', clipboardBridgeEnabled ? '1' : '0');
            clipboardStatus(clipboardBridgeEnabled
                ? t('remote.clipboard_bridge_on', 'Clipboard bridge enabled')
                : t('remote.clipboard_bridge_off', 'Clipboard bridge disabled'));
        });
    }

    // Type text as remote keystrokes (Winlogon / password fields)
    function sendTypeTextFromPanel() {
        const session = getActiveSession();
        const input = document.getElementById('type-text-input');
        const text = input?.value || '';
        if (!session || !session.client) return;
        if (session.client.viewOnly) {
            showToast(_('remote.view_only') || 'View only mode', 'warning');
            return;
        }
        if (!text) {
            showToast(_('remote.type_text_empty') || 'Enter text to type on the remote', 'warning');
            return;
        }
        if (typeof session.client.sendText !== 'function') {
            showToast(_('remote.type_text_unavailable') || 'Type text is not available on this transport', 'warning');
            return;
        }
        const ok = session.client.sendText(text);
        if (ok === false) {
            showToast(_('remote.type_text_unavailable') || 'Type text is not available on this transport', 'warning');
            return;
        }
        if (input) input.value = '';
        showToast(_('remote.type_text_done') || 'Text sent to remote keyboard', 'success');
        closeAllDropdowns();
    }

    document.getElementById('btn-type-text')?.addEventListener('click', (e) => {
        e.stopPropagation();
        closeAllDropdowns('type-text-menu');
        const menu = document.getElementById('type-text-menu');
        const btn = document.getElementById('btn-type-text');
        menu?.classList.toggle('open');
        const open = menu?.classList.contains('open');
        if (btn) btn.setAttribute('aria-expanded', open ? 'true' : 'false');
        if (open) {
            setTimeout(() => document.getElementById('type-text-input')?.focus(), 0);
        }
    });

    document.getElementById('btn-type-text-send')?.addEventListener('click', (e) => {
        e.stopPropagation();
        sendTypeTextFromPanel();
    });

    document.getElementById('type-text-input')?.addEventListener('keydown', (e) => {
        if (e.key === 'Escape') {
            e.preventDefault();
            e.stopPropagation();
            closeAllDropdowns();
            return;
        }
        if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
            e.preventDefault();
            e.stopPropagation();
            sendTypeTextFromPanel();
        }
    });

    document.getElementById('type-text-menu')?.addEventListener('click', (e) => {
        e.stopPropagation();
    });

    // Block Input toggle
    setupToggle('btn-block-input', (on) => withClient(c => c.setBlockInput(on)));

    // Quality items — map HTML data-quality to client presets (includes FPS adjustment)
    var qualityToPreset = { 'Best': 'best', 'Balanced': 'balanced', 'Low': 'speed' };
    document.querySelectorAll('.quality-item').forEach(btn => {
        btn.addEventListener('click', function () {
            var preset = qualityToPreset[this.dataset.quality] || 'balanced';
            var session = getActiveSession();
            withClient(c => c.setQualityPreset(preset));
            if (session) updateSessionViewerPref(session, { quality: this.dataset.quality });
            document.querySelectorAll('.quality-item').forEach(b => b.classList.remove('active'));
            this.classList.add('active');
        });
    });

    document.querySelectorAll('.fps-mode-item').forEach(btn => {
        btn.addEventListener('click', function () {
            var mode = this.dataset.fpsMode || '30';
            var session = getActiveSession();
            withClient(c => {
                if (typeof c.setFpsMode === 'function') c.setFpsMode(mode);
            });
            if (session) updateSessionViewerPref(session, { fpsMode: mode });
            document.querySelectorAll('.fps-mode-item').forEach(b => b.classList.remove('active'));
            this.classList.add('active');
        });
    });

    // Keyboard mode (Legacy / Map / Auto)
    document.querySelectorAll('.keyboard-mode-item').forEach(btn => {
        btn.addEventListener('click', function () {
            var mode = this.dataset.keyboardMode || 'Auto';
            var session = getActiveSession();
            withClient(c => {
                if (typeof c.setKeyboardMode === 'function') c.setKeyboardMode(mode);
            });
            if (session) updateSessionViewerPref(session, { keyboardMode: mode });
            document.querySelectorAll('.keyboard-mode-item').forEach(b => b.classList.remove('active'));
            this.classList.add('active');
        });
    });

    // Display menu cascading levels (quality / codec / scale / keyboard / zoom)
    (function setupDisplayMenuCascade() {
        var menu = document.getElementById('display-menu');
        if (!menu) return;

        var ROOT_PANELS = ['quality', 'codec', 'scale', 'keyboard'];
        var closeTimer = 0;
        var CLOSE_DELAY_MS = 280;

        function panelEl(id) {
            return menu.querySelector('[data-cascade-panel="' + id + '"]');
        }

        function triggerEl(id) {
            return menu.querySelector('.display-cascade-trigger[data-cascade="' + id + '"]');
        }

        function setOpen(id, open) {
            var panel = panelEl(id);
            var trigger = triggerEl(id);
            if (panel) {
                if (open) panel.removeAttribute('hidden');
                else panel.setAttribute('hidden', '');
            }
            if (trigger) {
                trigger.setAttribute('aria-expanded', open ? 'true' : 'false');
                trigger.classList.toggle('active', !!open);
            }
        }

        function closeZoom() {
            setOpen('zoom', false);
        }

        function closeRootPanels(exceptId) {
            ROOT_PANELS.forEach(function (id) {
                if (id !== exceptId) setOpen(id, false);
            });
            if (exceptId !== 'scale') closeZoom();
        }

        function closeAllCascades() {
            closeRootPanels(null);
            closeZoom();
        }

        function cancelCloseTimer() {
            if (closeTimer) {
                clearTimeout(closeTimer);
                closeTimer = 0;
            }
        }

        function scheduleCloseAll() {
            cancelCloseTimer();
            closeTimer = setTimeout(function () {
                closeTimer = 0;
                closeAllCascades();
            }, CLOSE_DELAY_MS);
        }

        function openCascade(id) {
            cancelCloseTimer();
            if (id === 'zoom') {
                var zoomOpen = triggerEl('zoom') && triggerEl('zoom').getAttribute('aria-expanded') === 'true';
                setOpen('scale', true);
                setOpen('zoom', !zoomOpen);
                return;
            }
            var already = triggerEl(id) && triggerEl(id).getAttribute('aria-expanded') === 'true';
            closeRootPanels(already ? null : id);
            if (!already) setOpen(id, true);
        }

        function alignFlyout(panel, trigger) {
            if (!panel || !trigger || panel.hasAttribute('hidden')) return;
            if (panel.classList.contains('display-menu-zoom-inline')) return;
            if (window.matchMedia && window.matchMedia('(max-width: 720px)').matches) {
                panel.style.top = '';
                return;
            }
            // Staircase: align flyout top with the triggering row.
            var menuRect = menu.getBoundingClientRect();
            var triggerRect = trigger.getBoundingClientRect();
            panel.style.top = Math.max(0, triggerRect.top - menuRect.top) + 'px';
        }

        function showRootPanel(id, trigger) {
            cancelCloseTimer();
            closeRootPanels(id);
            setOpen(id, true);
            alignFlyout(panelEl(id), trigger || triggerEl(id));
            if (id !== 'scale') closeZoom();
        }

        menu.querySelectorAll('.display-cascade-trigger').forEach(function (btn) {
            btn.addEventListener('click', function (e) {
                e.stopPropagation();
                var id = this.dataset.cascade;
                if (id === 'zoom') {
                    openCascade('zoom');
                    return;
                }
                // Click toggles only when already open; otherwise opens.
                var already = this.getAttribute('aria-expanded') === 'true';
                cancelCloseTimer();
                if (already) {
                    setOpen(id, false);
                    if (id === 'scale') closeZoom();
                } else {
                    showRootPanel(id, this);
                }
            });
            btn.addEventListener('mouseenter', function () {
                var id = this.dataset.cascade;
                // Zoom expands only on click (inline accordion).
                if (id === 'zoom') {
                    cancelCloseTimer();
                    return;
                }
                if (window.matchMedia && window.matchMedia('(max-width: 720px)').matches) return;
                showRootPanel(id, this);
            });
        });

        // Keep open while pointer is over root OR any flyout; delay-close on true leave.
        menu.addEventListener('mouseenter', cancelCloseTimer);
        menu.addEventListener('mouseleave', scheduleCloseAll);
        menu.querySelectorAll('.display-menu-flyout').forEach(function (flyout) {
            flyout.addEventListener('mouseenter', cancelCloseTimer);
            flyout.addEventListener('mouseleave', function (e) {
                // Leaving into another menu descendant should not schedule close.
                if (e.relatedTarget && menu.contains(e.relatedTarget)) {
                    cancelCloseTimer();
                    return;
                }
                scheduleCloseAll();
            });
        });

        // Reset cascade whenever the display dropdown closes.
        var displayBtn = document.getElementById('btn-display');
        if (displayBtn) {
            displayBtn.addEventListener('click', function () {
                setTimeout(function () {
                    if (!menu.classList.contains('open')) {
                        cancelCloseTimer();
                        closeAllCascades();
                    }
                }, 0);
            });
        }
    })();

    // Scale items (including zoom-125 / zoom-150 / zoom-200)
    document.querySelectorAll('.scale-item').forEach(btn => {
        btn.addEventListener('click', function () {
            var session = getActiveSession();
            var scale = this.dataset.scale;
            withClient(c => c.setScaleMode(scale));
            if (session) updateSessionViewerPref(session, { scale: scale });
            document.querySelectorAll('.scale-item').forEach(b => b.classList.remove('active'));
            this.classList.add('active');
            var zoomTrigger = document.getElementById('btn-scale-zoom-trigger');
            if (zoomTrigger) {
                zoomTrigger.classList.toggle('active', String(scale || '').indexOf('zoom') === 0);
            }
        });
    });

    // Codec items — request the peer to (re)encode with a specific codec (GPU-friendly).
    document.querySelectorAll('.codec-item').forEach(btn => {
        btn.addEventListener('click', function () {
            if (this.classList.contains('disabled')) return;
            var session = getActiveSession();
            withClient(c => c.setCodec(this.dataset.codec));
            if (session) updateSessionViewerPref(session, { codec: this.dataset.codec });
            document.querySelectorAll('.codec-item').forEach(b => b.classList.remove('active'));
            this.classList.add('active');
        });
    });

    // Disable codec options the browser's decoder cannot handle.
    (function probeCodecMenu() {
        if (!window.RDVideo || typeof RDVideo.getSupportedCodecs !== 'function') return;
        RDVideo.getSupportedCodecs().then(function (support) {
            document.querySelectorAll('.codec-item').forEach(function (btn) {
                var codec = (btn.dataset.codec || '').toLowerCase();
                if (codec === 'auto') return; // always allowed
                if (support && support[codec] === false) {
                    btn.classList.add('disabled');
                    btn.setAttribute('disabled', 'disabled');
                    btn.title = 'Not supported by this browser';
                }
            });
        }).catch(function () { /* ignore */ });
    })();

    // Toggle helpers
    setupToggle('btn-show-cursor', (on) => withClient(c => c.setShowRemoteCursor(on)));
    setupToggle('btn-lock-session', (on) => withClient(c => c.setLockAfterSession(on)));
    setupToggle('btn-privacy-mode', (on) => withClient(c => c.setPrivacyMode(on)));
    setupToggle('btn-disable-clipboard', (on) => withClient(c => c.setDisableClipboard(on)));

    // Dropdown toggles
    document.getElementById('btn-actions')?.addEventListener('click', (e) => {
        e.stopPropagation();
        closeAllDropdowns('actions-menu');
        document.getElementById('actions-menu')?.classList.toggle('open');
    });

    document.getElementById('btn-display')?.addEventListener('click', (e) => {
        e.stopPropagation();
        closeAllDropdowns('display-menu');
        document.getElementById('display-menu')?.classList.toggle('open');
    });

    document.getElementById('btn-monitors')?.addEventListener('click', (e) => {
        e.stopPropagation();
        closeAllDropdowns();
        const session = getActiveSession();
        if (!session) return;
        if (session.monitorPickerOpen) {
            closeMonitorPicker(session);
        } else {
            openMonitorPicker(session);
        }
    });

    document.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape') return;
        const session = getActiveSession();
        if (session && session.monitorPickerOpen) {
            e.preventDefault();
            closeMonitorPicker(session);
        }
    });

    function refreshMonitorButton(session) {
        session = session || getActiveSession();
        if (!session || !session.client) return;
        const btn = document.getElementById('btn-monitors');
        if (!btn) return;
        let monitors = [];
        let vd = { supported: false };
        try { monitors = session.client.getMonitors() || []; } catch { monitors = []; }
        try {
            vd = (typeof session.client.getVirtualDisplaySupport === 'function')
                ? session.client.getVirtualDisplaySupport()
                : { supported: false };
        } catch { vd = { supported: false }; }
        const useStrip = monitors.length >= 2 && monitors.length <= 4;
        // Show whenever there is at least one display or virtual-display support.
        const showBtn = (monitors.length >= 1) || (vd && vd.supported);
        btn.style.display = showBtn ? '' : 'none';
        btn.classList.toggle('active', !!session.monitorPickerOpen);
        updateMonitorStrip(session, monitors, useStrip);
        if (session.monitorPickerOpen) {
            syncMonitorOverviewPanel(session);
        }
    }

    function updateMonitorStrip(session, monitors, useStrip) {
        const strip = document.getElementById('toolbar-monitor-strip');
        if (!strip) return;
        strip.innerHTML = '';
        if (!useStrip || !session || !session.client || monitors.length < 2) {
            strip.hidden = true;
            return;
        }
        strip.hidden = false;
        monitors.forEach(function (m, i) {
            const item = document.createElement('button');
            item.type = 'button';
            item.className = 'toolbar-monitor-btn' + (m.current ? ' active' : '');
            const monitorIndex = typeof m.idx === 'number' ? m.idx : i;
            const monitorLabel = t('remote.monitor_n', 'Monitor {{n}}')
                .replace('{{n}}', String(monitorIndex));
            item.title = monitorLabel;
            item.textContent = String(monitorIndex);
            item.addEventListener('click', function (e) {
                e.stopPropagation();
                session.client.switchMonitor(m.idx);
                strip.querySelectorAll('.toolbar-monitor-btn').forEach(function (b) {
                    b.classList.remove('active');
                });
                item.classList.add('active');
                if (session.monitorPickerOpen) syncMonitorOverviewPanel(session);
            });
            strip.appendChild(item);
        });
    }

    function openMonitorPicker(session) {
        session = session || getActiveSession();
        if (!session || !session.client || !session.monitorOverviewPanel) return;
        session.monitorPickerOpen = true;
        const client = session.client;
        const canOverview = typeof client.canUseMonitorOverview !== 'function'
            || client.canUseMonitorOverview();
        if (canOverview && typeof client.setOverviewMode === 'function') {
            client.setOverviewMode(true);
        } else if (!canOverview) {
            showToast(t('remote.overview_webcodecs_required',
                'Monitor overview requires WebCodecs (HTTPS).'), 'warning');
        }
        syncMonitorOverviewPanel(session);
        refreshMonitorButton(session);
    }

    function closeMonitorPicker(session) {
        session = session || getActiveSession();
        if (!session) return;
        session.monitorPickerOpen = false;
        if (session.client && typeof session.client.setOverviewMode === 'function') {
            const keepMulti = (typeof session.client.isCombinedView === 'function'
                    && session.client.isCombinedView())
                || (typeof session.client.isAllMonitorsView === 'function'
                    && session.client.isAllMonitorsView());
            if (!keepMulti) {
                session.client.setOverviewMode(false);
            }
        }
        if (session.monitorOverviewPanel) session.monitorOverviewPanel.hidden = true;
        if (session.client && typeof session.client.clearThumbnailCanvases === 'function') {
            session.client.clearThumbnailCanvases();
        }
        if (session.monitorOverviewThumbs) session.monitorOverviewThumbs.innerHTML = '';
        refreshMonitorButton(session);
    }

    function getMonitorSelection(session) {
        if (!session.monitorSelection) session.monitorSelection = new Set();
        return session.monitorSelection;
    }

    function sortedMonitorSelection(session) {
        return Array.from(getMonitorSelection(session)).sort(function (a, b) { return a - b; });
    }

    function applyCombinedMonitorSelection(session) {
        if (!session || !session.client) return;
        const selected = sortedMonitorSelection(session);
        if (selected.length < 2) {
            showToast(t('remote.combine_monitors_hint',
                'Select two or more monitors (checkbox or Shift+click), then combine.'), 'warning');
            return;
        }
        if (typeof session.client.setCombinedDisplays !== 'function') return;
        const ok = session.client.setCombinedDisplays(selected);
        if (ok) {
            showToast(t('remote.combine_monitors_applied',
                'Combined {{n}} monitors').replace('{{n}}', String(selected.length)), 'success');
            closeMonitorPicker(session);
            refreshMonitorButton(session);
        }
    }

    /**
     * Seed a thumbnail from the main session canvas (useful before live
     * multi-capture frames arrive, or when only one display is reported).
     */
    function seedThumbFromMainCanvas(session, thumbCanvas, monitorIdx) {
        if (!session || !session.canvas || !thumbCanvas) return;
        const client = session.client;
        const current = client && typeof client.getCurrentDisplay === 'function'
            ? client.getCurrentDisplay()
            : 0;
        if (monitorIdx !== current) return;
        try {
            const src = session.canvas;
            if (!src.width || !src.height) return;
            const maxW = 480;
            const scale = Math.min(1, maxW / src.width);
            const tw = Math.max(1, Math.round(src.width * scale));
            const th = Math.max(1, Math.round(src.height * scale));
            thumbCanvas.width = tw;
            thumbCanvas.height = th;
            const ctx = thumbCanvas.getContext('2d');
            if (ctx) ctx.drawImage(src, 0, 0, tw, th);
        } catch (_) { /* ignore */ }
    }

    /**
     * Centered floating grid of monitor tiles (+ multi-select + virtual-display add).
     */
    function syncMonitorOverviewPanel(session) {
        session = session || getActiveSession();
        if (!session || !session.monitorOverviewPanel || !session.client) return;
        if (!session.monitorPickerOpen || !isActive(session)) {
            session.monitorOverviewPanel.hidden = true;
            return;
        }

        const client = session.client;
        const monitors = (typeof client.getMonitors === 'function' ? client.getMonitors() : []) || [];
        session.monitorOverviewPanel.hidden = false;

        const thumbs = session.monitorOverviewThumbs;
        if (!thumbs) return;
        thumbs.innerHTML = '';
        if (typeof client.clearThumbnailCanvases === 'function') {
            client.clearThumbnailCanvases();
        }

        const selection = getMonitorSelection(session);
        // Drop stale indices after hotplug / virtual display changes.
        const validIdx = new Set(monitors.map(function (m) { return m.idx; }));
        Array.from(selection).forEach(function (idx) {
            if (!validIdx.has(idx)) selection.delete(idx);
        });

        const hint = document.createElement('div');
        hint.className = 'monitor-picker-hint';
        hint.textContent = t('remote.combine_monitors_hint',
            'Select two or more monitors (checkbox or Shift+click), then combine.');
        thumbs.appendChild(hint);

        monitors.forEach(function (m, i) {
            const wrap = document.createElement('div');
            wrap.className = 'monitor-overview-thumb'
                + (m.current ? ' active' : '')
                + (selection.has(m.idx) ? ' selected' : '');
            wrap.dataset.idx = String(m.idx);
            const monitorIndex = typeof m.idx === 'number' ? m.idx : i;
            const monitorLabel = t('remote.monitor_n', 'Monitor {{n}}')
                .replace('{{n}}', String(monitorIndex));
            const w = m.width || 16;
            const h = m.height || 9;
            wrap.style.aspectRatio = w + ' / ' + h;
            wrap.title = monitorLabel + (w && h ? ' · ' + w + '\u00d7' + h : '');

            const check = document.createElement('label');
            check.className = 'monitor-overview-check';
            check.title = t('remote.select_for_combine', 'Select for combined view');
            const input = document.createElement('input');
            input.type = 'checkbox';
            input.checked = selection.has(m.idx);
            input.addEventListener('click', function (ev) {
                ev.stopPropagation();
            });
            input.addEventListener('change', function (ev) {
                ev.stopPropagation();
                if (input.checked) {
                    selection.add(m.idx);
                    session.monitorSelectAnchor = m.idx;
                } else {
                    selection.delete(m.idx);
                }
                syncMonitorOverviewPanel(session);
            });
            check.appendChild(input);
            wrap.appendChild(check);

            const canvas = document.createElement('canvas');
            canvas.className = 'monitor-overview-canvas';
            canvas.setAttribute('aria-hidden', 'true');
            wrap.appendChild(canvas);

            const caption = document.createElement('span');
            caption.className = 'monitor-overview-caption';
            caption.textContent = monitorLabel
                + (w && h ? ' · ' + w + '\u00d7' + h : '');
            wrap.appendChild(caption);

            if (typeof client.setThumbnailCanvas === 'function') {
                client.setThumbnailCanvas(m.idx, canvas);
            }
            seedThumbFromMainCanvas(session, canvas, m.idx);

            wrap.addEventListener('click', function (ev) {
                ev.stopPropagation();
                if (ev.shiftKey) {
                    // Shift+click: toggle or range-select from anchor.
                    if (session.monitorSelectAnchor != null
                        && session.monitorSelectAnchor !== m.idx) {
                        const a = Math.min(session.monitorSelectAnchor, m.idx);
                        const b = Math.max(session.monitorSelectAnchor, m.idx);
                        monitors.forEach(function (mm) {
                            if (mm.idx >= a && mm.idx <= b) selection.add(mm.idx);
                        });
                    } else if (selection.has(m.idx)) {
                        selection.delete(m.idx);
                    } else {
                        selection.add(m.idx);
                        session.monitorSelectAnchor = m.idx;
                    }
                    if (!selection.has(m.idx) && session.monitorSelectAnchor === m.idx) {
                        session.monitorSelectAnchor = null;
                    } else if (selection.has(m.idx)) {
                        session.monitorSelectAnchor = m.idx;
                    }
                    syncMonitorOverviewPanel(session);
                    return;
                }

                // Plain click: focus one monitor (clears multi-select).
                selection.clear();
                session.monitorSelectAnchor = null;
                if (typeof client.focusDisplay === 'function') {
                    client.focusDisplay(m.idx);
                } else if (typeof client.switchMonitor === 'function') {
                    client.switchMonitor(m.idx);
                }
                closeMonitorPicker(session);
                refreshMonitorButton(session);
            });
            thumbs.appendChild(wrap);
        });

        if (selection.size >= 2) {
            const combine = document.createElement('button');
            combine.type = 'button';
            combine.className = 'monitor-overview-combine';
            combine.innerHTML = '<span class="material-icons">view_column</span>'
                + '<span>' + escapeHtml(t('remote.combine_monitors', 'Combine selected'))
                + ' (' + selection.size + ')</span>';
            combine.addEventListener('click', function (ev) {
                ev.stopPropagation();
                applyCombinedMonitorSelection(session);
            });
            thumbs.appendChild(combine);
        }

        appendVirtualDisplayPlusTile(session, thumbs);
    }

    /**
     * Plus tile to the right of monitor tiles — adds a virtual display when supported.
     */
    function appendVirtualDisplayPlusTile(session, thumbs) {
        if (!thumbs || !session.client) return;
        let vd = { supported: false };
        try {
            vd = (typeof session.client.getVirtualDisplaySupport === 'function')
                ? session.client.getVirtualDisplaySupport()
                : { supported: false };
        } catch { vd = { supported: false }; }
        if (!(vd && vd.supported)) return;

        let canAdd = true;
        let onAdd = null;
        if (vd.impl === 'rustdesk_idd') {
            const active = Array.isArray(vd.rustdeskDisplays) ? vd.rustdeskDisplays : [];
            let next = 0;
            for (let i = 1; i <= 4; i++) {
                if (active.indexOf(i) === -1) { next = i; break; }
            }
            canAdd = next > 0;
            onAdd = function () {
                if (next > 0) session.client.toggleVirtualDisplay(next, true);
            };
        } else if (vd.impl === 'amyuni_idd') {
            const count = (typeof vd.amyuniCount === 'number') ? vd.amyuniCount : 0;
            canAdd = count < 4;
            onAdd = function () {
                session.client.toggleVirtualDisplay(0, true);
            };
        } else {
            return;
        }

        const plus = document.createElement('button');
        plus.type = 'button';
        plus.className = 'monitor-overview-plus';
        plus.disabled = !canAdd;
        plus.title = t('remote.virtual_display', 'Virtual display');
        plus.setAttribute('aria-label', t('remote.virtual_display', 'Virtual display'));
        plus.innerHTML = '<span class="material-icons">add</span>';
        plus.addEventListener('click', function (ev) {
            ev.stopPropagation();
            if (!canAdd || !onAdd) return;
            onAdd();
            setTimeout(function () { syncMonitorOverviewPanel(session); }, 500);
        });
        thumbs.appendChild(plus);
    }

    function updateWindowsSessionMenu(session) {
        session = session || getActiveSession();
        const menu = document.getElementById('actions-menu');
        if (!menu || !session || !session.client) return;
        menu.querySelectorAll('.windows-session-item, .windows-session-sep').forEach(function (el) {
            el.remove();
        });
        let ws = { sessions: [], currentSid: 0 };
        try {
            ws = (typeof session.client.getWindowsSessions === 'function')
                ? session.client.getWindowsSessions()
                : { sessions: [], currentSid: 0 };
        } catch { ws = { sessions: [], currentSid: 0 }; }
        if (!ws.sessions || ws.sessions.length < 2) return;

        const sep = document.createElement('div');
        sep.className = 'dropdown-separator windows-session-sep';
        menu.appendChild(sep);

        const label = document.createElement('div');
        label.className = 'dropdown-label windows-session-sep';
        label.textContent = t('remote.windows_sessions', 'Windows sessions');
        menu.appendChild(label);

        ws.sessions.forEach(function (s) {
            const item = document.createElement('button');
            item.type = 'button';
            item.className = 'dropdown-item windows-session-item' +
                (s.sid === ws.currentSid ? ' active' : '');
            item.innerHTML = '<span class="material-icons">desktop_windows</span> ' + escapeHtml(s.name);
            item.addEventListener('click', function () {
                session.client.selectWindowsSession(s.sid);
                menu.querySelectorAll('.windows-session-item').forEach(function (b) {
                    b.classList.remove('active');
                });
                item.classList.add('active');
                closeAllDropdowns();
            });
            menu.appendChild(item);
        });
    }

    function updateMonitorMenu() {
        const session = getActiveSession();
        if (!session || !session.client) return;
        const monitors = session.client.getMonitors() || [];
        const menu = document.getElementById('monitors-menu');
        if (!menu) return;

        let vd = { supported: false };
        try {
            vd = (typeof session.client.getVirtualDisplaySupport === 'function')
                ? session.client.getVirtualDisplaySupport()
                : { supported: false };
        } catch { vd = { supported: false }; }

        // Nothing meaningful to show: a single physical display and no virtual
        // display support.
        if (monitors.length < 2 && !(vd && vd.supported)) return;

        const label = menu.querySelector('.dropdown-label');
        menu.innerHTML = '';
        if (label) menu.appendChild(label);

        const overviewOn = typeof session.client.isOverviewMode === 'function'
            && session.client.isOverviewMode();
        const allOn = typeof session.client.isAllMonitorsView === 'function'
            && session.client.isAllMonitorsView();
        const canOverview = typeof session.client.canUseMonitorOverview === 'function'
            ? session.client.canUseMonitorOverview()
            : true;

        if (monitors.length >= 2) {
            const overviewWrap = document.createElement('div');
            overviewWrap.className = 'monitors-menu-overview-actions';

            const overviewBtn = document.createElement('button');
            overviewBtn.type = 'button';
            overviewBtn.className = 'dropdown-item monitor-overview-toggle'
                + (overviewOn ? ' active' : '');
            overviewBtn.disabled = !canOverview && !overviewOn;
            overviewBtn.innerHTML = '<span class="material-icons">grid_view</span> '
                + escapeHtml(t('remote.monitor_overview', 'Monitor overview'));
            overviewBtn.title = canOverview
                ? ''
                : t('remote.overview_webcodecs_required',
                    'Monitor overview requires WebCodecs (HTTPS).');
            overviewBtn.addEventListener('click', (ev) => {
                ev.stopPropagation();
                if (typeof session.client.setOverviewMode === 'function') {
                    session.client.setOverviewMode(!overviewOn);
                }
                syncMonitorOverviewPanel(session);
                updateMonitorMenu();
                refreshMonitorButton(session);
            });
            overviewWrap.appendChild(overviewBtn);

            const allBtn = document.createElement('button');
            allBtn.type = 'button';
            allBtn.className = 'dropdown-item monitor-all-toggle' + (allOn ? ' active' : '');
            allBtn.disabled = !canOverview && !allOn;
            allBtn.innerHTML = '<span class="material-icons">dashboard</span> '
                + escapeHtml(t('remote.all_monitors', 'All monitors'));
            allBtn.addEventListener('click', (ev) => {
                ev.stopPropagation();
                if (typeof session.client.setAllMonitorsView === 'function') {
                    session.client.setAllMonitorsView(!allOn);
                }
                syncMonitorOverviewPanel(session);
                updateMonitorMenu();
                refreshMonitorButton(session);
            });
            overviewWrap.appendChild(allBtn);
            menu.appendChild(overviewWrap);

            const thumbGrid = document.createElement('div');
            thumbGrid.className = 'monitors-menu-thumbs';
            monitors.forEach((m, i) => {
                const card = document.createElement('button');
                card.type = 'button';
                card.className = 'monitors-menu-thumb' + (m.current ? ' active' : '');
                const monitorIndex = typeof m.idx === 'number' ? m.idx : i;
                const monitorLabel = t('remote.monitor_n', 'Monitor {{n}}')
                    .replace('{{n}}', String(monitorIndex));
                const w = m.width || 16;
                const h = m.height || 9;
                card.style.aspectRatio = w + ' / ' + h;
                card.title = monitorLabel;

                const canvas = document.createElement('canvas');
                canvas.className = 'monitors-menu-thumb-canvas';
                card.appendChild(canvas);
                const cap = document.createElement('span');
                cap.className = 'monitors-menu-thumb-cap';
                cap.textContent = monitorLabel;
                card.appendChild(cap);

                if (overviewOn && typeof session.client.setThumbnailCanvas === 'function') {
                    // Prefer dock canvases when overview panel is open; menu
                    // canvases still work if the dock is hidden.
                    if (!session.monitorOverviewPanel
                        || session.monitorOverviewPanel.hidden) {
                        session.client.setThumbnailCanvas(m.idx, canvas);
                    }
                }

                card.addEventListener('click', () => {
                    if (typeof session.client.focusDisplay === 'function'
                        && (overviewOn || allOn)) {
                        session.client.focusDisplay(m.idx);
                    } else {
                        session.client.switchMonitor(m.idx);
                    }
                    refreshMonitorButton(session);
                    updateMonitorMenu();
                    syncMonitorOverviewPanel(session);
                });
                thumbGrid.appendChild(card);
            });
            menu.appendChild(thumbGrid);
        }

        const listWrap = document.createElement('div');
        listWrap.className = 'monitors-menu-list';

        // Physical monitors (text fallback / accessibility)
        monitors.forEach((m, i) => {
            const item = document.createElement('button');
            item.className = 'dropdown-item monitor-item' + (m.current ? ' active' : '');
            item.dataset.idx = m.idx;
            const monitorIndex = typeof m.idx === 'number' ? m.idx : i;
            const monitorLabel = t('remote.monitor_n', 'Monitor {{n}}')
                .replace('{{n}}', String(monitorIndex));
            const res = (m.width && m.height)
                ? '<span class="monitor-item-meta">' + m.width + '\u00d7' + m.height + '</span>'
                : '';
            item.innerHTML = '<span class="material-icons">' +
                (m.primary ? 'desktop_windows' : 'monitor') +
                '</span><span class="monitor-item-text">' +
                '<span class="monitor-item-name">' + escapeHtml(monitorLabel) + '</span>' +
                res +
                '</span>';
            item.addEventListener('click', () => {
                if (typeof session.client.focusDisplay === 'function'
                    && (overviewOn || allOn)) {
                    session.client.focusDisplay(m.idx);
                } else {
                    session.client.switchMonitor(m.idx);
                }
                menu.querySelectorAll('.monitor-item').forEach(el => el.classList.remove('active'));
                item.classList.add('active');
                refreshMonitorButton(session);
                syncMonitorOverviewPanel(session);
            });
            listWrap.appendChild(item);
        });

        menu.appendChild(listWrap);

        // Virtual displays (RustDesk IDD / Amyuni IDD)
        if (vd && vd.supported) {
            const vdWrap = document.createElement('div');
            vdWrap.className = 'monitors-menu-vd';

            const vdLabel = document.createElement('div');
            vdLabel.className = 'dropdown-label';
            vdLabel.textContent = t('remote.virtual_displays', 'Virtual displays');
            vdWrap.appendChild(vdLabel);

            if (vd.impl === 'rustdesk_idd') {
                const active = Array.isArray(vd.rustdeskDisplays) ? vd.rustdeskDisplays : [];
                for (let i = 0; i < 4; i++) {
                    const idx = i + 1;
                    const on = active.indexOf(idx) !== -1;
                    const item = document.createElement('button');
                    item.className = 'dropdown-item virtual-display-item' + (on ? ' active' : '');
                    item.innerHTML = '<span class="material-icons">' +
                        (on ? 'check_box' : 'check_box_outline_blank') + '</span> ' +
                        escapeHtml(t('remote.virtual_display', 'Virtual display') + ' ' + idx);
                    item.addEventListener('click', () => {
                        session.client.toggleVirtualDisplay(idx, !on);
                    });
                    vdWrap.appendChild(item);
                }
            } else if (vd.impl === 'amyuni_idd') {
                const count = (typeof vd.amyuniCount === 'number') ? vd.amyuniCount : 0;
                const row = document.createElement('div');
                row.className = 'virtual-display-counter';

                const minus = document.createElement('button');
                minus.className = 'vd-count-btn';
                minus.innerHTML = '<span class="material-icons">remove</span>';
                minus.disabled = count <= 0;
                minus.addEventListener('click', (ev) => {
                    ev.stopPropagation();
                    session.client.toggleVirtualDisplay(0, false);
                });

                const num = document.createElement('span');
                num.className = 'vd-count-value';
                num.textContent = String(count);

                const plus = document.createElement('button');
                plus.className = 'vd-count-btn';
                plus.innerHTML = '<span class="material-icons">add</span>';
                plus.disabled = count >= 4;
                plus.addEventListener('click', (ev) => {
                    ev.stopPropagation();
                    session.client.toggleVirtualDisplay(0, true);
                });

                row.appendChild(minus);
                row.appendChild(num);
                row.appendChild(plus);
                vdWrap.appendChild(row);
            }

            // Plug out all
            const plugOut = document.createElement('button');
            plugOut.className = 'dropdown-item virtual-display-item';
            plugOut.innerHTML = '<span class="material-icons">power_off</span> ' +
                escapeHtml(t('remote.plug_out_all', 'Plug out all'));
            plugOut.addEventListener('click', () => {
                session.client.toggleVirtualDisplay(-1, false);
            });
            vdWrap.appendChild(plugOut);
            menu.appendChild(vdWrap);
        }
    }

    // Chat toggle
    document.getElementById('btn-chat')?.addEventListener('click', function () {
        const session = getActiveSession();
        if (!session) return;
        const isOpen = session.chatPanel.style.display !== 'none';
        session.chatPanel.style.display = isOpen ? 'none' : 'flex';
        this.classList.toggle('active', !isOpen);
        if (!isOpen && session.chatInput) session.chatInput.focus();
    });

    // File transfer modal toggle
    document.getElementById('btn-file-transfer')?.addEventListener('click', function () {
        const session = getActiveSession();
        if (!session || !session.client?.fileTransfer) return;
        const modal = window.__fileTransferModal;
        if (!modal) return;
        if (modal.isOpen()) {
            modal.close();
        } else {
            modal.open(session);
        }
    });

    // Recording
    document.getElementById('btn-record')?.addEventListener('click', function () {
        const session = getActiveSession();
        if (!session) return;

        if (session.mediaRecorder && session.mediaRecorder.state === 'recording') {
            session.mediaRecorder.stop();
            this.classList.remove('recording');
        } else if (window.__capabilities && window.__capabilities.transport === 'mesh') {
            session.meshServerRecord = !session.meshServerRecord;
            this.classList.toggle('recording', session.meshServerRecord);
            Notifications.info(session.meshServerRecord
                ? (_('mesh.recording_server_on') || 'Server recording enabled — reconnecting…')
                : (_('mesh.recording_server_off') || 'Server recording disabled — reconnecting…'));
            try { session.client.disconnect(); } catch { /* ignore */ }
            wireNewClient(session);
            session.client.connect().catch((err) => {
                session.lastTransportError = err && err.message
                    ? err.message
                    : String(err || _('remote.error'));
                setSessionStatus(session, 'error', session.lastTransportError);
            });
        } else {
            try {
                const stream = session.canvas.captureStream(30);
                session.recordedChunks = [];
                const mimeTypes = ['video/webm;codecs=vp9', 'video/webm;codecs=vp8', 'video/webm'];
                let mimeType = '';
                for (const mt of mimeTypes) {
                    if (MediaRecorder.isTypeSupported(mt)) { mimeType = mt; break; }
                }
                session.mediaRecorder = new MediaRecorder(stream, mimeType ? { mimeType } : {});
                session.mediaRecorder.ondataavailable = (e) => {
                    if (e.data.size > 0) session.recordedChunks.push(e.data);
                };
                session.mediaRecorder.onstop = () => {
                    const blob = new Blob(session.recordedChunks, { type: mimeType || 'video/webm' });
                    const url = URL.createObjectURL(blob);
                    const a = document.createElement('a');
                    a.href = url;
                    a.download = 'betterdesk-' + session.deviceId + '-' + Date.now() + '.webm';
                    a.click();
                    URL.revokeObjectURL(url);
                    session.mediaRecorder = null;
                };
                session.mediaRecorder.start(1000);
                this.classList.add('recording');
            } catch (err) {
                console.warn('[Remote] Recording not supported:', err);
            }
        }
    });

    // View Only toggle
    document.getElementById('btn-viewonly')?.addEventListener('click', function () {
        if (isForcedViewOnlyMode()) {
            this.classList.add('active');
            withClient(c => { if (typeof c.setViewOnly === 'function') c.setViewOnly(true); });
            return;
        }
        const isViewOnly = !this.classList.contains('active');
        this.classList.toggle('active', isViewOnly);
        withClient(c => c.setViewOnly(isViewOnly));
        syncMobileTouchForActive();
    });

    // Pin Toolbar toggle — keeps the expanded action pill open
    document.getElementById('btn-pin')?.addEventListener('click', function () {
        if (toolbarNotchSlot?.classList.contains('toolbar-chrome-hidden')) return;
        toolbarPinned = !toolbarPinned;
        toolbar.classList.toggle('pinned', toolbarPinned);
        this.classList.toggle('active', toolbarPinned);
        if (toolbarPinned) expandToolbar();
    });

    // ---- Compact handle: fullscreen (drawer toggle is on the handle itself) ----
    document.getElementById('btn-handle-fullscreen')?.addEventListener('click', (e) => {
        e.stopPropagation();
        toggleViewerShellFullscreen();
    });

    // ---- Back to devices — close all sessions first ----
    document.getElementById('btn-back-devices')?.addEventListener('click', (e) => {
        e.preventDefault();
        closeAllSessions();
        returnToDevices();
    });

    function closeAllDropdowns(exceptId) {
        document.querySelectorAll('.toolbar-dropdown-menu.open').forEach(m => {
            if (m.id !== exceptId) m.classList.remove('open');
        });
        const typeBtn = document.getElementById('btn-type-text');
        const typeMenu = document.getElementById('type-text-menu');
        if (typeBtn && typeMenu && !typeMenu.classList.contains('open')) {
            typeBtn.setAttribute('aria-expanded', 'false');
        }
    }

    function setupToggle(btnId, onChange) {
        document.getElementById(btnId)?.addEventListener('click', function () {
            const active = this.dataset.active !== 'true';
            this.dataset.active = active.toString();
            onChange(active);
        });
    }

    function escapeHtml(str) {
        const div = document.createElement('div');
        div.textContent = str || '';
        return div.innerHTML;
    }

    // Close dropdowns on outside click
    document.addEventListener('click', (e) => {
        if (!e.target.closest('.toolbar-dropdown')) {
            closeAllDropdowns();
        }
    });

    // Fullscreen handler
    document.addEventListener('fullscreenchange', () => {
        const fsIcon = document.fullscreenElement ? 'fullscreen_exit' : 'fullscreen';
        const handleIcon = document.getElementById('btn-handle-fullscreen')?.querySelector('.material-icons');
        if (handleIcon) handleIcon.textContent = fsIcon;
        setTimeout(() => {
            const session = getActiveSession();
            if (session && session.client && session.client.renderer) session.client.renderer.resize();
        }, 100);
    });

    // Escape to show toolbar; F11 toggles viewer shell fullscreen
    document.addEventListener('keydown', (e) => {
        if (e.key === 'F11') {
            e.preventDefault();
            toggleViewerShellFullscreen();
            return;
        }
        if (e.key === 'Escape' && !document.fullscreenElement) showToolbar();
    });

    // Window resize
    window.addEventListener('resize', () => {
        const session = getActiveSession();
        if (session && session.client && session.client.renderer) session.client.renderer.resize();
    });

    // ---- Session picker (address book) ----

    let sessionPicker = null;
    let sessionPickerLoaded = false;
    const sessionPickerBackdrop = document.getElementById('session-picker-backdrop');

    function openSessionPicker() {
        if (!sessionPickerBackdrop) return;
        sessionPickerBackdrop.hidden = false;
        sessionPickerBackdrop.classList.add('open');
        if (!sessionPickerLoaded && sessionPicker) {
            sessionPicker.loadAll(false).then(() => { sessionPickerLoaded = true; });
        } else if (sessionPicker) {
            sessionPicker.renderDevices();
        }
        document.getElementById('session-picker-search')?.focus();
    }

    function closeSessionPicker() {
        if (!sessionPickerBackdrop) return;
        sessionPickerBackdrop.classList.remove('open');
        sessionPickerBackdrop.hidden = true;
    }

    function toggleSessionPicker() {
        if (sessionPickerBackdrop?.classList.contains('open')) closeSessionPicker();
        else openSessionPicker();
    }

    function initSessionPicker() {
        if (isGuestAccessMode()) {
            applyGuestUiLockdown();
            return;
        }
        if (!window.RemoteAddressBook || !document.getElementById('session-picker-panel')) return;

        sessionPicker = window.RemoteAddressBook.create({
            classPrefix: 'rd-picker',
            compact: true,
            ids: {
                sidebar: 'session-picker-sidebar',
                contentRoot: 'session-picker-content',
                foldersCustom: 'session-picker-folders-custom',
                groups: 'session-picker-groups',
                groupsEmpty: 'session-picker-groups-empty',
                tags: 'session-picker-tags',
                tagsEmpty: 'session-picker-tags-empty',
                grid: 'session-picker-grid',
                tableWrap: 'session-picker-table-wrap',
                tbody: 'session-picker-tbody',
                loading: 'session-picker-loading',
                error: 'session-picker-error',
                errorText: 'session-picker-error-text',
                empty: 'session-picker-empty',
                search: 'session-picker-search',
                sectionTitle: 'session-picker-section-title',
                deviceCount: 'session-picker-count',
                countAll: 'rd-picker-count-all',
                countUnassigned: 'rd-picker-count-unassigned',
                viewGrid: 'session-picker-view-grid',
                viewList: 'session-picker-view-list',
                refreshBtn: 'session-picker-refresh',
                retry: 'session-picker-retry',
                quickId: 'session-picker-quick-id'
            },
            getConnectedIds: function () {
                return new Set(sessions.keys());
            },
            onConnect: function (deviceId, deviceName) {
                closeSessionPicker();
                createSession(deviceId, deviceName || '');
                if (sessionPicker) sessionPicker.renderDevices();
            }
        });

        sessionPicker.bindUi(document.getElementById('session-picker-panel'));

        document.getElementById('btn-add-session')?.addEventListener('click', (e) => {
            e.stopPropagation();
            toggleSessionPicker();
        });

        document.getElementById('session-picker-close')?.addEventListener('click', closeSessionPicker);

        document.getElementById('session-picker-quick-btn')?.addEventListener('click', () => {
            if (sessionPicker?.quickConnect('session-picker-quick-id')) {
                closeSessionPicker();
            }
        });

        document.getElementById('session-picker-quick-id')?.addEventListener('keydown', (e) => {
            if (e.key === 'Enter') {
                e.preventDefault();
                document.getElementById('session-picker-quick-btn')?.click();
            }
        });

        sessionPickerBackdrop?.addEventListener('click', (e) => {
            if (e.target === sessionPickerBackdrop) closeSessionPicker();
        });

        const sessionPickerPanel = document.getElementById('session-picker-panel');
        sessionPickerPanel?.addEventListener('click', (e) => e.stopPropagation());

        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape' && sessionPickerBackdrop?.classList.contains('open')) {
                closeSessionPicker();
            }
        });
    }

    bindSlimTabBar();
    initSessionPicker();

    // ---- HTTP Warning Banner ----

    let httpWarningShown = false;
    function showHttpWarningBanner() {
        if (httpWarningShown) return;
        httpWarningShown = true;
        const banner = document.createElement('div');
        banner.className = 'http-warning-banner';
        banner.innerHTML = '<span class="material-icons">warning</span> ' +
            '<span>' + (_('remote.http_warning') || 'HTTP mode: limited to H.264 software decode (~15 FPS). Use HTTPS for full performance (WebCodecs, VP9, 60 FPS).') + '</span>' +
            '<button class="http-warning-dismiss" title="Dismiss">&times;</button>';
        document.body.appendChild(banner);
        banner.querySelector('.http-warning-dismiss').addEventListener('click', () => banner.remove());
    }

    // ---- Translation helper fallback ----
    if (typeof window._ === 'undefined') {
        window._ = function (key) {
            const parts = key.split('.');
            let val = window.BetterDesk?.translations;
            for (const p of parts) {
                if (!val) return key;
                val = val[p];
            }
            return val || key;
        };
    }

    // ---- Initialize ----

    // ---- Mobile / tablet rdclient ----
    const touchHandlers = new Map();
    let mobileTouchMode = 'direct';

    function attachMobileTouch(session) {
        if (!window.RdClientMobile || !window.RdClientMobile.isMobileRdClient()) return;
        if (typeof RDTouch !== 'function' || !session.client) return;
        // RDTouch emits RustDesk mouseEvent messages. CDAP and Mesh expose
        // different input contracts, so do not attach it unless this
        // transport explicitly provides the RDClient sendMessage callback.
        if (!session.client.input || typeof session.client.input.sendMessage !== 'function') return;
        let touch = touchHandlers.get(session.deviceId);
        if (!touch) {
            touch = new RDTouch(session.canvas, session.client.renderer, function(msg) {
                if (session.client && session.client.input) {
                    session.client.input.sendMessage(msg);
                }
            });
            touchHandlers.set(session.deviceId, touch);
        }
        touch.setMode(mobileTouchMode);
        if (session.deviceId === activeSessionId && session.state === 'streaming' && !(session.client && session.client.viewOnly)) {
            touch.start();
        } else {
            touch.stop();
        }
    }

    function syncMobileTouchForActive() {
        if (!window.RdClientMobile || !window.RdClientMobile.isMobileRdClient()) return;
        touchHandlers.forEach(function(touch, id) {
            var session = sessions.get(id);
            if (id === activeSessionId && session && session.state === 'streaming' && !(session.client && session.client.viewOnly)) {
                touch.setMode(mobileTouchMode);
                touch.start();
            } else {
                touch.stop();
            }
        });
    }

    function resizeViewerForViewport() {
        sessions.forEach(function(session) {
            if (session.client && session.client.renderer) {
                session.client.renderer.resize();
            }
        });
    }

    function initMobileViewerBindings() {
        var kbBridge = document.getElementById('rd-keyboard-bridge');
        var specialPanel = document.getElementById('rd-special-keys-panel');

        document.getElementById('rd-mob-input-touch')?.addEventListener('click', function() {
            mobileTouchMode = 'direct';
            document.querySelectorAll('#rd-mobile-toolbar [data-mode]').forEach(function(b) {
                b.classList.toggle('active', b.dataset.mode === 'direct');
            });
            syncMobileTouchForActive();
        });

        document.getElementById('rd-mob-input-touchpad')?.addEventListener('click', function() {
            mobileTouchMode = 'touchpad';
            document.querySelectorAll('#rd-mobile-toolbar [data-mode]').forEach(function(b) {
                b.classList.toggle('active', b.dataset.mode === 'touchpad');
            });
            syncMobileTouchForActive();
        });

        document.getElementById('rd-mob-keyboard')?.addEventListener('click', function() {
            if (window.RdClientMobile) window.RdClientMobile.focusKeyboardBridge(kbBridge);
        });

        document.getElementById('rd-mob-special')?.addEventListener('click', function() {
            if (specialPanel) specialPanel.classList.toggle('open');
        });

        document.getElementById('rd-mob-cad')?.addEventListener('click', function() {
            withClient(function(c) { c.sendCtrlAltDel(); });
        });

        document.getElementById('rd-mob-fullscreen')?.addEventListener('click', function() {
            toggleViewerShellFullscreen();
        });

        specialPanel?.querySelectorAll('.rd-special-key-btn').forEach(function(btn) {
            btn.addEventListener('click', function() {
                var session = getActiveSession();
                if (!session || !session.client || !session.client.input) return;
                var input = session.client.input;
                var map = {
                    Meta: 'MetaLeft',
                    'Alt+Tab': 'Tab',
                    PrintScreen: 'PrintScreen',
                    Escape: 'Escape'
                };
                var code = map[btn.dataset.special];
                if (!code) return;
                var down = new KeyboardEvent('keydown', { code: code, bubbles: true, cancelable: true });
                if (btn.dataset.special === 'Alt+Tab') {
                    down = new KeyboardEvent('keydown', { code: 'Tab', altKey: true, bubbles: true, cancelable: true });
                }
                input._handleKeyDown(down);
                var up = new KeyboardEvent('keyup', { code: code, bubbles: true, cancelable: true });
                if (btn.dataset.special === 'Alt+Tab') {
                    up = new KeyboardEvent('keyup', { code: 'Tab', altKey: true, bubbles: true, cancelable: true });
                }
                input._handleKeyUp(up);
                specialPanel.classList.remove('open');
            });
        });

        if (kbBridge) {
            kbBridge.addEventListener('keydown', function(e) {
                var session = getActiveSession();
                if (!session || !session.client || !session.client.input) return;
                session.client.input._handleKeyDown(e);
            });
            kbBridge.addEventListener('keyup', function(e) {
                var session = getActiveSession();
                if (!session || !session.client || !session.client.input) return;
                session.client.input._handleKeyUp(e);
            });
        }

        if (window.RdClientMobile) {
            window.RdClientMobile.initVisualViewport(resizeViewerForViewport);
        }
    }

    var viewerInitialized = false;
    var mobileBindingsDone = false;

    function consumePendingViewerSessions() {
        if (isGuestAccessMode()) return [];
        try {
            const operatorKey = window.BetterDesk && window.BetterDesk.user
                ? (window.BetterDesk.user.id || window.BetterDesk.user.username || 'current')
                : 'current';
            const key = 'betterdesk.remote.pendingSessions.' +
                encodeURIComponent(String(operatorKey));
            const pending = JSON.parse(window.localStorage.getItem(key) || '[]');
            window.localStorage.removeItem(key);
            if (!Array.isArray(pending)) return [];
            return pending.filter(function (item) {
                return item && /^[A-Za-z0-9_-]+$/.test(String(item.deviceId || ''))
                    && Date.now() - Number(item.queuedAt || 0) < 300000;
            });
        } catch (_) {
            return [];
        }
    }

    function startViewerInit() {
        if (viewerInitialized) return;
        viewerInitialized = true;

        applyTransportCapabilities();
        if (!mobileBindingsDone) {
            initMobileViewerBindings();
            mobileBindingsDone = true;
        }

        const deviceId = window.__initialDeviceId;
        const deviceName = window.__initialDeviceName || '';
        const panelPref = new URLSearchParams(window.location.search).get('panel');
        if (panelPref === 'files') {
            window.__openFilePanelOnConnect = true;
        }
        if (deviceId) {
            createSession(deviceId, deviceName);
        }

        // Support opening additional sessions via URL hash: #add=DEVICE_ID
        if (window.location.hash && !isGuestAccessMode()) {
            const match = window.location.hash.match(/add=([A-Za-z0-9_-]+)/);
            if (match && match[1] && match[1] !== deviceId) {
                createSession(match[1], '');
            }
        }

        consumePendingViewerSessions().forEach(function (item) {
            createSession(String(item.deviceId), item.deviceName || '');
        });

        // ---- BroadcastChannel for cross-tab session adding ----
        // Devices page can send {type:'add-session', deviceId, deviceName}
        // to add a new tab here without opening a new browser tab.
        try {
            const bc = new BroadcastChannel('betterdesk-remote');
            bc.onmessage = (ev) => {
                const msg = ev.data;
                if (!msg || typeof msg !== 'object') return;
                if (msg.type === 'add-sessions' && Array.isArray(msg.sessions)) {
                    const accepted = [];
                    msg.sessions.forEach(function (item) {
                        if (!item || !item.deviceId) return;
                        const id = String(item.deviceId);
                        if (!/^[A-Za-z0-9_-]+$/.test(id) || !isPeerAllowedForGuest(id)) return;
                        createSession(id, item.deviceName || '');
                        accepted.push(id);
                    });
                    bc.postMessage({ type: 'session-added', deviceIds: accepted });
                    if (accepted.length) window.focus();
                } else if (msg.type === 'add-session' && msg.deviceId) {
                    // Validate deviceId format (alphanumeric, hyphens, underscores)
                    if (!/^[A-Za-z0-9_-]+$/.test(msg.deviceId)) return;
                    if (!isPeerAllowedForGuest(msg.deviceId)) return;
                    createSession(msg.deviceId, msg.deviceName || '');
                    // Acknowledge so the sender knows we handled it
                    bc.postMessage({ type: 'session-added', deviceId: msg.deviceId });
                    // Bring this window to front
                    window.focus();
                } else if (msg.type === 'ping') {
                    bc.postMessage({ type: 'pong' });
                }
            };
        } catch (_) {
            // BroadcastChannel not supported — cross-tab disabled
        }
    }

    function bootViewer() {
        installLifecycleHandlers();
        if (window.RdClientMobile && window.RdClientMobile.watchPhoneGate) {
            window.RdClientMobile.watchPhoneGate(startViewerInit);
        } else {
            startViewerInit();
        }
    }

    // ── Tab / window lifecycle: auto-disconnect on tab close ─────────────
    //
    // Without this hook the remote peer keeps streaming video/audio until
    // the relay notices the WebSocket is gone (seconds, sometimes longer
    // when the OS pauses the page). An explicit `pagehide` / `beforeunload`
    // triggers a clean `disconnect()` on every active session so the peer
    // tears down immediately — saves bandwidth and CPU on the remote end.
    function installLifecycleHandlers() {
        const teardown = (event) => {
            // Mobile browsers can place the viewer in the back-forward cache.
            // Preserve the live session while the page is restorable; unload
            // and navigation events still perform the normal cleanup.
            if (event && event.persisted) return;
            for (const session of sessions.values()) {
                try {
                    if (session.client) session.client.disconnect();
                } catch { /* ignore */ }
                if (session.mediaRecorder && session.mediaRecorder.state === 'recording') {
                    try { session.mediaRecorder.stop(); } catch { /* ignore */ }
                }
            }
        };
        // pagehide fires on tab close, navigation, and bfcache eviction —
        // the most reliable modern hook.
        window.addEventListener('pagehide', teardown, { capture: true });
        // Keep the legacy fallback only where pagehide is unavailable;
        // beforeunload listeners can prevent mobile bfcache restoration.
        if (!('onpagehide' in window)) {
            window.addEventListener('beforeunload', teardown, { capture: true });
        }
    }

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', bootViewer);
    } else {
        bootViewer();
    }
})();
