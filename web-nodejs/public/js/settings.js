/**
 * BetterDesk Console - Settings Page
 */

(function() {
    'use strict';

    let _ldapWasEnabled = false;
    let _oidcWasEnabled = false;
    let _smtpWasConfigured = false;
    let _emailSignInPolicy = null;
    let _restartPending = null;
    let _restartPollTimer = null;
    let _restartPollAttempts = 0;
    let _connectionModeSnapshot = null;
    let _connectionModeWritable = false;
    
    document.addEventListener('DOMContentLoaded', init);
    
    function init() {
        initTabs();
        initRestartCoordinator();
        initSettingsSearch();
        initPasswordForm();
        initTotpSection();
        initBrandingSection();

        // Only init server-config sections when their admin panels are rendered.
        if (document.getElementById('auth-panel-enrollment')) {
            initEnrollmentSection();
            initClientSessionsSection();
            initLdapSection();
            initOidcSection();
        }
        if (document.getElementById('tab-backup') && document.getElementById('tab-backup').style.display !== 'none') {
            initBackupSection();
        }
        if (document.getElementById('update-check-btn')) {
            initUpdateSection();
        }
        if (document.getElementById('tab-advanced') && document.getElementById('tab-advanced').style.display !== 'none') {
            initAdvancedSection();
        }
        if (document.getElementById('tab-email') && document.getElementById('tab-email').style.display !== 'none') {
            initEmailSection();
        }
        if (document.getElementById('tab-time') && document.getElementById('tab-time').style.display !== 'none') {
            initTimeSettingsTab();
        }

        loadAuditLog();
        initMeshSettingsSection();
        initDeviceScopeSection();
        initAvailabilityHistorySection();
        initConnectionModeSection();
        initPublicEndpointsSection();
        initAuthSubnav();
        
        // Refresh handler
        window.addEventListener('app:refresh', loadAuditLog);
    }

    // ==================== Settings UI helpers ====================

    const _settingsSaveTimers = {};

    function restartLabelList(pending) {
        return (pending?.changes || [])
            .map((change) => `<li>${Utils.escapeHtml(change.label || change.key || '')}</li>`)
            .join('');
    }

    function restartModalContent(message, pending, progress = '') {
        return `
            <div class="settings-restart-modal">
                <p>${Utils.escapeHtml(message)}</p>
                ${pending?.changes?.length ? `<ul class="update-wizard-error-list">${restartLabelList(pending)}</ul>` : ''}
                <p id="settings-restart-modal-status" class="text-muted">${Utils.escapeHtml(progress)}</p>
            </div>
        `;
    }

    function showRestartPrompt(pending) {
        if (!pending || !pending.id || pending.phase !== 'pending') return;
        _restartPending = pending;
        if (!window.Modal) return;
        Modal.show({
            title: tSettings('restart_required_title', 'Restart required'),
            content: restartModalContent(
                tSettings('restart_required_message', 'The saved settings require a BetterDesk service restart. Cancel to restore the previous values, or restart now.'),
                pending,
                tSettings('restart_required_waiting', 'Waiting for your confirmation.')
            ),
            closable: false,
            size: 'medium',
            buttons: [
                {
                    label: tSettings('restart_cancel', 'Cancel and restore'),
                    class: 'btn-secondary',
                    icon: 'undo',
                    onClick: cancelPendingRestart
                },
                {
                    label: tSettings('restart_confirm', 'Restart services'),
                    class: 'btn-danger',
                    icon: 'restart_alt',
                    onClick: confirmPendingRestart
                }
            ]
        });
    }

    function setRestartModalStatus(text) {
        const el = document.getElementById('settings-restart-modal-status');
        if (el) el.textContent = text;
    }

    function showRestartProgress(pending, text) {
        _restartPending = pending;
        if (window.Modal) Modal.close();
        Modal.show({
            title: tSettings('restart_progress_title', 'Restarting BetterDesk'),
            content: restartModalContent(
                tSettings('restart_progress_message', 'The BetterDesk services are restarting. Keep this page open.'),
                pending,
                text
            ),
            closable: false,
            size: 'medium'
        });
    }

    function showRestartReady(pending) {
        if (window.Modal) Modal.close();
        Modal.show({
            title: tSettings('restart_ready_title', 'BetterDesk is ready'),
            content: restartModalContent(
                tSettings('restart_ready_message', 'The BetterDesk services have restarted successfully. Continue to the login page to start a fresh session.'),
                pending,
                tSettings('restart_ready_status', 'Restart completed.')
            ),
            closable: false,
            size: 'medium',
            buttons: [{
                label: tSettings('restart_ready_button', 'Ready — go to login'),
                class: 'btn-primary',
                icon: 'login',
                onClick: completeRestartAndLogin
            }]
        });
    }

    function showRestartFailure(pending, message) {
        _restartPending = { ...pending, phase: 'failed' };
        if (window.Modal) Modal.close();
        Modal.show({
            title: tSettings('restart_failed_title', 'Restart needs attention'),
            content: restartModalContent(
                tSettings('restart_failed_message', 'BetterDesk could not complete the service restart. The saved values were kept so you can retry after checking the service permissions.'),
                pending,
                message || tSettings('restart_failed_status', 'Restart failed.')
            ),
            closable: true,
            size: 'medium',
            buttons: [{
                label: tSettings('restart_retry', 'Retry restart'),
                class: 'btn-danger',
                icon: 'replay',
                onClick: confirmPendingRestart
            }, {
                label: tSettings('restart_ready_button', 'Continue'),
                class: 'btn-secondary',
                icon: 'check',
                onClick: dismissFailedRestart
            }]
        });
    }

    async function dismissFailedRestart() {
        const pending = _restartPending;
        if (!pending?.id) return;
        try {
            await Utils.api('/api/settings/restart/complete', {
                method: 'POST',
                body: { id: pending.id }
            });
            _restartPending = null;
            Modal.close();
            Notifications.warning(tSettings(
                'restart_failed_message',
                'The saved values were kept. Service restart is still required outside the panel.'
            ));
        } catch (err) {
            Notifications.error(err.message || tSettings(
                'restart_failed_status',
                'Restart failed.'
            ));
        }
    }

    async function cancelPendingRestart() {
        const pending = _restartPending;
        if (!pending?.id) return;
        try {
            await Utils.api('/api/settings/restart/cancel', {
                method: 'POST',
                body: { id: pending.id }
            });
            _restartPending = null;
            Modal.close();
            Notifications.success(tSettings('restart_canceled', 'Changes were canceled and the previous values were restored.'));
            await loadConnectionMode();
            if (typeof loadAdvancedFile === 'function' && advancedState?.activeId) {
                await loadAdvancedFile(advancedState.activeId, true);
            }
        } catch (err) {
            Notifications.error(err.message || tSettings('restart_rollback_failed', 'Could not restore the previous values.'));
        }
    }

    async function confirmPendingRestart() {
        const pending = _restartPending;
        if (!pending?.id) return;
        try {
            const result = await Utils.api('/api/settings/restart/confirm', {
                method: 'POST',
                body: { id: pending.id }
            });
            if (result?.phase === 'failed' || result?.failed) {
                showRestartFailure(pending, result.error);
                return;
            }
            window.BetterDesk = window.BetterDesk || {};
            window.BetterDesk.consoleRestarting = true;
            showRestartProgress(pending, tSettings('restart_phase_stopping', 'Stopping and starting the BetterDesk services…'));
            startRestartPolling(pending.id, result.token);
        } catch (err) {
            showRestartFailure(pending, err.message);
        }
    }

    async function completeRestartAndLogin() {
        const pending = _restartPending;
        if (typeof window.BetterDeskRestart?.completeAndLogin === 'function') {
            await window.BetterDeskRestart.completeAndLogin(pending?.id);
            return;
        }
        try {
            if (pending?.id) {
                await Utils.api('/api/settings/restart/complete', {
                    method: 'POST',
                    body: { id: pending.id }
                });
            }
        } catch (_) {
            // A changed session secret can invalidate the old session; the
            // login redirect below is still the correct recovery path.
        }
        window.location.href = '/login';
    }

    function startRestartPolling(id, token) {
        clearInterval(_restartPollTimer);
        _restartPollAttempts = 0;
        _restartPollTimer = setInterval(async () => {
            _restartPollAttempts++;
            setRestartModalStatus(
                `${tSettings('restart_phase_checking', 'Checking service health…')} (${_restartPollAttempts}/90)`
            );
            try {
                const response = await fetch(
                    `/api/settings/restart-status?job=${encodeURIComponent(id)}&token=${encodeURIComponent(token)}&_=${Date.now()}`,
                    { credentials: 'same-origin', cache: 'no-store', headers: { 'Cache-Control': 'no-cache' } }
                );
                const body = await response.json().catch(() => null);
                const status = body?.data || body || {};
                if (status.ready === true || status.phase === 'ready') {
                    clearInterval(_restartPollTimer);
                    _restartPollTimer = null;
                    window.BetterDesk.consoleRestarting = false;
                    showRestartReady(_restartPending);
                    return;
                }
                if (status.phase === 'failed') {
                    clearInterval(_restartPollTimer);
                    _restartPollTimer = null;
                    window.BetterDesk.consoleRestarting = false;
                    showRestartFailure(_restartPending, status.error);
                    return;
                }
            } catch (_) {
                // The console is expected to be unreachable while it restarts.
            }
            if (_restartPollAttempts >= 90) {
                clearInterval(_restartPollTimer);
                _restartPollTimer = null;
                window.BetterDesk.consoleRestarting = false;
                showRestartFailure(_restartPending, tSettings('restart_timeout', 'The restart did not become ready within the expected time.'));
            }
        }, 2000);
    }

    async function initRestartCoordinator() {
        window.addEventListener('beforeunload', (event) => {
            if (_restartPending || isRestartSensitiveDirty()) {
                event.preventDefault();
                event.returnValue = '';
            }
        });
        try {
            const pending = await Utils.api('/api/settings/restart/pending');
            if (pending) {
                _restartPending = pending;
                if (pending.phase === 'pending') showRestartPrompt(pending);
            }
        } catch (_) {
            // Optional helper; normal settings loading should continue.
        }
    }

    function tSettings(key, fallback) {
        const val = _('settings.' + key);
        if (!val || val === 'settings.' + key) return fallback || key;
        return val;
    }

    async function settingsConfirmCritical(options) {
        if (window.Modal && typeof Modal.confirm === 'function') {
            return Modal.confirm({
                title: options.title || _('common.confirm'),
                message: options.message || '',
                confirmLabel: options.confirmLabel || _('actions.confirm'),
                cancelLabel: options.cancelLabel,
                confirmIcon: options.icon || 'warning',
                danger: options.danger
            });
        }
        return false;
    }

    function scheduleSettingsSave(key, saveFn, debounceMs = 400) {
        clearTimeout(_settingsSaveTimers[key]);
        _settingsSaveTimers[key] = setTimeout(() => {
            saveFn().catch((err) => {
                console.error('Settings save failed:', err);
            });
        }, debounceMs);
    }

    async function applyWithConfirm({ previousValue, newValue, setUiValue, confirmOptions, save }) {
        if (!(await settingsConfirmCritical(confirmOptions))) {
            if (setUiValue) setUiValue(previousValue);
            return false;
        }
        try {
            await save(newValue);
            return true;
        } catch (err) {
            if (setUiValue) setUiValue(previousValue);
            throw err;
        }
    }

    function initAuthSubnav() {
        const subtabs = document.querySelectorAll('.settings-auth-subtab');
        const panels = document.querySelectorAll('.settings-auth-panel');
        if (!subtabs.length) return;

        subtabs.forEach((tab) => {
            tab.addEventListener('click', () => {
                const panelId = tab.dataset.authPanel;
                if (!panelId) return;

                subtabs.forEach((t) => {
                    t.classList.remove('active');
                    t.setAttribute('aria-selected', 'false');
                });
                tab.classList.add('active');
                tab.setAttribute('aria-selected', 'true');

                panels.forEach((panel) => {
                    const isActive = panel.id === 'auth-panel-' + panelId;
                    panel.classList.toggle('active', isActive);
                    panel.hidden = !isActive;
                });

                applySettingsSearchFilter();
            });
        });
    }
    
    // ==================== Tab Navigation ====================
    
    const SETTINGS_TAB_PANELS = {
        general: ['general'],
        auth: ['auth'],
        email: ['email'],
        updates: ['updates', 'backup'],
        branding: ['branding'],
        advanced: ['advanced', 'time']
    };

    function settingsTabs() {
        return Array.from(document.querySelectorAll('.settings-shell-nav .ui-tab'));
    }

    function activateSettingsPanels(tabName) {
        const ids = SETTINGS_TAB_PANELS[tabName] || [tabName];
        document.querySelectorAll('.settings-tab-content').forEach((panel) => {
            panel.classList.toggle('active', ids.includes(panel.id.replace(/^tab-/, '')));
        });
    }

    function initTabs() {
        const tabs = settingsTabs();
        tabs.forEach(tab => {
            tab.addEventListener('click', async (event) => {
                if (!(await canNavigateAwayFromRestartSettings())) {
                    event.preventDefault();
                    return;
                }
                tabs.forEach(t => {
                    t.classList.remove('active', 'is-active');
                    t.setAttribute('aria-selected', 'false');
                });

                tab.classList.add('active', 'is-active');
                tab.setAttribute('aria-selected', 'true');
                activateSettingsPanels(tab.dataset.tab);
                window.history.replaceState(null, '', '#' + tab.dataset.tab);
                if (typeof tab.scrollIntoView === 'function') {
                    tab.scrollIntoView({ inline: 'nearest', block: 'nearest' });
                }
                applySettingsSearchFilter();
                onSettingsTabChanged(tab.dataset.tab);
            });
        });

        // Deep links: ?tab=<name> and legacy #hash names map to one of the six tabs.
        const requestedTab = new URLSearchParams(window.location.search).get('tab') || '';
        const rawHash = window.location.hash.replace(/^#/, '');
        const sectionHashes = new Set(['public-endpoints', 'public-endpoints-section']);
        const aliases = { server: 'general', security: 'auth', backup: 'updates', time: 'advanced' };
        const known = new Set(['general', 'branding', 'backup', 'updates', 'auth', 'advanced', 'email', 'time', 'server', 'security']);
        const hash = requestedTab || (sectionHashes.has(rawHash) ? 'general' : rawHash);
        if (known.has(hash)) {
            const tabName = aliases[hash] || hash;
            const tab = tabs.find(t => t.dataset.tab === tabName);
            if (tab) {
                tab.click();
                if (requestedTab && !sectionHashes.has(rawHash)) {
                    window.history.replaceState(null, '', window.location.pathname + '#' + tab.dataset.tab);
                }
            }
        }
        if (sectionHashes.has(rawHash)) {
            const section = document.getElementById('public-endpoints-section');
            if (section && typeof section.scrollIntoView === 'function') {
                setTimeout(() => section.scrollIntoView({ behavior: 'smooth', block: 'start' }), 80);
            }
        }
    }

    function isRestartSensitiveDirty() {
        if (_connectionModeSnapshot) {
            const current = getConnectionModePayload();
            if (JSON.stringify(current) !== JSON.stringify(_connectionModeSnapshot)) return true;
        }
        return !!advancedState?.dirty;
    }

    async function canNavigateAwayFromRestartSettings() {
        if (_restartPending?.phase === 'pending') {
            showRestartPrompt(_restartPending);
            return false;
        }
        if (_restartPending?.phase === 'failed') {
            showRestartFailure(_restartPending, _restartPending.error);
            return false;
        }
        if (!isRestartSensitiveDirty()) return true;

        const save = await settingsConfirmCritical({
            title: tSettings('confirm.restart_tab_title', 'Unsaved restart-required changes'),
            message: tSettings('confirm.restart_tab_message', 'This section has changes that need a service restart. Save them before leaving this tab?'),
            confirmLabel: tSettings('confirm.restart_tab_save', 'Save changes'),
            cancelLabel: tSettings('confirm.restart_tab_stay', 'Stay here'),
            icon: 'save'
        });
        if (!save) return false;
        if (advancedState?.dirty) {
            await saveAdvancedFile();
        } else {
            await saveConnectionMode();
        }
        return false;
    }

    function onSettingsTabChanged(tabName) {
        if (tabName === 'time' || tabName === 'advanced') {
            loadTimeSettingsTab();
        }
    }

    // ==================== Time / NTP / billing timezone ====================

    let _timeClockDockerMode = false;
    let _timeCommonZones = [];

    function fillTimezoneSelect(selected, common) {
        const select = document.getElementById('time-billing-timezone');
        if (!select) return;
        const zones = Array.from(new Set([...(common || []), selected, 'UTC', 'Europe/Warsaw'].filter(Boolean))).sort();
        select.innerHTML = zones.map((z) =>
            `<option value="${Utils.escapeHtml(z)}"${z === selected ? ' selected' : ''}>${Utils.escapeHtml(z)}</option>`
        ).join('');
        const custom = document.getElementById('time-billing-timezone-custom');
        if (custom && selected && !zones.includes(selected)) {
            custom.value = selected;
        }
    }

    async function loadTimeSettingsTab() {
        if (!document.getElementById('tab-time')) return;
        try {
            const detect = await Utils.api('/api/panel/billing/clock/detect-timezone');
            _timeCommonZones = detect.common || [];
        } catch (_) {
            _timeCommonZones = ['UTC', 'Europe/Warsaw'];
        }
        try {
            const data = await Utils.api('/api/panel/billing/clock/settings');
            _timeClockDockerMode = data.dockerMode === true;
            const settings = data.settings || {};
            fillTimezoneSelect(settings.billing_timezone || 'UTC', _timeCommonZones);
            const serversEl = document.getElementById('time-clock-ntp-servers');
            const skewEl = document.getElementById('time-clock-max-skew');
            const requireEl = document.getElementById('time-clock-require-sync');
            const trustEl = document.getElementById('time-clock-trust-os');
            if (serversEl) serversEl.value = settings.ntp_servers || '';
            if (skewEl) skewEl.value = settings.max_skew_ms || 2000;
            if (requireEl) requireEl.checked = settings.require_synced_clock !== false;
            if (trustEl) trustEl.checked = settings.trust_os_ntp !== false;
        } catch (e) {
            console.warn('[settings] clock settings', e);
        }
        await refreshTimeSyncStatus();
    }

    function tClock(key, fallback) {
        const full = 'commercialization.clock.' + key;
        const val = _(full);
        if (!val || val === full) return fallback || key;
        return val;
    }

    async function refreshTimeSyncStatus() {
        const badge = document.getElementById('time-clock-badge');
        const detail = document.getElementById('time-clock-detail');
        const badgeIcon = document.getElementById('time-clock-badge-icon');
        try {
            const st = await Utils.api('/api/panel/billing/timesync/status');
            const offsetEl = document.getElementById('time-clock-offset');
            const ntpServerEl = document.getElementById('time-clock-ntp-server');
            const osSyncEl = document.getElementById('time-clock-os-sync');
            const lastErrorEl = document.getElementById('time-clock-last-error');
            const synced = !!st.synced;
            if (detail) {
                detail.textContent = synced
                    ? tClock('synced_detail', 'Clock synchronized for billing')
                    : tClock('unsynced', 'Server clock is not synchronized — billable sessions may be blocked');
            }
            if (badge) badge.dataset.state = synced ? 'ok' : 'warn';
            if (badgeIcon) badgeIcon.textContent = synced ? 'check_circle' : 'warning';
            if (offsetEl) offsetEl.textContent = st.offset_ms != null ? `${st.offset_ms} ms` : '—';
            if (ntpServerEl) ntpServerEl.textContent = st.ntp_server || '—';
            if (osSyncEl) {
                if (st.os_clock_synced === true) osSyncEl.textContent = tClock('os_yes', 'Yes');
                else if (st.os_clock_synced === false) osSyncEl.textContent = tClock('os_no', 'No');
                else osSyncEl.textContent = '—';
            }
            if (lastErrorEl) lastErrorEl.textContent = st.last_error || '—';
        } catch (e) {
            console.warn('[settings] timesync status', e);
            if (detail) detail.textContent = e.message || tClock('unsynced', 'Server clock is not synchronized');
            if (badge) badge.dataset.state = 'error';
            if (badgeIcon) badgeIcon.textContent = 'error';
        }
    }

    function resolveSelectedTimezone() {
        const custom = (document.getElementById('time-billing-timezone-custom')?.value || '').trim();
        if (custom) return custom;
        return document.getElementById('time-billing-timezone')?.value || 'UTC';
    }

    function collectTimeClockPayload() {
        return {
            ntp_servers: document.getElementById('time-clock-ntp-servers')?.value || '',
            max_skew_ms: Number(document.getElementById('time-clock-max-skew')?.value || 2000),
            require_synced_clock: document.getElementById('time-clock-require-sync')?.checked !== false,
            trust_os_ntp: document.getElementById('time-clock-trust-os')?.checked !== false,
            billing_timezone: resolveSelectedTimezone()
        };
    }

    async function saveTimeClockSettings() {
        if (!_timeClockDockerMode) {
            const ok = await settingsConfirmCritical({
                title: tSettings('time.save_title', 'Save time settings'),
                message: tClock(
                    'save_restart',
                    'Save NTP settings and restart the BetterDesk Go server? Active sessions may disconnect briefly.'
                ),
                confirmLabel: tSettings('time.save', 'Save'),
                icon: 'schedule'
            });
            if (!ok) return;
        }

        const saveBtns = [
            document.getElementById('time-save-clock-settings-btn'),
            document.getElementById('time-save-timezone-btn')
        ].filter(Boolean);
        saveBtns.forEach((btn) => { btn.disabled = true; });

        try {
            const result = await Utils.api('/api/panel/billing/clock/settings', {
                method: 'PUT',
                body: collectTimeClockPayload()
            });
            if (result.dockerMode) _timeClockDockerMode = true;
            if (result.settings) {
                fillTimezoneSelect(result.settings.billing_timezone || resolveSelectedTimezone(), _timeCommonZones);
                const custom = document.getElementById('time-billing-timezone-custom');
                if (custom && result.settings.billing_timezone) {
                    const zones = Array.from(document.getElementById('time-billing-timezone')?.options || [])
                        .map((o) => o.value);
                    custom.value = zones.includes(result.settings.billing_timezone)
                        ? ''
                        : result.settings.billing_timezone;
                }
                const serversEl = document.getElementById('time-clock-ntp-servers');
                const skewEl = document.getElementById('time-clock-max-skew');
                const requireEl = document.getElementById('time-clock-require-sync');
                const trustEl = document.getElementById('time-clock-trust-os');
                if (serversEl) serversEl.value = result.settings.ntp_servers || '';
                if (skewEl) skewEl.value = result.settings.max_skew_ms || 2000;
                if (requireEl) requireEl.checked = result.settings.require_synced_clock !== false;
                if (trustEl) trustEl.checked = result.settings.trust_os_ntp !== false;
            }
            if (result.restartRequired && typeof showRestartPrompt === 'function') {
                showRestartPrompt(result.restartRequired);
            } else {
                Notifications.success(
                    result.dockerMode
                        ? tClock('saved_hot_reload', 'Clock settings saved.')
                        : tSettings('time.saved', 'Time settings saved.')
                );
            }
            await refreshTimeSyncStatus();
        } catch (e) {
            Notifications.error(e.message || 'Save failed');
        } finally {
            saveBtns.forEach((btn) => { btn.disabled = false; });
        }
    }

    function initTimeSettingsTab() {
        if (!document.getElementById('tab-time')) return;

        document.getElementById('time-detect-timezone-btn')?.addEventListener('click', async () => {
            try {
                const data = await Utils.api('/api/panel/billing/clock/detect-timezone');
                const tz = data.timezone || 'UTC';
                fillTimezoneSelect(tz, data.common || _timeCommonZones);
                const custom = document.getElementById('time-billing-timezone-custom');
                if (custom) custom.value = '';
                Notifications.success(tSettings('time.detected', 'Detected timezone: {tz}').replace('{tz}', tz));
            } catch (e) {
                Notifications.error(e.message || 'Failed to detect timezone');
            }
        });

        document.getElementById('time-timesync-check-btn')?.addEventListener('click', async () => {
            const btn = document.getElementById('time-timesync-check-btn');
            if (btn) btn.disabled = true;
            try {
                await Utils.api('/api/panel/billing/timesync/check', { method: 'POST' });
                Notifications.success(tClock('checked', 'Clock check completed'));
                await refreshTimeSyncStatus();
            } catch (e) {
                Notifications.error(e.message || 'Clock check failed');
            } finally {
                if (btn) btn.disabled = false;
            }
        });

        document.getElementById('time-save-timezone-btn')?.addEventListener('click', () => {
            saveTimeClockSettings();
        });

        document.getElementById('time-clock-settings-form')?.addEventListener('submit', (e) => {
            e.preventDefault();
            saveTimeClockSettings();
        });
    }

    function initSettingsSearch() {
        const input = document.getElementById('settings-search-input');
        const clear = document.getElementById('settings-search-clear');
        if (!input) return;
        input.addEventListener('input', applySettingsSearchFilter);
        clear?.addEventListener('click', () => {
            input.value = '';
            applySettingsSearchFilter();
            input.focus();
        });
    }

    function applySettingsSearchFilter() {
        const input = document.getElementById('settings-search-input');
        const clear = document.getElementById('settings-search-clear');
        const status = document.getElementById('settings-search-status');
        const query = (input?.value || '').trim().toLowerCase();
        if (clear) clear.hidden = !query;

        const activeTabs = Array.from(document.querySelectorAll('.settings-tab-content.active'));
        if (!activeTabs.length) return;

        // Topics are settings pages in their own right: when the typed words
        // match a topic name and nothing here, say which topic has it.
        const tabs = Array.from(document.querySelectorAll('.settings-shell-nav .ui-tab'));
        const otherTopic = query ? tabs.find(tab => {
            if (tab.classList.contains('active')) return false;
            return (tab.textContent || '').toLowerCase().includes(query);
        }) : null;

        const panels = activeTabs.flatMap(tc => Array.from(tc.querySelectorAll('.settings-panel, .settings-auth-panel.active .settings-panel')));
        let visible = 0;
        panels.forEach(panel => {
            if (!query) {
                panel.hidden = false;
                visible++;
                return;
            }
            const haystack = panel.textContent.toLowerCase();
            const match = haystack.includes(query);
            panel.hidden = !match;
            if (match) visible++;
        });

        if (status) {
            if (query && !visible && otherTopic) {
                status.textContent = tSettings('ui.search_topic', '{topic} is a separate topic')
                    .replace('{topic}', (otherTopic.textContent || '').trim());
                status.hidden = false;
            } else if (query) {
                const tpl = tSettings('ui.search_results', '{count} matching sections');
                status.textContent = tpl.replace('{count}', String(visible));
                status.hidden = false;
            } else {
                status.textContent = '';
                status.hidden = true;
            }
        }
    }
    
    /**
     * Initialize password change form
     */
    function initPasswordForm() {
        const form = document.getElementById('password-form');
        const newPassword = document.getElementById('new-password');
        
        if (!form) return;
        
        // Real-time password validation
        newPassword?.addEventListener('input', () => {
            validatePassword(newPassword.value);
        });
        
        // Form submission
        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            
            const currentPassword = document.getElementById('current-password').value;
            const newPass = document.getElementById('new-password').value;
            const confirmPass = document.getElementById('confirm-password').value;
            
            // Validation
            if (!currentPassword || !newPass || !confirmPass) {
                Notifications.error(_('settings.fill_all_fields'));
                return;
            }
            
            if (newPass !== confirmPass) {
                Notifications.error(_('settings.passwords_not_match'));
                return;
            }
            
            if (!validatePassword(newPass)) {
                Notifications.error(_('settings.password_requirements_not_met'));
                return;
            }
            
            try {
                await Utils.api('/api/auth/password', {
                    method: 'POST',
                    body: {
                        currentPassword: currentPassword,
                        newPassword: newPass,
                        confirmPassword: confirmPass
                    }
                });
                
                Notifications.success(_('settings.password_changed'));
                form.reset();
                
                // Reset validation indicators
                document.querySelectorAll('.password-requirements li').forEach(li => {
                    li.classList.remove('valid');
                });
                
            } catch (error) {
                Notifications.error(error.message || _('errors.password_change_failed'));
            }
        });
    }
    
    /**
     * Validate password and update UI indicators
     */
    function validatePassword(password) {
        const requirements = {
            'req-length': password.length >= 8,
            'req-uppercase': /[A-Z]/.test(password),
            'req-lowercase': /[a-z]/.test(password),
            'req-number': /[0-9]/.test(password)
        };
        
        let allMet = true;
        
        for (const [id, met] of Object.entries(requirements)) {
            const el = document.getElementById(id);
            if (el) {
                el.classList.toggle('valid', met);
            }
            if (!met) allMet = false;
        }
        
        return allMet;
    }
    
    /**
     * Load audit log
     */
    async function loadAuditLog() {
        const tbody = document.getElementById('audit-log-body');
        if (!tbody) return;
        
        try {
            const logs = await Utils.api('/api/settings/audit');
            
            if (!logs || logs.length === 0) {
                tbody.innerHTML = `<tr><td colspan="4" class="text-center text-muted">${_('settings.no_audit_logs')}</td></tr>`;
                return;
            }
            
            tbody.innerHTML = logs.map(log => {
                var actionLabel = Utils.formatAuditAction(log.action);
                var actionClass = String(log.action || '').replace(/[^a-z0-9_-]/gi, '');
                var detailsText = Utils.formatAuditDetails
                    ? Utils.formatAuditDetails(log.action, log.details, { ip: log.ip_address })
                    : (log.details || '-');
                return `
                <tr>
                    <td>${Utils.formatDate(log.created_at)}</td>
                    <td>${Utils.escapeHtml(log.username || '-')}</td>
                    <td><span class="audit-action ${actionClass}">${Utils.escapeHtml(actionLabel)}</span></td>
                    <td>${Utils.escapeHtml(detailsText || '-')}</td>
                </tr>
            `;
            }).join('');
            
        } catch (error) {
            tbody.innerHTML = `<tr><td colspan="4" class="text-center text-danger">${_('errors.load_audit_failed')}</td></tr>`;
        }
    }
    
    // ==================== Device scope default ====================

    function initDeviceScopeSection() {
        const form = document.getElementById('device-scope-form');
        if (!form) return;

        const warningEl = document.getElementById('device-scope-warning');
        let savedMode = 'open';

        function updateWarning() {
            const restricted = document.getElementById('device-scope-restricted')?.checked;
            if (warningEl) warningEl.hidden = !restricted;
        }

        async function loadDeviceScopeSetting() {
            try {
                const data = await Utils.api('/api/settings/device-scope');
                const mode = data.mode === 'restricted' ? 'restricted' : 'open';
                savedMode = mode;
                const openEl = document.getElementById('device-scope-open');
                const restrictedEl = document.getElementById('device-scope-restricted');
                if (openEl) openEl.checked = mode === 'open';
                if (restrictedEl) restrictedEl.checked = mode === 'restricted';
                updateWarning();
            } catch (err) {
                console.error('Failed to load device scope setting:', err);
            }
        }

        form.querySelectorAll('input[name="device_scope_mode"]').forEach(input => {
            input.addEventListener('change', updateWarning);
        });

        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            const selected = form.querySelector('input[name="device_scope_mode"]:checked');
            const mode = selected ? selected.value : 'open';
            const restricted = mode === 'restricted';
            const modeChanged = mode !== savedMode;

            const confirmed = await settingsConfirmCritical({
                title: _('settings.device_scope_confirm_title'),
                message: restricted
                    ? _('settings.device_scope_confirm_restricted')
                    : _('settings.device_scope_confirm_open'),
                confirmLabel: _('settings.device_scope_save'),
                icon: restricted ? 'warning' : 'visibility',
                danger: restricted
            });
            if (!confirmed) return;

            const submitBtn = form.querySelector('button[type="submit"]');
            if (submitBtn) submitBtn.disabled = true;
            try {
                await Utils.api('/api/settings/device-scope', {
                    method: 'POST',
                    body: { mode }
                });
                Notifications.success(_('settings.device_scope_saved'));
                updateWarning();
                await loadDeviceScopeSetting();

                // Optional restart only when the default actually changed.
                if (!modeChanged) return;
                const wantRestart = await settingsConfirmCritical({
                    title: _('settings.device_scope_restart_title'),
                    message: _('settings.device_scope_restart_message'),
                    confirmLabel: tSettings('restart_confirm', 'Restart services'),
                    cancelLabel: _('settings.device_scope_restart_later'),
                    icon: 'restart_alt',
                    danger: true
                });
                if (wantRestart) {
                    const pending = await Utils.api('/api/settings/device-scope/restart', {
                        method: 'POST'
                    });
                    if (pending?.id) {
                        _restartPending = pending;
                        await confirmPendingRestart();
                    }
                }
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            } finally {
                if (submitBtn) submitBtn.disabled = false;
            }
        });

        loadDeviceScopeSetting();
    }

    // ==================== Availability history (#455) ====================

    function initAvailabilityHistorySection() {
        const form = document.getElementById('availability-history-form');
        if (!form) return;

        const enabledEl = document.getElementById('availability-history-enabled');
        const retentionEl = document.getElementById('availability-history-retention');

        async function loadAvailabilityHistorySetting() {
            try {
                const data = await Utils.api('/api/settings/availability-history');
                if (enabledEl) enabledEl.checked = !!data.enabled;
                if (retentionEl) retentionEl.value = data.retention_days || 30;
            } catch (err) {
                console.error('Failed to load availability history setting:', err);
            }
        }

        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            const enabled = !!(enabledEl && enabledEl.checked);
            let retention = parseInt(retentionEl && retentionEl.value, 10);
            if (!Number.isFinite(retention) || retention < 1) retention = 30;
            try {
                await Utils.api('/api/settings/availability-history', {
                    method: 'POST',
                    body: { enabled, retention_days: retention }
                });
                Notifications.success(_('settings.availability_history_saved'));
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            }
        });

        loadAvailabilityHistorySetting();
    }

    // ==================== MeshCentral compatibility ====================

    function initMeshSettingsSection() {
        const panel = document.getElementById('mesh-settings-panel');
        if (!panel) return;

        const enabledEl = document.getElementById('mesh-status-enabled');
        const agentsEl = document.getElementById('mesh-agents-online');
        const serverIdEl = document.getElementById('mesh-server-id');
        const downloadBtn = document.getElementById('mesh-download-msh');
        const copyBtn = document.getElementById('mesh-copy-server-id');
        const nameInput = document.getElementById('mesh-msh-name');
        const certBanner = document.getElementById('mesh-cert-banner');
        const groupsList = document.getElementById('mesh-groups-list');
        const recordingsTable = document.getElementById('mesh-recordings-table');
        let meshGroups = [];

        async function loadMeshStatus() {
            try {
                const resp = await Utils.api('/api/mesh/status');
                const data = resp.data || resp;
                if (enabledEl) {
                    enabledEl.textContent = data.enabled
                        ? (tSettings('mesh.enabled_label', 'Enabled'))
                        : (tSettings('mesh.disabled_label', 'Disabled'));
                }
                if (agentsEl) agentsEl.textContent = String(data.agents_online != null ? data.agents_online : 0);
                if (serverIdEl && data.server_id) serverIdEl.textContent = data.server_id;
                if (certBanner) {
                    if (data.enabled && !data.cert_present) {
                        certBanner.textContent = tSettings('mesh.cert_missing', 'Agent-server certificate not found — backup after first agent connects.');
                        certBanner.classList.remove('hidden');
                    } else if (data.cert_present) {
                        certBanner.textContent = (tSettings('mesh.cert_ok', 'Certificate present')) + (data.cert_modified ? ' — ' + data.cert_modified : '');
                        certBanner.classList.remove('hidden', 'alert-warning');
                        certBanner.classList.add('alert-info');
                    } else {
                        certBanner.classList.add('hidden');
                    }
                }
            } catch {
                if (enabledEl) enabledEl.textContent = tSettings('mesh.disabled_label', 'Disabled');
            }
        }

        async function loadMeshGroups() {
            if (!groupsList) return;
            try {
                const resp = await Utils.api('/api/mesh/groups');
                const data = resp.data || resp;
                meshGroups = Array.isArray(data.groups) ? data.groups : [];
                groupsList.innerHTML = meshGroups.map((g, idx) => {
                    const meshId = g.mesh_id || '';
                    const meshIdLine = meshId
                        ? `<br><small>MeshID=<code>${Utils.escapeHtml(meshId)}</code></small>`
                        : '';
                    return `<div class="mesh-group-row" data-idx="${idx}"><code>${Utils.escapeHtml(g.id || '')}</code> — ${Utils.escapeHtml(g.name || '')}${meshIdLine}</div>`;
                }).join('') || '<p class="text-muted">' + tSettings('mesh.groups_empty', 'No mesh groups yet.') + '</p>';
            } catch {
                groupsList.innerHTML = '<p class="text-muted">' + tSettings('mesh.groups_load_error', 'Could not load groups.') + '</p>';
            }
        }

        async function loadMeshRecordings() {
            if (!recordingsTable) return;
            try {
                const resp = await Utils.api('/api/session/recordings');
                const data = resp.data || resp;
                const rows = Array.isArray(data.recordings) ? data.recordings : [];
                if (!rows.length) {
                    recordingsTable.innerHTML = '<p class="text-muted">' + tSettings('mesh.recordings_empty', 'No server recordings yet.') + '</p>';
                    return;
                }
                recordingsTable.innerHTML = '<table class="data-table"><thead><tr><th>Transport</th><th>Peer</th><th>Type</th><th>Size</th><th></th></tr></thead><tbody>' +
                    rows.map((r) => {
                        const dl = r.transport === 'mesh' && r.id
                            ? `<a class="btn btn-sm btn-secondary" href="/api/mesh/recordings/${encodeURIComponent(r.id)}">${tSettings('mesh.recording_download', 'Download')}</a>`
                            : '';
                        return `<tr><td>${Utils.escapeHtml(r.transport || '')}</td><td>${Utils.escapeHtml(r.peer_id || '')}</td><td>${Utils.escapeHtml(r.session_type || '')}</td><td>${r.size || 0}</td><td>${dl}</td></tr>`;
                    }).join('') + '</tbody></table>';
            } catch {
                recordingsTable.innerHTML = '<p class="text-muted">' + tSettings('mesh.recordings_load_error', 'Could not load recordings.') + '</p>';
            }
        }

        document.getElementById('mesh-group-add')?.addEventListener('click', () => {
            const id = document.getElementById('mesh-group-id')?.value.trim();
            const name = document.getElementById('mesh-group-name')?.value.trim();
            if (!id || !name) return;
            meshGroups.push({ id, name });
            const idInput = document.getElementById('mesh-group-id');
            const nameInputG = document.getElementById('mesh-group-name');
            if (idInput) idInput.value = '';
            if (nameInputG) nameInputG.value = '';
            if (groupsList) {
                groupsList.innerHTML = meshGroups.map((g) => {
                    const meshId = g.mesh_id || '';
                    const meshIdLine = meshId
                        ? `<br><small>MeshID=<code>${Utils.escapeHtml(meshId)}</code></small>`
                        : '';
                    return `<div class="mesh-group-row"><code>${Utils.escapeHtml(g.id)}</code> — ${Utils.escapeHtml(g.name)}${meshIdLine}</div>`;
                }).join('');
            }
        });

        document.getElementById('mesh-groups-save')?.addEventListener('click', async () => {
            try {
                await Utils.api('/api/mesh/groups', { method: 'POST', body: { groups: meshGroups } });
                Notifications.success(tSettings('mesh.groups_saved', 'Mesh groups saved'));
                loadMeshGroups();
            } catch (err) {
                Notifications.error(err.message || tSettings('mesh.groups_save_error', 'Save failed'));
            }
        });

        if (downloadBtn) {
            downloadBtn.addEventListener('click', () => {
                const name = encodeURIComponent((nameInput && nameInput.value.trim()) || 'BetterDesk Mesh');
                const group = meshGroups.find((g) => g.id === 'default') || meshGroups[0];
                const meshId = (group && group.mesh_id) ? String(group.mesh_id).trim() : '';
                let href = `/api/mesh/download.msh?name=${name}`;
                if (meshId) {
                    href += `&mesh_id=${encodeURIComponent(meshId)}`;
                }
                const meshServer = `wss://${window.location.host}/agent.ashx`;
                href += `&mesh_server=${encodeURIComponent(meshServer)}`;
                downloadBtn.href = href;
            });
        }

        copyBtn?.addEventListener('click', () => {
            const text = serverIdEl?.textContent || '';
            if (!text || text === '-') return;
            navigator.clipboard?.writeText(text).then(() => {
                Notifications.success(tSettings('mesh.copy_server_id_ok', 'Server ID copied'));
            }).catch(() => {});
        });

        loadMeshStatus();
        loadMeshGroups();
        loadMeshRecordings();
    }

    // ==================== Connection Mode (P2P / Relay) ====================

    function initConnectionModeSection() {
        const section = document.getElementById('connection-mode-section');
        if (!section) return;

        const saveBtn = document.getElementById('connection-mode-save');
        const saveRestartBtn = document.getElementById('connection-mode-save-restart');
        saveBtn?.addEventListener('click', () => saveConnectionMode(false));
        saveRestartBtn?.addEventListener('click', () => saveConnectionMode(true));

        loadConnectionMode();
    }

    async function loadConnectionMode() {
        const sourceEl = document.getElementById('connection-mode-source');
        const runtimeEl = document.getElementById('connection-mode-runtime');
        try {
            const resp = await Utils.api('/api/settings/connection-mode');
            const data = resp.data || resp;
            const mode = data.mode || 'p2p_first';
            const p2pRadio = document.getElementById('conn-mode-p2p');
            const relayRadio = document.getElementById('conn-mode-relay');
            if (p2pRadio) p2pRadio.checked = mode === 'p2p_first';
            if (relayRadio) relayRadio.checked = mode === 'relay_only';

            const fallbackInput = document.getElementById('conn-p2p-fallback-ms');
            if (fallbackInput && data.p2p_fallback_ms != null) {
                fallbackInput.value = data.p2p_fallback_ms;
            }
            const sameNat = document.getElementById('conn-same-nat-relay');
            if (sameNat) sameNat.checked = data.same_nat_relay !== false;
            const sharedNatInit = document.getElementById('conn-allow-shared-nat-initiator');
            if (sharedNatInit) sharedNatInit.checked = data.allow_shared_nat_initiator === true;
            const loggedInOnlyInit = document.getElementById('conn-logged-in-only-initiator');
            if (loggedInOnlyInit) loggedInOnlyInit.checked = data.logged_in_only_initiator === true;
            const operatorOnlyOutbound = document.getElementById('conn-operator-only-outbound');
            if (operatorOnlyOutbound) operatorOnlyOutbound.checked = data.operator_only_outbound === true;

            if (sourceEl) {
                const src = data.source || data.deployment || 'defaults';
                const writable = data.writable !== false && src !== 'defaults';
                _connectionModeWritable = writable;
                sourceEl.textContent = writable
                    ? (_('settings.connection_mode_source_saved') || 'Saved in') + ': ' + src
                    : (_('settings.connection_mode_source_defaults') || 'Using server defaults (not writable from panel)');
            }

            if (runtimeEl && data.runtime) {
                const r = data.runtime;
                runtimeEl.hidden = false;
                runtimeEl.textContent = (_('settings.connection_mode_runtime') || 'Active server') + ': '
                    + (r.always_use_relay ? 'relay only' : 'P2P first')
                    + ', fallback=' + (r.p2p_fallback_ms ?? '-')
                    + 'ms, same_nat_relay=' + (r.same_nat_relay ? 'Y' : 'N')
                    + ', allow_shared_nat_initiator=' + (r.allow_shared_nat_initiator ? 'Y' : 'N')
                    + ', logged_in_only_initiator=' + (r.logged_in_only_initiator ? 'Y' : 'N')
                    + ', operator_only_outbound=' + (r.operator_only_outbound ? 'Y' : 'N');
            } else if (runtimeEl) {
                runtimeEl.hidden = true;
            }

            const saveBtns = [document.getElementById('connection-mode-save'), document.getElementById('connection-mode-save-restart')];
            const disabled = data.writable === false || data.source === 'defaults';
            saveBtns.forEach((b) => { if (b) b.disabled = disabled; });
            _connectionModeSnapshot = getConnectionModePayload();
        } catch (err) {
            console.error('Failed to load connection mode:', err);
            _connectionModeWritable = false;
            if (sourceEl) sourceEl.textContent = _('errors.server_error');
        }
    }

    function getConnectionModePayload() {
        const mode = document.querySelector('input[name="connection-mode"]:checked')?.value || 'p2p_first';
        const fallbackMs = parseInt(document.getElementById('conn-p2p-fallback-ms')?.value, 10);
        const sameNatRelay = document.getElementById('conn-same-nat-relay')?.checked !== false;
        const allowSharedNat = document.getElementById('conn-allow-shared-nat-initiator')?.checked === true;
        const loggedInOnly = document.getElementById('conn-logged-in-only-initiator')?.checked === true;
        const operatorOnlyOutbound = document.getElementById('conn-operator-only-outbound')?.checked === true;
        return {
            mode,
            p2p_fallback_ms: Number.isFinite(fallbackMs) ? fallbackMs : 2000,
            same_nat_relay: sameNatRelay,
            allow_shared_nat_initiator: allowSharedNat,
            logged_in_only_initiator: loggedInOnly,
            operator_only_outbound: operatorOnlyOutbound
        };
    }

    async function saveConnectionMode(restartAfterSave = false) {
        const saveBtn = document.getElementById('connection-mode-save');
        const saveRestartBtn = document.getElementById('connection-mode-save-restart');
        [saveBtn, saveRestartBtn].forEach((b) => { if (b) b.disabled = true; });

        try {
            const payload = getConnectionModePayload();
            const resp = await Utils.api('/api/settings/connection-mode', {
                method: 'PUT',
                body: JSON.stringify(payload)
            });

            if (typeof Notifications !== 'undefined') {
                Notifications.success(resp.message || _('settings.connection_mode_saved'));
            }
            await loadConnectionMode();
            const result = resp.data || resp;
            if (result.restartRequired) {
                if (restartAfterSave) {
                    _restartPending = result.restartRequired;
                    await confirmPendingRestart();
                } else {
                    showRestartPrompt(result.restartRequired);
                }
            }
        } catch (err) {
            console.error('Save connection mode failed:', err);
            if (typeof Notifications !== 'undefined') {
                Notifications.error(err.message || _('errors.server_error'));
            }
        } finally {
            [saveBtn, saveRestartBtn].forEach((b) => {
                if (b) b.disabled = !_connectionModeWritable;
            });
        }
    }

    // ==================== Public RustDesk client endpoints ====================

    function initPublicEndpointsSection() {
        const section = document.getElementById('public-endpoints-section');
        if (!section) return;

        document.getElementById('public-endpoints-save')?.addEventListener('click', savePublicEndpoints);
        loadPublicEndpoints();
    }

    async function loadPublicEndpoints() {
        try {
            const resp = await Utils.api('/api/settings/public-endpoints');
            const data = resp.data || resp;
            const serverIdEl = document.getElementById('public-server-id');
            const relayEl = document.getElementById('public-relay-server');
            const apiEl = document.getElementById('public-api-url');
            if (serverIdEl) serverIdEl.value = data.public_server_id || '';
            if (relayEl) relayEl.value = data.public_relay_server || '';
            if (apiEl) apiEl.value = data.public_api_url || '';
        } catch (err) {
            console.error('Failed to load public endpoints:', err);
        }
    }

    function getPublicEndpointsPayload() {
        return {
            public_server_id: document.getElementById('public-server-id')?.value?.trim() || '',
            public_relay_server: document.getElementById('public-relay-server')?.value?.trim() || '',
            public_api_url: document.getElementById('public-api-url')?.value?.trim() || '',
        };
    }

    async function savePublicEndpoints() {
        const confirmed = await settingsConfirmCritical({
            title: tSettings('public_endpoints_save_title', 'Save public client endpoints?'),
            message: tSettings('public_endpoints_save_confirm', 'Update RustDesk client configuration values used on the Dashboard (ID server, relay, API URL)?'),
            confirmLabel: _('settings.public_endpoints_save'),
            icon: 'public',
            danger: false
        });
        if (!confirmed) return;

        const saveBtn = document.getElementById('public-endpoints-save');
        if (saveBtn) saveBtn.disabled = true;

        try {
            const payload = getPublicEndpointsPayload();
            const resp = await Utils.api('/api/settings/public-endpoints', {
                method: 'PUT',
                body: JSON.stringify(payload)
            });

            if (typeof Notifications !== 'undefined') {
                Notifications.success(resp.message || _('settings.public_endpoints_saved'));
            }

            await loadPublicEndpoints();
        } catch (err) {
            console.error('Save public endpoints failed:', err);
            if (typeof Notifications !== 'undefined') {
                Notifications.error(err.message || _('errors.server_error'));
            }
        } finally {
            if (saveBtn) saveBtn.disabled = false;
        }
    }
    
    // ==================== TOTP (2FA) Section ====================
    
    /**
     * Initialize TOTP section
     */
    async function initTotpSection() {
        const container = document.getElementById('totp-status-container');
        if (!container) return;
        
        try {
            const data = await Utils.api('/api/auth/totp/status');
            
            if (data.enabled) {
                renderTotpEnabled(container);
            } else {
                renderTotpDisabled(container);
            }
        } catch (error) {
            container.innerHTML = `<p class="text-danger">${_('errors.server_error')}</p>`;
        }
    }
    
    /**
     * Render TOTP enabled state
     */
    function renderTotpEnabled(container) {
        container.innerHTML = `
            <div class="totp-status totp-enabled">
                <div class="totp-status-badge">
                    <span class="material-icons">verified_user</span>
                    <span>${_('settings.totp_enabled')}</span>
                </div>
                <p class="totp-status-desc">${_('settings.totp_enabled_desc')}</p>
                <button class="btn btn-danger" id="totp-disable-btn">
                    <span class="material-icons">lock_open</span>
                    ${_('settings.totp_disable')}
                </button>
            </div>
        `;
        
        document.getElementById('totp-disable-btn')?.addEventListener('click', handleDisableTotp);
    }
    
    /**
     * Render TOTP disabled state
     */
    function renderTotpDisabled(container) {
        container.innerHTML = `
            <div class="totp-status totp-disabled">
                <div class="totp-status-badge disabled">
                    <span class="material-icons">shield</span>
                    <span>${_('settings.totp_disabled')}</span>
                </div>
                <p class="totp-status-desc">${_('settings.totp_disabled_desc')}</p>
                <button class="btn btn-primary" id="totp-setup-btn">
                    <span class="material-icons">qr_code_2</span>
                    ${_('settings.totp_setup')}
                </button>
            </div>
        `;
        
        document.getElementById('totp-setup-btn')?.addEventListener('click', handleSetupTotp);
    }
    
    /**
     * Handle TOTP setup flow
     */
    async function handleSetupTotp() {
        const container = document.getElementById('totp-status-container');
        
        try {
            const data = await Utils.api('/api/auth/totp/setup', { method: 'POST' });
            
            container.innerHTML = `
                <div class="totp-setup">
                    <div class="totp-setup-steps">
                        <div class="totp-step">
                            <span class="step-number">1</span>
                            <span>${_('settings.totp_step1')}</span>
                        </div>
                        <div class="totp-step">
                            <span class="step-number">2</span>
                            <span>${_('settings.totp_step2')}</span>
                        </div>
                        <div class="totp-step">
                            <span class="step-number">3</span>
                            <span>${_('settings.totp_step3')}</span>
                        </div>
                    </div>
                    
                    <div class="totp-qr-container">
                        <img src="${data.qrCode}" alt="QR Code" class="totp-qr-image">
                    </div>
                    
                    <div class="totp-manual-key">
                        <p class="totp-manual-label">${_('settings.totp_manual_key')}:</p>
                        <code class="totp-secret-code">${data.secret}</code>
                        <button class="btn btn-sm btn-ghost" id="totp-copy-secret-btn">
                            <span class="material-icons" style="font-size: 16px;">content_copy</span>
                        </button>
                    </div>
                    
                    <div class="totp-verify-form">
                        <label class="form-label">${_('settings.totp_enter_code')}:</label>
                        <div class="totp-verify-input-group">
                            <input type="text" id="totp-setup-code" class="form-input totp-input" 
                                   placeholder="000000" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" autofocus>
                            <button class="btn btn-primary" id="totp-verify-btn">
                                <span class="material-icons">check</span>
                                ${_('settings.totp_verify_enable')}
                            </button>
                        </div>
                    </div>
                    
                    <button class="btn btn-ghost totp-cancel-btn" id="totp-cancel-btn">
                        ${_('actions.cancel')}
                    </button>
                </div>
            `;
            
            // Handle verify
            document.getElementById('totp-verify-btn')?.addEventListener('click', async () => {
                const code = document.getElementById('totp-setup-code').value.trim();
                if (!code || code.length !== 6) {
                    Notifications.error(_('auth.totp_enter_code'));
                    return;
                }
                
                try {
                    const result = await Utils.api('/api/auth/totp/enable', {
                        method: 'POST',
                        body: { code }
                    });
                    
                    // Show recovery codes
                    showRecoveryCodes(container, result.recoveryCodes);
                    
                } catch (err) {
                    Notifications.error(err.message || _('auth.totp_invalid_code'));
                }
            });
            
            // Auto-submit on 6 digits
            document.getElementById('totp-setup-code')?.addEventListener('input', (e) => {
                e.target.value = e.target.value.replace(/[^0-9]/g, '');
            });
            
            // Cancel
            document.getElementById('totp-cancel-btn')?.addEventListener('click', () => {
                initTotpSection();
            });

            document.getElementById('totp-copy-secret-btn')?.addEventListener('click', () => {
                navigator.clipboard.writeText(data.secret).catch(() => {});
            });
            
        } catch (error) {
            Notifications.error(error.message || _('errors.server_error'));
        }
    }
    
    /**
     * Show recovery codes after enabling TOTP
     */
    function showRecoveryCodes(container, codes) {
        container.innerHTML = `
            <div class="totp-recovery">
                <div class="totp-success-header">
                    <span class="material-icons totp-success-icon">verified_user</span>
                    <h3>${_('settings.totp_enabled_success')}</h3>
                </div>
                
                <div class="totp-recovery-warning">
                    <span class="material-icons">warning</span>
                    <p>${_('settings.totp_recovery_warning')}</p>
                </div>
                
                <div class="totp-recovery-codes">
                    ${codes.map(code => `<code class="recovery-code">${code}</code>`).join('')}
                </div>
                
                <div class="totp-recovery-actions">
                    <button class="btn btn-secondary" id="copy-recovery-btn">
                        <span class="material-icons">content_copy</span>
                        ${_('actions.copy')}
                    </button>
                </div>
                
                <button class="btn btn-primary totp-done-btn" id="totp-done-btn">
                    <span class="material-icons">check</span>
                    ${_('settings.totp_done')}
                </button>
            </div>
        `;
        
        document.getElementById('copy-recovery-btn')?.addEventListener('click', () => {
            navigator.clipboard.writeText(codes.join('\n'));
            Notifications.success(_('common.copied'));
        });
        
        document.getElementById('totp-done-btn')?.addEventListener('click', () => {
            initTotpSection();
        });
        
        Notifications.success(_('settings.totp_enabled_success'));
    }
    
    /**
     * Handle TOTP disable
     */
    async function handleDisableTotp() {
        const container = document.getElementById('totp-status-container');
        
        container.innerHTML = `
            <div class="totp-disable-confirm">
                <div class="totp-disable-warning">
                    <span class="material-icons">warning</span>
                    <p>${_('settings.totp_disable_warning')}</p>
                </div>
                <div class="form-group">
                    <label class="form-label">${_('settings.current_password')}:</label>
                    <input type="password" id="totp-disable-password" class="form-input" 
                           placeholder="${_('auth.password_placeholder')}" required>
                </div>
                <div class="totp-disable-actions">
                    <button class="btn btn-danger" id="confirm-disable-btn">
                        <span class="material-icons">lock_open</span>
                        ${_('settings.totp_disable')}
                    </button>
                    <button class="btn btn-ghost" id="cancel-disable-btn">
                        ${_('actions.cancel')}
                    </button>
                </div>
            </div>
        `;
        
        document.getElementById('confirm-disable-btn')?.addEventListener('click', async () => {
            const password = document.getElementById('totp-disable-password').value;
            if (!password) {
                Notifications.error(_('auth.fill_all_fields'));
                return;
            }
            
            try {
                await Utils.api('/api/auth/totp/disable', {
                    method: 'POST',
                    body: { password }
                });
                
                Notifications.success(_('settings.totp_disabled_success'));
                initTotpSection();
                
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            }
        });
        
        document.getElementById('cancel-disable-btn')?.addEventListener('click', () => {
            initTotpSection();
        });
    }
    
    // ==================== Branding / Theming Section ====================
    
    let brandingData = null;
    let _brandingSnapshot = null;
    let _brandingDirty = false;
    let _autosaveDebounce = null;
    let _canBrandingEdit = true;
    let _fontSource = 'google';
    let _brandingProfiles = [];
    const _backgroundUploads = new Map();
    const MAX_LOGIN_SLIDES = 10;
    const DEFAULT_LOGIN_SLIDES = [
        { id: 'free', slideKey: 'free', order: 0, imageUrl: '/img/login-slides/free.jpg', title: '', body: '', overlay: '45' },
        { id: 'remote', slideKey: 'remote', order: 1, imageUrl: '/img/login-slides/remote.jpg', title: '', body: '', overlay: '45' },
        { id: 'secure', slideKey: 'secure', order: 2, imageUrl: '/img/login-slides/secure.jpg', title: '', body: '', overlay: '45' },
        { id: 'platforms', slideKey: 'platforms', order: 3, imageUrl: '/img/login-slides/platforms.jpg', title: '', body: '', overlay: '45' }
    ];
    let _loginSlides = DEFAULT_LOGIN_SLIDES.map((s) => ({ ...s }));
    
    /**
     * Initialize branding configuration section
     */
    async function initBrandingSection() {
        const tab = document.getElementById('tab-branding');
        if (!tab) return;

        _canBrandingEdit = tab.dataset.canBrandingEdit !== '0';

        try {
            const response = await Utils.api('/api/settings/branding');
            brandingData = response.data || response;
            
            populateBrandingForm(brandingData);
            updateBrandingReadability(response.readability);
            _brandingSnapshot = JSON.stringify(collectBrandingData());
            initBrandingModules();
            initLogoTypeSelector();
            initColorPickers();
            initFontPickers();
            initFontSourceTabs();
            initBackgroundSelectors();
            initLoginSlidesEditor();
            initBrandingProfiles();
            initBuiltinThemes();
            initBrandingActions();
            initBrandingFieldTracking();
            setBrandingStatus('saved');
            
        } catch (error) {
            console.error('Failed to load branding:', error);
        }
    }

    function initBrandingModules() {
        const nav = document.getElementById('branding-module-nav');
        if (!nav) return;
        nav.querySelectorAll('.branding-module-btn').forEach(btn => {
            btn.addEventListener('click', () => {
                const module = btn.dataset.brandingModule;
                nav.querySelectorAll('.branding-module-btn').forEach(b => {
                    b.classList.remove('active');
                    b.setAttribute('aria-selected', 'false');
                });
                btn.classList.add('active');
                btn.setAttribute('aria-selected', 'true');
                document.querySelectorAll('.branding-module-panel').forEach(panel => {
                    panel.classList.toggle('active', panel.dataset.brandingModule === module);
                });
            });
        });
    }

    function setBrandingStatus(state, message) {
        const statusEl = document.getElementById('branding-save-status');
        const textEl = document.getElementById('branding-status-text');
        if (!statusEl || !textEl) return;
        statusEl.classList.remove('is-dirty', 'is-saving', 'is-saved', 'is-error');
        const map = {
            saved: [_('branding.status_saved'), 'is-saved', 'check_circle'],
            dirty: [_('branding.status_dirty'), 'is-dirty', 'edit'],
            saving: [_('branding.status_saving'), 'is-saving', 'sync'],
            error: [_('branding.status_error'), 'is-error', 'error']
        };
        const cfg = map[state] || map.saved;
        textEl.textContent = message || cfg[0];
        statusEl.classList.add(cfg[1]);
        const icon = statusEl.querySelector('.branding-status-icon');
        if (icon) icon.textContent = cfg[2];
        if (state === 'saving' && icon) icon.classList.add('spinning');
        else if (icon) icon.classList.remove('spinning');
    }

    function onBrandingFieldChange() {
        const current = JSON.stringify(collectBrandingData());
        _brandingDirty = current !== _brandingSnapshot;
        if (_brandingDirty) setBrandingStatus('dirty');
        if (_canBrandingEdit) scheduleBrandingAutosave();
    }

    function initBrandingFieldTracking() {
        const tab = document.getElementById('tab-branding');
        if (!tab) return;
        tab.addEventListener('input', (event) => {
            if (event.target.closest('#tab-branding')) onBrandingFieldChange();
        });
        tab.addEventListener('change', (event) => {
            if (event.target?.classList?.contains('branding-bg-file')) return;
            if (event.target.closest('#tab-branding')) onBrandingFieldChange();
        });
    }

    function scheduleBrandingAutosave() {
        // Appearance changes can touch many fields at once and the server rate
        // limiter is intentionally strict. Keep persistence explicit and predictable.
        clearTimeout(_autosaveDebounce);
    }

    async function saveBrandingNow(options = {}) {
        if (!_canBrandingEdit) return;
        setBrandingStatus('saving');
        try {
            await waitForBackgroundUploads();
            const data = collectBrandingData();
            const resp = await Utils.api('/api/settings/branding', {
                method: 'POST',
                body: data
            });
            brandingData = resp.data || data;
            updateBrandingReadability(resp.readability);
            _brandingSnapshot = JSON.stringify(collectBrandingData());
            _brandingDirty = false;
            setBrandingStatus('saved', options.silent ? _('branding.autosaved') : _('branding.saved'));
            refreshBrandingStylesheet(resp.revision || Date.now());
            applyBrandingToChrome(data);
            if (!options.silent) {
                Notifications.success(_('branding.saved'));
            }
            return true;
        } catch (error) {
            setBrandingStatus('error', error.message || _('errors.server_error'));
            if (!options.silent) Notifications.error(error.message || _('errors.server_error'));
            return false;
        }
    }

    function updateBrandingReadability(readability) {
        const box = document.getElementById('branding-readability-alert');
        const text = document.getElementById('branding-readability-text');
        if (!box || !text) return;
        const issues = Array.isArray(readability?.issues) ? readability.issues : [];
        if (!issues.length) {
            box.hidden = true;
            text.textContent = '';
            return;
        }
        const errors = issues.filter(issue => issue.severity === 'error');
        box.hidden = false;
        box.classList.toggle('has-errors', errors.length > 0);
        text.textContent = issues.slice(0, 3).map(issue => {
            if (issue.messageKey) {
                const translated = _(issue.messageKey, issue.messageParams || {});
                if (translated !== issue.messageKey) return translated;
            }
            return issue.message || '';
        }).filter(Boolean).join(' ');
    }

    async function waitForBackgroundUploads() {
        const pending = Array.from(_backgroundUploads.values());
        if (!pending.length) return;
        await Promise.all(pending);
    }

    function revertBrandingChanges() {
        if (!_brandingSnapshot) return;
        try {
            const data = JSON.parse(_brandingSnapshot);
            populateBrandingForm(data);
            _brandingDirty = false;
            setBrandingStatus('saved');
        } catch (e) {
            console.error('Revert failed:', e);
        }
    }

    function applyBrandingToChrome(data) {
        const name = data.appName || 'BetterDesk';
        document.querySelectorAll('.sidebar-logo-text, .brand-text-logo').forEach(el => {
            if (data.logoType === 'text' && data.logoText) {
                el.textContent = data.logoText;
            }
        });
        document.title = document.title.replace(/^[^-]+/, name);
        const favicon = document.querySelector('link[rel="icon"]');
        if (favicon) favicon.href = `/branding/favicon.svg?v=${Date.now()}`;
    }

    function refreshBrandingStylesheet(revision) {
        const rev = revision || Date.now();
        document.querySelectorAll('link[href*="/css/branding.css"]').forEach(link => {
            const base = link.getAttribute('href').split('?')[0];
            link.setAttribute('href', `${base}?v=${encodeURIComponent(rev)}`);
        });
    }

    async function brandingPrompt(message, options = {}) {
        if (window.Modal && typeof Modal.prompt === 'function') {
            return Modal.prompt({
                title: options.title || _('settings.tab_branding'),
                label: message,
                placeholder: options.placeholder || '',
                confirmLabel: options.confirmLabel || _('actions.save')
            });
        }
        return null;
    }

    async function brandingConfirm(message, options = {}) {
        if (window.Modal && typeof Modal.confirm === 'function') {
            return Modal.confirm({
                title: options.title || _('settings.tab_branding'),
                message,
                danger: !!options.danger,
                confirmLabel: options.confirmLabel || _('actions.confirm')
            });
        }
        return false;
    }

    async function initBrandingProfiles() {
        const select = document.getElementById('branding-profile-select');
        if (!select) return;
        await refreshBrandingProfiles(select);

        document.getElementById('branding-profile-apply-btn')?.addEventListener('click', async () => {
            const id = parseInt(select.value, 10);
            if (!id) return;
            try {
                const resp = await Utils.api(`/api/settings/branding/profiles/${id}/apply`, { method: 'POST' });
                brandingData = resp.data || brandingData;
                populateBrandingForm(brandingData);
                _brandingSnapshot = JSON.stringify(collectBrandingData());
                _brandingDirty = false;
                setBrandingStatus('saved');
                refreshBrandingStylesheet(resp.revision || Date.now());
                Notifications.success(_('branding.profile_applied'));
            } catch (e) {
                Notifications.error(e.message || _('errors.server_error'));
            }
        });

        document.getElementById('branding-profile-new-btn')?.addEventListener('click', async () => {
            const name = await brandingPrompt(_('branding.profile_name_prompt'));
            if (!name || !name.trim()) return;
            try {
                await Utils.api('/api/settings/branding/profiles', {
                    method: 'POST',
                    body: { name: name.trim(), description: '', branding: collectBrandingData() }
                });
                await refreshBrandingProfiles(select);
                Notifications.success(_('branding.profile_created'));
            } catch (e) {
                Notifications.error(e.message || _('errors.server_error'));
            }
        });

        document.getElementById('branding-profile-save-btn')?.addEventListener('click', async () => {
            const id = parseInt(select.value, 10);
            if (!id) {
                Notifications.error(_('branding.profile_select_first'));
                return;
            }
            try {
                await Utils.api(`/api/settings/branding/profiles/${id}`, {
                    method: 'PUT',
                    body: { branding: collectBrandingData() }
                });
                Notifications.success(_('branding.profile_updated'));
            } catch (e) {
                Notifications.error(e.message || _('errors.server_error'));
            }
        });

        document.getElementById('branding-profile-duplicate-btn')?.addEventListener('click', async () => {
            const id = parseInt(select.value, 10);
            if (!id) return;
            try {
                const profile = _brandingProfiles.find(item => String(item.id) === String(id));
                const copyName = profile
                    ? `${profile.name} (${_('branding.profile_duplicate')})`
                    : '';
                const resp = await Utils.api(`/api/settings/branding/profiles/${id}/duplicate`, {
                    method: 'POST',
                    body: copyName ? { name: copyName } : {}
                });
                const duplicatedId = resp?.data?.id;
                await refreshBrandingProfiles(select, duplicatedId);
                Notifications.success(_('branding.profile_duplicated'));
            } catch (e) {
                Notifications.error(e.message || _('errors.server_error'));
            }
        });

        document.getElementById('branding-profile-delete-btn')?.addEventListener('click', async () => {
            const id = parseInt(select.value, 10);
            if (!id) return;
            if (!(await brandingConfirm(_('branding.profile_delete_confirm'), { danger: true }))) return;
            try {
                await Utils.api(`/api/settings/branding/profiles/${id}`, { method: 'DELETE' });
                await refreshBrandingProfiles(select);
                Notifications.success(_('branding.profile_deleted'));
            } catch (e) {
                Notifications.error(e.message || _('errors.server_error'));
            }
        });
    }

    async function refreshBrandingProfiles(select, selectedId = '') {
        try {
            const resp = await Utils.api('/api/settings/branding/profiles');
            _brandingProfiles = resp.data || resp || [];
            select.innerHTML = `<option value="">${_('branding.profile_none')}</option>`;
            const preferredId = selectedId ? String(selectedId) : '';
            _brandingProfiles.forEach(p => {
                const opt = document.createElement('option');
                opt.value = p.id;
                opt.textContent = p.is_active ? `${p.name} (${_('branding.profile_active')})` : p.name;
                if (preferredId ? String(p.id) === preferredId : p.is_active) opt.selected = true;
                select.appendChild(opt);
            });
        } catch (e) {
            console.warn('Failed to load profiles:', e);
        }
    }

    async function initBuiltinThemes() {
        const gallery = document.getElementById('branding-theme-gallery');
        if (!gallery) return;
        try {
            const resp = await Utils.api('/api/settings/themes');
            const themes = resp.data || resp || [];
            gallery.innerHTML = '';
            themes.forEach(theme => {
                const card = document.createElement('button');
                card.type = 'button';
                card.className = 'branding-theme-card';
                card.title = theme.description || theme.name;
                const colors = theme.colors || {};
                const swatches = ['bgPrimary', 'bgSecondary', 'accentBlue', 'accentGreen']
                    .map(k => colors[k] || '#30363d')
                    .map(c => `<span class="branding-theme-swatch" style="background:${Utils.escapeHtml(c)}"></span>`)
                    .join('');
                card.innerHTML = `<div class="branding-theme-swatches">${swatches}</div><span class="branding-theme-name">${Utils.escapeHtml(theme.name || theme.id)}</span>`;
                card.addEventListener('click', async () => {
                    if (!_canBrandingEdit) return;
                    if (!(await brandingConfirm(_('branding.theme_apply_confirm')))) return;
                    try {
                        await Utils.api(`/api/settings/themes/${encodeURIComponent(theme.id)}/apply`, { method: 'POST' });
                        const fresh = await Utils.api('/api/settings/branding');
                        brandingData = fresh.data || fresh;
                        populateBrandingForm(brandingData);
                        _brandingSnapshot = JSON.stringify(collectBrandingData());
                        _brandingDirty = false;
                        setBrandingStatus('saved');
                        refreshBrandingStylesheet(Date.now());
                        Notifications.success(_('branding.theme_applied'));
                    } catch (e) {
                        Notifications.error(e.message || _('errors.server_error'));
                    }
                });
                gallery.appendChild(card);
            });
        } catch (e) {
            console.warn('Builtin themes failed:', e);
        }
    }

    function initFontSourceTabs() {
        document.querySelectorAll('.font-source-tab').forEach(tab => {
            tab.addEventListener('click', () => {
                _fontSource = tab.dataset.fontSource || 'google';
                document.querySelectorAll('.font-source-tab').forEach(t => t.classList.remove('active'));
                tab.classList.add('active');
                document.querySelectorAll('.font-source-panel').forEach(p => p.classList.remove('active'));
                const panel = document.getElementById(`font-source-${_fontSource}`);
                if (panel) panel.classList.add('active');
                if (_fontSource === 'local') renderLocalFontList();
            });
        });

        document.getElementById('font-upload-file')?.addEventListener('change', handleFontUpload);

        renderLocalFontList();
    }

    async function renderLocalFontList() {
        const list = document.getElementById('font-local-list');
        if (!list) return;
        try {
            const fonts = await Utils.api('/api/settings/fonts/local');
            list.innerHTML = '';
            if (!fonts || !fonts.length) {
                list.innerHTML = `<div class="font-dropdown-empty">${_('branding.font_local_empty')}</div>`;
                return;
            }
            fonts.forEach(font => {
                const row = document.createElement('div');
                row.className = 'font-local-item';
                row.innerHTML = `
                    <span style="font-family:'${Utils.escapeHtml(font.family)}',sans-serif">${Utils.escapeHtml(font.family)}</span>
                    <button type="button" class="btn btn-ghost btn-sm font-local-delete" data-family="${Utils.escapeHtml(font.family)}" title="${_('branding.font_delete')}">
                        <span class="material-icons">delete</span>
                    </button>`;
                row.querySelector('.font-local-delete')?.addEventListener('click', async () => {
                    try {
                        await Utils.api(`/api/settings/fonts/${encodeURIComponent(font.family)}`, { method: 'DELETE' });
                        renderLocalFontList();
                        loadLocalFontCount();
                    } catch (e) {
                        Notifications.error(e.message || _('errors.server_error'));
                    }
                });
                list.appendChild(row);
            });
        } catch (e) {
            list.innerHTML = `<div class="font-dropdown-empty">${_('errors.server_error')}</div>`;
        }
    }

    async function handleFontUpload(e) {
        const file = e.target.files[0];
        if (!file || !_canBrandingEdit) return;
        const family = document.getElementById('font-upload-name')?.value.trim() || file.name.replace(/\.[^.]+$/, '');
        const formData = new FormData();
        formData.append('font', file);
        formData.append('family', family);
        try {
            const resp = await fetch('/api/settings/fonts/upload', {
                method: 'POST',
                headers: { 'x-csrf-token': window.BetterDesk?.csrfToken || '' },
                body: formData
            });
            const result = await resp.json();
            if (!resp.ok || !result.success) throw new Error(result.error || 'Upload failed');
            Notifications.success(_('branding.font_upload_success'));
            renderLocalFontList();
            loadLocalFontCount();
            e.target.value = '';
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
            e.target.value = '';
        }
    }
    
    /**
     * Populate branding form with current config
     */
    function populateBrandingForm(data) {
        // Identity fields
        const nameInput = document.getElementById('brand-name');
        const descInput = document.getElementById('brand-description');
        if (nameInput) nameInput.value = data.appName || '';
        if (descInput) descInput.value = data.appDescription || '';
        
        // Logo type
        const logoTypeRadio = document.querySelector(`input[name="logo-type"][value="${data.logoType || 'icon'}"]`);
        if (logoTypeRadio) {
            logoTypeRadio.checked = true;
            showLogoPanel(data.logoType || 'icon');
        }
        
        // Logo fields
        const iconInput = document.getElementById('logo-icon-name');
        const svgInput = document.getElementById('logo-svg-input');
        const imageInput = document.getElementById('logo-image-url');
        const textInput = document.getElementById('logo-text-input');
        const textAccentInput = document.getElementById('logo-text-accent');
        if (iconInput) iconInput.value = data.logoIcon || 'dns';
        if (svgInput) svgInput.value = data.logoSvg || '';
        if (imageInput) imageInput.value = data.logoUrl || '';
        if (textInput) textInput.value = data.logoText || '';
        if (textAccentInput) textAccentInput.value = data.logoTextAccent || '';
        
        // Font fields
        if (data.fontHeading) {
            setFontPickerValue('heading', data.fontHeading);
        }
        if (data.fontBody) {
            setFontPickerValue('body', data.fontBody);
        }
        
        // Colors
        if (data.colors) {
            for (const [key, value] of Object.entries(data.colors)) {
                if (!value) continue;
                const picker = document.querySelector(`.color-picker[data-color="${key}"]`);
                const hex = document.querySelector(`.color-hex[data-color="${key}"]`);
                if (picker) picker.value = value;
                if (hex) hex.value = value;
            }
        }

        // Theme mode (dark / light / custom)
        const themeMode = data.themeMode === 'auto' ? 'dark' : (data.themeMode || 'dark');
        const themeRadio = document.querySelector(`input[name="theme-mode"][value="${themeMode}"]`)
            || document.querySelector('input[name="theme-mode"][value="dark"]');
        if (themeRadio) themeRadio.checked = true;
        
        // Background & appearance (console)
        const setVal = (id, val) => { const el = document.getElementById(id); if (el != null && el) el.value = val; };
        const setChecked = (id, val) => { const el = document.getElementById(id); if (el) el.checked = val; };
        const checkRadio = (name, val) => {
            const r = document.querySelector(`input[name="${name}"][value="${val}"]`);
            if (r) r.checked = true;
        };
        checkRadio('bg-type', data.bgType || 'none');
        setVal('bg-color', data.bgColor || '');
        setVal('bg-gradient', data.bgGradient || '');
        setVal('bg-image-url', data.bgImageUrl || '');
        setVal('bg-blur', data.bgBlur || '0');
        setVal('bg-overlay', data.bgOverlay || '0');
        setVal('bg-size', data.bgSize || 'cover');
        if (data.bgColor && document.getElementById('bg-color-picker') && /^#[0-9a-fA-F]{6}$/.test(data.bgColor)) {
            document.getElementById('bg-color-picker').value = data.bgColor;
        }
        const bgBlurVal = document.getElementById('bg-blur-value');
        if (bgBlurVal) bgBlurVal.textContent = data.bgBlur || '0';
        const bgOverlayVal = document.getElementById('bg-overlay-value');
        if (bgOverlayVal) bgOverlayVal.textContent = data.bgOverlay || '0';
        showBackgroundPanel('bg', data.bgType || 'none');

        // Glass surfaces
        setChecked('glass-enabled', data.glassEnabled !== 'false');
        setVal('glass-color', data.glassColor || '#161b22');
        setVal('glass-blur', data.glassBlur || '16');
        setVal('glass-opacity', data.glassOpacity || '55');
        if (data.glassColor && document.getElementById('glass-color-picker') && /^#[0-9a-fA-F]{6}$/.test(data.glassColor)) {
            document.getElementById('glass-color-picker').value = data.glassColor;
        }
        const glassBlurVal = document.getElementById('glass-blur-value');
        if (glassBlurVal) glassBlurVal.textContent = data.glassBlur || '16';
        const glassOpacityVal = document.getElementById('glass-opacity-value');
        if (glassOpacityVal) glassOpacityVal.textContent = data.glassOpacity || '55';
        
        // Login page
        setVal('login-title', data.loginTitle || '');
        setVal('login-subtitle', data.loginSubtitle || '');
        checkRadio('login-promo-mode', data.loginPromoMode || 'classic');
        checkRadio('login-bg-type', data.loginBgType || 'inherit');
        setVal('login-bg-color', data.loginBgColor || '');
        setVal('login-bg-gradient', data.loginBgGradient || '');
        setVal('login-bg-image-url', data.loginBgImageUrl || '');
        setVal('login-bg-overlay', data.loginBgOverlay || '0');
        if (data.loginBgColor && document.getElementById('login-bg-color-picker') && /^#[0-9a-fA-F]{6}$/.test(data.loginBgColor)) {
            document.getElementById('login-bg-color-picker').value = data.loginBgColor;
        }
        const loginOverlayVal = document.getElementById('login-bg-overlay-value');
        if (loginOverlayVal) loginOverlayVal.textContent = data.loginBgOverlay || '0';
        showBackgroundPanel('login-bg', data.loginBgType || 'inherit');
        _loginSlides = Array.isArray(data.loginSlides) && data.loginSlides.length
            ? data.loginSlides.map((s, i) => ({
                id: s.id || `slide-${i + 1}`,
                slideKey: s.slideKey || '',
                order: i,
                imageUrl: s.imageUrl || '',
                title: s.title || '',
                body: s.body || '',
                overlay: String(s.overlay != null ? s.overlay : '45')
            }))
            : DEFAULT_LOGIN_SLIDES.map((s) => ({ ...s }));
        renderLoginSlidesEditor();
        syncLoginPromoPanels();
        
        // Agent download page
        checkRadio('agent-bg-type', data.agentBgType || 'none');
        setVal('agent-bg-color', data.agentBgColor || '');
        setVal('agent-bg-gradient', data.agentBgGradient || '');
        setVal('agent-bg-image-url', data.agentBgImageUrl || '');
        setChecked('agent-show-powered', data.agentShowPoweredBy !== 'false');
        if (data.agentBgColor && document.getElementById('agent-bg-color-picker') && /^#[0-9a-fA-F]{6}$/.test(data.agentBgColor)) {
            document.getElementById('agent-bg-color-picker').value = data.agentBgColor;
        }
        showBackgroundPanel('agent-bg', data.agentBgType || 'none');

        // RdClient / remote dashboard
        checkRadio('rdclient-bg-type', data.rdclientBgType || 'inherit');
        setVal('rdclient-bg-color', data.rdclientBgColor || '');
        setVal('rdclient-bg-gradient', data.rdclientBgGradient || '');
        setVal('rdclient-bg-image-url', data.rdclientBgImageUrl || '');
        setVal('rdclient-bg-overlay', data.rdclientBgOverlay || '0');
        setVal('rdclient-bg-size', data.rdclientBgSize || 'cover');
        if (data.rdclientBgColor && document.getElementById('rdclient-bg-color-picker') && /^#[0-9a-fA-F]{6}$/.test(data.rdclientBgColor)) {
            document.getElementById('rdclient-bg-color-picker').value = data.rdclientBgColor;
        }
        const rdclientOverlayVal = document.getElementById('rdclient-bg-overlay-value');
        if (rdclientOverlayVal) rdclientOverlayVal.textContent = data.rdclientBgOverlay || '0';
        showBackgroundPanel('rdclient-bg', data.rdclientBgType || 'inherit');
        syncExistingBackgroundUploadStatuses(data);
        markSelectedBackgroundImage(data.bgImageUrl || '');
        
        // Footer & custom CSS
        setVal('footer-text', data.footerText || '');
        setChecked('show-powered', data.showPoweredBy !== 'false');
        setVal('custom-css', data.customCss || '');
        
    }
    
    /**
     * Show the active panel for a background group (bg / login-bg / agent-bg)
     * and hide the rest. "none"/"inherit" hide all detail panels.
     */
    function showBackgroundPanel(prefix, type) {
        ['none', 'inherit', 'color', 'gradient', 'image'].forEach(t => {
            const panel = document.getElementById(`${prefix}-${t}-panel`);
            if (panel) panel.classList.add('hidden');
        });
        const active = document.getElementById(`${prefix}-${type}-panel`);
        if (active) active.classList.remove('hidden');
    }
    
    /**
     * Wire background selectors: radio toggles, range value labels,
     * color picker sync and image uploads for console/login/agent groups.
     */
    function syncLoginPromoPanels() {
        const mode = document.querySelector('input[name="login-promo-mode"]:checked')?.value || 'classic';
        const slidesPanel = document.getElementById('login-slides-panel');
        const bgConfig = document.getElementById('login-bg-config');
        if (slidesPanel) slidesPanel.hidden = mode !== 'slides';
        if (bgConfig) bgConfig.hidden = mode === 'slides';
    }

    function collectLoginSlidesFromDom() {
        const list = document.getElementById('login-slides-list');
        if (!list) return _loginSlides.slice(0, MAX_LOGIN_SLIDES);
        const cards = Array.from(list.querySelectorAll('.login-slide-card'));
        return cards.slice(0, MAX_LOGIN_SLIDES).map((card, i) => ({
            id: card.dataset.slideId || `slide-${i + 1}`,
            slideKey: card.dataset.slideKey || '',
            order: i,
            imageUrl: card.querySelector('.login-slide-image-url')?.value.trim() || '',
            title: card.querySelector('.login-slide-title')?.value.trim() || '',
            body: card.querySelector('.login-slide-body')?.value.trim() || '',
            overlay: card.querySelector('.login-slide-overlay')?.value || '45'
        }));
    }

    function renderLoginSlidesEditor() {
        const list = document.getElementById('login-slides-list');
        if (!list) return;
        const esc = (typeof Utils !== 'undefined' && Utils.escapeHtml)
            ? Utils.escapeHtml
            : (s) => String(s || '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
        list.innerHTML = _loginSlides.map((slide, idx) => `
            <div class="login-slide-card" data-slide-id="${esc(slide.id)}" data-slide-key="${esc(slide.slideKey || '')}" data-index="${idx}">
                <div class="login-slide-card-header">
                    <strong>#${idx + 1}</strong>
                    <div class="login-slide-card-actions">
                        <button type="button" class="btn btn-ghost btn-sm login-slide-up" title="${esc(_('branding.login_slide_move_up'))}" ${idx === 0 ? 'disabled' : ''}>
                            <span class="material-icons" aria-hidden="true">arrow_upward</span>
                        </button>
                        <button type="button" class="btn btn-ghost btn-sm login-slide-down" title="${esc(_('branding.login_slide_move_down'))}" ${idx >= _loginSlides.length - 1 ? 'disabled' : ''}>
                            <span class="material-icons" aria-hidden="true">arrow_downward</span>
                        </button>
                        <button type="button" class="btn btn-ghost btn-sm login-slide-remove" title="${esc(_('branding.login_slides_remove'))}">
                            <span class="material-icons" aria-hidden="true">delete</span>
                        </button>
                    </div>
                </div>
                <div class="form-group">
                    <label class="form-label">${esc(_('branding.login_slide_image'))}</label>
                    <div class="logo-upload-area">
                        <input type="file" class="logo-file-input login-slide-file" accept="image/png,image/jpeg,image/webp,image/gif" data-index="${idx}">
                        <label class="logo-upload-btn login-slide-file-label">
                            <span class="material-icons" aria-hidden="true">upload_file</span>
                            <span>${esc(_('branding.bg_image_choose'))}</span>
                        </label>
                    </div>
                    <input type="text" class="form-input login-slide-image-url" value="${esc(slide.imageUrl || '')}" placeholder="/img/login-slides/free.jpg">
                </div>
                <div class="form-group">
                    <label class="form-label">${esc(_('branding.login_slide_title'))}</label>
                    <input type="text" class="form-input login-slide-title" maxlength="120" value="${esc(slide.title || '')}" placeholder="${esc(slide.slideKey ? _('login_promo.slides.' + slide.slideKey + '.title') : '')}">
                </div>
                <div class="form-group">
                    <label class="form-label">${esc(_('branding.login_slide_body'))}</label>
                    <textarea class="form-input login-slide-body" rows="2" maxlength="400" placeholder="${esc(slide.slideKey ? _('login_promo.slides.' + slide.slideKey + '.body') : '')}">${esc(slide.body || '')}</textarea>
                </div>
                <div class="form-group">
                    <label class="form-label">${esc(_('branding.bg_overlay'))} (<span class="login-slide-overlay-value">${esc(slide.overlay || '45')}</span>%)</label>
                    <input type="range" class="form-range login-slide-overlay" min="0" max="90" step="5" value="${esc(slide.overlay || '45')}">
                </div>
            </div>
        `).join('');

        const addBtn = document.getElementById('login-slides-add');
        const maxHint = document.getElementById('login-slides-max-hint');
        if (addBtn) addBtn.disabled = _loginSlides.length >= MAX_LOGIN_SLIDES;
        if (maxHint) maxHint.hidden = _loginSlides.length < MAX_LOGIN_SLIDES;

        list.querySelectorAll('.login-slide-file-label').forEach((label) => {
            const input = label.parentElement?.querySelector('.login-slide-file');
            if (input && !input.id) {
                const id = `login-slide-file-${label.closest('.login-slide-card')?.dataset.index || '0'}`;
                input.id = id;
                label.setAttribute('for', id);
            }
        });
    }

    function initLoginSlidesEditor() {
        const list = document.getElementById('login-slides-list');
        document.querySelectorAll('input[name="login-promo-mode"]').forEach((radio) => {
            radio.addEventListener('change', () => {
                syncLoginPromoPanels();
                onBrandingFieldChange();
            });
        });

        document.getElementById('login-slides-add')?.addEventListener('click', () => {
            if (_loginSlides.length >= MAX_LOGIN_SLIDES) return;
            _loginSlides = collectLoginSlidesFromDom();
            _loginSlides.push({
                id: `slide-${Date.now().toString(36)}`,
                slideKey: '',
                order: _loginSlides.length,
                imageUrl: '',
                title: '',
                body: '',
                overlay: '45'
            });
            renderLoginSlidesEditor();
            onBrandingFieldChange();
        });

        document.getElementById('login-slides-restore')?.addEventListener('click', () => {
            _loginSlides = DEFAULT_LOGIN_SLIDES.map((s) => ({ ...s }));
            renderLoginSlidesEditor();
            onBrandingFieldChange();
        });

        list?.addEventListener('click', (e) => {
            const card = e.target.closest('.login-slide-card');
            if (!card) return;
            const idx = Number(card.dataset.index);
            if (e.target.closest('.login-slide-remove')) {
                _loginSlides = collectLoginSlidesFromDom();
                if (_loginSlides.length <= 1) return;
                _loginSlides.splice(idx, 1);
                renderLoginSlidesEditor();
                onBrandingFieldChange();
                return;
            }
            if (e.target.closest('.login-slide-up') && idx > 0) {
                _loginSlides = collectLoginSlidesFromDom();
                const tmp = _loginSlides[idx - 1];
                _loginSlides[idx - 1] = _loginSlides[idx];
                _loginSlides[idx] = tmp;
                renderLoginSlidesEditor();
                onBrandingFieldChange();
                return;
            }
            if (e.target.closest('.login-slide-down') && idx < _loginSlides.length - 1) {
                _loginSlides = collectLoginSlidesFromDom();
                const tmp = _loginSlides[idx + 1];
                _loginSlides[idx + 1] = _loginSlides[idx];
                _loginSlides[idx] = tmp;
                renderLoginSlidesEditor();
                onBrandingFieldChange();
            }
        });

        list?.addEventListener('input', (e) => {
            if (e.target.classList.contains('login-slide-overlay')) {
                const val = e.target.closest('.login-slide-card')?.querySelector('.login-slide-overlay-value');
                if (val) val.textContent = e.target.value;
            }
        });

        list?.addEventListener('change', async (e) => {
            const fileInput = e.target.closest('.login-slide-file');
            if (!fileInput || !fileInput.files?.length) return;
            const file = fileInput.files[0];
            const card = fileInput.closest('.login-slide-card');
            const idx = Number(card?.dataset.index);
            try {
                const formData = new FormData();
                formData.append('background', file);
                const csrf = window.BetterDesk?.csrfToken || '';
                const res = await fetch('/api/settings/branding/upload-background', {
                    method: 'POST',
                    headers: csrf ? { 'X-CSRF-Token': csrf } : {},
                    credentials: 'same-origin',
                    body: formData
                });
                const payload = await res.json().catch(() => ({}));
                if (!res.ok) throw new Error(payload.error || payload.message || _('errors.server_error'));
                const url = payload.url || payload.data?.url;
                if (!url) throw new Error(_('errors.server_error'));
                _loginSlides = collectLoginSlidesFromDom();
                if (_loginSlides[idx]) _loginSlides[idx].imageUrl = url;
                renderLoginSlidesEditor();
                onBrandingFieldChange();
                Notifications.success(_('branding.bg_upload_success'));
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            } finally {
                fileInput.value = '';
            }
        });

        syncLoginPromoPanels();
    }

    function initBackgroundSelectors() {
        // Radio toggles for the three background groups
        [['bg-type', 'bg'], ['login-bg-type', 'login-bg'], ['agent-bg-type', 'agent-bg'], ['rdclient-bg-type', 'rdclient-bg']].forEach(([name, prefix]) => {
            document.querySelectorAll(`input[name="${name}"]`).forEach(radio => {
                radio.addEventListener('change', () => showBackgroundPanel(prefix, radio.value));
            });
        });
        
        // Color picker <-> hex text sync for the standalone background pickers
        [['bg-color-picker', 'bg-color'], ['login-bg-color-picker', 'login-bg-color'], ['agent-bg-color-picker', 'agent-bg-color'], ['rdclient-bg-color-picker', 'rdclient-bg-color'], ['glass-color-picker', 'glass-color']].forEach(([pickerId, textId]) => {
            const picker = document.getElementById(pickerId);
            const text = document.getElementById(textId);
            if (picker && text) {
                picker.addEventListener('input', () => { text.value = picker.value; });
                text.addEventListener('input', () => {
                    if (/^#[0-9a-fA-F]{6}$/.test(text.value)) picker.value = text.value;
                });
            }
        });
        
        // Range value labels
        [['bg-blur', 'bg-blur-value'], ['bg-overlay', 'bg-overlay-value'], ['login-bg-overlay', 'login-bg-overlay-value'], ['rdclient-bg-overlay', 'rdclient-bg-overlay-value'], ['glass-blur', 'glass-blur-value'], ['glass-opacity', 'glass-opacity-value']].forEach(([rangeId, labelId]) => {
            const range = document.getElementById(rangeId);
            const label = document.getElementById(labelId);
            if (range && label) {
                range.addEventListener('input', () => { label.textContent = range.value; });
            }
        });
        
        // Background image uploads (shared route, data-target picks the URL field)
        document.querySelectorAll('.branding-bg-file').forEach(input => {
            input.addEventListener('change', handleBackgroundFileUpload);
            const label = document.querySelector(`label[for="${input.id}"]`);
            label?.addEventListener('click', (event) => {
                event.preventDefault();
                input.click();
            });
        });
        initBackgroundLibrary();
    }

    async function initBackgroundLibrary() {
        const library = document.getElementById('bg-image-library');
        if (!library) return;
        library.addEventListener('click', (event) => {
            const item = event.target.closest('.background-library-item');
            if (!item) return;
            selectBackgroundLibraryImage(item.dataset.url || '');
        });
        await loadBackgroundLibrary(document.getElementById('bg-image-url')?.value || '');
    }

    async function loadBackgroundLibrary(selectedUrl = '') {
        const library = document.getElementById('bg-image-library');
        if (!library) return;
        library.innerHTML = `<div class="background-library-empty">${_('common.loading')}</div>`;
        try {
            const resp = await Utils.api('/api/settings/branding/backgrounds');
            const items = Array.isArray(resp.data) ? resp.data : [];
            renderBackgroundLibrary(items, selectedUrl || document.getElementById('bg-image-url')?.value || '');
        } catch (err) {
            library.innerHTML = `<div class="background-library-empty">${Utils.escapeHtml(err.message || _('errors.server_error'))}</div>`;
        }
    }

    function renderBackgroundLibrary(items, selectedUrl = '') {
        const library = document.getElementById('bg-image-library');
        if (!library) return;
        if (!items.length) {
            library.innerHTML = `<div class="background-library-empty">${_('desktop.wp_unavailable')}</div>`;
            return;
        }
        library.innerHTML = items.map(item => {
            const url = String(item.url || '');
            const name = String(item.name || url.split('/').pop() || '');
            const isActive = url === selectedUrl;
            return `
                <button type="button" class="background-library-item${isActive ? ' active' : ''}" data-url="${Utils.escapeHtml(url)}" title="${Utils.escapeHtml(name)}">
                    <span class="background-library-thumb" style="background-image:url('${Utils.escapeHtml(url).replace(/'/g, '%27')}')"></span>
                    <span class="background-library-name">${Utils.escapeHtml(name)}</span>
                </button>
            `;
        }).join('');
    }

    function selectBackgroundLibraryImage(url) {
        if (!url) return;
        const input = document.getElementById('bg-image-url');
        if (input) input.value = url;
        selectBackgroundImageType('bg-image-url');
        setBackgroundUploadStatus(document.getElementById('bg-file-name'), url.split('/').pop() || url, url);
        markSelectedBackgroundImage(url);
        onBrandingFieldChange();
    }

    function markSelectedBackgroundImage(url) {
        const library = document.getElementById('bg-image-library');
        if (!library) return;
        library.querySelectorAll('.background-library-item').forEach(item => {
            item.classList.toggle('active', item.dataset.url === url);
        });
    }
    
    /**
     * Handle background image upload — uploads to the shared background route
     * and fills the URL field referenced by the input's data-target attribute.
     */
    async function handleBackgroundFileUpload(e) {
        const file = e.target.files[0];
        if (!file) return;
        
        const maxSize = 8 * 1024 * 1024; // 8 MB
        if (file.size > maxSize) {
            Notifications.error(_('branding.bg_image_too_large'));
            e.target.value = '';
            return;
        }
        const validTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'];
        if (!validTypes.includes(file.type)) {
            Notifications.error(_('branding.bg_image_invalid_type'));
            e.target.value = '';
            return;
        }
        
        const targetId = e.target.dataset.target;
        const nameEl = getBackgroundFileNameElement(e.target);
        const statusEl = getBackgroundUploadStatusElement(e.target);
        setBackgroundUploadStatus(nameEl, file.name, _('branding.status_saving'));
        updateBackgroundUploadPanel(statusEl, {
            state: 'uploading',
            icon: 'sync',
            message: `${file.name} — ${_('branding.status_saving')}`,
            percent: 1
        });
        
        const formData = new FormData();
        formData.append('background', file);
        formData.append('target', backgroundTargetToBrandingKey(targetId));

        const uploadKey = targetId || e.target.id;
        const uploadPromise = (async () => {
            const result = await uploadBackgroundImage(formData, (percent) => {
                setBackgroundUploadStatus(nameEl, file.name, `${percent}%`);
                updateBackgroundUploadPanel(statusEl, {
                    state: 'uploading',
                    icon: 'sync',
                    message: `${file.name} — ${percent}%`,
                    percent
                });
            });
            const urlInput = document.getElementById(targetId);
            if (urlInput) urlInput.value = result.url;
            setBackgroundUploadStatus(nameEl, file.name, result.url || 'OK');
            updateBackgroundUploadPanel(statusEl, {
                state: 'saving',
                icon: 'sync',
                message: `${_('branding.bg_upload_success')} ${_('branding.status_saving')}`,
                percent: 100
            });
            selectBackgroundImageType(targetId);
            if (result.data && typeof result.data === 'object') {
                brandingData = result.data;
                populateBrandingForm(brandingData);
                _brandingSnapshot = JSON.stringify(collectBrandingData());
                _brandingDirty = false;
                setBrandingStatus('saved', _('branding.autosaved'));
                refreshBrandingStylesheet(result.revision || Date.now());
            } else {
                onBrandingFieldChange();
            }
            return result.url;
        })();

        _backgroundUploads.set(uploadKey, uploadPromise);

        let uploadedUrl = '';
        try {
            uploadedUrl = await uploadPromise;
        } catch (err) {
            setBackgroundUploadStatus(nameEl, file.name, err.message || _('errors.server_error'));
            updateBackgroundUploadPanel(statusEl, {
                state: 'error',
                icon: 'error',
                message: err.message || _('errors.server_error'),
                percent: 100
            });
            Notifications.error(err.message || _('errors.server_error'));
        } finally {
            if (_backgroundUploads.get(uploadKey) === uploadPromise) {
                _backgroundUploads.delete(uploadKey);
            }
            e.target.value = '';
        }

        if (uploadedUrl) {
            clearTimeout(_autosaveDebounce);
            await loadBackgroundLibrary(uploadedUrl);
            markSelectedBackgroundImage(uploadedUrl);
            updateBackgroundUploadPanel(statusEl, {
                state: 'success',
                icon: 'check_circle',
                message: `${_('branding.bg_upload_success')} ${_('branding.autosaved')}`,
                percent: 100
            });
            Notifications.success(`${_('branding.bg_upload_success')} ${_('branding.autosaved')}`);
        }
    }

    function getBackgroundFileNameElement(input) {
        const map = {
            'bg-image-file': 'bg-file-name',
            'login-bg-image-file': 'login-bg-file-name',
            'agent-bg-image-file': 'agent-bg-file-name',
            'rdclient-bg-image-file': 'rdclient-bg-file-name'
        };
        return document.getElementById(map[input.id])
            || document.getElementById(input.id.replace('-file', '-file-name'));
    }

    function setBackgroundUploadStatus(el, fileName, status) {
        if (!el) return;
        el.textContent = status ? `${fileName} (${status})` : fileName;
        el.title = el.textContent;
    }

    function syncExistingBackgroundUploadStatuses(data) {
        [
            { targetId: 'bg-image-url', type: data.bgType, url: data.bgImageUrl, labelId: 'bg-file-name' },
            { targetId: 'login-bg-image-url', type: data.loginBgType, url: data.loginBgImageUrl, labelId: 'login-bg-file-name' },
            { targetId: 'agent-bg-image-url', type: data.agentBgType, url: data.agentBgImageUrl, labelId: 'agent-bg-file-name' },
            { targetId: 'rdclient-bg-image-url', type: data.rdclientBgType, url: data.rdclientBgImageUrl, labelId: 'rdclient-bg-file-name' }
        ].forEach(item => {
            const statusEl = getBackgroundUploadStatusElementByTarget(item.targetId);
            const labelEl = document.getElementById(item.labelId);
            if (!item.url || item.type !== 'image') {
                if (statusEl) statusEl.hidden = true;
                if (labelEl) labelEl.textContent = '';
                return;
            }
            const fileName = item.url.split('/').pop() || item.url;
            setBackgroundUploadStatus(labelEl, fileName, item.url);
            updateBackgroundUploadPanel(statusEl, {
                state: 'success',
                icon: 'check_circle',
                message: `${_('branding.status_saved')}: ${item.url}`,
                percent: 100
            });
        });
    }

    function getBackgroundUploadStatusElement(input) {
        return getBackgroundUploadStatusElementByTarget(input.dataset.target);
    }

    function getBackgroundUploadStatusElementByTarget(targetId) {
        const map = {
            'bg-image-url': 'bg-upload-status',
            'login-bg-image-url': 'login-bg-upload-status',
            'agent-bg-image-url': 'agent-bg-upload-status',
            'rdclient-bg-image-url': 'rdclient-bg-upload-status'
        };
        return document.getElementById(map[targetId]);
    }

    function updateBackgroundUploadPanel(el, { state, icon, message, percent }) {
        if (!el) return;
        el.hidden = false;
        el.classList.remove('is-uploading', 'is-saving', 'is-success', 'is-error');
        if (state) el.classList.add(`is-${state}`);
        const iconEl = el.querySelector('.branding-upload-status-icon');
        const messageEl = el.querySelector('.branding-upload-message');
        const fillEl = el.querySelector('.branding-upload-progress-fill');
        if (iconEl && icon) iconEl.textContent = icon;
        if (messageEl) messageEl.textContent = message || '';
        if (fillEl && Number.isFinite(percent)) {
            fillEl.style.width = `${Math.max(0, Math.min(100, percent))}%`;
        }
    }

    function uploadBackgroundImage(formData, onProgress) {
        return new Promise((resolve, reject) => {
            const xhr = new XMLHttpRequest();
            xhr.open('POST', '/api/settings/branding/upload-background');
            xhr.withCredentials = true;
            const token = window.BetterDesk?.csrfToken || '';
            if (token) xhr.setRequestHeader('x-csrf-token', token);
            xhr.responseType = 'json';

            xhr.upload.onprogress = (event) => {
                if (!event.lengthComputable || typeof onProgress !== 'function') return;
                const percent = Math.max(1, Math.min(99, Math.round((event.loaded / event.total) * 100)));
                onProgress(percent);
            };

            xhr.onload = () => {
                const result = xhr.response || parseUploadJsonResponse(xhr.responseText);
                if (xhr.status < 200 || xhr.status >= 300 || !result?.success) {
                    reject(new Error(result?.error || `Upload failed (${xhr.status})`));
                    return;
                }
                if (typeof onProgress === 'function') onProgress(100);
                resolve(result);
            };

            xhr.onerror = () => reject(new Error('Upload failed'));
            xhr.onabort = () => reject(new Error('Upload cancelled'));
            xhr.send(formData);
        });
    }

    function parseUploadJsonResponse(text) {
        if (!text) return null;
        try {
            return JSON.parse(text);
        } catch (_) {
            return null;
        }
    }

    function selectBackgroundImageType(targetId) {
        const map = {
            'bg-image-url': ['bg-type', 'bg'],
            'login-bg-image-url': ['login-bg-type', 'login-bg'],
            'agent-bg-image-url': ['agent-bg-type', 'agent-bg'],
            'rdclient-bg-image-url': ['rdclient-bg-type', 'rdclient-bg']
        };
        const cfg = map[targetId];
        if (!cfg) return;
        const [radioName, prefix] = cfg;
        const imageRadio = document.querySelector(`input[name="${radioName}"][value="image"]`);
        if (imageRadio && !imageRadio.checked) {
            imageRadio.checked = true;
            showBackgroundPanel(prefix, 'image');
        }
    }

    function backgroundTargetToBrandingKey(targetId) {
        const map = {
            'bg-image-url': 'bgImageUrl',
            'login-bg-image-url': 'loginBgImageUrl',
            'agent-bg-image-url': 'agentBgImageUrl',
            'rdclient-bg-image-url': 'rdclientBgImageUrl'
        };
        return map[targetId] || '';
    }
    
    /**
     * Initialize logo type selector
     */
    function initLogoTypeSelector() {
        const radios = document.querySelectorAll('input[name="logo-type"]');
        radios.forEach(radio => {
            radio.addEventListener('change', () => {
                showLogoPanel(radio.value);
            });
        });
        
        // File upload handler
        document.getElementById('logo-image-file')?.addEventListener('change', handleLogoFileUpload);
    }
    
    /**
     * Show the correct logo config panel
     */
    function showLogoPanel(type) {
        document.querySelectorAll('.logo-config-panel').forEach(p => p.classList.add('hidden'));
        const panel = document.getElementById(`logo-${type}-panel`);
        if (panel) panel.classList.remove('hidden');
    }
    
    /**
     * Handle logo image file upload — uploads to server disk and fills URL field
     */
    async function handleLogoFileUpload(e) {
        const file = e.target.files[0];
        if (!file) return;
        
        const maxSize = 2 * 1024 * 1024; // 2 MB
        if (file.size > maxSize) {
            Notifications.error(_('branding.logo_image_too_large'));
            e.target.value = '';
            return;
        }
        
        const validTypes = ['image/png', 'image/jpeg', 'image/gif', 'image/webp', 'image/svg+xml'];
        if (!validTypes.includes(file.type)) {
            Notifications.error(_('branding.logo_image_invalid_type'));
            e.target.value = '';
            return;
        }
        
        // Show filename
        const nameEl = document.getElementById('logo-file-name');
        if (nameEl) nameEl.textContent = file.name;

        // Upload to server
        const formData = new FormData();
        formData.append('logo', file);

        try {
            const resp = await fetch('/api/settings/branding/upload-logo', {
                method: 'POST',
                headers: { 'x-csrf-token': window.BetterDesk?.csrfToken || '' },
                body: formData
            });
            const result = await resp.json();
            if (!resp.ok || !result.success) {
                throw new Error(result.error || 'Upload failed');
            }
            const urlInput = document.getElementById('logo-image-url');
            if (urlInput) urlInput.value = result.url;
            Notifications.success(_('branding.logo_upload_success'));
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }
    
    /**
     * Initialize color picker sync (picker <-> hex input)
     */
    function initColorPickers() {
        document.querySelectorAll('.color-picker').forEach(picker => {
            picker.addEventListener('input', () => {
                const key = picker.dataset.color;
                const hex = document.querySelector(`.color-hex[data-color="${key}"]`);
                if (hex) hex.value = picker.value;
                const customRadio = document.querySelector('input[name="theme-mode"][value="custom"]');
                if (customRadio) customRadio.checked = true;
                onBrandingFieldChange();
            });
        });
        
        document.querySelectorAll('.color-hex').forEach(hex => {
            hex.addEventListener('input', () => {
                const key = hex.dataset.color;
                const picker = document.querySelector(`.color-picker[data-color="${key}"]`);
                if (picker && /^#[0-9a-fA-F]{6}$/.test(hex.value)) {
                    picker.value = hex.value;
                }
                const customRadio = document.querySelector('input[name="theme-mode"][value="custom"]');
                if (customRadio) customRadio.checked = true;
                onBrandingFieldChange();
            });
        });

        document.querySelectorAll('input[name="theme-mode"]').forEach(radio => {
            radio.addEventListener('change', () => {
                if (!radio.checked) return;
                if (radio.value === 'light') {
                    applyBuiltInPalette(window.BetterDesk?.themePalettes?.light || {});
                    const glassColor = document.getElementById('glass-color');
                    const glassPicker = document.getElementById('glass-color-picker');
                    if (glassColor) glassColor.value = '#ffffff';
                    if (glassPicker) glassPicker.value = '#ffffff';
                } else if (radio.value === 'dark') {
                    applyBuiltInPalette(window.BetterDesk?.themePalettes?.dark || {});
                    const glassColor = document.getElementById('glass-color');
                    const glassPicker = document.getElementById('glass-color-picker');
                    if (glassColor) glassColor.value = '#161b22';
                    if (glassPicker) glassPicker.value = '#161b22';
                }
                onBrandingFieldChange();
            });
        });
    }

    function applyBuiltInPalette(colors) {
        Object.entries(colors).forEach(([key, value]) => {
            const picker = document.querySelector(`.color-picker[data-color="${key}"]`);
            const hex = document.querySelector(`.color-hex[data-color="${key}"]`);
            if (picker) picker.value = value;
            if (hex) hex.value = value;
        });
    }
    
    /**
     * Collect branding form data
     */
    function collectBrandingData() {
        const data = {
            appName: document.getElementById('brand-name')?.value || 'BetterDesk',
            appDescription: document.getElementById('brand-description')?.value || '',
            logoType: document.querySelector('input[name="logo-type"]:checked')?.value || 'icon',
            logoIcon: document.getElementById('logo-icon-name')?.value || 'dns',
            logoSvg: document.getElementById('logo-svg-input')?.value || '',
            logoUrl: document.getElementById('logo-image-url')?.value || '',
            logoText: document.getElementById('logo-text-input')?.value || '',
            logoTextAccent: document.getElementById('logo-text-accent')?.value || '',
            fontHeading: document.getElementById('font-heading-value')?.value || '',
            fontBody: document.getElementById('font-body-value')?.value || '',
            colors: {}
        };
        
        // Collect colors
        document.querySelectorAll('.color-hex').forEach(hex => {
            const key = hex.dataset.color;
            const value = hex.value.trim();
            if (value && /^#[0-9a-fA-F]{6}$/.test(value)) {
                data.colors[key] = value;
            }
        });

        data.themeMode = document.querySelector('input[name="theme-mode"]:checked')?.value || 'dark';
        
        // Background & appearance (console)
        data.bgType = document.querySelector('input[name="bg-type"]:checked')?.value || 'none';
        data.bgColor = document.getElementById('bg-color')?.value.trim() || '';
        data.bgGradient = document.getElementById('bg-gradient')?.value.trim() || '';
        data.bgImageUrl = document.getElementById('bg-image-url')?.value.trim() || '';
        data.bgBlur = document.getElementById('bg-blur')?.value || '';
        data.bgOverlay = document.getElementById('bg-overlay')?.value || '';
        data.bgSize = document.getElementById('bg-size')?.value || 'cover';

        // Glass surfaces
        data.glassEnabled = document.getElementById('glass-enabled')?.checked ? 'true' : 'false';
        data.glassColor = document.getElementById('glass-color')?.value.trim() || '';
        data.glassBlur = document.getElementById('glass-blur')?.value || '';
        data.glassOpacity = document.getElementById('glass-opacity')?.value || '';
        
        // Login page
        data.loginBgType = document.querySelector('input[name="login-bg-type"]:checked')?.value || 'inherit';
        data.loginBgColor = document.getElementById('login-bg-color')?.value.trim() || '';
        data.loginBgGradient = document.getElementById('login-bg-gradient')?.value.trim() || '';
        data.loginBgImageUrl = document.getElementById('login-bg-image-url')?.value.trim() || '';
        data.loginBgOverlay = document.getElementById('login-bg-overlay')?.value || '';
        data.loginTitle = document.getElementById('login-title')?.value.trim() || '';
        data.loginSubtitle = document.getElementById('login-subtitle')?.value.trim() || '';
        data.loginPromoMode = document.querySelector('input[name="login-promo-mode"]:checked')?.value || 'classic';
        data.loginSlides = collectLoginSlidesFromDom();
        
        // Agent download page
        data.agentBgType = document.querySelector('input[name="agent-bg-type"]:checked')?.value || 'none';
        data.agentBgColor = document.getElementById('agent-bg-color')?.value.trim() || '';
        data.agentBgGradient = document.getElementById('agent-bg-gradient')?.value.trim() || '';
        data.agentBgImageUrl = document.getElementById('agent-bg-image-url')?.value.trim() || '';
        data.agentShowPoweredBy = document.getElementById('agent-show-powered')?.checked ? 'true' : 'false';

        // RdClient / remote dashboard
        data.rdclientBgType = document.querySelector('input[name="rdclient-bg-type"]:checked')?.value || 'inherit';
        data.rdclientBgColor = document.getElementById('rdclient-bg-color')?.value.trim() || '';
        data.rdclientBgGradient = document.getElementById('rdclient-bg-gradient')?.value.trim() || '';
        data.rdclientBgImageUrl = document.getElementById('rdclient-bg-image-url')?.value.trim() || '';
        data.rdclientBgOverlay = document.getElementById('rdclient-bg-overlay')?.value || '';
        data.rdclientBgSize = document.getElementById('rdclient-bg-size')?.value || 'cover';
        
        // Footer & custom CSS
        data.footerText = document.getElementById('footer-text')?.value.trim() || '';
        data.showPoweredBy = document.getElementById('show-powered')?.checked ? 'true' : 'false';
        data.customCss = document.getElementById('custom-css')?.value || '';
        
        return data;
    }
    
    /**
     * Font picker state
     */
    let _fontSearchTimeout = null;
    let _fontCategory = '';

    /**
     * Set font picker value
     */
    function setFontPickerValue(slot, family) {
        const valueInput = document.getElementById(`font-${slot}-value`);
        const currentLabel = document.getElementById(`font-${slot}-current`);
        const clearBtn = document.querySelector(`#font-${slot}-slot .font-clear-btn`);
        
        if (valueInput) valueInput.value = family || '';
        if (currentLabel) currentLabel.textContent = family || _('branding.font_system_default');
        if (clearBtn) clearBtn.style.display = family ? 'inline-flex' : 'none';
    }

    /**
     * Initialize font pickers
     */
    function initFontPickers() {
        ['heading', 'body'].forEach(slot => {
            const searchInput = document.getElementById(`font-${slot}-search`);
            const dropdown = document.getElementById(`font-${slot}-dropdown`);
            const clearBtn = document.querySelector(`#font-${slot}-slot .font-clear-btn`);
            
            if (!searchInput || !dropdown) return;

            // Search input
            searchInput.addEventListener('input', () => {
                clearTimeout(_fontSearchTimeout);
                _fontSearchTimeout = setTimeout(() => {
                    searchFonts(slot, searchInput.value.trim());
                }, 300);
            });

            searchInput.addEventListener('focus', () => {
                if (!dropdown.children.length) {
                    searchFonts(slot, '');
                }
                dropdown.style.display = 'block';
            });

            // Close dropdown on outside click
            document.addEventListener('click', (e) => {
                if (!e.target.closest(`#font-${slot}-slot`)) {
                    dropdown.style.display = 'none';
                }
            });

            // Clear button
            if (clearBtn) {
                clearBtn.addEventListener('click', () => {
                    setFontPickerValue(slot, '');
                });
            }
        });

        // Category filter buttons
        document.querySelectorAll('.font-cat-btn').forEach(btn => {
            btn.addEventListener('click', () => {
                document.querySelectorAll('.font-cat-btn').forEach(b => b.classList.remove('active'));
                btn.classList.add('active');
                _fontCategory = btn.dataset.category || '';
                // Re-search both slots with new category
                ['heading', 'body'].forEach(slot => {
                    const searchInput = document.getElementById(`font-${slot}-search`);
                    const dropdown = document.getElementById(`font-${slot}-dropdown`);
                    if (searchInput && dropdown && dropdown.style.display === 'block') {
                        searchFonts(slot, searchInput.value.trim());
                    }
                });
            });
        });

        // Load local fonts count
        loadLocalFontCount();
    }

    /**
     * Search fonts and populate dropdown
     */
    async function searchFonts(slot, query) {
        const dropdown = document.getElementById(`font-${slot}-dropdown`);
        if (!dropdown) return;

        try {
            const params = new URLSearchParams();
            if (query) params.set('q', query);
            if (_fontCategory) params.set('category', _fontCategory);
            if (_fontSource === 'google') params.set('source', 'google');
            
            const fonts = await Utils.api(`/api/settings/fonts?${params}`);
            
            dropdown.innerHTML = '';
            
            if (!fonts || !fonts.length) {
                dropdown.innerHTML = '<div class="font-dropdown-empty">No fonts found</div>';
                dropdown.style.display = 'block';
                return;
            }

            fonts.forEach(font => {
                const item = document.createElement('div');
                item.className = 'font-dropdown-item';
                
                item.innerHTML = `
                    <span class="font-item-name">${Utils.escapeHtml(font.family)}</span>
                    <span class="font-item-meta">
                        <span class="font-item-category">${Utils.escapeHtml(font.category)}</span>
                        ${font.downloaded ? '<span class="font-item-local" title="Downloaded">●</span>' : ''}
                    </span>
                `;
                
                item.addEventListener('click', async () => {
                    // Auto-download if not yet cached
                    if (!font.downloaded) {
                        item.classList.add('font-downloading');
                        try {
                            await Utils.api('/api/settings/fonts/download', {
                                method: 'POST',
                                body: { family: font.family }
                            });
                            loadLocalFontCount();
                        } catch (e) {
                            // Still use via CDN even if download fails
                            console.warn('Font download failed, using CDN:', e);
                        }
                        item.classList.remove('font-downloading');
                    }
                    
                    setFontPickerValue(slot, font.family);
                    dropdown.style.display = 'none';
                });
                
                dropdown.appendChild(item);
            });
            
            dropdown.style.display = 'block';
        } catch (error) {
            console.error('Font search failed:', error);
            dropdown.innerHTML = '<div class="font-dropdown-empty">Search failed</div>';
            dropdown.style.display = 'block';
        }
    }

    /**
     * Load local font count
     */
    async function loadLocalFontCount() {
        try {
            const fonts = await Utils.api('/api/settings/fonts/local');
            const counter = document.getElementById('font-local-count');
            if (counter && Array.isArray(fonts)) {
                counter.textContent = fonts.length;
            }
        } catch (e) {
            // ignore
        }
    }

    /**
     * Initialize branding action buttons
     */
    function initBrandingActions() {
        document.getElementById('branding-save-btn')?.addEventListener('click', () => saveBrandingNow());
        document.getElementById('branding-revert-btn')?.addEventListener('click', revertBrandingChanges);
        
        document.getElementById('branding-export-btn')?.addEventListener('click', async () => {
            try {
                const response = await Utils.api('/api/settings/branding/export');
                const blob = new Blob([JSON.stringify(response, null, 2)], { type: 'application/json' });
                const url = URL.createObjectURL(blob);
                const a = document.createElement('a');
                a.href = url;
                a.download = 'betterdesk-theme.json';
                a.click();
                URL.revokeObjectURL(url);
                Notifications.success(_('branding.exported'));
            } catch (error) {
                Notifications.error(error.message || _('errors.server_error'));
            }
        });
        
        // Import
        document.getElementById('branding-import-input')?.addEventListener('change', async (e) => {
            const file = e.target.files[0];
            if (!file) return;
            
            try {
                const text = await file.text();
                const preset = JSON.parse(text);
                
                await Utils.api('/api/settings/branding/import', {
                    method: 'POST',
                    body: preset
                });
                
                const fresh = await Utils.api('/api/settings/branding');
                brandingData = fresh.data || fresh;
                populateBrandingForm(brandingData);
                _brandingSnapshot = JSON.stringify(collectBrandingData());
                _brandingDirty = false;
                setBrandingStatus('saved');
                refreshBrandingStylesheet(Date.now());
                Notifications.success(_('branding.imported'));
                
            } catch (error) {
                Notifications.error(error.message || _('branding.import_error'));
            }
            
            // Reset file input
            e.target.value = '';
        });
        
        // Reset
        document.getElementById('branding-reset-btn')?.addEventListener('click', async () => {
            if (!(await brandingConfirm(_('branding.reset_confirm'), { danger: true }))) return;
            
            try {
                await Utils.api('/api/settings/branding/reset', { method: 'POST' });
                const fresh = await Utils.api('/api/settings/branding');
                brandingData = fresh.data || fresh;
                populateBrandingForm(brandingData);
                _brandingSnapshot = JSON.stringify(collectBrandingData());
                _brandingDirty = false;
                setBrandingStatus('saved');
                refreshBrandingStylesheet(Date.now());
                Notifications.success(_('branding.reset_success'));
            } catch (error) {
                Notifications.error(error.message || _('errors.server_error'));
            }
        });
    }
    
    // ==================== Backup & Restore ======================================
    
    function initBackupSection() {
        loadBackupStats();
        initScheduledBackupSection();
        
        // Download backup
        document.getElementById('backup-download-btn')?.addEventListener('click', async () => {
            const btn = document.getElementById('backup-download-btn');
            if (!btn) return;
            btn.disabled = true;
            btn.innerHTML = '<span class="material-icons spinning">sync</span> ' + _('backup.creating');
            
            try {
                const fetchHeaders = {};
                if (window.BetterDesk && window.BetterDesk.csrfToken) {
                    fetchHeaders['X-CSRF-Token'] = window.BetterDesk.csrfToken;
                }
                const response = await fetch('/api/settings/backup', {
                    credentials: 'same-origin',
                    headers: fetchHeaders
                });
                if (!response.ok) throw new Error('Backup failed');
                
                const blob = await response.blob();
                const url = URL.createObjectURL(blob);
                const a = document.createElement('a');
                a.href = url;
                // Prefer the server-provided filename (full backup .tar.gz).
                let filename = '';
                const disp = response.headers.get('Content-Disposition') || '';
                const match = disp.match(/filename="?([^";]+)"?/i);
                if (match) filename = match[1];
                if (!filename) {
                    const date = new Date().toISOString().slice(0, 10);
                    filename = `betterdesk-backup-${date}.tar.gz`;
                }
                a.download = filename;
                a.click();
                URL.revokeObjectURL(url);
                
                Notifications.success(_('backup.download_success'));
            } catch (error) {
                Notifications.error(error.message || _('errors.server_error'));
            } finally {
                btn.disabled = false;
                btn.innerHTML = '<span class="material-icons">download</span> ' + _('backup.download');
            }
        });
        
        // Restore from file
        document.getElementById('restore-file-input')?.addEventListener('change', async (e) => {
            const file = e.target.files[0];
            if (!file) return;
            
            const name = file.name.toLowerCase();
            const isArchive = name.endsWith('.gz') || name.endsWith('.tar.gz');
            const isJson = name.endsWith('.json');
            if (!isArchive && !isJson) {
                Notifications.error(_('backup.invalid_format'));
                e.target.value = '';
                return;
            }
            
            if (!await settingsConfirmCritical({
                title: tSettings('confirm.backup_restore_title', 'Restore backup?'),
                message: tSettings('confirm.backup_restore', _('backup.restore_confirm')),
                confirmLabel: _('backup.upload'),
                icon: 'restore',
                danger: true
            })) {
                e.target.value = '';
                return;
            }
            
            const resultEl = document.getElementById('restore-result');
            const label = document.getElementById('restore-upload-label');
            
            try {
                // Build FormData with restore options. The server auto-detects the
                // archive format (gzip magic bytes) vs a legacy JSON snapshot.
                const formData = new FormData();
                formData.append('backup', file);
                // Full disaster-recovery archive options
                formData.append('restoreDatabase', document.getElementById('restore-database')?.checked ?? true);
                formData.append('restoreUploads', document.getElementById('restore-uploads')?.checked ?? true);
                formData.append('restoreSecrets', document.getElementById('restore-secrets')?.checked ?? false);
                formData.append('restoreEnv', document.getElementById('restore-env')?.checked ?? false);
                formData.append('restoreGoDb', document.getElementById('restore-godb')?.checked ?? false);
                
                if (label) label.classList.add('loading');
                
                const headers = {};
                if (window.BetterDesk && window.BetterDesk.csrfToken) {
                    headers['X-CSRF-Token'] = window.BetterDesk.csrfToken;
                }
                
                const response = await fetch('/api/settings/restore', {
                    method: 'POST',
                    credentials: 'same-origin',
                    headers: headers,
                    body: formData
                });
                
                const result = await response.json();
                
                if (result.success) {
                    Notifications.success(_('backup.restore_success'));
                    showRestoreResult(result.data, resultEl);
                    if (result.data && result.data.requiresRestart) {
                        Notifications.warning(_('backup.restart_required'));
                    }
                } else {
                    Notifications.error(result.error || _('errors.server_error'));
                }
            } catch (error) {
                Notifications.error(error.message || _('errors.server_error'));
            } finally {
                e.target.value = '';
                if (label) label.classList.remove('loading');
            }
        });
    }

    async function initScheduledBackupSection() {
        const form = document.getElementById('scheduled-backup-form');
        if (!form) return;
        const enabled = document.getElementById('scheduled-backup-enabled');
        const interval = document.getElementById('scheduled-backup-interval');
        const retention = document.getElementById('scheduled-backup-retention');
        const destinationType = document.getElementById('scheduled-backup-destination-type');
        const destinationPath = document.getElementById('scheduled-backup-path');
        const pathGroup = document.getElementById('scheduled-backup-path-group');
        const statusEl = document.getElementById('scheduled-backup-status');
        const showStatus = (message, ok = true) => {
            if (!statusEl) return;
            statusEl.style.display = 'block';
            statusEl.innerHTML = `<p class="${ok ? 'restore-ok' : 'restore-warn'}">${Utils.escapeHtml(message)}</p>`;
        };
        const syncPathVisibility = () => {
            if (pathGroup) pathGroup.hidden = destinationType?.value !== 'path';
        };
        destinationType?.addEventListener('change', syncPathVisibility);
        syncPathVisibility();

        const renderStatus = (status) => {
            if (!status?.lastAttemptAt) return;
            const label = status.lastError
                ? `${_('backup.schedule_last_run')}: ${status.lastError}`
                : `${_('backup.schedule_last_run')}: ${status.lastSuccessAt || status.lastAttemptAt}`;
            showStatus(label, !status.lastError);
        };

        try {
            const data = await Utils.api('/api/settings/backup/schedule');
            const schedule = data?.schedule || {};
            if (enabled) enabled.checked = !!schedule.enabled;
            if (interval) interval.value = String(schedule.intervalHours || 24);
            if (retention) retention.value = String(schedule.retentionCount || 7);
            if (destinationType) destinationType.value = schedule.destinationType || 'local';
            if (destinationPath) destinationPath.value = schedule.destinationPath || '';
            syncPathVisibility();
            renderStatus(data?.status);
        } catch (err) {
            showStatus(err.message || _('errors.server_error'), false);
        }

        form.addEventListener('submit', async (event) => {
            event.preventDefault();
            try {
                const saved = await Utils.api('/api/settings/backup/schedule', {
                    method: 'PUT',
                    body: {
                        enabled: !!enabled?.checked,
                        intervalHours: Number(interval?.value || 24),
                        retentionCount: Number(retention?.value || 7),
                        destinationType: destinationType?.value || 'local',
                        destinationPath: destinationPath?.value || ''
                    }
                });
                if (destinationType) destinationType.value = saved?.destinationType || destinationType.value;
                Notifications.success(_('backup.schedule_saved'));
            } catch (err) {
                showStatus(err.message || _('errors.server_error'), false);
            }
        });

        document.getElementById('scheduled-backup-test-btn')?.addEventListener('click', async () => {
            try {
                const result = await Utils.api('/api/settings/backup/destination/test', {
                    method: 'POST',
                    body: {
                        destinationType: destinationType?.value || 'local',
                        destinationPath: destinationPath?.value || ''
                    }
                });
                showStatus(`${_('backup.schedule_destination_ok')}: ${result?.destination || ''}`);
            } catch (err) {
                showStatus(err.message || _('errors.server_error'), false);
            }
        });

        document.getElementById('scheduled-backup-run-btn')?.addEventListener('click', async () => {
            const button = document.getElementById('scheduled-backup-run-btn');
            if (button) button.disabled = true;
            try {
                const result = await Utils.api('/api/settings/backup/schedule/run', { method: 'POST' });
                showStatus(`${_('backup.schedule_run_success')}: ${result?.filename || ''}`);
                Notifications.success(_('backup.schedule_run_success'));
            } catch (err) {
                showStatus(err.message || _('errors.server_error'), false);
            } finally {
                if (button) button.disabled = false;
            }
        });

        const smbForm = document.getElementById('scheduled-backup-smb-form');
        const smbStatus = document.getElementById('backup-smb-status');
        const smbField = (name) => document.getElementById('backup-smb-' + name);
        const showSmbStatus = (message, ok = true) => {
            if (!smbStatus) return;
            smbStatus.style.display = 'block';
            smbStatus.innerHTML = `<p class="${ok ? 'restore-ok' : 'restore-warn'}">${Utils.escapeHtml(message)}</p>`;
        };
        const smbPayload = () => ({
            host: smbField('host')?.value || '',
            share: smbField('share')?.value || '',
            domain: smbField('domain')?.value || '',
            username: smbField('username')?.value || '',
            password: smbField('password')?.value || '',
            mountPath: smbField('mountPath')?.value || ''
        });
        try {
            const smb = await Utils.api('/api/settings/backup/smb');
            for (const key of ['host', 'share', 'domain', 'username', 'password', 'mountPath']) {
                const field = smbField(key);
                if (field) field.value = smb?.[key] || '';
            }
        } catch (err) {
            showSmbStatus(err.message || _('errors.server_error'), false);
        }
        smbForm?.addEventListener('submit', async (event) => {
            event.preventDefault();
            try {
                await Utils.api('/api/settings/backup/smb', { method: 'PUT', body: smbPayload() });
                Notifications.success(_('backup.smb_saved'));
            } catch (err) {
                showSmbStatus(err.message || _('errors.server_error'), false);
            }
        });
        document.getElementById('backup-smb-test-btn')?.addEventListener('click', async () => {
            try {
                const result = await Utils.api('/api/settings/backup/smb/test', {
                    method: 'POST',
                    body: smbPayload()
                });
                showSmbStatus(`${_('backup.smb_test_success')}: ${result?.target || ''}`);
            } catch (err) {
                showSmbStatus(err.message || _('errors.server_error'), false);
            }
        });
    }
    
    async function loadBackupStats() {
        try {
            const data = await Utils.api('/api/settings/backup/stats');
            if (!data) return;
            
            const setVal = (id, val) => {
                const el = document.getElementById(id);
                if (el) el.textContent = val;
            };
            const yn = (b) => b ? _('common.yes') : _('common.no');
            
            setVal('backup-stat-users', data.users || 0);
            setVal('backup-stat-settings', data.settings || 0);
            setVal('backup-stat-folders', data.folders || 0);
            setVal('backup-stat-groups', (data.userGroups || 0) + (data.deviceGroups || 0));
            setVal('backup-stat-strategies', data.strategies || 0);
            setVal('backup-stat-backend', data.backend === 'betterdesk' ? 'BetterDesk Go' : 'RustDesk');
            const comp = data.components || {};
            setVal('backup-stat-database', (data.dbType === 'postgres' ? 'PostgreSQL' : 'SQLite'));
            setVal('backup-stat-keys', yn(comp.goPrivKey || comp.goApiKey));
            setVal('backup-stat-env', yn(comp.env));
            setVal('backup-stat-uploads', comp.uploads || 0);
        } catch { /* silent */ }
    }
    
    function showRestoreResult(data, el) {
        if (!el) return;
        el.style.display = 'block';
        
        let html = '<div class="restore-result-inner">';
        if (data.restored.length) {
            html += `<p class="restore-ok"><span class="material-icons">check_circle</span> ${_('backup.restored')}: <strong>${Utils.escapeHtml(data.restored.join(', '))}</strong></p>`;
        }
        if (data.skipped.length) {
            html += `<p class="restore-skip"><span class="material-icons">skip_next</span> ${_('backup.skipped')}: ${Utils.escapeHtml(data.skipped.join(', '))}</p>`;
        }
        if (data.warnings && data.warnings.length) {
            html += `<p class="restore-warn"><span class="material-icons">warning</span> ${data.warnings.map(w => Utils.escapeHtml(w)).join('<br>')}</p>`;
        }
        if (data.backupDate) {
            html += `<p class="restore-meta">${_('backup.backup_date')}: ${Utils.escapeHtml(data.backupDate)}</p>`;
        }
        html += '</div>';
        el.innerHTML = html;
    }
    
    // ==================== Self-Update ====================
    
    let _updateState = { remoteSHA: null, changedData: null, dockerMode: false };
    let _updateChannelSaved = null;
    let _updateChannelBusy = false;
    let _updatePreflight = { ready: null, issues: [], warnings: [] };

    function renderUpdateHeroStatus(state, opts = {}) {
        const icon = document.getElementById('update-hero-icon');
        const badge = document.getElementById('update-hero-badge');
        const headline = document.getElementById('update-status-headline');
        const desc = document.getElementById('update-status-desc');
        if (!icon || !headline) return;

        const iconStateByStatus = {
            idle: 'idle',
            checking: 'checking',
            uptodate: 'success',
            available: 'warning',
            baseline: 'success',
            error: 'error'
        };
        icon.dataset.state = iconStateByStatus[state] || 'idle';

        const badgeByStatus = {
            uptodate: { variant: 'success', icon: 'check' },
            available: { variant: 'warning', icon: 'priority_high' },
            baseline: { variant: 'success', icon: 'check' },
            error: { variant: 'error', icon: 'error_outline' }
        };
        const badgeCfg = badgeByStatus[state];
        if (badge) {
            if (badgeCfg) {
                badge.hidden = false;
                badge.className = 'win11-updates-hero-badge win11-updates-hero-badge--' + badgeCfg.variant;
                const badgeIcon = badge.querySelector('.material-icons');
                if (badgeIcon) badgeIcon.textContent = badgeCfg.icon;
            } else {
                badge.hidden = true;
                badge.className = 'win11-updates-hero-badge';
            }
        }

        const messages = {
            idle:      { h: _('updates.title'), d: _('updates.desc') },
            checking:  { h: _('updates.checking'), d: _('updates.desc') },
            uptodate:  { h: _('updates.up_to_date'), d: opts.detail || _('updates.desc') },
            available: { h: _('updates.update_available'), d: opts.detail || _('updates.desc') },
            baseline:  { h: _('updates.baseline_set'), d: _('updates.desc') },
            error:     { h: _('updates.install_failed'), d: opts.detail || _('updates.desc') }
        };
        const msg = messages[state] || messages.idle;
        headline.textContent = msg.h;
        if (desc) desc.textContent = msg.d;
    }
    
    function initUpdateSection() {
        const checkBtn = document.getElementById('update-check-btn');
        const installBtn = document.getElementById('update-install-btn');
        
        if (!checkBtn) return;
        
        checkBtn.addEventListener('click', checkForUpdates);
        installBtn?.addEventListener('click', installUpdate);

        const rebuildBtn = document.getElementById('update-rebuild-server-btn');
        rebuildBtn?.addEventListener('click', rebuildServerBinary);
        document.getElementById('update-rebuild-error-dismiss')
            ?.addEventListener('click', hideRebuildServerError);
        loadServerBinaryStatus();
        loadConsoleNativeStatus();

        const brokerRecheckBtn = document.getElementById('update-broker-recheck-btn');
        brokerRecheckBtn?.addEventListener('click', () => loadBrokerMaintenanceStatus({ notifyOk: true }));
        loadBrokerMaintenanceStatus();

        loadUpdateChannel();
        const channelSelect = document.getElementById('update-channel-select');
        channelSelect?.addEventListener('change', onUpdateChannelSelectChange);

        loadUpdateBackups();
        loadBackupRetention();
        loadLastUpdateResult();
        loadUpdateBackupPreference();
        renderUpdateHeroStatus('idle');
    }

    async function loadUpdateBackupPreference() {
        const toggle = document.getElementById('update-backup-toggle');
        if (!toggle) return;
        try {
            const data = await Utils.api('/api/settings/updates/backup-before');
            toggle.checked = !data || data.enabled !== false;
        } catch (_) { /* keep the default checked state */ }
        toggle.addEventListener('change', async () => {
            try {
                await Utils.api('/api/settings/updates/backup-before', {
                    method: 'PUT',
                    body: { enabled: !!toggle.checked }
                });
            } catch (_) { /* non-fatal preference */ }
        });
    }

    function renderUpdateChannelBadge(data) {
        const badge = document.getElementById('update-channel-active-badge');
        if (!badge || !data?.channel) return;
        const isDev = data.channel === 'development';
        badge.className = `badge badge-sm ${isDev ? 'badge-warning' : 'badge-success'}`;
        badge.textContent = isDev ? _('updates.channel_development') : _('updates.channel_stable');
    }

    async function loadUpdateChannel() {
        const select = document.getElementById('update-channel-select');
        const branchEl = document.getElementById('update-channel-branch');
        if (!select) return;
        try {
            const payload = await Utils.api('/api/settings/updates/channel');
            const data = payload?.data ?? payload;
            _updateChannelSaved = data?.channel || 'stable';
            if (data?.channel) select.value = data.channel;
            renderUpdateChannelBadge(data);
            if (branchEl) {
                branchEl.textContent = data?.branch
                    ? `${data.branch} · ${data.owner || 'UNITRONIX'}/${data.repo || 'BetterDesk'}`
                    : '—';
            }
        } catch (_e) {
            if (branchEl) branchEl.textContent = '—';
        }
    }

    function channelToBranch(channel) {
        return channel === 'development' ? 'dev' : 'main';
    }

    async function onUpdateChannelSelectChange() {
        if (_updateChannelBusy) return;
        const select = document.getElementById('update-channel-select');
        if (!select) return;

        const channel = select.value;
        if (channel === _updateChannelSaved) return;

        const previous = _updateChannelSaved || 'stable';
        const confirmed = await Modal.confirm({
            title: _('updates.channel_save'),
            message: _('updates.channel_confirm_switch', {
                from: channelToBranch(previous),
                to: channelToBranch(channel)
            }),
            confirmLabel: _('updates.channel_save'),
            confirmIcon: 'alt_route'
        });

        if (!confirmed) {
            select.value = _updateChannelSaved || 'stable';
            return;
        }

        await persistUpdateChannel(channel, select);
    }

    async function persistUpdateChannel(channel, selectEl) {
        _updateChannelBusy = true;
        if (selectEl) selectEl.disabled = true;
        try {
            const payload = await Utils.api('/api/settings/updates/channel', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ channel })
            });
            const data = payload?.data ?? payload;
            _updateChannelSaved = channel;
            await loadUpdateChannel();
            Notifications.success(_('updates.channel_saved'));
            if (data?.previousBranch && data.previousBranch !== data.branch) {
                _updateState.remoteSHA = null;
                _updateState.changedData = null;
                const detailsSection = document.getElementById('update-details-section');
                if (detailsSection) detailsSection.style.display = 'none';
                const remoteEl = document.getElementById('update-remote-version');
                if (remoteEl) remoteEl.textContent = '—';
                const statusRow = document.getElementById('update-status-row');
                if (statusRow) statusRow.style.display = 'none';
            }
        } catch (error) {
            if (selectEl) selectEl.value = _updateChannelSaved || 'stable';
            Notifications.error(error.message || _('updates.channel_save_failed'));
        } finally {
            _updateChannelBusy = false;
            if (selectEl) selectEl.disabled = false;
        }
    }

    async function loadLastUpdateResult() {
        const host = document.getElementById('update-alerts');
        if (!host) return;
        let banner = document.getElementById('update-last-result-banner');
        try {
            const payload = await Utils.api('/api/settings/updates/last-result');
            const record = payload?.data ?? payload;
            if (!record || (!record.failed?.length && !record.servicesFailed?.length && !record.consoleRestartBlocked)) {
                if (banner) banner.remove();
                return;
            }
            if (!banner) {
                banner = document.createElement('div');
                banner.id = 'update-last-result-banner';
                banner.className = 'update-stale-warning';
                banner.style.marginTop = '12px';
                host.appendChild(banner);
            }
            const lines = [];
            lines.push(`<strong>${Utils.escapeHtml(_('updates.complete_with_errors'))}</strong>`);
            lines.push(`<div style="font-size:12px;margin-top:6px;">SHA: ${Utils.escapeHtml(String(record.sha || '').slice(0, 7))} · ${Utils.escapeHtml(record.savedAt || '')}</div>`);
            for (const f of (record.failed || [])) {
                lines.push(`<div style="font-size:12px;color:var(--danger,#e34935);">${Utils.escapeHtml(f.file)}: ${Utils.escapeHtml(f.error || '')}</div>`);
            }
            for (const s of (record.servicesFailed || [])) {
                lines.push(`<div style="font-size:12px;color:var(--danger,#e34935);">${Utils.escapeHtml(s.service)}: ${Utils.escapeHtml(s.error || '')}</div>`);
            }
            if (record.consoleRestartBlocked) {
                lines.push(`<div style="font-size:12px;color:var(--danger,#e34935);">${Utils.escapeHtml(record.consoleRestartBlocked)}</div>`);
            }
            banner.innerHTML = lines.join('');
        } catch (_) {
            /* optional panel */
        }
    }

    function serverVersionMismatchText(status) {
        return updateI18n(
            'settings.go_server_version_mismatch',
            'The running Go server reports {running}, but this panel expects {product}. Update again, then run Build & deploy server so systemd starts the deployed binary.'
        )
            .replace('{running}', String(status.runningVersion || '?'))
            .replace('{product}', String(status.productVersion || '?'));
    }

    async function loadServerBinaryStatus() {
        const warning = document.getElementById('update-stale-warning');
        if (!warning) return;
        try {
            const status = await Utils.api('/api/settings/updates/server-binary/status');
            if (status && status.dockerMode) {
                warning.style.display = 'none';
                return;
            }
            if (status && status.stale) {
                const detailEl = document.getElementById('update-stale-detail');
                if (detailEl) {
                    if (status.mismatch) {
                        // Panel version and the running process disagree (#568):
                        // the update installed a binary systemd is not starting.
                        detailEl.textContent = serverVersionMismatchText(status);
                    } else if (status.detail) {
                        detailEl.textContent = `${_('updates.server_stale_desc')} (${status.detail})`;
                    } else {
                        detailEl.textContent = _('updates.server_stale_desc');
                    }
                }
                warning.style.display = '';
            } else {
                warning.style.display = 'none';
            }
        } catch (_e) {
            warning.style.display = 'none';
        }
    }

    function consoleNativeMismatchText(status) {
        const native = status && status.native ? status.native : {};
        const crashed = (native.crashed || []).map((entry) => `${entry.pkg} (${entry.signal})`);
        const failed = native.failed || [];
        const names = crashed.length ? crashed : failed;
        return updateI18n(
            'updates.console_native_hint',
            'A console dependency was built for a different Node ABI and crashes on load (status=11/SEGV with no log output). From the install tree: sudo ./betterdesk.sh → Repair → Repair console dependencies. If that menu entry is missing, refresh betterdesk.sh via Update, then retry; or run npm rebuild in the console directory and systemctl restart betterdesk-console.'
        ).replace('{packages}', names.join(', ') || '?')
            .replace('{node}', String(status.nodeVersion || '?'))
            .replace('{abi}', String(status.abi || '?'));
    }

    async function loadConsoleNativeStatus() {
        const warning = document.getElementById('update-console-native-warning');
        if (!warning) return;
        try {
            const status = await Utils.api('/api/settings/updates/console-dependencies/status');
            if (!status || !status.mismatch) {
                warning.style.display = 'none';
                return;
            }
            const detailEl = document.getElementById('update-console-native-detail');
            if (detailEl) detailEl.textContent = consoleNativeMismatchText(status);
            warning.style.display = '';
        } catch (_e) {
            warning.style.display = 'none';
        }
    }

    function renderBrokerMaintenanceBanner(status) {
        const banner = document.getElementById('update-broker-maintenance');
        if (!banner) return;
        const required = !!(status && status.applicable && status.required);
        if (!required) {
            banner.style.display = 'none';
            return;
        }

        const detailEl = document.getElementById('update-broker-maintenance-detail');
        const commandEl = document.getElementById('update-broker-maintenance-command');
        const titleEl = document.getElementById('update-broker-maintenance-title');
        if (titleEl) titleEl.textContent = _('updates.broker_maintenance_title');
        if (detailEl) {
            if (status.reason === 'stale') {
                detailEl.textContent = updateI18n(
                    'updates.broker_maintenance_stale',
                    'The installed root update broker is older than this panel (v{installed} < v{required}). Run the one-time root command below, then click Recheck.'
                )
                    .replace('{installed}', String(status.version ?? '?'))
                    .replace('{required}', String(status.expectedVersion ?? '?'));
            } else {
                detailEl.textContent = updateI18n(
                    'updates.broker_maintenance_missing',
                    'The fixed root update broker is not installed. Panel updates that restart services or deploy the Go server binary cannot finish until it is installed.'
                );
            }
        }
        if (commandEl) {
            commandEl.textContent = status.command || '';
            commandEl.style.display = status.command ? '' : 'none';
        }
        banner.style.display = '';
    }

    async function loadBrokerMaintenanceStatus(opts = {}) {
        const btn = document.getElementById('update-broker-recheck-btn');
        const original = btn ? btn.innerHTML : '';
        if (btn) {
            btn.disabled = true;
            btn.innerHTML = `<span class="material-icons spinning">sync</span> ${updateI18n('updates.broker_maintenance_recheck', 'Recheck broker')}`;
        }
        try {
            const status = await Utils.api('/api/settings/updates/broker-status');
            renderBrokerMaintenanceBanner(status);
            if (opts.notifyOk && status && status.applicable && !status.required) {
                Notifications.success(updateI18n(
                    'updates.broker_maintenance_ok',
                    'Root update broker is ready'
                ));
            }
            if (_updateState.remoteSHA) {
                await refreshUpdatePreflight(!!_updateState.dockerMode);
            } else {
                applyInstallButtonState(!!_updateState.dockerMode);
            }
            return status;
        } catch (error) {
            if (opts.notifyOk) {
                Notifications.error(error.message || updateI18n(
                    'updates.broker_maintenance_recheck_failed',
                    'Could not recheck the root update broker'
                ));
            }
            return null;
        } finally {
            if (btn) {
                btn.disabled = false;
                btn.innerHTML = original;
            }
        }
    }

    function hideRebuildServerError() {
        const panel = document.getElementById('update-rebuild-error');
        if (panel) panel.style.display = 'none';
    }

    function showRebuildServerError(payload = {}) {
        const panel = document.getElementById('update-rebuild-error');
        if (!panel) return;
        const detailEl = document.getElementById('update-rebuild-error-detail');
        const hintEl = document.getElementById('update-rebuild-error-hint');
        const commandEl = document.getElementById('update-rebuild-error-command');
        const titleEl = document.getElementById('update-rebuild-error-title');
        const errorText = String(payload.error || _('updates.rebuild_server_failed'));
        // Prefer the deploy paste command; fall back to the one-time ensure hint.
        const command = String(
            payload.manualCommand
            || payload.ensureCommand
            || ''
        ).trim();
        if (titleEl) titleEl.textContent = _('updates.rebuild_server_failed');
        if (detailEl) detailEl.textContent = errorText;
        if (hintEl) hintEl.style.display = command ? '' : 'none';
        if (commandEl) {
            commandEl.textContent = command;
            commandEl.style.display = command ? '' : 'none';
        }
        panel.style.display = '';
        try { panel.scrollIntoView({ behavior: 'smooth', block: 'nearest' }); } catch (_e) { /* ok */ }
    }

    function extractRebuildFailurePayload(result, error) {
        const body = (error && error.data && typeof error.data === 'object')
            ? error.data
            : (result && typeof result === 'object' ? result : null);
        const nested = body && body.data && typeof body.data === 'object' ? body.data : body;
        const deploy = nested && nested.steps && nested.steps.deploy
            ? nested.steps.deploy
            : null;
        return {
            error: (body && body.error)
                || (nested && nested.error)
                || (error && error.message)
                || _('updates.rebuild_server_failed'),
            manualCommand: (nested && nested.manualCommand)
                || (deploy && deploy.manualCommand)
                || null,
            ensureCommand: (nested && nested.ensureCommand)
                || (deploy && deploy.ensureCommand)
                || null,
        };
    }

    async function rebuildServerBinary() {
        const btn = document.getElementById('update-rebuild-server-btn');
        if (!btn) return;
        const original = btn.innerHTML;
        btn.disabled = true;
        btn.innerHTML = `<span class="material-icons spinning">sync</span> ${_('updates.rebuilding_server')}`;
        hideRebuildServerError();
        try {
            const result = await Utils.api('/api/settings/updates/server-binary/rebuild', { method: 'POST' });
            if (result && result.success) {
                Notifications.success(_('updates.rebuild_server_success'));
                await loadServerBinaryStatus();
            } else {
                showRebuildServerError(extractRebuildFailurePayload(result, null));
            }
        } catch (error) {
            showRebuildServerError(extractRebuildFailurePayload(null, error));
        } finally {
            btn.disabled = false;
            btn.innerHTML = original;
        }
    }
    
    function syncDockerInstallUi(dockerMode) {
        const installBtn = document.getElementById('update-install-btn');
        const installNote = document.getElementById('update-docker-install-note');
        if (!installBtn) return;
        if (dockerMode) {
            installBtn.style.display = 'none';
            installBtn.disabled = true;
            if (installNote) installNote.style.display = '';
        } else {
            installBtn.style.display = '';
            if (installNote) installNote.style.display = 'none';
        }
    }

    function applyInstallButtonState(dockerMode) {
        const installBtn = document.getElementById('update-install-btn');
        const hint = document.getElementById('update-install-blocked-hint');
        if (!installBtn || dockerMode) return;
        const brokerBlocked = !!(_updatePreflight?.brokerMaintenance?.required);
        const blocked = _updatePreflight.ready === false || brokerBlocked;
        installBtn.disabled = blocked;
        if (hint) hint.hidden = !blocked;
        if (hint && blocked) {
            hint.textContent = brokerBlocked
                ? updateI18n(
                    'updates.broker_maintenance_blocked',
                    'Install is blocked until the root update broker is refreshed.'
                )
                : updateI18n(
                    'updates.install_blocked_hint',
                    'Install is disabled until the issues above are resolved.'
                );
        }
    }

    function updateI18n(key, fallback) {
        const value = _(key);
        return (typeof value === 'string' && value !== key) ? value : fallback;
    }

    function formatPreflightIssue(message) {
        const text = String(message || '');
        const staleMatch = text.match(
            /root update broker is older than this panel\s*\(v([^<\s]+)\s*<\s*v([^)]+)\)/i
        );
        if (staleMatch) {
            return updateI18n(
                'updates.broker_maintenance_stale',
                'The installed root update broker is older than this panel (v{installed} < v{required}). Run the one-time root command below, then click Recheck.'
            )
                .replace('{installed}', staleMatch[1])
                .replace('{required}', staleMatch[2]);
        }
        if (/root update broker is not installed/i.test(text)) {
            return updateI18n(
                'updates.broker_maintenance_missing',
                'The fixed root update broker is not installed. Panel updates that restart services or deploy the Go server binary cannot finish until it is installed.'
            );
        }
        const treeMatch = text.match(
            /Console code tree is not writable by the panel user\s*\(([^)]+)\)[\s\S]*?Run once as root:\s*(\S.*)$/i
        );
        if (treeMatch) {
            return updateI18n(
                'updates.preflight_console_tree_not_writable',
                'The console code tree is not writable by the panel user: {paths}. File replacement will fail. Run once as root: {command}'
            )
                .replace('{paths}', treeMatch[1])
                .replace('{command}', treeMatch[2]);
        }
        return text;
    }

    function formatPreflightWarning(message) {
        const text = String(message || '');
        if (/toolchain will be (installed|downloaded)/i.test(text)
            || /below\s+[\d.]+\s*;/i.test(text)) {
            return updateI18n('updates.toolchain_will_install', 'Go toolchain will be installed or updated automatically during the update');
        }
        // Backend preflight still emits English prose — map known deploy warnings for locale UI.
        if (/root-owned.*fixed root broker/i.test(text)) {
            return updateI18n(
                'updates.preflight_server_binary_broker_deploy',
                'Server binary is root-owned; the panel will deploy it through the fixed root broker'
            );
        }
        const binaryDirMatch = text.match(
            /Server binary directory is (?:protected from panel writes|not writable):\s*([^\s—-]+)/i
        );
        if (binaryDirMatch || /deploy helper as root/i.test(text)) {
            const dir = (binaryDirMatch && binaryDirMatch[1]) || '';
            return updateI18n(
                'updates.preflight_server_binary_protected',
                'Server binary directory is protected from panel writes: {dir} — this is expected for a root-owned server binary; build can continue, but deployment requires the documented Go server deploy helper as root'
            ).replace('{dir}', dir || '…');
        }
        return text;
    }

    function renderUpdatePreflightBanner() {
        const host = document.getElementById('update-alerts');
        if (!host) return;
        let banner = document.getElementById('update-preflight-banner');
        const pf = _updatePreflight;
        if (!pf || pf.ready === null) {
            if (banner) banner.remove();
            return;
        }

        const issues = Array.isArray(pf.issues) ? pf.issues : [];
        const warnings = Array.isArray(pf.warnings) ? pf.warnings : [];
        const capabilityWarnings = Object.entries(pf.capabilities?.groups || {})
            .filter(([name, group]) => name !== 'health' && group && group.ready === false)
            .map(([name, group]) => {
                const failed = (group.checks || [])
                    .filter((check) => check.ready === false)
                    .map((check) => `${check.id}: ${check.error || 'blocked'}`)
                    .join(', ');
                return `${name}: ${failed || 'blocked'}`;
            });
        const allWarnings = warnings.concat(capabilityWarnings);
        if (pf.ready && allWarnings.length === 0) {
            if (banner) banner.remove();
            return;
        }

        if (!banner) {
            banner = document.createElement('div');
            banner.id = 'update-preflight-banner';
            host.insertBefore(banner, host.firstChild);
        }

        const brokerMaint = pf.brokerMaintenance && pf.brokerMaintenance.required
            ? pf.brokerMaintenance
            : null;
        if (brokerMaint) {
            renderBrokerMaintenanceBanner(brokerMaint);
        }

        const blocked = !pf.ready && issues.length > 0;
        banner.className = blocked
            ? 'update-stale-warning win11-updates-alert update-preflight-blocked'
            : 'win11-updates-alert update-preflight-info';

        const parts = [];
        if (blocked) {
            parts.push(`<strong>${Utils.escapeHtml(updateI18n('updates.preflight_blocked_title', 'Update install blocked'))}</strong>`);
            parts.push(`<ul style="margin:8px 0 0 0;padding-left:18px;font-size:12px;">${
                issues.map((item) => `<li>${Utils.escapeHtml(formatPreflightIssue(item))}</li>`).join('')
            }</ul>`);
        }
        if (allWarnings.length) {
            const title = blocked
                ? updateI18n('updates.preflight_warnings_title', 'Before installing')
                : updateI18n('updates.preflight_info_title', 'Before installing');
            parts.push(`<div style="margin-top:${blocked ? '8px' : '0'};font-size:12px;">`);
            parts.push(`<strong>${Utils.escapeHtml(title)}</strong>`);
            if (!blocked) {
                parts.push(`<p style="margin:6px 0 0;font-size:12px;color:var(--text-secondary);">${Utils.escapeHtml(
                    updateI18n('updates.preflight_info_note', 'You can install the update — these notices are informational.')
                )}</p>`);
            }
            parts.push(`<ul style="margin:4px 0 0;padding-left:18px;">${
                allWarnings.map((item) => `<li>${Utils.escapeHtml(formatPreflightWarning(item))}</li>`).join('')
            }</ul></div>`);
        }
        banner.innerHTML = parts.join('');
    }

    async function refreshUpdatePreflight(dockerMode = false) {
        if (dockerMode || !_updateState.remoteSHA) {
            _updatePreflight = { ready: null, issues: [], warnings: [] };
            renderUpdatePreflightBanner();
            applyInstallButtonState(dockerMode);
            return;
        }

        const hasServerUpdate = (_updateState.changedData?.grouped?.server || []).length > 0;
        const url = hasServerUpdate
            ? `/api/settings/updates/preflight?serverUpdate=1&sha=${encodeURIComponent(_updateState.remoteSHA)}`
            : '/api/settings/updates/preflight';
        try {
            const pf = await Utils.api(url);
            _updatePreflight = pf && typeof pf === 'object'
                ? pf
                : { ready: true, issues: [], warnings: [] };
        } catch (_e) {
            _updatePreflight = { ready: true, issues: [], warnings: [] };
        }
        renderUpdatePreflightBanner();
        applyInstallButtonState(dockerMode);
    }

    function renderDockerUpdatePanel(data) {
        const panel = document.getElementById('update-docker-info');
        const commandsEl = document.getElementById('update-docker-commands');
        const imagesEl = document.getElementById('update-docker-images');
        const staleWarning = document.getElementById('update-stale-warning');
        const channelSelect = document.getElementById('update-channel-select');
        const channelHint = document.getElementById('update-channel-docker-hint');
        const dockerMode = data.deploymentMode === 'docker-image' || data.dockerImageMode;

        syncDockerInstallUi(dockerMode);
        if (!panel) return dockerMode;

        if (dockerMode) {
            panel.style.display = '';
            if (staleWarning) staleWarning.style.display = 'none';
            if (channelSelect) {
                channelSelect.disabled = true;
                channelSelect.title = _('updates.channel_docker_blocked');
            }
            if (channelHint) {
                channelHint.style.display = '';
                channelHint.textContent = _('updates.channel_docker_note');
            }

            const dockerUpdate = data.dockerUpdate || {};
            const commands = dockerUpdate.commands || ['docker compose pull', 'docker compose up -d'];
            if (commandsEl) {
                const tagNote = dockerUpdate.channelNote
                    ? `${dockerUpdate.channelNote}\n\n${commands.join('\n')}`
                    : commands.join('\n');
                commandsEl.textContent = tagNote;
            }
            if (imagesEl && Array.isArray(dockerUpdate.images) && dockerUpdate.images.length) {
                imagesEl.textContent = `${_('updates.docker_images')}: ${dockerUpdate.images.join(', ')}`;
            }
        } else {
            panel.style.display = 'none';
            if (channelSelect) {
                channelSelect.disabled = false;
                channelSelect.removeAttribute('title');
            }
            if (channelHint) {
                channelHint.style.display = 'none';
                channelHint.textContent = '';
            }
        }

        return dockerMode;
    }

    async function checkForUpdates() {
        const btn = document.getElementById('update-check-btn');
        const statusRow = document.getElementById('update-status-row');
        const statusBadge = document.getElementById('update-status-badge');
        const remoteEl = document.getElementById('update-remote-version');
        const detailsSection = document.getElementById('update-details-section');
        const installBtn = document.getElementById('update-install-btn');
        
        if (!btn) return;
        btn.disabled = true;
        renderUpdateHeroStatus('checking');
        btn.innerHTML = `<span class="material-icons spinning">sync</span> ${_('updates.checking')}`;
        
        try {
            const data = await Utils.api('/api/settings/updates/check');
            const dockerMode = renderDockerUpdatePanel(data);
            _updateState.dockerMode = !!dockerMode;
            
            // Show commit SHA + message
            if (remoteEl) {
                const sha = data.remoteSHA ? data.remoteSHA.slice(0, 7) : '—';
                remoteEl.textContent = sha;
                if (data.latestMessage) remoteEl.title = data.latestMessage;
            }
            if (statusRow) statusRow.style.display = '';
            
            if (data.baselineEstablished) {
                if (statusBadge) statusBadge.innerHTML = `<span class="badge badge-info">${_('updates.baseline_set')}</span>`;
                renderUpdateHeroStatus('baseline');
                if (detailsSection) detailsSection.style.display = 'none';
                if (installBtn) installBtn.disabled = true;
            } else if (data.updateAvailable) {
                const behind = data.commitsBehind > 0 ? ` (${data.commitsBehind} ${_('updates.commits_behind')})` : '';
                const badgeLabel = dockerMode ? _('updates.docker_update_available') : _('updates.update_available');
                if (statusBadge) statusBadge.innerHTML = `<span class="badge badge-warning">${badgeLabel}${behind}</span>`;
                const detail = data.latestMessage
                    ? `${data.latestMessage}${behind}`
                    : `${badgeLabel}${behind}`.trim();
                renderUpdateHeroStatus('available', { detail });
                
                _updateState.remoteSHA = data.remoteSHA;
                
                // Fetch changed files
                try {
                    const changes = await Utils.api(`/api/settings/updates/changes?sha=${data.remoteSHA}`);
                    _updateState.changedData = changes;
                    renderUpdateDetails(data, changes, dockerMode);
                } catch (_e) {
                    const cl = document.getElementById('update-changelog');
                    if (cl) cl.innerHTML = `<p class="text-muted">${_('updates.changes_unavailable')}</p>`;
                }

                if (detailsSection) detailsSection.style.display = '';
                await refreshUpdatePreflight(dockerMode);
            } else {
                if (statusBadge) {
                    const label = data.dockerShaUnknown ? _('updates.docker_sha_unknown') : _('updates.up_to_date');
                    statusBadge.innerHTML = `<span class="badge badge-success">${label}</span>`;
                }
                const detail = data.latestMessage || (data.remoteSHA ? `SHA ${data.remoteSHA.slice(0, 7)}` : '');
                renderUpdateHeroStatus('uptodate', { detail: detail || _('updates.desc') });
                if (detailsSection) detailsSection.style.display = 'none';
                if (installBtn) installBtn.disabled = true;
            }
        } catch (error) {
            renderUpdateHeroStatus('error', { detail: error.message || _('errors.server_error') });
            Notifications.error(error.message || _('errors.server_error'));
        } finally {
            btn.disabled = false;
            btn.innerHTML = `<span class="material-icons">refresh</span> ${_('updates.check_now')}`;
        }
    }
    
    function renderUpdateDetails(checkData, changesData, dockerMode = false) {
        const changelogEl = document.getElementById('update-changelog');
        const summaryEl = document.getElementById('update-files-summary');
        
        // ---- Recent commits ----
        if (changelogEl) {
            const commits = changesData.commits || [];
            if (commits.length > 0) {
                let html = '<div class="update-commits">';
                for (const c of commits.slice(0, 20)) {
                    const d = c.date ? new Date(c.date).toLocaleDateString() : '';
                    html += `<div class="update-commit-item">
                        <code class="update-commit-sha">${Utils.escapeHtml(c.sha || '')}</code>
                        <span class="update-commit-msg">${Utils.escapeHtml(c.message || '')}</span>
                        <span class="update-commit-meta">${Utils.escapeHtml(c.author || '')} · ${d}</span>
                    </div>`;
                }
                html += '</div>';
                changelogEl.innerHTML = html;
            } else {
                changelogEl.innerHTML = `<p class="text-muted">${_('updates.no_changelog')}</p>`;
            }
        }
        
        // ---- Component breakdown ----
        if (summaryEl) {
            const grouped = changesData.grouped || {};
            const meta = {
                console: { icon: 'web',       label: _('updates.component_console'),  auto: true },
                server:  { icon: 'dns',       label: _('updates.component_server'),   auto: true },
                agent:   { icon: 'smart_toy', label: _('updates.component_agent'),    auto: false },
                scripts: { icon: 'terminal',  label: _('updates.component_scripts'),  auto: true },
                other:   { icon: 'folder',    label: _('updates.component_other'),    auto: false }
            };
            
            let html = '<div class="update-components">';
            for (const [comp, files] of Object.entries(grouped)) {
                if (!files || files.length === 0) continue;
                const m = meta[comp] || meta.other;
                const badge = m.auto
                    ? `<span class="badge badge-success badge-sm">${_('updates.auto')}</span>`
                    : `<span class="badge badge-warning badge-sm">${_('updates.manual')}</span>`;
                html += `<div class="update-component-row">
                    <span class="material-icons">${m.icon}</span>
                    <span class="update-component-label">${m.label}</span>
                    <span class="update-component-count">${files.length} ${_('updates.files')}</span>
                    ${badge}
                </div>`;
            }
            html += '</div>';
            html += `<p class="text-muted" style="margin-top:8px;font-size:12px;">${_('updates.total_files')}: <strong>${changesData.totalFiles || 0}</strong></p>`;
            
            if (grouped.server?.length > 0) {
                html += `<div class="update-server-section" style="margin-top:12px;padding:12px;border:1px solid var(--border-color, #333);border-radius:8px;">
                    <div style="display:flex;align-items:flex-start;gap:10px;margin-bottom:8px;">
                        <span class="material-icons" style="font-size:20px;color:var(--primary);">auto_mode</span>
                        <div style="flex:1;min-width:0;">
                            <div style="font-weight:600;color:var(--text-primary);">${_('updates.include_server')}</div>
                            <div class="text-muted" style="font-size:12px;margin-top:2px;">${_('updates.auto_strategy_hint')}</div>
                        </div>
                        <span id="update-server-status" class="badge badge-warning badge-sm">${_('updates.checking_go')}</span>
                    </div>
                    <div id="update-server-info" class="text-muted" style="font-size:11px;"></div>
                </div>`;
            }
            
            summaryEl.innerHTML = html;
            
            // Check Go availability when server section is shown
            if (grouped.server?.length > 0 && !dockerMode) {
                checkServerBuildInfo();
            }
        }
    }
    
    async function checkServerBuildInfo() {
        const statusEl = document.getElementById('update-server-status');
        const infoEl = document.getElementById('update-server-info');
        if (!statusEl) return;

        try {
            const info = await Utils.api('/api/settings/updates/server-info');
            const hasGo = !!info.goAvailable && info.goMeetsMinimum !== false;
            const goNeedsUpgrade = !!info.goAvailable && info.goMeetsMinimum === false;
            const canInstallGo = !!info.canInstallGo;
            const vendoredReady = !!info.vendoredGoInstalled;

            // Status badge
            if (hasGo) {
                statusEl.className = 'badge badge-success badge-sm';
                statusEl.textContent = info.goVersion ? info.goVersion.replace('go version ', '') : 'Go';
            } else if (goNeedsUpgrade || canInstallGo) {
                statusEl.className = 'badge badge-info badge-sm';
                statusEl.textContent = vendoredReady ? _('updates.toolchain_ready') : _('updates.auto_available');
            } else {
                statusEl.className = 'badge badge-warning badge-sm';
                statusEl.textContent = _('updates.no_method');
            }

            // Info line
            if (infoEl) {
                const parts = [];
                if (info.binaryPath) parts.push(`Binary: ${info.binaryPath}`);
                if (info.sourcePresent) parts.push('Source: present');
                if (info.goSource && info.goSource !== 'path') parts.push(`Go: ${info.goSource}`);
                if (goNeedsUpgrade) parts.push(_('updates.toolchain_will_install'));
                if (!hasGo && canInstallGo) parts.push(_('updates.toolchain_will_install'));
                infoEl.textContent = parts.join(' · ');
            }
        } catch (_e) {
            statusEl.className = 'badge badge-warning badge-sm';
            statusEl.textContent = _('updates.go_check_failed');
        }
    }

    function getUpdateScopeLabels() {
        const grouped = _updateState.changedData?.grouped || {};
        const labels = {
            console: _('updates.component_console'),
            server: _('updates.component_server'),
            scripts: _('updates.component_scripts'),
            agent: _('updates.component_agent'),
            other: _('updates.component_other')
        };
        return Object.entries(grouped)
            .filter(([, files]) => files?.length > 0)
            .map(([component, files]) => `${labels[component] || labels.other}: ${files.length} ${_('updates.files')}`);
    }
    
    // ---------- Update progress modal ----------

    const UPDATE_PHASES = [
        { id: 'confirm',  icon: 'task_alt',          key: 'updates.phase_confirm' },
        { id: 'backup',   icon: 'inventory',         key: 'updates.phase_backup' },
        { id: 'console',  icon: 'cloud_download',    key: 'updates.phase_console' },
        { id: 'server',   icon: 'memory',            key: 'updates.phase_server' },
        { id: 'restart',  icon: 'restart_alt',       key: 'updates.phase_restart' },
        { id: 'done',     icon: 'check_circle',      key: 'updates.phase_done' }
    ];

    let _updateReloadTimers = { countdown: null, auto: null };

    function getActiveUpdateModalEl() {
        return document.querySelector('#modal-container .modal-overlay.open .modal');
    }

    function updateModalTitle(title) {
        const titleEl = document.querySelector('#modal-container .modal-overlay.open .modal-title');
        if (titleEl) titleEl.textContent = title;
    }

    function setModalClosable(closable) {
        const overlay = document.querySelector('#modal-container .modal-overlay.open');
        if (!overlay) return;
        const header = overlay.querySelector('.modal-header');
        if (!header) return;
        let closeBtn = header.querySelector('.modal-close');
        if (closable && !closeBtn) {
            closeBtn = document.createElement('button');
            closeBtn.className = 'modal-close';
            closeBtn.setAttribute('aria-label', _('actions.close'));
            closeBtn.innerHTML = '<span class="material-icons">close</span>';
            closeBtn.addEventListener('click', () => window.Modal.close());
            header.appendChild(closeBtn);
        } else if (!closable && closeBtn) {
            closeBtn.remove();
        }
    }

    function updateModalFooter(buttons) {
        const modal = getActiveUpdateModalEl();
        if (!modal) return;
        let footer = modal.querySelector('.modal-footer');
        if (!footer && buttons.length) {
            footer = document.createElement('div');
            footer.className = 'modal-footer update-wizard-footer-enter';
            modal.appendChild(footer);
        } else if (footer && !buttons.length) {
            footer.remove();
            return;
        }
        if (!footer) return;
        footer.classList.add('update-wizard-footer-enter');
        footer.innerHTML = buttons.map((btn, idx) => `
            <button type="button" class="btn ${btn.class || 'btn-secondary'}" data-btn-index="${idx}">
                ${btn.icon ? `<span class="material-icons">${btn.icon}</span>` : ''}
                ${Utils.escapeHtml(btn.label)}
            </button>
        `).join('');
        buttons.forEach((btn, idx) => {
            footer.querySelector(`[data-btn-index="${idx}"]`)?.addEventListener('click', () => btn.onClick?.());
        });
    }

    function clearUpdateReloadTimers() {
        if (_updateReloadTimers.countdown) clearInterval(_updateReloadTimers.countdown);
        if (_updateReloadTimers.auto) clearTimeout(_updateReloadTimers.auto);
        _updateReloadTimers = { countdown: null, auto: null };
    }

    function buildUpdateModalContent() {
        const stepLabel = _('updates.progress_step')
            .replace('{current}', '1')
            .replace('{total}', String(UPDATE_PHASES.length));
        const items = UPDATE_PHASES.map(p => `
            <div class="update-phase is-pending" data-phase="${p.id}">
                <span class="update-phase-icon material-icons">${p.icon}</span>
                <span class="update-phase-label">${_(p.key)}</span>
                <span class="update-phase-state" data-phase-state="${p.id}">
                    <span class="material-icons">radio_button_unchecked</span>
                </span>
            </div>
        `).join('');
        return `
            <div class="update-wizard" data-state="running">
                <div class="update-wizard-header">
                    <div class="update-wizard-meta">
                        <span class="update-wizard-step" id="update-modal-step">${Utils.escapeHtml(stepLabel)}</span>
                        <span class="update-wizard-detail" id="update-modal-detail">${Utils.escapeHtml(_('updates.preparing'))}</span>
                        <span class="update-wizard-percent" id="update-modal-percent">0%</span>
                    </div>
                    <div class="update-wizard-bar" role="progressbar" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0" id="update-modal-bar-track">
                        <div class="update-wizard-bar-fill" id="update-modal-bar" style="width:0%"></div>
                    </div>
                </div>
                <div class="update-wizard-phases update-phases">${items}</div>
                <div class="update-wizard-log-panel" id="update-wizard-log-panel">
                    <div class="update-wizard-log-toolbar">
                        <span class="update-wizard-log-title">${Utils.escapeHtml(_('updates.log_title'))}</span>
                        <div class="update-wizard-log-actions">
                            <button type="button" class="btn btn-ghost btn-sm" id="update-log-expand">${Utils.escapeHtml(_('updates.log_expand'))}</button>
                            <button type="button" class="btn btn-ghost btn-sm" id="update-log-copy">
                                <span class="material-icons">content_copy</span>
                                ${Utils.escapeHtml(_('updates.log_copy'))}
                            </button>
                        </div>
                    </div>
                    <pre class="update-progress-log" id="update-modal-log" aria-live="polite"></pre>
                </div>
                <div class="update-wizard-banner" id="update-wizard-banner" hidden>
                    <div class="update-wizard-banner-body">
                        <div id="update-wizard-banner-text"></div>
                        <div id="update-wizard-banner-details" class="update-wizard-banner-details"></div>
                        <div class="update-wizard-countdown" id="update-reload-countdown-wrap" hidden>
                            <span id="update-reload-countdown"></span>
                            <div class="update-wizard-countdown-bar">
                                <div class="update-wizard-countdown-bar-fill"></div>
                            </div>
                        </div>
                    </div>
                </div>
            </div>
        `;
    }

    function bindUpdateLogControls() {
        document.getElementById('update-log-expand')?.addEventListener('click', () => toggleUpdateLogExpanded());
        document.getElementById('update-log-copy')?.addEventListener('click', () => copyUpdateLog());
    }

    function getUpdateLogText() {
        return document.getElementById('update-modal-log')?.textContent || '';
    }

    function copyUpdateLog() {
        const text = getUpdateLogText();
        if (!text) return;
        navigator.clipboard?.writeText(text).then(() => {
            Notifications.success(_('common.copied'));
        }).catch(() => {});
    }

    function toggleUpdateLogExpanded(forceExpand) {
        const panel = document.getElementById('update-wizard-log-panel');
        const btn = document.getElementById('update-log-expand');
        if (!panel) return;
        const expanded = forceExpand === true ? true
            : forceExpand === false ? false
            : !panel.classList.contains('expanded');
        panel.classList.toggle('expanded', expanded);
        if (btn) btn.textContent = _(expanded ? 'updates.log_collapse' : 'updates.log_expand');
    }

    function updateUpdateStepCounter(phaseId, state) {
        const stepEl = document.getElementById('update-modal-step');
        if (!stepEl) return;
        const idx = UPDATE_PHASES.findIndex(p => p.id === phaseId);
        if (idx < 0) return;
        let current = idx + 1;
        if (state === 'pending') current = Math.max(1, idx);
        stepEl.textContent = _('updates.progress_step')
            .replace('{current}', String(current))
            .replace('{total}', String(UPDATE_PHASES.length));
    }

    function updateUpdateProgress() {
        const terminalStates = new Set(['done', 'skipped', 'warning', 'error']);
        const completed = UPDATE_PHASES.reduce((count, phase) => {
            const state = document.querySelector(`[data-phase-state="${phase.id}"]`)?.dataset?.state;
            return count + (terminalStates.has(state) ? 1 : 0);
        }, 0);
        const percent = Math.round((completed / UPDATE_PHASES.length) * 100);
        const bar = document.getElementById('update-modal-bar');
        const track = document.getElementById('update-modal-bar-track');
        const label = document.getElementById('update-modal-percent');
        if (bar) bar.style.width = `${percent}%`;
        if (track) track.setAttribute('aria-valuenow', String(percent));
        if (label) label.textContent = `${percent}%`;
    }

    function setUpdatePhase(phaseId, state, detail) {
        // state: 'pending' | 'active' | 'done' | 'warning' | 'error' | 'skipped'
        const row = document.querySelector(`.update-phase[data-phase="${phaseId}"]`);
        if (row) {
            row.classList.remove('is-pending', 'is-active', 'is-done', 'is-warning', 'is-error', 'is-skipped');
            const rowState = state === 'pending' ? 'pending'
                : state === 'active' ? 'active'
                : state === 'done' ? 'done'
                : state === 'warning' ? 'warning'
                : state === 'error' ? 'error'
                : state === 'skipped' ? 'skipped' : 'pending';
            row.classList.add(`is-${rowState}`);
        }
        const stateEl = document.querySelector(`[data-phase-state="${phaseId}"]`);
        if (stateEl) {
            const icons = {
                pending: 'radio_button_unchecked',
                active:  'sync',
                done:    'check_circle',
                warning: 'warning',
                error:   'error',
                skipped: 'remove_circle_outline'
            };
            const cls = {
                pending: '',
                active:  'spinning',
                done:    state === 'done' ? 'just-done' : '',
                warning: '',
                error:   '',
                skipped: ''
            };
            stateEl.innerHTML = `<span class="material-icons ${cls[state] || ''}">${icons[state] || 'help'}</span>`;
            stateEl.dataset.state = state;
            if (state === 'done') {
                setTimeout(() => {
                    stateEl.querySelector('.just-done')?.classList.remove('just-done');
                }, 400);
            }
        }
        if (detail) {
            const det = document.getElementById('update-modal-detail');
            if (det) det.textContent = detail;
        }
        updateUpdateStepCounter(phaseId, state);
        updateUpdateProgress();
    }

    function logUpdate(line) {
        const log = document.getElementById('update-modal-log');
        if (!log) return;
        const ts = new Date().toLocaleTimeString();
        const atBottom = log.scrollHeight - log.scrollTop - log.clientHeight < 24;
        log.textContent += `[${ts}] ${line}\n`;
        if (atBottom) log.scrollTop = log.scrollHeight;
    }

    function reloadConsole() {
        clearUpdateReloadTimers();
        const url = new URL(window.location.href);
        url.searchParams.set('_bd_reload', Date.now().toString());
        window.location.replace(url.toString());
    }

    // Mirrors presentUpdateFailures() in lib/updateFailurePolicy.js.
    // The browser bundle cannot require that module.
    const ROOT_OWNED_UPDATE_ARTIFACTS = new Set([
        'betterdesk.sh',
        'betterdesk.ps1',
        'betterdesk-docker.sh',
        'install.sh',
        'docker/docker-entrypoint.sh',
        'docker/entrypoint.sh',
        'docker-compose.yml',
        'docker-compose.single.yml',
        'docker/compose/docker-compose.quick.yml',
        'docker/compose/docker-compose.quick.single.yml',
        'docker/compose/docker-compose.quick.macvlan.yml',
        'docker/compose/docker-compose.quick.single.macvlan.yml',
        'docker/Dockerfile',
        'docker/Dockerfile.server',
        'docker/Dockerfile.console',
        'VERSION',
    ]);

    function isRootOwnedUpdateArtifact(fileKey) {
        const file = String(fileKey || '').replace(/\\/g, '/');
        if (!file) return false;
        if (ROOT_OWNED_UPDATE_ARTIFACTS.has(file)) return true;
        const base = file.slice(file.lastIndexOf('/') + 1);
        for (const name of ROOT_OWNED_UPDATE_ARTIFACTS) {
            if (!name.includes('/') && name === base) return true;
        }
        return false;
    }

    function getUpdateFailureBuckets(result) {
        if (!result || typeof result !== 'object') {
            return { critical: [], skipped: [], rootSkips: [] };
        }
        let critical;
        let skipped;
        if (Array.isArray(result.criticalFailures) || Array.isArray(result.nonCriticalFailures)) {
            critical = Array.isArray(result.criticalFailures) ? result.criticalFailures : [];
            skipped = Array.isArray(result.nonCriticalFailures) ? result.nonCriticalFailures : [];
        } else {
            critical = [];
            skipped = [];
            for (const entry of result.failed || []) {
                if (entry && entry.nonCritical) skipped.push(entry);
                else critical.push(entry);
            }
        }
        return {
            critical,
            skipped,
            rootSkips: skipped.filter((entry) => isRootOwnedUpdateArtifact(entry && entry.file)),
        };
    }

    function criticalServicesFailed(result) {
        return (result?.servicesFailed || []).filter(s => !s.nonCritical);
    }

    function hasUpdateFailures(result) {
        if (!result) return false;
        const deployFailed = !!(result.serverDeploy && result.serverDeploy.success === false);
        const { critical } = getUpdateFailureBuckets(result);
        return critical.length > 0
            || criticalServicesFailed(result).length > 0
            || !!result.consoleRestartBlocked
            || !!result.restartTimeout
            || deployFailed;
    }

    function updateSummaryKey(result) {
        if (hasUpdateFailures(result)) return 'updates.complete_with_errors';
        const { rootSkips } = getUpdateFailureBuckets(result);
        return rootSkips.length ? 'updates.complete_with_skips' : 'updates.complete_summary';
    }

    function buildUpdateSummaryHtml(result, options = {}) {
        const { includeSummary = true } = options;
        const lines = [];
        const deployFailed = !!(result?.serverDeploy && result.serverDeploy.success === false);
        const { critical, skipped, rootSkips } = getUpdateFailureBuckets(result);
        const serviceErrors = criticalServicesFailed(result);
        if (includeSummary) {
            lines.push(`<p>${Utils.escapeHtml(_(updateSummaryKey(result)))}</p>`);
        }
        const stats = [
            { label: _('updates.applied'), value: result?.applied?.length || 0 },
            { label: _('updates.failed'), value: critical.length },
            { label: _('updates.removed'), value: result?.removed?.length || 0 }
        ];
        if (rootSkips.length) {
            stats.splice(2, 0, { label: _('updates.skipped_root_scripts'), value: rootSkips.length });
        }
        lines.push(`<ul>${stats.map(s => `<li>${Utils.escapeHtml(s.label)}: <strong>${s.value}</strong></li>`).join('')}</ul>`);
        if (critical.length) {
            lines.push(`<ul class="update-wizard-error-list">${critical.map(f =>
                `<li><strong>${Utils.escapeHtml(f.file || 'unknown')}</strong>${f.error ? `: ${Utils.escapeHtml(f.error)}` : ''}</li>`
            ).join('')}</ul>`);
        }
        if (serviceErrors.length) {
            lines.push(`<ul class="update-wizard-error-list">${serviceErrors.map(s =>
                `<li><strong>${Utils.escapeHtml(s.service || 'service')}</strong>${s.error ? `: ${Utils.escapeHtml(s.error)}` : ''}</li>`
            ).join('')}</ul>`);
        }
        if (rootSkips.length) {
            if (critical.length || serviceErrors.length) {
                lines.push(`<p>${Utils.escapeHtml(_('updates.root_script_skip_hint'))}</p>`);
            }
            lines.push(`<ul>${rootSkips.map(f =>
                `<li><strong>${Utils.escapeHtml(f.file || 'unknown')}</strong></li>`
            ).join('')}</ul>`);
        }
        const otherSkipped = skipped.filter((entry) => !isRootOwnedUpdateArtifact(entry && entry.file));
        if (otherSkipped.length) {
            lines.push(`<ul>${otherSkipped.map(f =>
                `<li><strong>${Utils.escapeHtml(_('updates.skipped'))}: ${Utils.escapeHtml(f.file || 'unknown')}</strong>${f.error ? ` — ${Utils.escapeHtml(f.error)}` : ''}</li>`
            ).join('')}</ul>`);
        }
        if (result?.consoleRestartBlocked) {
            lines.push(`<p class="update-wizard-error-list">${Utils.escapeHtml(result.consoleRestartBlocked)}</p>`);
        }
        if (result?.restartTimeout) {
            lines.push(`<p>${Utils.escapeHtml(_('updates.restart_timeout'))}</p>`);
            lines.push(`<p>${Utils.escapeHtml(_('updates.refresh_recommended'))}</p>`);
        }
        if (result?.outboundClientsNeedReregister) {
            lines.push(`<p>${Utils.escapeHtml(_('updates.outbound_clients_reregister'))}</p>`);
        }
        if (result?.errorMessage) {
            lines.push(`<p class="update-wizard-error-list">${Utils.escapeHtml(result.errorMessage)}</p>`);
        }
        if (deployFailed) {
            const errMsg = result.serverDeploy.error || '';
            lines.push(`<p class="update-wizard-error-list"><strong>${Utils.escapeHtml(_('updates.server_deploy_failed'))}</strong></p>`);
            if (errMsg) lines.push(`<pre style="font-size:11px;white-space:pre-wrap;margin:4px 0 0;">${Utils.escapeHtml(errMsg)}</pre>`);
            const manualCommand = result.serverDeploy.manualCommand;
            if (manualCommand) {
                lines.push(`<p>${Utils.escapeHtml(_('updates.server_deploy_manual_hint'))}</p>`);
                lines.push(`<pre style="font-size:11px;white-space:pre-wrap;margin:4px 0 0;">${Utils.escapeHtml(manualCommand)}</pre>`);
            }
        } else if (result?.serverBuild?.success) {
            lines.push(`<p>${Utils.escapeHtml(_('updates.server_built'))}</p>`);
        }
        const needsReload = (result?.applied || []).some(p => /\.(js|css|html|ejs)$/i.test(p));
        if (needsReload && !result?.restartTimeout) {
            lines.push(`<p>${Utils.escapeHtml(_('updates.refresh_recommended'))}</p>`);
        }
        return lines.join('');
    }

    function startReloadCountdown(seconds = 8) {
        clearUpdateReloadTimers();
        const wrap = document.getElementById('update-reload-countdown-wrap');
        const countdownEl = document.getElementById('update-reload-countdown');
        const barFill = document.querySelector('.update-wizard-countdown-bar-fill');
        if (wrap) wrap.hidden = false;
        if (barFill) {
            barFill.style.animation = 'none';
            void barFill.offsetWidth;
            barFill.style.animation = `updateCountdownShrink ${seconds}s linear forwards`;
        }
        let remaining = seconds;
        const tick = () => {
            if (countdownEl) {
                countdownEl.textContent = _('updates.reload_countdown').replace('{seconds}', String(remaining));
            }
        };
        tick();
        _updateReloadTimers.countdown = setInterval(() => {
            remaining -= 1;
            if (remaining >= 0) tick();
        }, 1000);
        _updateReloadTimers.auto = setTimeout(reloadConsole, seconds * 1000);
    }

    function transitionUpdateModal(state, result) {
        const wizard = document.querySelector('.update-wizard');
        if (!wizard) return;
        wizard.dataset.state = state;

        const banner = document.getElementById('update-wizard-banner');
        const bannerText = document.getElementById('update-wizard-banner-text');
        const bannerDetails = document.getElementById('update-wizard-banner-details');
        const countdownWrap = document.getElementById('update-reload-countdown-wrap');

        clearUpdateReloadTimers();
        if (countdownWrap) countdownWrap.hidden = true;

        banner.hidden = false;
        banner.classList.remove('is-success', 'is-error', 'is-warning');

        const hasFailures = hasUpdateFailures(result);
        const closeFooterBtn = {
            label: _('updates.modal_close'),
            class: 'btn-secondary',
            onClick: () => {
                window.Modal.close();
                enableUpdateInstallBtn();
            }
        };

        if (state === 'success_reload') {
            setModalClosable(true);
            updateModalTitle(_('updates.modal_done_title'));
            banner.classList.add('is-success');
            if (bannerText) {
                const parts = [`<p>${Utils.escapeHtml(_('updates.restart_complete_msg'))}</p>`];
                if (getUpdateFailureBuckets(result).rootSkips.length) {
                    parts.push(`<p>${Utils.escapeHtml(_('updates.complete_with_skips'))}</p>`);
                }
                bannerText.innerHTML = parts.join('');
            }
            if (bannerDetails) {
                bannerDetails.innerHTML = getUpdateFailureBuckets(result).rootSkips.length
                    ? buildUpdateSummaryHtml(result, { includeSummary: false })
                    : '';
            }
            updateModalFooter([
                closeFooterBtn,
                { label: _('updates.modal_reload_now'), class: 'btn-primary', icon: 'refresh', onClick: reloadConsole }
            ]);
            startReloadCountdown(8);
        } else if (state === 'success_no_reload') {
            setModalClosable(true);
            updateModalTitle(_('updates.modal_done_title'));
            banner.classList.add('is-success');
            if (bannerText) bannerText.innerHTML = `<p>${Utils.escapeHtml(_(updateSummaryKey(result)))}</p>`;
            if (bannerDetails) bannerDetails.innerHTML = buildUpdateSummaryHtml(result, { includeSummary: false });
            const footer = [closeFooterBtn];
            const needsReload = (result?.applied || []).some(p => /\.(js|css|html|ejs)$/i.test(p));
            if (needsReload) {
                footer.push({ label: _('updates.modal_reload_now'), class: 'btn-primary', icon: 'refresh', onClick: reloadConsole });
            }
            updateModalFooter(footer);
        } else if (state === 'partial_error' || state === 'error') {
            toggleUpdateLogExpanded(true);
            setModalClosable(true);
            updateModalTitle(_('updates.modal_done_with_errors_title'));
            banner.classList.add(result?.restartTimeout ? 'is-warning' : 'is-error');
            if (bannerText) bannerText.innerHTML = '';
            if (bannerDetails) bannerDetails.innerHTML = buildUpdateSummaryHtml(result);
            const errorFooter = [
                closeFooterBtn,
                { label: _('updates.log_copy'), class: 'btn-secondary', icon: 'content_copy', onClick: copyUpdateLog },
                { label: _('updates.retry_update'), class: 'btn-primary', icon: 'replay', onClick: retryUpdateInstall }
            ];
            if (result?.restartTimeout) {
                errorFooter.splice(1, 0, {
                    label: _('updates.modal_reload_now'),
                    class: 'btn-secondary',
                    icon: 'refresh',
                    onClick: reloadConsole
                });
            }
            updateModalFooter(errorFooter);
            enableUpdateInstallBtn();
        }

        loadLastUpdateResult();
    }

    function enableUpdateInstallBtn() {
        const installBtn = document.getElementById('update-install-btn');
        if (!installBtn || !_updateState.remoteSHA) return;
        applyInstallButtonState(false);
    }

    async function retryUpdateInstall() {
        const proceed = await window.Modal.confirm({
            title: _('updates.retry_update'),
            message: _('updates.retry_confirm'),
            confirmLabel: _('updates.retry_update'),
            confirmIcon: 'replay'
        });
        if (!proceed) return;
        window.Modal.close();
        installUpdate({ skipConfirm: true });
    }

    function showUpdateCompletionModal(result) {
        if (hasUpdateFailures(result)) {
            transitionUpdateModal('partial_error', result);
        } else {
            transitionUpdateModal('success_no_reload', result);
        }
    }

    async function installUpdate(options = {}) {
        const { skipConfirm = false } = options;
        const installBtn = document.getElementById('update-install-btn');

        if (!_updateState.remoteSHA) {
            Notifications.error(_('updates.no_version'));
            return;
        }

        const hasServerUpdate = (_updateState.changedData?.grouped?.server || []).length > 0;
        const createBackup = document.getElementById('update-backup-toggle')?.checked ?? true;

        if (!skipConfirm) {
            // Preflight checks (issue #158)
            let preflightWarnings = [];
            try {
                const pfUrl = hasServerUpdate
                    ? `/api/settings/updates/preflight?serverUpdate=1&sha=${encodeURIComponent(_updateState.remoteSHA)}`
                    : '/api/settings/updates/preflight';
                const pf = await Utils.api(pfUrl);
                if (pf && pf.ready === false && Array.isArray(pf.issues) && pf.issues.length) {
                    Notifications.error(pf.issues.join('; '));
                    return;
                }
                if (pf && Array.isArray(pf.warnings)) preflightWarnings = pf.warnings;
            } catch (_e) { /* non-blocking if preflight endpoint unavailable */ }

            const scopeItems = getUpdateScopeLabels();
            const strategyNote = hasServerUpdate ? _('updates.auto_strategy_hint') : '';
            const warnHtml = preflightWarnings.length
                ? `<p class="text-muted" style="font-size:12px;margin-top:8px;">${preflightWarnings.map(w => Utils.escapeHtml(formatPreflightWarning(w))).join('<br>')}</p>`
                : '';
            const confirmHtml = `
                <p>${Utils.escapeHtml(_('updates.install_confirm'))}</p>
                <ul style="margin:8px 0 0 0;padding-left:20px;font-size:13px;color:var(--text-secondary);">
                    <li>${Utils.escapeHtml(createBackup ? _('updates.confirm_with_backup') : _('updates.confirm_no_backup'))}</li>
                    ${scopeItems.map(item => `<li>${Utils.escapeHtml(item)}</li>`).join('')}
                    ${hasServerUpdate ? `<li>${Utils.escapeHtml(strategyNote || '')}</li>` : ''}
                </ul>
                ${warnHtml}
            `;
            const proceed = await new Promise((resolve) => {
                window.Modal.show({
                    title: _('updates.confirm_title'),
                    content: confirmHtml,
                    buttons: [
                        { label: _('actions.cancel'),  class: 'btn-secondary', onClick: () => { window.Modal.close(); resolve(false); } },
                        { label: _('updates.install'), class: 'btn-primary', icon: 'system_update', onClick: () => { window.Modal.close(); resolve(true); } }
                    ],
                    closable: true,
                    onClose: () => resolve(false)
                });
            });
            if (!proceed) return;
        }

        if (installBtn) installBtn.disabled = true;
        clearUpdateReloadTimers();

        window.Modal.show({
            title: _('updates.modal_title'),
            content: buildUpdateModalContent(),
            buttons: [],
            closable: false,
            size: 'large',
            onOpen: () => bindUpdateLogControls()
        });

        UPDATE_PHASES.forEach(p => setUpdatePhase(p.id, 'pending'));
        setUpdatePhase('confirm', 'done');
        if (createBackup) setUpdatePhase('backup', 'active', _('updates.creating_backup'));
        else setUpdatePhase('backup', 'skipped', _('updates.backup_skipped'));
        if (!hasServerUpdate) setUpdatePhase('console', 'active', _('updates.downloading'));
        logUpdate(`Starting update to ${_updateState.remoteSHA.slice(0, 7)}…`);

        try {
            let result;
            try {
                result = await Utils.api('/api/settings/updates/install', {
                    method: 'POST',
                    body: { remoteSHA: _updateState.remoteSHA, createBackup }
                });
            } catch (installErr) {
                if (!isRecoverableInstallDisconnect(installErr)) throw installErr;
                logUpdate(_('updates.proxy_timeout_recovering'));
                setUpdatePhase('console', 'active', _('updates.proxy_timeout_recovering'));
                Notifications.info(_('updates.proxy_timeout_recovering'));
                result = await recoverInstallAfterDisconnect(_updateState.remoteSHA, hasServerUpdate);
            }

            finishInstallUi(result, hasServerUpdate);
        } catch (error) {
            const activePhase = UPDATE_PHASES.find(p => {
                const st = document.querySelector(`[data-phase-state="${p.id}"]`)?.dataset?.state;
                return st === 'active';
            });
            if (activePhase) setUpdatePhase(activePhase.id, 'error', error.message || _('updates.install_failed'));
            logUpdate(`ERROR: ${error.message || error}`);
            transitionUpdateModal('error', { errorMessage: error.message || _('errors.server_error') });
            Notifications.error(error.message || _('updates.install_failed'));
            enableUpdateInstallBtn();
        }
    }

    function isRecoverableInstallDisconnect(error) {
        if (!error) return false;
        if (error.gatewayTimeout) return true;
        if (error.status === 502 || error.status === 504) return true;
        const msg = String(error.message || '');
        if (/gateway\/proxy timeout/i.test(msg)) return true;
        if (!error.status && /failed to fetch|networkerror|network error|load failed|aborted/i.test(msg)) {
            return true;
        }
        return false;
    }

    function updateShaMatches(a, b) {
        if (!a || !b) return false;
        const left = String(a).trim().toLowerCase();
        const right = String(b).trim().toLowerCase();
        if (!left || !right) return false;
        return left === right
            || left.startsWith(right.slice(0, 7))
            || right.startsWith(left.slice(0, 7));
    }

    async function recoverInstallAfterDisconnect(targetSha, hasServerUpdate) {
        const maxMs = 600000;
        const intervalMs = 3000;
        const started = Date.now();
        let sawInProgress = false;
        let lastStatus = null;

        while (Date.now() - started < maxMs) {
            try {
                lastStatus = await Utils.api('/api/settings/updates/install-status');
                if (lastStatus?.inProgress) {
                    if (!sawInProgress) {
                        logUpdate(_('updates.install_still_running'));
                    }
                    sawInProgress = true;
                    setUpdatePhase('console', 'active', _('updates.install_still_running'));
                } else if (sawInProgress || updateShaMatches(lastStatus?.localSHA, targetSha)) {
                    logUpdate(_('updates.install_recovered'));
                    const lr = lastStatus?.lastResult || null;
                    const failed = Array.isArray(lr?.failed) ? lr.failed : [];
                    const servicesFailed = Array.isArray(lr?.servicesFailed) ? lr.servicesFailed : [];
                    const appliedCount = typeof lr?.applied === 'number' ? lr.applied : (updateShaMatches(lastStatus?.localSHA, targetSha) ? 1 : 0);
                    return {
                        applied: Array.from({ length: appliedCount }, () => ({ file: 'recovered' })),
                        failed,
                        servicesFailed,
                        servicesRestarted: lr?.servicesRestarted || [],
                        removed: [],
                        needsConsoleRestart: !lr?.consoleRestartBlocked,
                        outboundClientsNeedReregister: !!hasServerUpdate,
                        consoleRestartBlocked: lr?.consoleRestartBlocked || null,
                        consoleRestartNote: lr?.consoleRestartNote || null,
                        shaSaved: updateShaMatches(lastStatus?.localSHA, targetSha),
                        serverBuild: lr?.serverBuild || (hasServerUpdate ? null : undefined),
                        serverDeploy: lr?.serverDeploy || null,
                        recoveredAfterDisconnect: true,
                    };
                }
            } catch (_e) {
                // Console may be restarting mid-poll — keep waiting.
                setUpdatePhase('restart', 'active', _('updates.restarting'));
            }
            await new Promise((resolve) => setTimeout(resolve, intervalMs));
        }

        throw new Error(_('updates.install_recovery_timeout'));
    }

    function finishInstallUi(result, hasServerUpdate) {
        ['backup', 'console'].forEach(p => {
            const st = document.querySelector(`[data-phase-state="${p}"]`)?.dataset?.state;
            if (st !== 'done' && st !== 'skipped') setUpdatePhase(p, 'done');
        });

        if (hasServerUpdate) {
            if (result.toolchainInstall) {
                if (result.toolchainInstall.success) {
                    logUpdate(`Go toolchain ready: ${result.toolchainInstall.version || ''}`.trim());
                } else {
                    logUpdate(`Go toolchain install failed: ${result.toolchainInstall.error || 'unknown'}`);
                }
            }
            const deployFailed = !!(result.serverDeploy && result.serverDeploy.success === false);
            if (result.serverBuild) {
                if (result.serverBuild.success && !deployFailed) {
                    const ms = result.serverBuild.duration || 0;
                    const secs = ms ? Math.round(ms / 1000) : 0;
                    const detail = `${_('updates.server_built')}${secs ? ` · ${secs}s` : ''}`;
                    setUpdatePhase('server', 'done', detail);
                    logUpdate(detail);
                } else if (result.serverBuild.success && deployFailed) {
                    const detail = _('updates.server_deploy_failed');
                    setUpdatePhase('server', 'error', detail);
                    logUpdate(`${detail}: ${result.serverDeploy.error || ''}`);
                } else {
                    const detail = _('updates.server_build_failed');
                    setUpdatePhase('server', 'error', detail);
                    logUpdate(`${detail}: ${result.serverBuild.error || ''}`);
                }
            } else if (result.recoveredAfterDisconnect) {
                setUpdatePhase('server', 'done', _('updates.install_recovered'));
            } else {
                setUpdatePhase('server', 'skipped', _('updates.server_skipped'));
            }
            if (result.autoRebuild) {
                if (result.autoRebuild.success) {
                    logUpdate(_('updates.server_built') + ' (auto-rebuild)');
                    setUpdatePhase('server', 'done', _('updates.server_built'));
                } else if (result.autoRebuild.error) {
                    logUpdate(`Auto-rebuild: ${result.autoRebuild.error}`);
                }
            }
            if (deployFailed && result.serverBuild?.success) {
                logUpdate(`Deploy failed: ${result.serverDeploy.error || ''}`);
            }
        } else {
            setUpdatePhase('server', 'skipped', _('updates.server_skipped'));
        }

        const applied = result.applied?.length || 0;
        const { critical: criticalFailures, skipped: skippedFailures, rootSkips } = getUpdateFailureBuckets(result);
        const failed  = criticalFailures.length;
        const removed = result.removed?.length || 0;
        const statsLine = [
            `${_('updates.applied')}: ${applied}`,
            `${_('updates.failed')}: ${failed}`,
            rootSkips.length ? `${_('updates.skipped_root_scripts')}: ${rootSkips.length}` : '',
            `${_('updates.removed')}: ${removed}`,
        ].filter(Boolean).join(' · ');
        logUpdate(statsLine);
        if (result.agentRebuildDeferred) {
            logUpdate(`Support Agent rebuild deferred until the console restarts (${result.agentRebuildRemoteSHA?.slice(0, 7) || 'pending'}).`);
        } else if (result.agentRebuildQueued) {
            logUpdate(
                _('updates.agent_rebuild_queued')
                    .replace('{{count}}', String(result.agentRebuildBundles ?? '?'))
                    .replace('{{staged}}', String(result.agentSourcesStaged ?? 0))
                    .replace('{{paths}}', String(result.agentSourcePaths ?? 0))
            );
        }
        for (const item of criticalFailures) {
            logUpdate(`${item.file}: ${item.error || ''}`);
        }
        if (rootSkips.length) {
            logUpdate(_('updates.root_script_skip_hint'));
            for (const item of rootSkips) {
                logUpdate(`${_('updates.skipped')}: ${item.file || 'unknown'}`);
            }
        }
        for (const item of skippedFailures) {
            if (isRootOwnedUpdateArtifact(item && item.file)) continue;
            if (item.file === 'support-agent-source-sync') {
                logUpdate(`${_('updates.agent_source_sync_failed')} ${item.error || ''}`);
            } else {
                logUpdate(`${_('updates.skipped')}: ${item.file || 'unknown'}${item.error ? `: ${item.error}` : ''}`);
            }
        }
        for (const item of criticalServicesFailed(result)) {
            logUpdate(`${item.service}: ${item.error || ''}`);
        }
        if (result.outboundClientsNeedReregister) {
            logUpdate(_('updates.outbound_clients_reregister'));
        }

        if (result.needsConsoleRestart && !result.consoleRestartBlocked) {
            window.BetterDesk = window.BetterDesk || {};
            window.BetterDesk.consoleRestarting = true;
            setUpdatePhase('restart', 'active', _('updates.restarting'));
            logUpdate(_('updates.console_will_restart'));
            // systemd/NSSM normally needs a few seconds to replace the
            // process. Waiting through that grace window avoids logging
            // expected connection-refused probes in the browser console.
            setTimeout(() => pollConsoleRestart(result), result.recoveredAfterDisconnect ? 2000 : 8000);
        } else if (result.consoleRestartBlocked) {
            setUpdatePhase('restart', 'error', result.consoleRestartBlocked);
            logUpdate(result.consoleRestartBlocked);
            setUpdatePhase('done', 'done', _('updates.complete_with_errors'));
            showUpdateCompletionModal(result);
            loadServerBinaryStatus();
            loadConsoleNativeStatus();
        } else {
            setUpdatePhase('restart', 'skipped', _('updates.no_restart_needed'));
            setUpdatePhase('done', 'done', _('updates.complete'));
            showUpdateCompletionModal(result);
            enableUpdateInstallBtn();
            loadServerBinaryStatus();
            loadConsoleNativeStatus();
        }
    }

    function pollConsoleRestart(installResult) {
        window.BetterDesk = window.BetterDesk || {};
        window.BetterDesk.consoleRestarting = true;
        let attempts = 0;
        const maxAttempts = 90;
        const previousCacheVersion = window.BetterDesk?.cacheVersion || '';
        const interval = setInterval(async () => {
            attempts++;
            setUpdatePhase('restart', 'active', `${_('updates.restarting')} (${attempts}/${maxAttempts})`);
            try {
                const resp = await fetch('/api/settings/restart-status?_=' + Date.now(), {
                    credentials: 'same-origin',
                    cache: 'no-store',
                    headers: { 'Cache-Control': 'no-cache' }
                });
                if (resp.ok) {
                    const body = await resp.json().catch(() => null);
                    const status = body?.data || body || {};
                    if (previousCacheVersion && status.cacheVersion && status.cacheVersion === previousCacheVersion) {
                        return;
                    }

                    clearInterval(interval);
                    window.BetterDesk.consoleRestarting = false;
                    setUpdatePhase('restart', 'done', _('updates.restart_complete'));
                    setUpdatePhase('done', 'done', _('updates.complete'));
                    logUpdate(_('updates.restart_complete'));

                    const merged = { ...(installResult || {}), restartTimeout: false };
                    if (hasUpdateFailures(merged)) {
                        transitionUpdateModal('partial_error', merged);
                    } else {
                        transitionUpdateModal('success_reload', merged);
                    }
                    return;
                }
            } catch (_e) {
                // Server still down, keep polling
            }
            if (attempts >= maxAttempts) {
                clearInterval(interval);
                window.BetterDesk.consoleRestarting = false;
                setUpdatePhase('restart', 'warning', _('updates.restart_timeout'));
                setUpdatePhase('done', 'done', _('updates.complete'));
                logUpdate(_('updates.restart_timeout'));

                const merged = {
                    ...(installResult || {}),
                    restartTimeout: true,
                    failed: installResult?.failed || [],
                    applied: installResult?.applied || [],
                    removed: installResult?.removed || []
                };
                transitionUpdateModal('partial_error', merged);
            }
        }, 2000);
    }
    
    function formatBytes(n) {
        if (!Number.isFinite(n) || n <= 0) return '0 B';
        const units = ['B', 'KB', 'MB', 'GB', 'TB'];
        let i = 0;
        let v = n;
        while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
        return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${units[i]}`;
    }

    async function loadBackupRetention() {
        const input = document.getElementById('backup-retention-input');
        if (!input) return;
        try {
            const data = await Utils.api('/api/settings/backup/retention');
            const count = (data && typeof data.count === 'number') ? data.count : 0;
            input.value = String(count);
        } catch {
            input.value = '0';
        }
    }

    async function saveBackupRetention() {
        const input = document.getElementById('backup-retention-input');
        if (!input) return;
        const count = parseInt(input.value, 10);
        if (!Number.isFinite(count) || count < 0 || count > 1000) {
            Notifications.error(_('updates.retention_invalid'));
            return;
        }
        try {
            await Utils.api('/api/settings/backup/retention', {
                method: 'PUT',
                body: { count }
            });
            Notifications.success(_('updates.retention_saved'));
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }

    async function pruneBackupsNow() {
        const input = document.getElementById('backup-retention-input');
        const count = parseInt(input?.value, 10);
        if (!Number.isFinite(count) || count <= 0) {
            Notifications.error(_('updates.retention_required_for_prune'));
            return;
        }
        if (!(await Modal.confirm({
            message: _('updates.prune_confirm').replace('{n}', String(count)),
            danger: true,
            confirmIcon: 'delete_sweep'
        }))) return;
        try {
            const data = await Utils.api('/api/settings/updates/backups/prune', {
                method: 'POST',
                body: { keep: count }
            });
            const deleted = (data && Array.isArray(data.deleted)) ? data.deleted.length : 0;
            Notifications.success(_('updates.prune_done').replace('{n}', String(deleted)));
            await loadUpdateBackups();
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }

    async function deleteBackup(name, btn) {
        if (!(await Modal.confirm({
            message: _('updates.delete_confirm').replace('{name}', name),
            danger: true,
            confirmIcon: 'delete'
        }))) return;
        if (btn) btn.disabled = true;
        try {
            await Utils.api(`/api/settings/updates/backups/${encodeURIComponent(name)}`, {
                method: 'DELETE'
            });
            Notifications.success(_('updates.delete_success'));
            await loadUpdateBackups();
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
            if (btn) btn.disabled = false;
        }
    }

    async function loadUpdateBackups() {
        const listEl = document.getElementById('update-backups-list');
        if (!listEl) return;
        const summaryEl = document.getElementById('backup-summary');
        
        try {
            const data = await Utils.api('/api/settings/updates/backups');
            const backups = Array.isArray(data) ? data : (data.backups || []);
            
            if (!backups.length) {
                listEl.innerHTML = `<p class="text-muted">${_('updates.no_backups')}</p>`;
                if (summaryEl) summaryEl.textContent = '';
                return;
            }

            const totalBytes = backups.reduce((acc, b) => acc + (b.sizeBytes || 0), 0);
            if (summaryEl) {
                summaryEl.textContent = `${_('updates.total_size')}: ${formatBytes(totalBytes)} · ${backups.length} ${_('updates.backups_count')}`;
            }
            
            let html = '<div class="update-backups">';
            for (const b of backups) {
                const date = b.timestamp ? new Date(b.timestamp).toLocaleString() : '';
                const sha = b.sha ? ` · ${Utils.escapeHtml(b.sha)}` : '';
                const size = formatBytes(b.sizeBytes || 0);
                html += `<div class="update-backup-item">
                    <div class="update-backup-info">
                        <strong>${Utils.escapeHtml(b.name)}</strong>
                        <span class="text-muted">${date}${sha} · ${b.fileCount || b.filesBackedUp || 0} ${_('updates.files')} · ${size}</span>
                    </div>
                    <div class="update-backup-actions">
                        <button class="btn btn-sm btn-outline" data-backup-restore="${Utils.escapeHtml(b.name)}">
                            <span class="material-icons">restore</span> ${_('updates.restore')}
                        </button>
                        <button class="btn btn-sm btn-danger" data-backup-delete="${Utils.escapeHtml(b.name)}">
                            <span class="material-icons">delete</span> ${_('updates.delete')}
                        </button>
                    </div>
                </div>`;
            }
            html += '</div>';
            listEl.innerHTML = html;
            
            // Attach restore handlers
            listEl.querySelectorAll('[data-backup-restore]').forEach(btn => {
                btn.addEventListener('click', async () => {
                    const name = btn.dataset.backupRestore;
                    if (!(await Modal.confirm({
                        message: _('updates.restore_confirm'),
                        danger: true,
                        confirmIcon: 'restore'
                    }))) return;
                    
                    btn.disabled = true;
                    try {
                        await Utils.api('/api/settings/updates/restore', {
                            method: 'POST',
                            body: { backupName: name }
                        });
                        Notifications.success(_('updates.restore_success'));
                        setTimeout(() => window.location.reload(), 2000);
                    } catch (error) {
                        Notifications.error(error.message || _('errors.server_error'));
                        btn.disabled = false;
                    }
                });
            });

            // Attach delete handlers
            listEl.querySelectorAll('[data-backup-delete]').forEach(btn => {
                btn.addEventListener('click', () => deleteBackup(btn.dataset.backupDelete, btn));
            });
        } catch {
            listEl.innerHTML = `<p class="text-muted">${_('updates.no_backups')}</p>`;
            if (summaryEl) summaryEl.textContent = '';
        }
    }

    // Wire retention controls (idempotent — handles tab re-mount)
    document.addEventListener('click', (ev) => {
        const target = ev.target.closest('#backup-retention-save, #backup-prune-now');
        if (!target) return;
        if (target.id === 'backup-retention-save') saveBackupRetention();
        else if (target.id === 'backup-prune-now') pruneBackupsNow();
    });

    // Expose retention loader so tab activation can call it
    window.loadBackupRetention = loadBackupRetention;

    // ==================== LDAP / Authentication Section ====================

    /**
     * Initialize LDAP settings section
     */
    async function initEnrollmentSection() {
        const section = document.getElementById('enrollment-settings-section');
        if (!section) return;

        const modeRadios = document.querySelectorAll('input[name="settings_enrollment_mode"]');
        const requireCb = document.getElementById('enrollment-require-approval');
        const richCb = document.getElementById('enrollment-rich-approve');
        const tagPickerCb = document.getElementById('enrollment-tag-picker');
        const pendingHint = document.getElementById('enrollment-pending-hint');

        let saveTimer = null;

        let enrollmentMode = 'open';

        async function loadEnrollmentSettings() {
            try {
                const res = await Utils.api('/api/settings/enrollment');
                const data = res.data || res;
                const mode = data.mode || 'open';
                enrollmentMode = mode;
                modeRadios.forEach(r => { r.checked = r.value === mode; });
                if (requireCb) requireCb.checked = mode === 'managed';
                if (richCb) richCb.checked = data.rich_approve !== false;
                if (tagPickerCb) tagPickerCb.checked = data.tag_picker !== false;
                if (pendingHint && data.pending_count > 0) {
                    const msg = (window.BetterDesk?.translations?.settings?.enrollment_pending_count
                        || '{count} pending enrollment request(s)')
                        .replace('{count}', String(data.pending_count));
                    pendingHint.textContent = msg;
                } else if (pendingHint) {
                    pendingHint.textContent = '';
                }
            } catch (err) {
                console.error('Load enrollment settings:', err);
            }
        }

        function scheduleSave(patch) {
            clearTimeout(saveTimer);
            saveTimer = setTimeout(async () => {
                try {
                    await Utils.api('/api/settings/enrollment', {
                        method: 'PUT',
                        body: patch,
                    });
                    Notifications?.success?.(window.BetterDesk?.translations?.common?.saved || 'Saved');
                    await loadEnrollmentSettings();
                } catch (err) {
                    Notifications?.error?.(err.message || 'Save failed');
                }
            }, 400);
        }

        modeRadios.forEach(radio => {
            radio.addEventListener('change', async () => {
                if (!radio.checked) return;
                const previous = enrollmentMode;
                const next = radio.value;
                if (next === previous) return;

                const modeLabel = (window.BetterDesk?.translations?.tokens?.['mode_' + next]
                    || next);
                const ok = await applyWithConfirm({
                    previousValue: previous,
                    newValue: next,
                    setUiValue: (val) => {
                        modeRadios.forEach(r => { r.checked = r.value === val; });
                        if (requireCb) requireCb.checked = val === 'managed';
                    },
                    confirmOptions: {
                        title: tSettings('confirm.enrollment_mode_title', 'Change enrollment mode?'),
                        message: tSettings('confirm.enrollment_mode', 'Switch enrollment to “{mode}”? This affects how new RustDesk clients can register.')
                            .replace('{mode}', modeLabel),
                        confirmLabel: _('actions.save'),
                        icon: 'how_to_reg'
                    },
                    save: async (mode) => {
                        if (requireCb) requireCb.checked = mode === 'managed';
                        await Utils.api('/api/settings/enrollment', {
                            method: 'PUT',
                            body: { mode },
                        });
                        enrollmentMode = mode;
                        Notifications?.success?.(window.BetterDesk?.translations?.common?.saved || 'Saved');
                        await loadEnrollmentSettings();
                    }
                });
                if (!ok && requireCb) requireCb.checked = previous === 'managed';
            });
        });

        if (requireCb) {
            requireCb.addEventListener('change', () => {
                scheduleSave({ require_approval: requireCb.checked });
            });
        }
        if (richCb) {
            richCb.addEventListener('change', () => {
                scheduleSave({ rich_approve: richCb.checked });
            });
        }
        if (tagPickerCb) {
            tagPickerCb.addEventListener('change', () => {
                scheduleSave({ tag_picker: tagPickerCb.checked });
            });
        }

        await loadEnrollmentSettings();
    }

    async function initClientSessionsSection() {
        const form = document.getElementById('client-sessions-form');
        if (!form) return;

        const expiryInput = document.getElementById('client-sessions-expiry-days');
        const slidingCb = document.getElementById('client-sessions-sliding');
        const maxDaysInput = document.getElementById('client-sessions-max-days');

        async function loadClientSessionsSettings() {
            try {
                const res = await Utils.api('/api/settings/client-sessions');
                const data = res.data || res;
                if (expiryInput) expiryInput.value = String(data.expiry_days ?? 7);
                if (slidingCb) slidingCb.checked = data.sliding !== false;
                if (maxDaysInput) maxDaysInput.value = String(data.max_days ?? 30);
            } catch (err) {
                console.error('Load client session settings:', err);
            }
        }

        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            const expiryDays = parseInt(expiryInput?.value, 10) || 7;
            const maxDays = parseInt(maxDaysInput?.value, 10) || 30;
            try {
                await Utils.api('/api/settings/client-sessions', {
                    method: 'PUT',
                    body: {
                        expiry_days: expiryDays,
                        sliding: !!slidingCb?.checked,
                        max_days: maxDays,
                    },
                });
                Notifications?.success?.(window.BetterDesk?.translations?.common?.saved || 'Saved');
                await loadClientSessionsSettings();
            } catch (err) {
                Notifications?.error?.(err.message || 'Save failed');
            }
        });

        await loadClientSessionsSettings();
    }

    async function initLdapSection() {
        const form = document.getElementById('ldap-form');
        if (!form) return;

        const enabledCb = document.getElementById('ldap-enabled');
        const configFields = document.getElementById('ldap-config-fields');

        if (enabledCb && configFields) {
            enabledCb.addEventListener('change', async () => {
                if (enabledCb.checked && !_ldapWasEnabled) {
                    const ok = await settingsConfirmCritical({
                        title: tSettings('confirm.ldap_enable_title', 'Enable LDAP?'),
                        message: tSettings('confirm.ldap_enable', 'Enable LDAP / Active Directory sign-in? Console users may authenticate against your directory.'),
                        confirmLabel: _('settings.ldap_enabled'),
                        icon: 'domain'
                    });
                    if (!ok) {
                        enabledCb.checked = false;
                        configFields.style.display = 'none';
                        return;
                    }
                }
                configFields.style.display = enabledCb.checked ? '' : 'none';
            });
        }

        // Toggle direct bind vs bind+search fields
        const directBindCb = document.getElementById('ldap-direct-bind');
        const bindSearchFields = document.getElementById('ldap-bind-search-fields');
        const directBindFields = document.getElementById('ldap-direct-bind-fields');
        if (directBindCb) {
            directBindCb.addEventListener('change', () => {
                if (bindSearchFields) bindSearchFields.style.display = directBindCb.checked ? 'none' : '';
                if (directBindFields) directBindFields.style.display = directBindCb.checked ? '' : 'none';
            });
        }

        // Auto-update port when TLS checkbox changes
        const useTlsCb = document.getElementById('ldap-use-tls');
        const portInput = document.getElementById('ldap-port');
        if (useTlsCb && portInput) {
            useTlsCb.addEventListener('change', () => {
                const current = parseInt(portInput.value, 10);
                if (useTlsCb.checked && (current === 389 || !current)) {
                    portInput.value = 636;
                } else if (!useTlsCb.checked && current === 636) {
                    portInput.value = 389;
                }
            });
        }

        // Load existing config
        await loadLdapConfig();

        // Test connection button
        document.getElementById('ldap-test-btn')?.addEventListener('click', testLdapConnection);

        // Form submission
        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            const data = collectLdapData();
            if (data.enabled) {
                const confirmed = await settingsConfirmCritical({
                    title: tSettings('confirm.ldap_save_title', 'Save LDAP settings?'),
                    message: tSettings('confirm.ldap_save', 'Save LDAP configuration? Incorrect settings can block directory sign-in.'),
                    confirmLabel: _('settings.ldap_save'),
                    icon: 'save'
                });
                if (!confirmed) return;
            }
            await saveLdapConfig();
        });
    }

    /**
     * Load LDAP configuration from Go server (via Node.js proxy)
     */
    async function loadLdapConfig() {
        try {
            const data = await Utils.api('/api/settings/ldap');
            populateLdapForm(data);
        } catch (error) {
            console.error('Failed to load LDAP config:', error);
        }
    }

    /**
     * Populate LDAP form fields with config data
     */
    function populateLdapForm(data) {
        if (!data) return;

        const setVal = (id, val) => {
            const el = document.getElementById(id);
            if (el) el.value = val ?? '';
        };
        const setChecked = (id, val) => {
            const el = document.getElementById(id);
            if (el) el.checked = !!val;
        };

        setChecked('ldap-enabled', data.enabled);
        _ldapWasEnabled = !!data.enabled;
        setVal('ldap-host', data.host);
        setVal('ldap-port', data.port || 389);
        setChecked('ldap-use-tls', data.use_tls);
        setChecked('ldap-start-tls', data.start_tls);
        setChecked('ldap-skip-tls-verify', data.skip_tls_verify);
        setVal('ldap-bind-dn', data.bind_dn);
        setVal('ldap-bind-password', data.bind_password);
        setVal('ldap-base-dn', data.base_dn);
        setVal('ldap-user-filter', data.user_filter);
        setVal('ldap-user-attr-id', data.user_attr_id);
        setVal('ldap-user-attr-email', data.user_attr_email);
        setVal('ldap-user-attr-name', data.user_attr_name);
        setVal('ldap-group-base-dn', data.group_base_dn);
        setVal('ldap-group-filter', data.group_filter);
        setVal('ldap-group-attr-name', data.group_attr_name);
        setVal('ldap-default-role', data.default_role || 'viewer');
        setVal('ldap-group-role-map', data.group_role_map);
        setChecked('ldap-direct-bind', data.direct_bind);
        setVal('ldap-direct-bind-dn', data.direct_bind_dn);
        setVal('ldap-conn-timeout', data.conn_timeout_sec || 10);

        // Update visibility
        const configFields = document.getElementById('ldap-config-fields');
        if (configFields) configFields.style.display = data.enabled ? '' : 'none';

        const bindSearchFields = document.getElementById('ldap-bind-search-fields');
        const directBindFields = document.getElementById('ldap-direct-bind-fields');
        if (bindSearchFields) bindSearchFields.style.display = data.direct_bind ? 'none' : '';
        if (directBindFields) directBindFields.style.display = data.direct_bind ? '' : 'none';
    }

    /**
     * Collect LDAP form data
     */
    function collectLdapData() {
        const getVal = (id) => {
            const el = document.getElementById(id);
            return el ? el.value.trim() : '';
        };
        const getChecked = (id) => {
            const el = document.getElementById(id);
            return el ? el.checked : false;
        };

        return {
            enabled: getChecked('ldap-enabled'),
            host: getVal('ldap-host'),
            port: parseInt(getVal('ldap-port'), 10) || 389,
            use_tls: getChecked('ldap-use-tls'),
            start_tls: getChecked('ldap-start-tls'),
            skip_tls_verify: getChecked('ldap-skip-tls-verify'),
            bind_dn: getVal('ldap-bind-dn'),
            bind_password: getVal('ldap-bind-password'),
            base_dn: getVal('ldap-base-dn'),
            user_filter: getVal('ldap-user-filter'),
            user_attr_id: getVal('ldap-user-attr-id'),
            user_attr_email: getVal('ldap-user-attr-email'),
            user_attr_name: getVal('ldap-user-attr-name'),
            group_base_dn: getVal('ldap-group-base-dn'),
            group_filter: getVal('ldap-group-filter'),
            group_attr_name: getVal('ldap-group-attr-name'),
            default_role: getVal('ldap-default-role'),
            group_role_map: getVal('ldap-group-role-map'),
            direct_bind: getChecked('ldap-direct-bind'),
            direct_bind_dn: getVal('ldap-direct-bind-dn'),
            conn_timeout_sec: parseInt(getVal('ldap-conn-timeout'), 10) || 10
        };
    }

    /**
     * Save LDAP configuration
     */
    async function saveLdapConfig() {
        try {
            const data = collectLdapData();
            await Utils.api('/api/settings/ldap', {
                method: 'PUT',
                body: data
            });
            Notifications.success(_('settings.ldap_saved'));
            _ldapWasEnabled = data.enabled;
        } catch (error) {
            Notifications.error(error.message || _('errors.server_error'));
        }
    }

    /**
     * Test LDAP connection with current form values
     */
    async function testLdapConnection() {
        const btn = document.getElementById('ldap-test-btn');
        const resultEl = document.getElementById('ldap-test-result');
        if (!btn) return;

        btn.disabled = true;
        btn.innerHTML = '<span class="material-icons spin">sync</span> ' + _('settings.ldap_testing');

        if (resultEl) {
            resultEl.innerHTML = '';
            resultEl.style.display = 'none';
        }

        try {
            const data = collectLdapData();
            const result = await Utils.api('/api/settings/ldap/test', {
                method: 'POST',
                body: data
            });

            if (resultEl) {
                resultEl.style.display = 'block';
                if (result.success) {
                    resultEl.innerHTML = '<div class="alert alert-success"><span class="material-icons">check_circle</span> ' + _('settings.ldap_test_success') + '</div>';
                } else {
                    resultEl.innerHTML = '<div class="alert alert-danger"><span class="material-icons">error</span> ' + Utils.escapeHtml(result.error || _('settings.ldap_test_failed')) + '</div>';
                }
            }
        } catch (error) {
            if (resultEl) {
                resultEl.style.display = 'block';
                resultEl.innerHTML = '<div class="alert alert-danger"><span class="material-icons">error</span> ' + Utils.escapeHtml(error.message || _('settings.ldap_test_failed')) + '</div>';
            }
        } finally {
            btn.disabled = false;
            btn.innerHTML = '<span class="material-icons">cable</span> ' + _('settings.ldap_test_connection');
        }
    }

    // ==================== OIDC / OAuth2 Section ====================

    const OIDC_CALLBACK_PATHS = ['/api/auth/oidc/callback', '/api/oidc/callback'];

    function suggestedOidcRedirectUrl() {
        return window.location.origin.replace(/\/+$/, '') + '/api/auth/oidc/callback';
    }

    function isValidOidcRedirectUrlClient(raw) {
        if (!raw || typeof raw !== 'string') return false;
        try {
            const u = new URL(raw.trim());
            if (u.protocol !== 'http:' && u.protocol !== 'https:') return false;
            const path = (u.pathname || '/').replace(/\/+$/, '') || '/';
            return OIDC_CALLBACK_PATHS.includes(path);
        } catch {
            return false;
        }
    }

    function updateOidcRedirectWarning() {
        const warn = document.getElementById('oidc-redirect-url-warning');
        const input = document.getElementById('oidc-redirect-url');
        const enabled = document.getElementById('oidc-enabled')?.checked;
        if (!warn || !input) return;

        const value = (input.value || '').trim();
        if (!enabled || !value) {
            warn.style.display = 'none';
            warn.textContent = '';
            return;
        }
        if (isValidOidcRedirectUrlClient(value)) {
            warn.style.display = 'none';
            warn.textContent = '';
            return;
        }
        const suggest = suggestedOidcRedirectUrl();
        warn.style.display = '';
        warn.textContent = _('settings.oidc_redirect_url_invalid') + ' ' +
            _('settings.oidc_redirect_url_example').replace('{url}', suggest);
    }

    async function initOidcSection() {
        const form = document.getElementById('oidc-form');
        if (!form) return;

        // Toggle config fields visibility based on enabled checkbox
        const enabledCb = document.getElementById('oidc-enabled');
        const configFields = document.getElementById('oidc-config-fields');
        if (enabledCb && configFields) {
            enabledCb.addEventListener('change', async () => {
                if (enabledCb.checked && !_oidcWasEnabled) {
                    const ok = await settingsConfirmCritical({
                        title: tSettings('confirm.oidc_enable_title', 'Enable SSO?'),
                        message: tSettings('confirm.oidc_enable', 'Enable OIDC / SSO sign-in? Users may authenticate through your identity provider.'),
                        confirmLabel: _('settings.oidc_enabled'),
                        icon: 'login'
                    });
                    if (!ok) {
                        enabledCb.checked = false;
                        configFields.style.display = 'none';
                        updateOidcRedirectWarning();
                        return;
                    }
                }
                configFields.style.display = enabledCb.checked ? '' : 'none';
                // Prefill Redirect URL with panel callback when enabling and field is empty
                if (enabledCb.checked) {
                    const redirectInput = document.getElementById('oidc-redirect-url');
                    if (redirectInput && !redirectInput.value.trim()) {
                        redirectInput.value = suggestedOidcRedirectUrl();
                    }
                    const panelInput = document.getElementById('oidc-panel-url');
                    if (panelInput && !panelInput.value.trim()) {
                        panelInput.value = window.location.origin;
                    }
                }
                updateOidcRedirectWarning();
            });
        }

        // Toggle manual endpoints based on auto-discovery checkbox
        const autoDiscoveryCb = document.getElementById('oidc-auto-discovery');
        const manualEndpoints = document.getElementById('oidc-manual-endpoints');
        if (autoDiscoveryCb && manualEndpoints) {
            autoDiscoveryCb.addEventListener('change', () => {
                manualEndpoints.style.display = autoDiscoveryCb.checked ? 'none' : '';
            });
        }

        document.getElementById('oidc-redirect-url')?.addEventListener('input', updateOidcRedirectWarning);
        document.getElementById('oidc-redirect-url')?.addEventListener('change', updateOidcRedirectWarning);

        // Load existing config
        await loadOidcConfig();

        // Test discovery button
        document.getElementById('oidc-test-btn')?.addEventListener('click', testOidcDiscovery);

        // Form submission
        form.addEventListener('submit', async (e) => {
            e.preventDefault();
            const data = collectOidcData();
            if (data.enabled) {
                if (!isValidOidcRedirectUrlClient(data.redirect_url)) {
                    updateOidcRedirectWarning();
                    Notifications.error(_('settings.oidc_redirect_url_invalid'));
                    document.getElementById('oidc-redirect-url')?.focus();
                    return;
                }
                const confirmed = await settingsConfirmCritical({
                    title: tSettings('confirm.oidc_save_title', 'Save SSO settings?'),
                    message: tSettings('confirm.oidc_save', 'Save OIDC / SSO configuration? Incorrect settings can block SSO sign-in.'),
                    confirmLabel: _('settings.oidc_save'),
                    icon: 'save'
                });
                if (!confirmed) return;
            }
            await saveOidcConfig();
        });
    }

    async function loadOidcConfig() {
        try {
            const data = await Utils.api('/api/settings/oidc');
            populateOidcForm(data);
        } catch (error) {
            console.error('Failed to load OIDC config:', error);
        }
    }

    function populateOidcForm(data) {
        if (!data) return;

        const setVal = (id, val) => {
            const el = document.getElementById(id);
            if (el) el.value = val ?? '';
        };
        const setChecked = (id, val) => {
            const el = document.getElementById(id);
            if (el) el.checked = !!val;
        };

        setChecked('oidc-enabled', data.enabled);
        _oidcWasEnabled = !!data.enabled;
        setVal('oidc-display-name', data.display_name);
        setVal('oidc-issuer-url', data.issuer_url);
        setVal('oidc-allowed-private-cidrs', data.allowed_private_cidrs);
        setVal('oidc-client-id', data.client_id);
        setVal('oidc-client-secret', data.client_secret);
        setVal('oidc-redirect-url', data.redirect_url || '');
        setVal('oidc-panel-url', data.panel_url || window.location.origin);
        setVal('oidc-scopes', data.scopes || 'openid profile email');
        setChecked('oidc-use-pkce', data.use_pkce);
        setChecked('oidc-auto-discovery', data.auto_discovery !== false);
        setChecked('oidc-allow-signup', data.allow_signup !== false);
        setChecked('oidc-prefer-sso', data.prefer_sso === true);
        setVal('oidc-authorization-url', data.authorization_url);
        setVal('oidc-token-url', data.token_url);
        setVal('oidc-userinfo-url', data.userinfo_url);
        setVal('oidc-claim-username', data.claim_username || 'preferred_username');
        setVal('oidc-claim-email', data.claim_email || 'email');
        setVal('oidc-claim-name', data.claim_name || 'name');
        setVal('oidc-claim-groups', data.claim_groups || 'groups');
        setVal('oidc-default-role', data.default_role || 'viewer');
        setVal('oidc-group-role-map', data.group_role_map);

        // Update visibility
        const configFields = document.getElementById('oidc-config-fields');
        if (configFields) configFields.style.display = data.enabled ? '' : 'none';
        const manualEndpoints = document.getElementById('oidc-manual-endpoints');
        if (manualEndpoints) manualEndpoints.style.display = (data.auto_discovery !== false) ? 'none' : '';
        updateOidcRedirectWarning();
    }

    function collectOidcData() {
        const getVal = (id) => {
            const el = document.getElementById(id);
            return el ? el.value.trim() : '';
        };
        const getChecked = (id) => {
            const el = document.getElementById(id);
            return el ? el.checked : false;
        };

        return {
            enabled: getChecked('oidc-enabled'),
            display_name: getVal('oidc-display-name'),
            issuer_url: getVal('oidc-issuer-url'),
            allowed_private_cidrs: getVal('oidc-allowed-private-cidrs'),
            client_id: getVal('oidc-client-id'),
            client_secret: getVal('oidc-client-secret'),
            redirect_url: getVal('oidc-redirect-url'),
            panel_url: getVal('oidc-panel-url') || window.location.origin,
            scopes: getVal('oidc-scopes'),
            use_pkce: getChecked('oidc-use-pkce'),
            auto_discovery: getChecked('oidc-auto-discovery'),
            allow_signup: getChecked('oidc-allow-signup'),
            prefer_sso: getChecked('oidc-prefer-sso'),
            authorization_url: getVal('oidc-authorization-url'),
            token_url: getVal('oidc-token-url'),
            userinfo_url: getVal('oidc-userinfo-url'),
            claim_username: getVal('oidc-claim-username'),
            claim_email: getVal('oidc-claim-email'),
            claim_name: getVal('oidc-claim-name'),
            claim_groups: getVal('oidc-claim-groups'),
            default_role: getVal('oidc-default-role'),
            group_role_map: getVal('oidc-group-role-map')
        };
    }

    async function saveOidcConfig() {
        try {
            const data = collectOidcData();
            await Utils.api('/api/settings/oidc', {
                method: 'PUT',
                body: data
            });
            Notifications.success(_('settings.oidc_saved'));
            _oidcWasEnabled = data.enabled;
        } catch (error) {
            Notifications.error(error.message || _('errors.server_error'));
        }
    }

    async function testOidcDiscovery() {
        const btn = document.getElementById('oidc-test-btn');
        const resultEl = document.getElementById('oidc-test-result');
        if (!btn) return;

        btn.disabled = true;
        btn.innerHTML = '<span class="material-icons spin">sync</span> ' + _('settings.oidc_testing');

        if (resultEl) {
            resultEl.innerHTML = '';
            resultEl.style.display = 'none';
        }

        try {
            const issuerUrl = document.getElementById('oidc-issuer-url')?.value?.trim();
            if (!issuerUrl) {
                throw new Error(_('settings.oidc_issuer_required'));
            }

            const result = await Utils.api('/api/settings/oidc/test', {
                method: 'POST',
                body: {
                    issuer_url: issuerUrl,
                    allowed_private_cidrs: document.getElementById('oidc-allowed-private-cidrs')?.value?.trim() || ''
                }
            });

            if (resultEl) {
                resultEl.style.display = 'block';
                if (result.success) {
                    let details = '';
                    if (result.authorization_endpoint) details += '<br><small>Authorization: ' + Utils.escapeHtml(result.authorization_endpoint) + '</small>';
                    if (result.token_endpoint) details += '<br><small>Token: ' + Utils.escapeHtml(result.token_endpoint) + '</small>';
                    if (result.userinfo_endpoint) details += '<br><small>Userinfo: ' + Utils.escapeHtml(result.userinfo_endpoint) + '</small>';
                    resultEl.innerHTML = '<div class="alert alert-success"><span class="material-icons">check_circle</span> ' + _('settings.oidc_test_success') + details + '</div>';
                } else {
                    resultEl.innerHTML = '<div class="alert alert-danger"><span class="material-icons">error</span> ' + Utils.escapeHtml(result.error || _('settings.oidc_test_failed')) + '</div>';
                }
            }
        } catch (error) {
            if (resultEl) {
                resultEl.style.display = 'block';
                resultEl.innerHTML = '<div class="alert alert-danger"><span class="material-icons">error</span> ' + Utils.escapeHtml(error.message || _('settings.oidc_test_failed')) + '</div>';
            }
        } finally {
            btn.disabled = false;
            btn.innerHTML = '<span class="material-icons">travel_explore</span> ' + _('settings.oidc_test_discovery');
        }
    }

    // ==================== Advanced config files =================================

    const advancedState = { files: [], activeId: null, dirty: false, original: '' };

    /** Utils.api unwraps { success, data } — accept both shapes. */
    function unwrapAdvancedPayload(resp) {
        if (resp == null) return resp;
        if (Array.isArray(resp)) return resp;
        if (typeof resp === 'object' && resp.content !== undefined && resp.path !== undefined) {
            return resp;
        }
        if (typeof resp === 'object' && resp.data !== undefined) return resp.data;
        return resp;
    }

    function initAdvancedSection() {
        const listEl = document.getElementById('advanced-config-file-list');
        const textarea = document.getElementById('advanced-config-textarea');
        const saveBtn = document.getElementById('advanced-config-save');
        const reloadBtn = document.getElementById('advanced-config-reload');
        const restartBtn = document.getElementById('advanced-config-restart');
        if (!listEl) return;

        loadAdvancedFileList();

        saveBtn?.addEventListener('click', saveAdvancedFile);
        restartBtn?.addEventListener('click', restartAdvancedServices);
        reloadBtn?.addEventListener('click', () => {
            if (advancedState.activeId) loadAdvancedFile(advancedState.activeId, true);
        });

        textarea?.addEventListener('input', () => {
            advancedState.dirty = textarea.value !== advancedState.original;
            if (saveBtn) saveBtn.disabled = !advancedState.dirty;
        });

        window.addEventListener('beforeunload', (e) => {
            if (advancedState.dirty) {
                e.preventDefault();
                e.returnValue = '';
            }
        });
    }

    async function loadAdvancedFileList() {
        const listEl = document.getElementById('advanced-config-file-list');
        if (!listEl) return;
        try {
            const resp = await Utils.api('/api/settings/advanced/files');
            advancedState.files = unwrapAdvancedPayload(resp) || [];
            if (!Array.isArray(advancedState.files)) advancedState.files = [];
            if (!advancedState.files.length) {
                listEl.innerHTML = '<li class="text-muted">' + _('settings.advanced_no_files') + '</li>';
                return;
            }
            listEl.innerHTML = advancedState.files.map((f) => {
                const label = _('settings.advanced_file_' + f.id) !== 'settings.advanced_file_' + f.id
                    ? _('settings.advanced_file_' + f.id)
                    : f.id;
                const status = f.exists
                    ? (f.writable ? '' : ' <span class="badge badge-muted">' + _('settings.advanced_readonly') + '</span>')
                    : ' <span class="badge badge-muted">' + _('settings.advanced_missing') + '</span>';
                const disabled = !f.exists && !f.canCreate;
                return '<li><button type="button" class="advanced-config-file-btn' +
                    (advancedState.activeId === f.id ? ' active' : '') +
                    '" data-id="' + Utils.escapeHtml(f.id) + '"' +
                    (disabled ? ' disabled' : '') + '>' +
                    Utils.escapeHtml(label) + status + '</button></li>';
            }).join('');

            listEl.querySelectorAll('.advanced-config-file-btn').forEach((btn) => {
                btn.addEventListener('click', async () => {
                    const id = btn.getAttribute('data-id');
                    if (!id) return;
                    if (advancedState.dirty && !await settingsConfirmCritical({
                        title: tSettings('confirm.advanced_discard_title', 'Discard changes?'),
                        message: _('settings.advanced_unsaved_confirm'),
                        confirmLabel: _('actions.confirm'),
                        icon: 'undo',
                        danger: true
                    })) return;
                    loadAdvancedFile(id);
                });
            });

        } catch (err) {
            listEl.innerHTML = '<li class="text-danger">' + Utils.escapeHtml(err.message || _('errors.server_error')) + '</li>';
        }
    }

    function advancedRestartHint(restart) {
        if (restart === 'none') return _('settings.advanced_restart_none');
        const map = {
            console: _('settings.advanced_restart_console'),
            goserver: _('settings.advanced_restart_goserver'),
            systemd: _('settings.advanced_restart_systemd')
        };
        return map[restart] || _('settings.advanced_restart_generic');
    }

    function updateAdvancedRestartButton(catalogOrData) {
        const restartBtn = document.getElementById('advanced-config-restart');
        if (!restartBtn) return;
        const hasPendingRestart = _restartPending?.phase === 'pending';
        const requiresRestart = catalogOrData && catalogOrData.requiresRestart !== 'none';
        const show = hasPendingRestart && requiresRestart && (catalogOrData.exists || catalogOrData.canCreate);
        restartBtn.hidden = !show;
    }

    async function loadAdvancedFile(id, force) {
        if (!force && advancedState.dirty && !await settingsConfirmCritical({
            title: tSettings('confirm.advanced_discard_title', 'Discard changes?'),
            message: _('settings.advanced_unsaved_confirm'),
            confirmLabel: _('actions.confirm'),
            icon: 'undo',
            danger: true
        })) return;

        const placeholder = document.getElementById('advanced-config-placeholder');
        const toolbar = document.getElementById('advanced-config-toolbar');
        const textarea = document.getElementById('advanced-config-textarea');
        const hint = document.getElementById('advanced-config-restart-hint');
        const saveBtn = document.getElementById('advanced-config-save');
        const meta = document.getElementById('advanced-config-meta');
        const pathEl = document.getElementById('advanced-config-path');

        const catalog = advancedState.files.find((f) => f.id === id);
        if (catalog && !catalog.exists && catalog.canCreate) {
            advancedState.activeId = id;
            advancedState.original = '';
            advancedState.dirty = false;
            if (placeholder) placeholder.hidden = true;
            if (toolbar) toolbar.hidden = false;
            if (textarea) {
                textarea.hidden = false;
                textarea.value = '# ' + _('settings.advanced_new_file_hint') + '\n';
                textarea.disabled = !catalog.writable;
            }
            if (pathEl) pathEl.textContent = catalog.path;
            if (meta) meta.textContent = _('settings.advanced_new_file');
            if (hint) {
                hint.hidden = false;
                hint.textContent = advancedRestartHint(catalog.requiresRestart);
            }
            if (saveBtn) saveBtn.disabled = !catalog.writable;
            updateAdvancedRestartButton(catalog);
            document.querySelectorAll('.advanced-config-file-btn').forEach((b) => {
                b.classList.toggle('active', b.getAttribute('data-id') === id);
            });
            return;
        }

        try {
            const resp = await Utils.api('/api/settings/advanced/files/' + encodeURIComponent(id));
            const data = unwrapAdvancedPayload(resp);
            const cat = advancedState.files.find((f) => f.id === id);
            advancedState.activeId = id;
            advancedState.original = data.content || '';
            advancedState.dirty = false;

            if (placeholder) placeholder.hidden = true;
            if (toolbar) toolbar.hidden = false;
            if (textarea) {
                textarea.hidden = false;
                textarea.value = advancedState.original;
                textarea.disabled = cat ? !cat.writable : false;
            }
            if (pathEl) pathEl.textContent = data.path;
            if (meta) {
                const kb = ((data.size || 0) / 1024).toFixed(1);
                meta.textContent = kb + ' KB · ' + (data.mtime || '');
            }
            if (hint) {
                hint.hidden = false;
                hint.textContent = advancedRestartHint(data.requiresRestart);
            }
            if (saveBtn) saveBtn.disabled = !cat || !cat.writable;
            updateAdvancedRestartButton(cat || { exists: true });

            document.querySelectorAll('.advanced-config-file-btn').forEach((b) => {
                b.classList.toggle('active', b.getAttribute('data-id') === id);
            });
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }

    async function saveAdvancedFile() {
        const id = advancedState.activeId;
        const textarea = document.getElementById('advanced-config-textarea');
        if (!id || !textarea) return;

        const catalog = advancedState.files.find((f) => f.id === id);
        if (catalog && !catalog.writable) {
            Notifications.error(_('settings.advanced_error_not_writable'));
            return;
        }

        if (!await settingsConfirmCritical({
            title: tSettings('confirm.advanced_save_title', 'Save configuration file?'),
            message: _('settings.advanced_save_confirm'),
            confirmLabel: _('settings.advanced_save'),
            icon: 'save'
        })) return;

        const saveBtn = document.getElementById('advanced-config-save');
        if (saveBtn) saveBtn.disabled = true;

        try {
            const resp = await Utils.api('/api/settings/advanced/files/' + encodeURIComponent(id), {
                method: 'PUT',
                body: { content: textarea.value }
            });
            advancedState.original = textarea.value;
            advancedState.dirty = false;
            let msg = _('settings.advanced_saved');
            if (resp && resp.backupPath) {
                msg += ' (' + _('settings.advanced_backup_created') + ')';
            }
            Notifications.success(msg);
            await loadAdvancedFileList();
            loadAdvancedFile(id, true);
            if (resp?.restartRequired) showRestartPrompt(resp.restartRequired);
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
            if (saveBtn) saveBtn.disabled = advancedState.dirty;
        }
    }

    async function restartAdvancedServices(skipConfirm) {
        const id = advancedState.activeId;
        if (!id) return;

        if (advancedState.dirty && !await settingsConfirmCritical({
            title: tSettings('confirm.advanced_discard_title', 'Discard changes?'),
            message: _('settings.advanced_unsaved_confirm'),
            confirmLabel: _('actions.confirm'),
            icon: 'undo',
            danger: true
        })) return;

        if (_restartPending?.phase === 'pending') {
            if (!skipConfirm) showRestartPrompt(_restartPending);
            else await confirmPendingRestart();
            return;
        }
        Notifications.info(tSettings('restart_save_first', 'Save the configuration before restarting the services.'));
    }

    function pollAdvancedConsoleRestart() {
        window.BetterDesk = window.BetterDesk || {};
        window.BetterDesk.consoleRestarting = true;
        let attempts = 0;
        const maxAttempts = 90;
        const previousCacheVersion = window.BetterDesk?.cacheVersion || '';
        Notifications.info(_('settings.advanced_restart_polling'));

        const interval = setInterval(async () => {
            attempts++;
            try {
                const resp = await fetch('/api/settings/restart-status?_=' + Date.now(), {
                    credentials: 'same-origin',
                    cache: 'no-store'
                });
                if (resp.ok) {
                    const body = await resp.json().catch(() => null);
                    const status = body?.data || body || {};
                    if (previousCacheVersion && status.cacheVersion && status.cacheVersion === previousCacheVersion) {
                        return;
                    }
                    clearInterval(interval);
                    window.BetterDesk.consoleRestarting = false;
                    Notifications.success(_('settings.advanced_restart_done'));
                    setTimeout(() => window.location.reload(), 2000);
                    return;
                }
            } catch (_) { /* console still restarting */ }
            if (attempts >= maxAttempts) {
                clearInterval(interval);
                window.BetterDesk.consoleRestarting = false;
                Notifications.warning(_('settings.advanced_restart_timeout'));
            }
        }, 2000);
    }

    // ==================== Email / SMTP ====================

    function initEmailSection() {
        const saveBtn = document.getElementById('email-smtp-save-btn');
        const testBtn = document.getElementById('email-smtp-test-btn');
        if (!saveBtn || !testBtn) return;

        loadEmailSmtpConfig();

        saveBtn.addEventListener('click', async () => {
            const body = {
                host: document.getElementById('email-smtp-host')?.value.trim() || '',
                port: parseInt(document.getElementById('email-smtp-port')?.value, 10) || 587,
                secure: !!document.getElementById('email-smtp-secure')?.checked,
                user: document.getElementById('email-smtp-user')?.value.trim() || '',
                pass: document.getElementById('email-smtp-pass')?.value || '',
                from: document.getElementById('email-smtp-from')?.value.trim() || '',
                alert_email: document.getElementById('email-smtp-alert')?.value.trim() || '',
            };
            if (!_smtpWasConfigured || body.host) {
                const confirmed = await settingsConfirmCritical({
                    title: tSettings('confirm.smtp_save_title', 'Save SMTP settings?'),
                    message: tSettings('confirm.smtp_save', 'Save SMTP configuration? Alert emails and notifications will use this mail server.'),
                    confirmLabel: _('settings.email.smtp_save') || _('actions.save'),
                    icon: 'email'
                });
                if (!confirmed) return;
            }
            try {
                await Utils.api('/api/settings/email/smtp', { method: 'PUT', body });
                Notifications.success(_('settings.email.smtp_saved'));
                document.getElementById('email-smtp-pass').value = '';
                await loadEmailSmtpConfig();
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            }
        });

        testBtn.addEventListener('click', async () => {
            try {
                const data = await Utils.api('/api/settings/email/smtp/test', { method: 'POST', body: {} });
                if (data.success) {
                    Notifications.success(_('settings.email.smtp_test_success'));
                } else {
                    Notifications.error(data.error || _('settings.email.smtp_test_failed'));
                }
            } catch (_) {
                Notifications.error(_('settings.email.smtp_test_failed'));
            }
        });
    }

    async function loadEmailSmtpConfig() {
        try {
            const config = await Utils.api('/api/settings/email/smtp');
            if (!config.configured) {
                _smtpWasConfigured = false;
            } else {
                _smtpWasConfigured = true;
                document.getElementById('email-smtp-host').value = config.host || '';
                document.getElementById('email-smtp-port').value = config.port || 587;
                document.getElementById('email-smtp-secure').checked = !!config.secure;
                document.getElementById('email-smtp-user').value = config.user || '';
                document.getElementById('email-smtp-from').value = config.from || '';
                document.getElementById('email-smtp-alert').value = config.alert_email || '';
            }
            // The sign-in code switches depend on SMTP being configured.
            await loadEmailSignInPolicy();
        } catch (_) {
            await loadEmailSignInPolicy();
        }
    }

    // ---------- E-mail sign-in code policy ----------

    async function loadEmailSignInPolicy() {
        const enabledBox = document.getElementById('email-sign-in-enabled');
        const requiredBox = document.getElementById('email-sign-in-required');
        const saveBtn = document.getElementById('email-sign-in-save-btn');
        const notice = document.getElementById('email-sign-in-unavailable');
        const coverage = document.getElementById('email-sign-in-coverage');
        if (!enabledBox || !requiredBox || !saveBtn) return;

        const applyPolicy = (policy) => {
            _emailSignInPolicy = policy || {};
            const smtp = !!_emailSignInPolicy.smtpConfigured;
            enabledBox.checked = !!_emailSignInPolicy.emailLoginEnabled;
            requiredBox.checked = !!_emailSignInPolicy.emailLoginRequired;
            enabledBox.disabled = !smtp;
            requiredBox.disabled = !smtp || !enabledBox.checked;
            saveBtn.disabled = !smtp;
            if (notice) notice.hidden = smtp;
        };

        try {
            const data = await Utils.api('/api/settings/email/sign-in');
            applyPolicy(data && data.data);
        } catch (_) {
            applyPolicy(null);
        }

        enabledBox.addEventListener('change', () => {
            requiredBox.disabled = !enabledBox.checked;
            if (!enabledBox.checked) requiredBox.checked = false;
        });

        if (saveBtn.dataset.bound === '1') return;
        saveBtn.dataset.bound = '1';
        const onSave = async () => {
            try {
                const data = await Utils.api('/api/settings/email/sign-in', {
                    method: 'PUT',
                    body: {
                        enabled: !!enabledBox.checked,
                        required: !!requiredBox.checked,
                    },
                });
                applyPolicy(data && data.data);
                Notifications.success(_('settings.email.sign_in_saved'));
                await refreshEmailSignInCoverage();
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            }
        };
        saveBtn.addEventListener('click', onSave);
        await refreshEmailSignInCoverage();

        async function refreshEmailSignInCoverage() {
            if (!coverage) return;
            try {
                const data = await Utils.api('/api/users');
                const users = (data && (data.data || data.users)) || [];
                const list = Array.isArray(users) ? users : [];
                const missing = list.filter((u) => !String(u.email || '').trim()).length;
                coverage.textContent = missing
                    ? (_('settings.email.sign_in_coverage_missing') || '').replace('{count}', String(missing))
                    : (_('settings.email.sign_in_coverage_ok') || '');
            } catch (_) {
                coverage.textContent = '';
            }
        }
    }

})();
