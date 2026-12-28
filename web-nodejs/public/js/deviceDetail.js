/**
 * BetterDesk Console - Device Detail Panel
 * Full workspace modal for device management.
 *
 * Usage:
 *   DeviceDetail.open(deviceId)   — opens the panel
 *   DeviceDetail.close()          — closes the panel
 *
 * Dispatches 'deviceDetail:changed' on document when device is modified.
 */

const DeviceDetail = (function () {
    'use strict';

    document.addEventListener('devices:updated', function (event) {
        const detail = event.detail || {};
        if (!device || !detail.id || device.id !== detail.id) return;

        if (typeof detail.display_name === 'string') {
            device.display_name = detail.display_name;
        }
        if (typeof detail.note === 'string') {
            device.note = detail.note;
        }
        if (Array.isArray(detail.tags)) {
            device.tags = detail.tags;
        }
        if (typeof detail.online === 'boolean' || detail.status || detail.live_status) {
            device.online = detail.online ?? device.online;
            device.status = detail.status || device.status;
            device.live_status = detail.live_status || detail.status || device.live_status;
        }

        _render();
    });

    document.addEventListener('devices:live-status', function (event) {
        const detail = event.detail || {};
        if (!device || !detail.id || device.id !== detail.id) return;
        const normalized = String(detail.status || '').toLowerCase();
        device.live_status = normalized;
        device.online = normalized === 'online';
        device.status = normalized;
        const statusBar = overlayEl?.querySelector('.device-panel-status-bar');
        if (statusBar) {
            const statusInfo = _resolveDeviceStatus(device);
            const badge = statusBar.querySelector('.device-panel-status-badge');
            if (badge) {
                badge.className = 'device-panel-status-badge ' + statusInfo.className;
                if (statusInfo.title) badge.title = statusInfo.title;
                else badge.removeAttribute('title');
                badge.innerHTML = '<span class="status-dot"></span>' + statusInfo.label;
            }
        }
    });

    document.addEventListener('devices:id-changed', function (event) {
        const detail = event.detail || {};
        if (!device || !detail.old_id || device.id !== detail.old_id) return;
        const newId = detail.new_id;
        if (!newId) return;
        device.id = newId;
        _stopRefresh();
        _startRefresh(newId);
        const titleEl = overlayEl?.querySelector('.device-panel-device-id');
        if (titleEl) titleEl.textContent = newId;
        const copyBtn = overlayEl?.querySelector('.device-panel-copy-btn[data-copy]');
        if (copyBtn) copyBtn.dataset.copy = newId;
    });

    // ──────────────────────────────────────────────────────────────────────
    // State
    // ──────────────────────────────────────────────────────────────────────
    let overlayEl = null;
    let device = null;
    let activeTab = 'overview';
    // Set when the device presents a new key after a reinstall/reset. Rendered
    // as an alert above the overview with approve/reject actions.
    let pendingKey = null;
    let refreshTimer = null;
    let availableTags = [];
    let availableTagsLoaded = false;
    let availabilityDay = null; // YYYY-MM-DD (browser-local)
    let availabilityData = null;
    let availabilityLoading = false;
    let connectionSessionsData = null;
    let connectionSessionsLoading = false;

    // ──────────────────────────────────────────────────────────────────────
    // Public API
    // ──────────────────────────────────────────────────────────────────────

    /**
     * Open device detail panel for the given device ID.
     * @param {string} deviceId
     */
    function _localDayString(date) {
        const d = date || new Date();
        const y = d.getFullYear();
        const m = String(d.getMonth() + 1).padStart(2, '0');
        const day = String(d.getDate()).padStart(2, '0');
        return y + '-' + m + '-' + day;
    }

    function _shiftDay(dayStr, delta) {
        const parts = String(dayStr || '').split('-').map(Number);
        const d = new Date(parts[0], (parts[1] || 1) - 1, parts[2] || 1);
        d.setDate(d.getDate() + delta);
        return _localDayString(d);
    }

    /**
     * Ask whether this device presented a new key that waits for approval.
     * Failures are silent: the alert is informational and must never block
     * opening the device panel.
     */
    async function _loadPendingKey(deviceId) {
        try {
            const result = await Utils.api('/api/devices/' + encodeURIComponent(deviceId) + '/pending-key');
            pendingKey = result && result.pending ? result : null;
        } catch (_) {
            pendingKey = null;
        }
    }

    async function _loadAvailability(dayStr) {
        if (!device || !device.id) return;
        availabilityLoading = true;
        availabilityDay = dayStr || availabilityDay || _localDayString();
        try {
            const data = await Utils.api(
                '/api/devices/' + encodeURIComponent(device.id) + '/availability'
                + '?day=' + encodeURIComponent(availabilityDay)
                + '&tz_offset=' + encodeURIComponent(String(new Date().getTimezoneOffset()))
            );
            availabilityData = data || null;
        } catch (err) {
            console.warn('DeviceDetail: availability load failed', err);
            availabilityData = { enabled: false, events: [], error: err.message || 'error' };
        } finally {
            availabilityLoading = false;
        }
    }

    async function _loadConnectionSessions() {
        if (!device || !device.id) return;
        connectionSessionsLoading = true;
        try {
            const data = await Utils.api(
                '/api/devices/' + encodeURIComponent(device.id) + '/connection-sessions?limit=50'
            );
            connectionSessionsData = data || null;
        } catch (err) {
            console.warn('DeviceDetail: connection sessions load failed', err);
            connectionSessionsData = { sessions: [], error: err.message || 'error' };
        } finally {
            connectionSessionsLoading = false;
        }
    }

    async function open(deviceId) {        if (!deviceId) return;
        activeTab = 'overview';
        pendingKey = null;
        availabilityDay = _localDayString();
        availabilityData = null;
        connectionSessionsData = null;
        _createOverlay();
        _showLoading();
        _show();
        document.body.classList.add('device-detail-open');

        try {
            device = await Utils.api('/api/devices/' + encodeURIComponent(deviceId));
            await Promise.all([
                _loadAvailability(availabilityDay),
                _loadConnectionSessions(),
                _loadPendingKey(deviceId)
            ]);
            _render();
        } catch (err) {
            console.error('DeviceDetail: failed to load device', err);
            Notifications.error(err.message || _('errors.load_device_failed'));
            close();
        }

        // Auto-refresh every 15 s while panel is open
        _startRefresh(deviceId);
    }

    /**
     * Close the panel.
     */
    function close() {
        _stopRefresh();
        document.body.classList.remove('device-detail-open');
        if (overlayEl) {
            if (overlayEl._escHandler) {
                document.removeEventListener('keydown', overlayEl._escHandler);
            }
            overlayEl.classList.remove('open');
            setTimeout(() => {
                if (overlayEl) {
                    overlayEl.remove();
                    overlayEl = null;
                }
            }, 300);
        }
        device = null;
        pendingKey = null;
    }

    // ──────────────────────────────────────────────────────────────────────
    // Overlay / skeleton
    // ──────────────────────────────────────────────────────────────────────

    function _createOverlay() {
        if (overlayEl) overlayEl.remove();

        overlayEl = document.createElement('div');
        overlayEl.className = 'device-panel-overlay';
        overlayEl.innerHTML = '<div class="device-panel" id="device-panel-inner"></div>';

        // Close on overlay click — skip if a modal dialog is open on top
        overlayEl.addEventListener('click', function (e) {
            if (e.target === overlayEl) {
                if (document.querySelector('.modal-overlay.open, .modal-container.open')) return;
                close();
            }
        });

        // Escape key — skip if a modal dialog is open on top
        overlayEl._escHandler = function (e) {
            if (e.key === 'Escape') {
                if (document.querySelector('.modal-overlay.open, .modal-container.open')) return;
                close();
            }
        };
        document.addEventListener('keydown', overlayEl._escHandler);

        document.body.appendChild(overlayEl);
    }

    function _show() {
        requestAnimationFrame(() => {
            if (overlayEl) overlayEl.classList.add('open');
        });
    }

    function _showLoading() {
        const inner = overlayEl.querySelector('#device-panel-inner');
        inner.innerHTML = `
            <div class="device-panel-loading">
                <div class="device-panel-spinner"></div>
                <div class="device-panel-loading-text">${_('common.loading')}</div>
            </div>`;
    }

    // ──────────────────────────────────────────────────────────────────────
    // Render
    // ──────────────────────────────────────────────────────────────────────

    function _render() {
        if (!overlayEl || !device) return;
        const inner = overlayEl.querySelector('#device-panel-inner');

        inner.innerHTML = _headerHTML() + _tabsHTML() + _contentHTML() + _footerHTML();

        _attachEvents();
        _bindAvailabilityControls();
        _switchTab(activeTab);
    }

    // ── Header ──

    function _resolveDeviceStatus(d) {
        if (d.soft_deleted) {
            return { className: 'deleted', label: _('devices.deleted_badge'), title: '' };
        }
        if (d.banned) {
            return { className: 'banned', label: _('status.banned'), title: '' };
        }
        if (d.online) {
            const tier = (d.status_tier || 'online').toLowerCase();
            if (tier === 'degraded' || tier === 'critical') {
                return { className: tier, label: _('status.' + tier), title: '' };
            }
            return { className: 'online', label: _('status.online'), title: '' };
        }
        if (d.no_signal) {
            return {
                className: 'no_signal',
                label: _('status.no_signal'),
                title: _('devices.no_signal_tooltip')
            };
        }
        return { className: 'offline', label: _('status.offline'), title: '' };
    }

    function _headerHTML() {
        const d = device;
        const platformLabel = d.platform || d.os || '-';
        const platformIcon = Utils.getPlatformIcon(d.platform || d.os);
        const statusInfo = _resolveDeviceStatus(d);
        const statusClass = statusInfo.className;
        const statusLabel = statusInfo.label;
        const statusTitle = statusInfo.title;

        return `
        <div class="device-panel-header">
            <div class="device-panel-header-top">
                <div class="device-panel-identity">
                    <div class="device-panel-id-row">
                        <span class="device-panel-device-id">${Utils.escapeHtml(d.id)}</span>
                        <button class="device-panel-copy-btn" data-copy="${Utils.escapeHtml(d.id)}" title="${_('actions.copy')}">
                            <span class="material-icons">content_copy</span>
                        </button>
                    </div>
                    <div class="device-panel-subtitle">
                        <span class="material-icons">${platformIcon}</span>
                        <span>${Utils.escapeHtml(d.display_name || d.hostname || d.note || '-')}</span>
                        ${d.username ? ` &middot; <span>${Utils.escapeHtml(d.username)}</span>` : ''}
                    </div>
                </div>
                <button class="device-panel-close" title="${_('actions.close')}">
                    <span class="material-icons">close</span>
                </button>
            </div>
            <div class="device-panel-status-bar">
                <span class="device-panel-status-badge ${statusClass}"${statusTitle ? ` title="${Utils.escapeHtml(statusTitle)}"` : ''}>
                    <span class="status-dot"></span>${statusLabel}
                </span>
                <span class="device-panel-platform-badge">
                    <span class="material-icons">${platformIcon}</span>
                    ${Utils.escapeHtml(platformLabel)}
                </span>
            </div>
        </div>`;
    }

    // ── Tabs ──

    function _tabsHTML() {
        const identity = device?.telemetry?.snapshots?.identity?.data || {};
        const supportAgent = _isSupportAgent(identity);
        const tabs = [
            { id: 'overview',  icon: 'info',            label: _('device_detail.tab_overview') },
            { id: 'hardware',  icon: 'memory',          label: _('device_detail.tab_hardware') },
            { id: 'metrics',   icon: 'monitoring',      label: _('device_detail.tab_metrics') },
            { id: 'services',  icon: 'settings',          label: _('device_detail.tab_services') },
            { id: 'processes', icon: 'memory',          label: _('device_detail.tab_processes') },
            { id: 'events',    icon: 'event_note',      label: _('device_detail.tab_events') },
            { id: 'activity',  icon: 'timeline',        label: _('device_detail.tab_activity') },
            { id: 'files',     icon: 'folder_open',     label: _('device_detail.tab_files') },
            { id: 'tags',      icon: 'sell',             label: _('device_detail.tab_tags') },
            { id: 'actions',   icon: 'play_arrow',       label: _('device_detail.tab_actions') }
        ].filter(tab => !supportAgent || !['services', 'processes', 'events', 'activity', 'files'].includes(tab.id));
        return `<div class="device-panel-tabs">` +
            tabs.map(t =>
                `<button class="device-panel-tab${t.id === activeTab ? ' active' : ''}" data-tab="${t.id}">
                    <span class="material-icons">${t.icon}</span>${t.label}
                </button>`
            ).join('') +
            `</div>`;
    }

    // ── Content ──

    function _contentHTML() {
        return `<div class="device-panel-content">
            ${_overviewPane()}
            ${_hardwarePane()}
            ${_metricsPane()}
            ${_agentPane('services', 'settings', 'tab_services')}
            ${_agentPane('processes', 'memory', 'tab_processes')}
            ${_agentPane('events', 'event_note', 'tab_events')}
            ${_agentPane('activity', 'timeline', 'tab_activity')}
            ${_agentPane('files', 'folder_open', 'tab_files')}
            ${_tagsPane()}
            ${_actionsPane()}
        </div>`;
    }

    // ── Live-agent tabs (lazy loaded) ────────────────────────────────────
    //
    // These panes are populated on first tab activation by `_loadAgentTab()`.
    // Keeping them in separate functions would duplicate 200+ lines of
    // boilerplate. Instead, each pane is a placeholder that shows an empty
    // state and a "Load" button; real data is fetched when tab is shown.

    function _agentPane(paneId, icon, labelKey) {
        return `<div class="device-panel-tab-pane" data-pane="${paneId}">
            <div class="device-panel-agent-pane" data-agent-pane="${paneId}">
                <div class="device-panel-agent-empty">
                    <span class="material-icons">${icon}</span>
                    <div>${_('device_detail.' + labelKey)}</div>
                    <div class="device-panel-agent-hint">${_('device_detail.agent_lazy_hint')}</div>
                </div>
            </div>
        </div>`;
    }

    // ── Overview tab ──

    function _resolvedIdentity(snapshots) {
        const verified = snapshots?.identity_verified?.data || null;
        const claimed = snapshots?.identity?.data || {};
        // Panel product claims and connection-mode UI prefer the sealed envelope.
        // Plaintext self-report (stock RustDesk Pro) stays claimed-only.
        return {
            identity: verified && typeof verified === 'object' ? verified : claimed,
            verified: !!(verified && typeof verified === 'object'),
            claimed
        };
    }

    // Pack sections into two independent columns (odd → left, even → right) so a
    // tall card does not create empty space under its shorter neighbour. On
    // narrow screens CSS flattens the columns and restores source order via flex order.
    function _masonryHTML(sections) {
        const items = (sections || []).filter(Boolean);
        if (!items.length) return '';
        let left = '';
        let right = '';
        items.forEach(function (sectionHtml, i) {
            const item = `<div class="device-panel-masonry-item" style="order:${i}">${sectionHtml}</div>`;
            if (i % 2 === 0) left += item;
            else right += item;
        });
        return `<div class="device-panel-masonry">
            <div class="device-panel-masonry-col">${left}</div>
            <div class="device-panel-masonry-col">${right}</div>
        </div>`;
    }

    function _identitySection(d, resolved) {
        const identity = resolved.identity || {};
        const claimed = resolved.claimed || {};
        const trustText = resolved.verified
            ? _('device_detail.identity_verified')
            : _('device_detail.identity_claimed');
        const trustHtml = `<span class="device-panel-trust-badge ${resolved.verified ? 'verified' : 'claimed'}" title="${Utils.escapeHtml(trustText)}">${Utils.escapeHtml(trustText)}</span>`;

        const verifiedSku = resolved.verified ? (identity.product_sku || '') : '';
        const claimedSku = claimed.product_sku || (!resolved.verified ? identity.product_sku : '') || '';
        let skuRows = '';
        if (resolved.verified && verifiedSku) {
            skuRows += _infoRow('SKU', Utils.escapeHtml(verifiedSku));
            if (claimedSku && claimedSku !== verifiedSku) {
                skuRows += _infoRow(_('device_detail.identity_claimed_sku'), Utils.escapeHtml(claimedSku));
            }
        } else if (claimedSku) {
            skuRows += _infoRow('SKU', Utils.escapeHtml(claimedSku));
        }

        const caps = Array.isArray(identity.capabilities) ? identity.capabilities : [];
        const capsRow = caps.length
            ? _infoRow(
                _('device_detail.capabilities'),
                `<div class="device-panel-cap-tags">${caps.map(function (c) {
                    return `<span class="device-panel-cap-tag">${Utils.escapeHtml(String(c))}</span>`;
                }).join('')}</div>`
            )
            : '';

        const uuidRow = d.uuid
            ? _infoRow(
                'UUID',
                `<span class="mono device-panel-mono-ellipsis" title="${Utils.escapeHtml(d.uuid)}">${Utils.escapeHtml(d.uuid)}</span>`,
                d.uuid
            )
            : '';

        const clientVersion = (d.sysinfo && d.sysinfo.version) || d.version || '';

        return `
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">badge</span> ${_('device_detail.section_identity')}</div>
            <div class="device-panel-info-grid">
                ${_infoRow(_('devices.id'), `<span class="mono">${Utils.escapeHtml(d.id)}</span>`, d.id)}
                ${_infoRow(_('devices.display_name'), Utils.escapeHtml(d.display_name || '-'))}
                ${_infoRow(_('devices.hostname'), Utils.escapeHtml(d.hostname || d.note || '-'))}
                ${_infoRow(_('devices.username'), Utils.escapeHtml(d.username || '-'))}
                ${uuidRow}
                ${_infoRow(_('devices.platform'), Utils.escapeHtml(d.platform || d.os || (d.sysinfo && d.sysinfo.platform) || '-'))}
                ${clientVersion ? _infoRow(_('device_detail.version'), Utils.escapeHtml(clientVersion)) : ''}
                ${_infoRow(_('device_detail.identity_trust'), trustHtml)}
                ${skuRows}
                ${identity.conn_mode ? _infoRow(_('device_detail.client_mode'), Utils.escapeHtml(_connectionModeLabel(identity.conn_mode))) : ''}
                ${capsRow}
            </div>
        </div>`;
    }

    function _overviewPane() {
        const d = device;
        const snapshots = d.telemetry?.snapshots || {};
        const resolved = _resolvedIdentity(snapshots);
        const identity = resolved.identity;
        const telemetryMetrics = snapshots.metrics?.data || {};
        const currentMetrics = d.metrics || (Object.keys(telemetryMetrics).length > 0 ? {
            cpu_usage: telemetryMetrics.cpu_percent,
            memory_usage: telemetryMetrics.memory_percent,
            disk_usage: telemetryMetrics.disk_percent,
            updated_at: snapshots.metrics?.collected_at
        } : null);
        let html = `<div class="device-panel-tab-pane" data-pane="overview">`;

        // Ban alert (full width, above masonry)
        if (d.banned) {
            html += `
            <div class="device-panel-ban-alert">
                <span class="material-icons">gpp_bad</span>
                <div class="device-panel-ban-alert-text">
                    <div class="device-panel-ban-alert-title">${_('device_detail.device_banned')}</div>
                    <div class="device-panel-ban-alert-reason">${d.ban_reason ? Utils.escapeHtml(d.ban_reason) : _('device_detail.no_reason')}</div>
                </div>
            </div>`;
        }

        // Key rotation request: the computer was reinstalled or reset and now
        // presents a new key for the same ID. It stays offline until someone
        // accepts the new identity here.
        if (pendingKey && pendingKey.pending) {
            const request = pendingKey.request || {};
            html += `
            <div class="device-panel-key-alert" data-pending-key="${Utils.escapeHtml(request.device_id || d.id || '')}">
                <span class="material-icons">key</span>
                <div class="device-panel-key-alert-text">
                    <div class="device-panel-key-alert-title">${_('device_detail.key_rotation_title')}</div>
                    <div class="device-panel-key-alert-body">${_('device_detail.key_rotation_body')}</div>
                    ${request.requested_at ? `<div class="device-panel-key-alert-meta">${_('device_detail.key_rotation_requested')} ${Utils.formatRelativeTime(request.requested_at)}</div>` : ''}
                </div>
                <div class="device-panel-key-alert-actions">
                    <button type="button" class="btn btn-primary btn-sm" data-key-action="approve">${_('device_detail.key_rotation_approve')}</button>
                    <button type="button" class="btn btn-secondary btn-sm" data-key-action="reject">${_('device_detail.key_rotation_reject')}</button>
                </div>
            </div>`;
        }

        const sections = [];

        // Quick metrics summary (if available)
        if (currentMetrics) {
            sections.push(`
            <div class="device-panel-section">
                <div class="device-panel-section-title"><span class="material-icons">monitoring</span> ${_('device_detail.section_live_metrics')}</div>
                <div class="device-panel-metrics-grid">
                    ${_metricCard('CPU', currentMetrics.cpu_usage, 'speed')}
                    ${_metricCard(_('device_detail.metric_memory'), currentMetrics.memory_usage, 'memory')}
                    ${_metricCard(_('device_detail.metric_disk'), currentMetrics.disk_usage, 'storage')}
                </div>
                ${currentMetrics.updated_at ? `<div class="device-panel-metrics-updated">${_('device_detail.metrics_updated')} ${Utils.formatRelativeTime(currentMetrics.updated_at)}</div>` : ''}
            </div>`);
        }

        // Identity section — compact field | value table (no verbose duplicate rows)
        sections.push(_identitySection(d, resolved));

        sections.push(_connectionModeSection(d, identity, resolved.verified));

        // Network section
        sections.push(`
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">lan</span> ${_('device_detail.section_network')}</div>
            <div class="device-panel-info-grid">
                ${_infoRow(_('devices.ip_address'), d.ip ? `<span class="mono">${Utils.escapeHtml(d.ip)}</span>` : '-', d.ip)}
                ${_infoRow(_('device_detail.folder'), _folderName(d.folder_id))}
                ${d.groups && d.groups.length > 0 ? _infoRow(_('device_detail.device_groups'), d.groups.map(g => `<span class="device-panel-group-badge">${Utils.escapeHtml(g.name || g.guid)}</span>`).join(' ')) : ''}
            </div>
        </div>`);

        // Timestamps
        sections.push(`
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">schedule</span> ${_('device_detail.section_timestamps')}</div>
            <div class="device-panel-info-grid">
                ${_infoRow(_('devices.first_seen'), Utils.formatDate(d.created_at))}
                ${_infoRow(_('devices.last_seen'), _lastSeenValue(d.last_online))}
                ${d.status_tier && d.status_tier.toLowerCase() !== 'online' && d.status_tier.toLowerCase() !== 'offline'
                    ? _infoRow(_('device_detail.status_tier'), _statusTierBadge(d.status_tier.toLowerCase()))
                    : ''}
            </div>
        </div>`);

        html += _masonryHTML(sections);
        html += `</div>`;
        return html;
    }

    // ── Hardware tab (sysinfo data) ──

    function _hardwarePane() {
        const d = device;
        const hardwareSnapshot = d.telemetry?.snapshots?.hardware;
        const s = d.sysinfo || hardwareSnapshot?.data || {};
        let html = `<div class="device-panel-tab-pane" data-pane="hardware">`;

        if (!d.sysinfo && !hardwareSnapshot) {
            html += `
            <div class="device-panel-empty-state">
                <span class="material-icons">memory</span>
                <p>${_('device_detail.no_sysinfo')}</p>
                <p class="device-panel-empty-hint">${_('device_detail.no_sysinfo_hint')}</p>
            </div>`;
            html += `</div>`;
            return html;
        }

        const sections = [];

        // System section
        sections.push(`
        <div class="device-panel-section">
            <div class="device-panel-section-title">
                <span class="material-icons">computer</span> ${_('device_detail.section_system')}
                <button type="button" class="device-panel-inline-action" data-refresh-hardware>
                    <span class="material-icons">refresh</span> ${_('actions.refresh')}
                </button>
            </div>
            <div class="device-panel-info-grid">
                ${s.hostname ? _infoRow(_('devices.hostname'), Utils.escapeHtml(s.hostname)) : ''}
                ${s.username ? _infoRow(_('devices.username'), Utils.escapeHtml(s.username)) : ''}
                ${s.os_full ? _infoRow(_('device_detail.os'), Utils.escapeHtml(s.os_full)) : ''}
                ${s.platform ? _infoRow(_('devices.platform'), Utils.escapeHtml(s.platform)) : ''}
                ${s.version ? _infoRow(_('device_detail.version'), Utils.escapeHtml(s.version)) : ''}
                ${s.vendor ? _infoRow(_('device_detail.vendor'), Utils.escapeHtml(s.vendor)) : ''}
                ${s.domain ? _infoRow(_('device_detail.domain'), Utils.escapeHtml(s.domain)) : ''}
                ${s.cpu ? _infoRow('CPU', Utils.escapeHtml(s.cpu)) : ''}
                ${s.memory ? _infoRow(_('device_detail.total_memory'), Utils.escapeHtml(s.memory)) : ''}
                ${hardwareSnapshot?.status && hardwareSnapshot.status !== 'ok'
                    ? _infoRow(_('device_detail.read_status'), Utils.escapeHtml(hardwareSnapshot.status)) : ''}
            </div>
        </div>`);

        // CPU section
        sections.push(`
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">speed</span> ${_('device_detail.section_cpu')}</div>
            <div class="device-panel-info-grid">
                ${s.cpu_name ? _infoRow(_('device_detail.cpu_model'), Utils.escapeHtml(s.cpu_name)) : ''}
                ${s.cpu_cores ? _infoRow(_('device_detail.cpu_cores'), s.cpu_cores + ' cores') : ''}
                ${s.cpu_freq_ghz ? _infoRow(_('device_detail.cpu_freq'), _formatFreq(s.cpu_freq_ghz)) : ''}
            </div>
        </div>`);

        // Memory section
        if (s.memory_gb) {
            sections.push(`
            <div class="device-panel-section">
                <div class="device-panel-section-title"><span class="material-icons">memory</span> ${_('device_detail.section_memory')}</div>
                <div class="device-panel-info-grid">
                    ${_infoRow(_('device_detail.total_memory'), _formatMemory(s.memory_gb))}
                </div>
            </div>`);
        }

        // Displays section
        const displays = _safeParseJSON(s.displays_json || s.displays, []);
        if (displays.length > 0) {
            sections.push(`
            <div class="device-panel-section">
                <div class="device-panel-section-title"><span class="material-icons">monitor</span> ${_('device_detail.section_displays')}</div>
                <div class="device-panel-displays-list">
                    ${displays.map((disp, i) => {
                        const w = disp.width || disp.w || 0;
                        const h = disp.height || disp.h || 0;
                        const name = disp.name || ('#' + (i + 1));
                        return `<div class="device-panel-display-item">
                            <span class="material-icons">monitor</span>
                            <span>${Utils.escapeHtml(name)}</span>
                            ${w && h ? `<span class="device-panel-display-res">${w}×${h}</span>` : ''}
                        </div>`;
                    }).join('')}
                </div>
            </div>`);
        }

        // Encoding capabilities
        const encoding = _safeParseJSON(s.encoding_json || s.encoding, []);
        if (encoding.length > 0) {
            sections.push(`
            <div class="device-panel-section">
                <div class="device-panel-section-title"><span class="material-icons">videocam</span> ${_('device_detail.section_encoding')}</div>
                <div class="device-panel-encoding-tags">
                    ${encoding.map(e => {
                        const label = typeof e === 'string' ? e : (e.name || e.codec || JSON.stringify(e));
                        return `<span class="device-panel-encoding-tag">${Utils.escapeHtml(label)}</span>`;
                    }).join('')}
                </div>
            </div>`);
        }

        html += _masonryHTML(sections);
        html += `</div>`;
        return html;
    }

    // ── Metrics tab (CPU, memory, disk usage + availability history) ──

    function _formatAvailabilityTime(iso) {
        if (!iso) return '—';
        try {
            const d = new Date(iso);
            if (Number.isNaN(d.getTime())) return Utils.escapeHtml(String(iso));
            return Utils.escapeHtml(d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' }));
        } catch (_) {
            return Utils.escapeHtml(String(iso));
        }
    }

    function _availabilityStatusLabel(status) {
        const s = String(status || '').toUpperCase();
        const key = 'device_detail.availability_status_' + s.toLowerCase();
        const translated = _(key);
        return translated !== key ? translated : s || '—';
    }

    function _availabilitySourceLabel(source) {
        const s = String(source || '').toLowerCase();
        const key = 'device_detail.availability_source_' + s;
        const translated = _(key);
        return translated !== key ? translated : (s || '—');
    }

    function _availabilitySection() {
        const day = availabilityDay || _localDayString();
        const enabled = !!(availabilityData && availabilityData.enabled);
        const events = (availabilityData && Array.isArray(availabilityData.events)) ? availabilityData.events : [];
        const isToday = day === _localDayString();

        let html = `
        <div class="device-panel-section" id="dp-availability-section">
            <div class="device-panel-section-title">
                <span class="material-icons">timeline</span> ${_('device_detail.section_availability_history')}
            </div>
            <div class="device-panel-availability-toolbar">
                <button type="button" class="btn btn-secondary btn-sm" id="dp-avail-prev" title="${_('device_detail.availability_prev_day')}">
                    <span class="material-icons">chevron_left</span>
                </button>
                <span class="device-panel-availability-day" id="dp-avail-day">${Utils.escapeHtml(day)}</span>
                <button type="button" class="btn btn-secondary btn-sm" id="dp-avail-next" title="${_('device_detail.availability_next_day')}" ${isToday ? 'disabled' : ''}>
                    <span class="material-icons">chevron_right</span>
                </button>
            </div>`;

        if (availabilityLoading) {
            html += `<p class="device-panel-empty-hint">${_('device_detail.availability_loading')}</p>`;
        } else if (!enabled) {
            html += `
            <div class="device-panel-empty-state device-panel-empty-compact">
                <span class="material-icons">history</span>
                <p>${_('device_detail.availability_disabled')}</p>
                <p class="device-panel-empty-hint">${_('device_detail.availability_disabled_hint')}</p>
            </div>`;
        } else if (!events.length) {
            html += `
            <div class="device-panel-empty-state device-panel-empty-compact">
                <span class="material-icons">event_note</span>
                <p>${_('device_detail.availability_empty')}</p>
                <p class="device-panel-empty-hint">${_('device_detail.availability_empty_hint')}</p>
            </div>`;
        } else {
            html += `
            <div class="device-panel-table-wrap">
                <table class="device-panel-availability-table">
                    <thead>
                        <tr>
                            <th>${_('device_detail.availability_col_time')}</th>
                            <th>${_('device_detail.availability_col_from')}</th>
                            <th>${_('device_detail.availability_col_to')}</th>
                            <th>${_('device_detail.availability_col_source')}</th>
                        </tr>
                    </thead>
                    <tbody>
                        ${events.map(ev => `
                        <tr>
                            <td>${_formatAvailabilityTime(ev.created_at)}</td>
                            <td><span class="device-panel-avail-status avail-${Utils.escapeHtml(String(ev.from_status || '').toLowerCase())}">${Utils.escapeHtml(_availabilityStatusLabel(ev.from_status))}</span></td>
                            <td><span class="device-panel-avail-status avail-${Utils.escapeHtml(String(ev.to_status || '').toLowerCase())}">${Utils.escapeHtml(_availabilityStatusLabel(ev.to_status))}</span></td>
                            <td>${Utils.escapeHtml(_availabilitySourceLabel(ev.source))}</td>
                        </tr>`).join('')}
                    </tbody>
                </table>
            </div>`;
        }

        html += `</div>`;
        return html;
    }

    function _bindAvailabilityControls() {
        const prev = overlayEl?.querySelector('#dp-avail-prev');
        const next = overlayEl?.querySelector('#dp-avail-next');
        if (prev) {
            prev.onclick = async () => {
                availabilityDay = _shiftDay(availabilityDay || _localDayString(), -1);
                await _loadAvailability(availabilityDay);
                _render();
                _switchTab('metrics');
            };
        }
        if (next) {
            next.onclick = async () => {
                const today = _localDayString();
                const nextDay = _shiftDay(availabilityDay || today, 1);
                if (nextDay > today) return;
                availabilityDay = nextDay;
                await _loadAvailability(availabilityDay);
                _render();
                _switchTab('metrics');
            };
        }
    }

    function _formatSessionDuration(seconds, active) {
        if (active && (seconds == null || seconds < 0)) {
            return _('device_detail.sessions_active');
        }
        const sec = Math.max(0, Math.floor(Number(seconds) || 0));
        if (active) {
            return _('device_detail.sessions_active') + ' · ' + _formatDurationHMS(sec);
        }
        return _formatDurationHMS(sec);
    }

    function _formatDurationHMS(sec) {
        const h = Math.floor(sec / 3600);
        const m = Math.floor((sec % 3600) / 60);
        const s = sec % 60;
        if (h > 0) {
            return h + 'h ' + String(m).padStart(2, '0') + 'm';
        }
        if (m > 0) {
            return m + 'm ' + String(s).padStart(2, '0') + 's';
        }
        return s + 's';
    }

    function _sessionTransportLabel(transport) {
        const t = String(transport || '').toLowerCase();
        if (t === 'punch_hole') return _('device_detail.sessions_transport_punch');
        if (t === 'request_relay') return _('device_detail.sessions_transport_relay');
        return transport || '—';
    }

    function _metricsSummarySection() {
        const d = device || {};
        const policy = d.connection_mode || {};
        const effective = policy.effective_mode || policy.desired_mode || '';
        const availCount = (availabilityData && Array.isArray(availabilityData.events))
            ? availabilityData.events.length
            : 0;
        const sessCount = (connectionSessionsData && Array.isArray(connectionSessionsData.sessions))
            ? connectionSessionsData.sessions.length
            : 0;
        const statusLabel = d.no_signal
            ? _('status.no_signal')
            : (d.status_tier || d.status || '—');

        return `
        <div class="device-panel-section device-panel-metrics-summary">
            <div class="device-panel-section-title">
                <span class="material-icons">assessment</span> ${_('device_detail.section_metrics_summary')}
            </div>
            <div class="device-panel-info-grid">
                ${_infoRow(_('devices.status'), Utils.escapeHtml(String(statusLabel)))}
                ${_infoRow(_('devices.last_seen'), _lastSeenValue(d.last_online))}
                ${_infoRow(_('devices.ip_address'), d.ip ? `<span class="mono">${Utils.escapeHtml(d.ip)}</span>` : '—')}
                ${effective ? _infoRow(_('device_detail.connection_mode_effective'), Utils.escapeHtml(_connectionModeLabel(effective))) : ''}
                ${_infoRow(_('device_detail.metrics_avail_today'), String(availCount))}
                ${_infoRow(_('device_detail.metrics_sessions_tracked'), String(sessCount))}
            </div>
        </div>`;
    }

    function _connectionSessionsSection() {
        const sessions = (connectionSessionsData && Array.isArray(connectionSessionsData.sessions))
            ? connectionSessionsData.sessions
            : [];
        let html = `
        <div class="device-panel-section" id="dp-sessions-section">
            <div class="device-panel-section-title">
                <span class="material-icons">link</span> ${_('device_detail.section_connection_sessions')}
            </div>`;

        if (connectionSessionsLoading) {
            html += `<p class="device-panel-empty-hint">${_('device_detail.sessions_loading')}</p>`;
        } else if (connectionSessionsData && connectionSessionsData.error) {
            html += `
            <div class="device-panel-empty-state device-panel-empty-compact">
                <span class="material-icons">link_off</span>
                <p>${_('device_detail.sessions_error')}</p>
                <p class="device-panel-empty-hint">${Utils.escapeHtml(connectionSessionsData.error)}</p>
            </div>`;
        } else if (!sessions.length) {
            html += `
            <div class="device-panel-empty-state device-panel-empty-compact">
                <span class="material-icons">link_off</span>
                <p>${_('device_detail.sessions_empty')}</p>
                <p class="device-panel-empty-hint">${_('device_detail.sessions_empty_hint')}</p>
            </div>`;
        } else {
            html += `
            <div class="device-panel-table-wrap">
                <table class="device-panel-availability-table">
                    <thead>
                        <tr>
                            <th>${_('device_detail.sessions_col_when')}</th>
                            <th>${_('device_detail.sessions_col_who')}</th>
                            <th>${_('device_detail.sessions_col_from')}</th>
                            <th>${_('device_detail.sessions_col_transport')}</th>
                            <th>${_('device_detail.sessions_col_duration')}</th>
                        </tr>
                    </thead>
                    <tbody>
                        ${sessions.map(s => {
                            const who = s.username || s.peer_name || s.peer_id || '—';
                            const whoExtra = (s.username && s.peer_name)
                                ? `<div class="device-panel-session-sub mono">${Utils.escapeHtml(s.peer_name)} · ${Utils.escapeHtml(s.peer_id || '')}</div>`
                                : (s.peer_id && who !== s.peer_id
                                    ? `<div class="device-panel-session-sub mono">${Utils.escapeHtml(s.peer_id)}</div>`
                                    : '');
                            return `
                            <tr>
                                <td>${Utils.escapeHtml(Utils.formatDate(s.started_at) || '—')}</td>
                                <td>${Utils.escapeHtml(who)}${whoExtra}</td>
                                <td class="mono">${Utils.escapeHtml(s.peer_ip || '—')}</td>
                                <td>${Utils.escapeHtml(_sessionTransportLabel(s.transport))}</td>
                                <td>${Utils.escapeHtml(_formatSessionDuration(s.duration_seconds, !!s.active))}</td>
                            </tr>`;
                        }).join('')}
                    </tbody>
                </table>
            </div>`;
        }

        html += `</div>`;
        return html;
    }

    function _metricsPane() {
        let html = `<div class="device-panel-tab-pane" data-pane="metrics">`;
        html += _metricsSummarySection();
        html += _metricsHistorySection();
        html += _availabilitySection();
        html += _connectionSessionsSection();
        html += `</div>`;
        return html;
    }

    /**
     * Recent CPU / memory / disk samples collected by heartbeats.
     *
     * The Go server already stores `peer_metrics` and the device payload ships
     * `metrics_history` (oldest last). This renders that history with the same
     * compact bars the overview uses, so an operator can see whether a device
     * is climbing before opening a session.
     */
    function _metricsHistorySection() {
        const history = Array.isArray(device?.metrics_history) ? device.metrics_history : [];
        if (!history.length) {
            return `
        <div class="device-panel-section">
            <div class="device-panel-section-title">
                <span class="material-icons">show_chart</span> ${_('device_detail.section_metrics_history')}
            </div>
            <div class="device-panel-empty-hint">${_('device_detail.metrics_history_empty')}</div>
        </div>`;
        }

        const series = [
            { key: 'cpu', label: _('device_detail.metric_cpu'), icon: 'speed' },
            { key: 'memory', label: _('device_detail.metric_memory'), icon: 'memory' },
            { key: 'disk', label: _('device_detail.metric_disk'), icon: 'storage' },
        ];
        const rows = series.map(({ key, label, icon }) => {
            const values = history
                .map(point => Number(point[key]))
                .filter(value => Number.isFinite(value));
            if (!values.length) return '';
            const latest = Math.round(values[0]);
            const peak = Math.round(Math.max(...values));
            const average = Math.round(values.reduce((sum, value) => sum + value, 0) / values.length);
            return `
                <div class="device-panel-history-row">
                    <div class="device-panel-history-label">
                        <span class="material-icons">${icon}</span>${label}
                    </div>
                    <div class="device-panel-history-chart">${_miniBarChart(values.slice(0, 20))}</div>
                    <div class="device-panel-history-values">
                        <span>${_('device_detail.metrics_now')} ${latest}%</span>
                        <span>${_('device_detail.metrics_avg')} ${average}%</span>
                        <span>${_('device_detail.metrics_peak')} ${peak}%</span>
                    </div>
                </div>`;
        }).join('');

        const firstTime = history[history.length - 1]?.time;
        const lastTime = history[0]?.time;
        const range = firstTime && lastTime
            ? `${Utils.formatRelativeTime(firstTime)} — ${Utils.formatRelativeTime(lastTime)}`
            : '';

        return `
        <div class="device-panel-section">
            <div class="device-panel-section-title">
                <span class="material-icons">show_chart</span> ${_('device_detail.section_metrics_history')}
            </div>
            <div class="device-panel-history-list">${rows}</div>
            ${range ? `<div class="device-panel-metrics-updated">${range} · ${_('device_detail.metrics_samples')} ${history.length}</div>` : ''}
        </div>`;
    }

    // ── Tags & Notes tab ──

    function _tagsPane() {
        const d = device;
        const tags = d.tags || [];
        const hasTags = tags.length > 0;

        let html = `<div class="device-panel-tab-pane" data-pane="tags">`;

        // Tags section
        html += `
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">sell</span> ${_('device_detail.tags')}</div>
            <p class="form-hint device-panel-tags-hint">${_('device_detail.tags_unassign_hint') || _('devices.tags_device_hint') || 'Removing a tag here unassigns it from this device only. Use Manage Tags on the Devices page to rename or delete a tag everywhere.'}</p>
            <div class="device-panel-tags-container" id="dp-tags-list">
                ${hasTags
                    ? tags.map(t => `
                        <span class="device-panel-tag">
                            ${Utils.escapeHtml(t)}
                            <button class="device-panel-tag-remove" data-tag="${Utils.escapeHtml(t)}" title="${_('devices.unassign_tag') || _('actions.delete')}">
                                <span class="material-icons">close</span>
                            </button>
                        </span>`).join('')
                    : `<div class="device-panel-tags-empty">${_('device_detail.no_tags')}</div>`
                }
            </div>
            <div class="device-panel-tag-input-row">
                <input type="text" class="device-panel-tag-input" id="dp-tag-input"
                       placeholder="${_('device_detail.tag_placeholder')}" maxlength="50" list="dp-tag-suggestions">
                <datalist id="dp-tag-suggestions">
                    ${_tagSuggestionOptions(tags)}
                </datalist>
                <button class="device-panel-tag-add-btn" id="dp-tag-add-btn">
                    <span class="material-icons">add</span>${_('device_detail.add_tag')}
                </button>
            </div>
        </div>`;

        // Notes section
        html += `
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">notes</span> ${_('device_detail.notes')}</div>
            <textarea class="device-panel-notes-textarea" id="dp-notes-textarea"
                      placeholder="${_('device_detail.notes_placeholder')}">${Utils.escapeHtml(d.note || '')}</textarea>
            <div class="device-panel-notes-actions">
                <button class="btn btn-primary btn-sm" id="dp-notes-save">
                    <span class="material-icons">save</span>${_('actions.save')}
                </button>
            </div>
        </div>`;

        html += `</div>`;
        return html;
    }

    // ── Actions tab ──

    function _actionsPane() {
        const d = device;
        const isBanned = d.banned;
        const isDeleted = !!d.soft_deleted;
        const identity = d.telemetry?.snapshots?.identity?.data || {};
        const supportAgent = _isSupportAgent(identity);

        let html = `<div class="device-panel-tab-pane" data-pane="actions">`;

        if (isDeleted) {
            html += `
            <div class="device-panel-section">
                <p class="form-hint">${Utils.escapeHtml(_('devices.delete_reserved_hint'))}</p>
            </div>
            <div class="device-panel-section">
                <div class="device-panel-section-title"><span class="material-icons">settings_backup_restore</span> ${_('devices.restore_action')}</div>
                <div class="device-panel-actions-grid">
                    <div class="device-panel-action-card" data-action="restore">
                        <div class="device-panel-action-icon green">
                            <span class="material-icons">restore</span>
                        </div>
                        <div class="device-panel-action-text">
                            <div class="device-panel-action-title">${_('devices.restore_action')}</div>
                            <div class="device-panel-action-desc">${_('devices.restore_confirm', { id: d.id })}</div>
                        </div>
                    </div>
                    <div class="device-panel-action-card" data-action="permanent-delete">
                        <div class="device-panel-action-icon red">
                            <span class="material-icons">delete_forever</span>
                        </div>
                        <div class="device-panel-action-text">
                            <div class="device-panel-action-title">${_('devices.permanent_delete_title')}</div>
                            <div class="device-panel-action-desc">${_('devices.permanent_delete_confirm', { id: d.id })}</div>
                        </div>
                    </div>
                </div>
            </div>`;
            html += `</div>`;
            return html;
        }

        // Connection actions
        html += `
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">link</span> ${_('device_detail.section_connect')}</div>
            <div class="device-panel-actions-grid">
                <div class="device-panel-action-card" data-action="connect-desktop">
                    <div class="device-panel-action-icon purple">
                        <span class="material-icons">computer</span>
                    </div>
                    <div class="device-panel-action-text">
                        <div class="device-panel-action-title">${_('device_detail.action_connect_desktop')}</div>
                        <div class="device-panel-action-desc">${_('device_detail.action_connect_desktop_desc')}</div>
                    </div>
                </div>
                <div class="device-panel-action-card" data-action="connect-web">
                    <div class="device-panel-action-icon blue">
                        <span class="material-icons">screen_share</span>
                    </div>
                    <div class="device-panel-action-text">
                        <div class="device-panel-action-title">${_('device_detail.action_connect_web')}</div>
                        <div class="device-panel-action-desc">${_('device_detail.action_connect_web_desc')}</div>
                    </div>
                </div>
            </div>
        </div>`;

        if (supportAgent) {
            html += `
            <div class="device-panel-section">
                <div class="device-panel-section-title"><span class="material-icons">info</span> ${_('device_detail.support_agent_mode')}</div>
                <div class="device-panel-info-grid">
                    ${_infoRow(_('device_detail.support_scope'), _('device_detail.support_scope_value'))}
                    ${_infoRow(_('device_detail.support_limits'), _('device_detail.support_limits_value'))}
                </div>
            </div>`;
            html += `</div>`;
            return html;
        }

        // Management actions
        html += `
        <div class="device-panel-section">
            <div class="device-panel-section-title"><span class="material-icons">settings</span> ${_('device_detail.section_manage')}</div>
            <div class="device-panel-actions-grid">
                <div class="device-panel-action-card" data-action="edit">
                    <div class="device-panel-action-icon blue">
                        <span class="material-icons">edit</span>
                    </div>
                    <div class="device-panel-action-text">
                        <div class="device-panel-action-title">${_('actions.edit')}</div>
                        <div class="device-panel-action-desc">${_('devices.display_name')} / ${_('devices.note')}</div>
                    </div>
                </div>
                <div class="device-panel-action-card" data-action="change-id">
                    <div class="device-panel-action-icon blue">
                        <span class="material-icons">swap_horiz</span>
                    </div>
                    <div class="device-panel-action-text">
                        <div class="device-panel-action-title">${_('devices.change_id')}</div>
                        <div class="device-panel-action-desc">${_('device_detail.action_change_id_desc')}</div>
                    </div>
                </div>
                <div class="device-panel-action-card" data-action="toggle-ban">
                    <div class="device-panel-action-icon ${isBanned ? 'green' : 'orange'}">
                        <span class="material-icons">${isBanned ? 'check_circle' : 'block'}</span>
                    </div>
                    <div class="device-panel-action-text">
                        <div class="device-panel-action-title">${isBanned ? _('actions.unban') : _('actions.ban')}</div>
                        <div class="device-panel-action-desc">${isBanned ? _('device_detail.action_unban_desc') : _('device_detail.action_ban_desc')}</div>
                    </div>
                </div>
            </div>
        </div>`;

        // Danger zone
        html += `
        <div class="device-panel-danger-zone">
            <div class="device-panel-section-title"><span class="material-icons">warning</span> ${_('device_detail.danger_zone')}</div>
            <div class="device-panel-actions-grid">
                <div class="device-panel-action-card" data-action="delete">
                    <div class="device-panel-action-icon red">
                        <span class="material-icons">delete_forever</span>
                    </div>
                    <div class="device-panel-action-text">
                        <div class="device-panel-action-title">${_('actions.delete')}</div>
                        <div class="device-panel-action-desc">${_('device_detail.action_delete_desc')}</div>
                    </div>
                </div>
            </div>
        </div>`;

        html += `</div>`;
        return html;
    }

    // ── Footer ──

    function _footerHTML() {
        const isDeleted = device && device.soft_deleted;
        const resolved = _resolvedIdentity(device?.telemetry?.snapshots || {});
        const supportAgent = resolved.verified && _isSupportAgent(resolved.identity);
        return `
        <div class="device-panel-footer">
            ${isDeleted ? '' : `
            ${supportAgent ? '' : `<button class="btn btn-secondary" id="dp-edit-btn">
                <span class="material-icons">edit</span>${_('actions.edit')}
            </button>`}
            <button class="btn btn-primary" id="dp-connect-btn">
                <span class="material-icons">link</span>${_('actions.connect')}
            </button>`}
            <button class="btn btn-secondary" id="dp-close-btn">
                ${_('actions.close')}
            </button>
        </div>`;
    }

    // ──────────────────────────────────────────────────────────────────────
    // Helpers
    // ──────────────────────────────────────────────────────────────────────

    function _isSupportAgent(identity) {
        if (!identity) return false;
        if (identity.product_sku === 'betterdesk-support') return true;
        if (identity.product_sku === 'betterdesk-desktop') return false;
        return identity.conn_mode === 'incoming-only';
    }

    function _connectionModeLabel(mode) {
        const m = String(mode || '').trim().toLowerCase();
        if (!m) return '-';
        if (m === 'normal') return _('device_detail.connection_mode_normal');
        if (m === 'incoming-only' || m === 'incoming_only') {
            return _('device_detail.connection_mode_incoming_only');
        }
        return mode;
    }

    function _connectionModeStatusLabel(status) {
        if (!status) return _('device_detail.connection_mode_status_none');
        const key = 'device_detail.connection_mode_status_' + status;
        const label = _(key);
        return label === key ? status : label;
    }

    function _connectionModeSection(d, identity, identityVerified) {
        const policy = d.connection_mode || {};
        const command = policy.command || {};
        const remembered = policy.policy || {};
        const effective = remembered.effective_mode || identity.conn_mode || '';
        const desired = remembered.desired_mode || '';
        const supportLocked = policy.support_agent || (identityVerified && _isSupportAgent(identity));
        const canToggle = !!(policy.controllable && policy.can_change && !d.banned && !d.soft_deleted);
        const selected = desired || effective || 'normal';

        let body = '';
        if (supportLocked) {
            body = `<p class="form-hint">${Utils.escapeHtml(_('device_detail.connection_mode_support_locked'))}</p>`;
        } else if (!policy.controllable) {
            const hint = identityVerified
                ? _('device_detail.connection_mode_unavailable')
                : _('device_detail.connection_mode_awaiting_verified');
            body = `<p class="form-hint">${Utils.escapeHtml(hint)}</p>`;
        } else {
            body = `
                <div class="device-panel-info-grid">
                    ${_infoRow(_('device_detail.connection_mode_effective'), Utils.escapeHtml(_connectionModeLabel(effective)))}
                    ${_infoRow(_('device_detail.connection_mode_desired'), Utils.escapeHtml(_connectionModeLabel(desired)))}
                    ${_infoRow(_('device_detail.connection_mode_status'), Utils.escapeHtml(_connectionModeStatusLabel(command.status)))}
                    ${command.rejection_code ? _infoRow(_('device_detail.connection_mode_status_rejected'), Utils.escapeHtml(command.rejection_code)) : ''}
                </div>
                ${canToggle ? `
                <div class="device-panel-notes-actions" style="margin-top:12px;flex-direction:column;align-items:stretch;gap:8px;">
                    <label class="form-hint" for="dp-conn-mode">${Utils.escapeHtml(_('device_detail.connection_mode_title'))}</label>
                    <select id="dp-conn-mode" class="form-input">
                        <option value="normal"${selected === 'normal' ? ' selected' : ''}>${Utils.escapeHtml(_('device_detail.connection_mode_normal'))}</option>
                        <option value="incoming-only"${selected === 'incoming-only' ? ' selected' : ''}>${Utils.escapeHtml(_('device_detail.connection_mode_incoming_only'))}</option>
                    </select>
                    <label class="form-hint" for="dp-conn-reason">${Utils.escapeHtml(_('device_detail.connection_mode_reason'))}</label>
                    <input id="dp-conn-reason" class="form-input" maxlength="500" placeholder="${Utils.escapeHtml(_('device_detail.connection_mode_reason_placeholder'))}">
                    <button class="btn btn-primary btn-sm" id="dp-conn-apply" type="button">
                        <span class="material-icons">sync_alt</span>${Utils.escapeHtml(_('device_detail.connection_mode_apply'))}
                    </button>
                </div>` : ''}
            `;
        }

        return `
        <div class="device-panel-section" id="dp-connection-mode">
            <div class="device-panel-section-title"><span class="material-icons">swap_horiz</span> ${_('device_detail.connection_mode_title')}</div>
            ${body}
        </div>`;
    }

    async function _saveConnectionMode() {
        if (!device?.id) return;
        const mode = document.getElementById('dp-conn-mode')?.value;
        const reason = (document.getElementById('dp-conn-reason')?.value || '').trim();
        if (!reason) {
            Notifications.error(_('device_detail.connection_mode_reason'));
            return;
        }
        const button = document.getElementById('dp-conn-apply');
        if (button) button.disabled = true;
        try {
            await Utils.api('/api/devices/' + encodeURIComponent(device.id) + '/connection-mode', {
                method: 'POST',
                body: JSON.stringify({ mode, reason })
            });
            Notifications.success(_('device_detail.connection_mode_saved'));
            device = await Utils.api('/api/devices/' + encodeURIComponent(device.id));
            _render();
        } catch (err) {
            Notifications.error(err.message || _('device_detail.connection_mode_failed'));
            if (button) button.disabled = false;
        }
    }

    function _infoRow(label, valueHTML, copyValue) {
        const copyBtn = copyValue
            ? `<button class="device-panel-copy-btn" data-copy="${Utils.escapeHtml(copyValue)}" title="${_('actions.copy')}">
                <span class="material-icons">content_copy</span>
               </button>`
            : '';
        return `
        <div class="device-panel-info-row">
            <span class="device-panel-info-label">${label}</span>
            <span class="device-panel-info-value">${valueHTML}${copyBtn}</span>
        </div>`;
    }

    /**
     * Render a metric card with circular progress indicator
     */
    function _metricCard(label, value, icon) {
        const available = typeof value === 'number' && Number.isFinite(value);
        const pct = available ? Math.min(100, Math.max(0, Math.round(value))) : 0;
        const colorClass = !available ? 'unsupported' : pct > 90 ? 'critical' : pct > 70 ? 'warning' : 'normal';
        return `
        <div class="device-panel-metric-card ${colorClass}">
            <div class="device-panel-metric-header">
                <span class="material-icons">${icon}</span>
                <span class="device-panel-metric-label">${label}</span>
            </div>
            <div class="device-panel-metric-bar-container">
                <div class="device-panel-metric-bar" style="width: ${available ? pct : 0}%"></div>
            </div>
            <div class="device-panel-metric-value">${available ? pct + '%' : '—'}</div>
        </div>`;
    }

    /**
     * Render a mini bar chart from an array of values (0-100)
     */
    function _miniBarChart(values, type) {
        if (!values || values.length === 0) return '';
        // Reverse so oldest is on the left
        const reversed = [...values].reverse();
        return `<div class="device-panel-mini-bars">` +
            reversed.map(v => {
                const pct = Math.min(100, Math.max(0, Math.round(v || 0)));
                const colorClass = pct > 90 ? 'critical' : pct > 70 ? 'warning' : 'normal';
                return `<div class="device-panel-mini-bar ${colorClass}" style="height: ${Math.max(2, pct)}%" title="${pct}%"></div>`;
            }).join('') +
            `</div>`;
    }

    /**
     * Format CPU frequency
     */
    function _formatFreq(ghz) {
        if (!ghz || ghz <= 0) return '-';
        if (ghz >= 1) return ghz.toFixed(2) + ' GHz';
        return (ghz * 1000).toFixed(0) + ' MHz';
    }

    /**
     * Format memory size
     */
    function _formatMemory(gb) {
        if (!gb || gb <= 0) return '-';
        if (gb >= 1024) return (gb / 1024).toFixed(1) + ' TB';
        if (gb >= 1) return gb.toFixed(1) + ' GB';
        return (gb * 1024).toFixed(0) + ' MB';
    }

    /**
     * Safely parse JSON string or return fallback
     */
    function _safeParseJSON(val, fallback) {
        if (Array.isArray(val)) return val;
        if (typeof val === 'object' && val !== null) return val;
        if (typeof val !== 'string' || !val) return fallback;
        try { return JSON.parse(val); } catch (e) { return fallback; }
    }

    function _lastSeenValue(lastOnline) {
        if (!lastOnline) return '-';
        const abs = Utils.formatDate(lastOnline);
        const rel = Utils.formatRelativeTime(lastOnline);
        return `${abs} <span style="color:var(--text-tertiary);font-size:var(--font-size-xs)">(${rel})</span>`;
    }

    function _folderName(folderId) {
        if (!folderId) return _('folders.unassigned');
        // Try to get folder name from the global folders list (devices.js maintains it)
        if (window._betterdesk_folders) {
            const target = Number(folderId);
            const f = window._betterdesk_folders.find(item => Number(item.id) === target);
            if (f) return Utils.escapeHtml(f.name);
        }
        return '#' + folderId;
    }

    function _statusTierBadge(tier) {
        const cls = (tier || 'offline').toLowerCase();
        const label = _('status.' + cls) || cls;
        return `<span class="device-panel-status-badge ${cls}"><span class="status-dot"></span>${label}</span>`;
    }

    // ──────────────────────────────────────────────────────────────────────
    // Events
    // ──────────────────────────────────────────────────────────────────────

    function _attachEvents() {
        if (!overlayEl) return;
        const panel = overlayEl.querySelector('#device-panel-inner');

        // Close button
        panel.querySelector('.device-panel-close')?.addEventListener('click', close);

        // Footer buttons
        panel.querySelector('#dp-close-btn')?.addEventListener('click', close);
        panel.querySelector('#dp-edit-btn')?.addEventListener('click', function () {
            if (window.BetterDeskDevices && typeof window.BetterDeskDevices.showEditModal === 'function' && device) {
                window.BetterDeskDevices.showEditModal(device.id);
            } else {
                Notifications.error(_('errors.server_error'));
            }
        });
        panel.querySelector('#dp-connect-btn')?.addEventListener('click', function () {
            // Unified web remote client: always /remote/:id
            if (device) window.open('/remote/' + encodeURIComponent(device.id), '_blank');
        });

        // Tabs
        panel.querySelectorAll('.device-panel-tab').forEach(function (tab) {
            tab.addEventListener('click', function () {
                _switchTab(tab.dataset.tab);
            });
        });

        // Copy buttons
        panel.querySelectorAll('.device-panel-copy-btn').forEach(function (btn) {
            btn.addEventListener('click', async function (e) {
                e.stopPropagation();
                const text = btn.dataset.copy;
                if (!text) return;
                await Utils.copyToClipboard(text);
                Notifications.success(_('common.copied'));
            });
        });

        // Tag events
        _attachTagEvents(panel);

        // Key rotation (reinstall with the same device ID)
        panel.querySelectorAll('[data-key-action]').forEach(function (btn) {
            btn.addEventListener('click', async function (e) {
                e.preventDefault();
                const action = btn.dataset.keyAction;
                const deviceId = device?.id;
                if (!deviceId || !action) return;

                if (action === 'reject') {
                    const confirmed = await Modal.confirm({
                        title: _('device_detail.key_rotation_reject_title'),
                        message: _('device_detail.key_rotation_reject_confirm'),
                        confirmLabel: _('device_detail.key_rotation_reject'),
                        icon: 'key_off'
                    });
                    if (!confirmed) return;
                }

                btn.disabled = true;
                try {
                    await Utils.api(
                        `/api/devices/${encodeURIComponent(deviceId)}/${action === 'approve' ? 'approve' : 'reject'}-key`,
                        { method: 'POST' }
                    );
                    Notifications.success(
                        action === 'approve'
                            ? _('device_detail.key_rotation_approved')
                            : _('device_detail.key_rotation_rejected')
                    );
                    pendingKey = null;
                    _render();
                } catch (err) {
                    Notifications.error(err.message || _('errors.server_error'));
                } finally {
                    btn.disabled = false;
                }
            });
        });

        panel.querySelector('[data-refresh-hardware]')?.addEventListener('click', async function (event) {
            event.preventDefault();
            if (!device?.id) return;
            const button = event.currentTarget;
            button.disabled = true;
            try {
                await Utils.api(`/api/devices/${encodeURIComponent(device.id)}/telemetry/refresh`, {
                    method: 'POST'
                });
                Notifications.success(_('device_detail.hardware_refresh_queued'));
            } catch (err) {
                Notifications.error(err.message || _('errors.server_error'));
            } finally {
                button.disabled = false;
            }
        });

        // Notes save
        panel.querySelector('#dp-notes-save')?.addEventListener('click', _saveNotes);
        panel.querySelector('#dp-conn-apply')?.addEventListener('click', _saveConnectionMode);

        // Action cards
        panel.querySelectorAll('.device-panel-action-card').forEach(function (card) {
            card.addEventListener('click', function () {
                if (card.classList.contains('disabled')) return;
                _handleAction(card.dataset.action);
            });
        });
    }

    function _switchTab(tabId) {
        activeTab = tabId;
        if (!overlayEl) return;
        const panel = overlayEl.querySelector('#device-panel-inner');

        panel.querySelectorAll('.device-panel-tab').forEach(function (t) {
            t.classList.toggle('active', t.dataset.tab === tabId);
        });
        panel.querySelectorAll('.device-panel-tab-pane').forEach(function (p) {
            p.classList.toggle('active', p.dataset.pane === tabId);
        });

        // Lazy-load agent-backed tabs on first activation.
        const AGENT_TABS = ['services', 'processes', 'events', 'activity', 'files'];
        if (AGENT_TABS.indexOf(tabId) !== -1) {
            _loadAgentTab(tabId);
        }
    }

    // ── Agent-backed tabs ───────────────────────────────────────────────

    // Track which tabs have been loaded so we don't refetch on every click.
    const _agentTabLoaded = {};

    async function _loadAgentTab(tabId) {
        if (_agentTabLoaded[tabId]) return;
        _agentTabLoaded[tabId] = true;

        if (!device || !device.id) return;
        const pane = overlayEl?.querySelector(`[data-agent-pane="${tabId}"]`);
        if (!pane) return;

        pane.innerHTML = `<div class="device-panel-agent-loading">
            <span class="material-icons spinning">autorenew</span>
            <div>${_('common.loading')}</div>
        </div>`;

        const endpointMap = {
            services:  { method: 'GET',  url: `/api/devices/${encodeURIComponent(device.id)}/services`  },
            processes: { method: 'GET',  url: `/api/devices/${encodeURIComponent(device.id)}/processes` },
            events:    { method: 'GET',  url: `/api/devices/${encodeURIComponent(device.id)}/events?limit=200` },
            activity:  { method: 'GET',  url: `/api/devices/${encodeURIComponent(device.id)}/activity`  },
            files:     { method: 'POST', url: `/api/devices/${encodeURIComponent(device.id)}/files/browse`, body: { path: '/', show_hidden: false } }
        };

        const ep = endpointMap[tabId];
        if (!ep) return;

        try {
            let resp;
            if (ep.method === 'POST') {
                resp = await Utils.api(ep.url, { method: 'POST', body: JSON.stringify(ep.body) });
            } else {
                resp = await Utils.api(ep.url);
            }
            const data = (resp && resp.data) || resp || null;
            _renderAgentTab(tabId, data, pane);
        } catch (err) {
            _agentTabLoaded[tabId] = false; // allow retry
            pane.innerHTML = _agentErrorHTML(err, tabId);
        }
    }

    function _agentErrorHTML(err, tabId) {
        const msg = err && err.message ? String(err.message) : 'unknown';
        // Differentiate offline vs generic error for clearer UX.
        const isOffline = msg.indexOf('503') !== -1 || msg.indexOf('offline') !== -1;
        const isTimeout = msg.indexOf('504') !== -1 || msg.indexOf('timeout') !== -1;
        const icon = isOffline ? 'cloud_off' : isTimeout ? 'hourglass_empty' : 'error_outline';
        const title = isOffline
            ? _('device_detail.agent_offline') || 'Agent is offline'
            : isTimeout
            ? _('device_detail.agent_timeout') || 'Agent did not respond in time'
            : _('device_detail.agent_error') || 'Failed to load data from agent';
        return `<div class="device-panel-agent-error">
            <span class="material-icons">${icon}</span>
            <div class="device-panel-agent-error-title">${title}</div>
            <div class="device-panel-agent-error-hint">${Utils.escapeHtml(msg)}</div>
            <button class="btn btn-secondary btn-sm" data-retry-tab="${tabId}">
                <span class="material-icons">refresh</span>${_('actions.retry') || 'Retry'}
            </button>
        </div>`;
    }

    function _renderAgentTab(tabId, data, pane) {
        if (data?.pending) {
            pane.innerHTML = `
                <div class="device-panel-agent-empty">
                    <span class="material-icons">schedule</span>
                    <div>${_('device_detail.agent_pending')}</div>
                    <div class="device-panel-agent-hint">${_('device_detail.agent_pending_hint')}</div>
                    <button type="button" class="btn btn-secondary btn-sm" data-retry-tab="${tabId}">
                        <span class="material-icons">refresh</span> ${_('actions.refresh')}
                    </button>
                </div>`;
            pane.querySelector('[data-retry-tab]')?.addEventListener('click', function () {
                _agentTabLoaded[tabId] = false;
                _loadAgentTab(tabId);
            });
            return;
        }
        if (tabId === 'services') {
            pane.innerHTML = _renderServicesList(data);
            _attachServiceEvents(pane);
        } else if (tabId === 'processes') {
            pane.innerHTML = _renderProcessList(data);
            _attachProcessEvents(pane);
        } else if (tabId === 'events') {
            pane.innerHTML = _renderEventList(data);
        } else if (tabId === 'activity') {
            pane.innerHTML = _renderActivity(data);
        } else if (tabId === 'files') {
            pane.innerHTML = _renderFileBrowser(data, '/');
            _attachFileBrowserEvents(pane);
        }

        // Generic retry button handler
        pane.querySelector('[data-retry-tab]')?.addEventListener('click', function () {
            const tid = this.dataset.retryTab;
            _agentTabLoaded[tid] = false;
            _loadAgentTab(tid);
        });
    }

    function _renderServicesList(data) {
        const services = Array.isArray(data?.services) ? data.services : Array.isArray(data) ? data : [];
        if (!services.length) {
            return `<div class="device-panel-agent-empty"><span class="material-icons">inbox</span><div>${_('common.no_data')}</div></div>`;
        }
        const rows = services.slice(0, 500).map(s => `
            <tr data-service-name="${Utils.escapeHtml(s.name || '')}">
                <td>${Utils.escapeHtml(s.name || '')}</td>
                <td>${Utils.escapeHtml(s.display_name || s.name || '')}</td>
                <td><span class="badge ${s.status === 'running' ? 'badge-success' : 'badge-neutral'}">${Utils.escapeHtml(s.status || '-')}</span></td>
                <td>${Utils.escapeHtml(s.start_type || '-')}</td>
                <td class="device-panel-agent-actions">
                    <button type="button" class="btn btn-secondary btn-sm" data-service-action="start">Start</button>
                    <button type="button" class="btn btn-secondary btn-sm" data-service-action="stop">Stop</button>
                </td>
            </tr>`).join('');
        return `<table class="device-panel-agent-table">
            <thead><tr>
                <th>${_('device_detail.service_name') || 'Name'}</th>
                <th>${_('device_detail.service_display') || 'Display'}</th>
                <th>${_('device_detail.service_status') || 'Status'}</th>
                <th>${_('device_detail.service_start') || 'Start'}</th>
                <th>${_('common.actions')}</th>
            </tr></thead>
            <tbody>${rows}</tbody>
        </table>`;
    }

    function _attachServiceEvents(pane) {
        pane.querySelectorAll('[data-service-action]').forEach(button => {
            button.addEventListener('click', async function () {
                const row = button.closest('tr');
                const name = row?.dataset.serviceName;
                if (!name || !device?.id) return;
                button.disabled = true;
                try {
                    const response = await Utils.api(`/api/devices/${encodeURIComponent(device.id)}/telemetry/command`, {
                        method: 'POST',
                        body: { command: 'service.control', args: { name, action: button.dataset.serviceAction } }
                    });
                    if (response?.pending || response?.data?.pending) {
                        Notifications.success(_('device_detail.service_change_queued'));
                    } else {
                        Notifications.success(_('device_detail.service_command_done'));
                    }
                } catch (err) {
                    Notifications.error(err.message || _('errors.server_error'));
                } finally {
                    button.disabled = false;
                }
            });
        });
    }

    function _renderProcessList(data) {
        const procs = Array.isArray(data?.processes) ? data.processes : Array.isArray(data) ? data : [];
        if (!procs.length) {
            return `<div class="device-panel-agent-empty"><span class="material-icons">inbox</span><div>${_('common.no_data')}</div></div>`;
        }
        // Sort by CPU descending, show top 200
        procs.sort((a, b) => (b.cpu || 0) - (a.cpu || 0));
        const rows = procs.slice(0, 200).map(p => `
            <tr>
                <td>${Utils.escapeHtml(String(p.pid ?? '-'))}</td>
                <td>${Utils.escapeHtml(p.name || '-')}</td>
                <td>${Utils.escapeHtml(p.user || '-')}</td>
                <td>${Number(p.cpu || 0).toFixed(1)}%</td>
                <td>${Number(p.memory_mb || 0).toFixed(0)} MB</td>
                <td><button type="button" class="btn btn-secondary btn-sm" data-process-kill="${Utils.escapeHtml(String(p.pid ?? ''))}">${_('device_detail.process_terminate')}</button></td>
            </tr>`).join('');
        return `<table class="device-panel-agent-table">
            <thead><tr>
                <th>PID</th>
                <th>${_('device_detail.process_name') || 'Name'}</th>
                <th>${_('device_detail.process_user') || 'User'}</th>
                <th>CPU</th>
                <th>${_('device_detail.process_memory') || 'Memory'}</th>
                <th>${_('common.actions')}</th>
            </tr></thead>
            <tbody>${rows}</tbody>
        </table>`;
    }

    function _attachProcessEvents(pane) {
        pane.querySelectorAll('[data-process-kill]').forEach(button => {
            button.addEventListener('click', async function () {
                const pid = button.dataset.processKill;
                if (!pid || !device?.id || !(await Modal.confirm({
                    message: _('device_detail.process_terminate_confirm'),
                    danger: true,
                    confirmIcon: 'dangerous'
                }))) return;
                button.disabled = true;
                try {
                    await Utils.api(`/api/devices/${encodeURIComponent(device.id)}/telemetry/command`, {
                        method: 'POST',
                        body: { command: 'process.terminate', args: { pid: Number(pid) } }
                    });
                    Notifications.success(_('device_detail.process_terminate_queued'));
                } catch (err) {
                    Notifications.error(err.message || _('errors.server_error'));
                } finally {
                    button.disabled = false;
                }
            });
        });
    }

    function _renderEventList(data) {
        const events = Array.isArray(data?.events) ? data.events : Array.isArray(data) ? data : [];
        if (!events.length) {
            return `<div class="device-panel-agent-empty"><span class="material-icons">inbox</span><div>${_('common.no_data')}</div></div>`;
        }
        const rows = events.slice(0, 500).map(e => {
            const level = String(e.level || 'info').toLowerCase();
            const levelClass = level === 'error' || level === 'critical' ? 'error'
                : level === 'warning' || level === 'warn' ? 'warn' : 'info';
            const detail = Utils.escapeHtml(JSON.stringify(e, null, 2));
            return `<details class="device-panel-event-row ${levelClass}">
                <summary>
                    <span class="device-panel-event-time">${Utils.escapeHtml(e.time || '')}</span>
                    <span class="device-panel-event-source">${Utils.escapeHtml(e.source || e.facility || '-')}</span>
                    <span class="device-panel-event-msg">${Utils.escapeHtml(e.message || '')}</span>
                </summary>
                <pre class="device-panel-event-detail">${detail}</pre>
            </details>`;
        }).join('');
        return `<div class="device-panel-event-list">${rows}</div>`;
    }

    function _renderActivity(data) {
        const items = Array.isArray(data?.apps) ? data.apps : Array.isArray(data) ? data : [];
        if (!items.length) {
            return `<div class="device-panel-agent-empty"><span class="material-icons">inbox</span><div>${_('common.no_data')}</div></div>`;
        }
        // Sort by total seconds
        items.sort((a, b) => (b.seconds || 0) - (a.seconds || 0));
        const maxSec = Math.max(1, items[0].seconds || 1);
        const rows = items.slice(0, 50).map(a => {
            const pct = Math.min(100, ((a.seconds || 0) / maxSec) * 100);
            const minutes = Math.floor((a.seconds || 0) / 60);
            return `<div class="device-panel-activity-row">
                <div class="device-panel-activity-name">${Utils.escapeHtml(a.name || a.app || '-')}</div>
                <div class="device-panel-activity-bar">
                    <div class="device-panel-activity-bar-fill" style="width:${pct.toFixed(1)}%"></div>
                </div>
                <div class="device-panel-activity-time">${minutes} min</div>
            </div>`;
        }).join('');
        return `<div class="device-panel-activity-list">${rows}</div>`;
    }

    function _renderFileBrowser(data, currentPath) {
        const entries = Array.isArray(data?.entries) ? data.entries : Array.isArray(data) ? data : [];
        const path = data?.path || currentPath || '/';
        const parent = data?.parent || null;
        const rows = entries.slice(0, 1000).map(e => {
            const icon = e.is_dir ? 'folder' : 'description';
            const size = e.is_dir ? '' : _formatBytes(e.size || 0);
            return `<div class="device-panel-file-row" data-is-dir="${e.is_dir ? '1' : '0'}" data-path="${Utils.escapeHtml(e.path || '')}">
                <span class="material-icons">${icon}</span>
                <div class="device-panel-file-name">${Utils.escapeHtml(e.name || '')}</div>
                <div class="device-panel-file-size">${size}</div>
                ${e.is_dir ? '' : `<span class="material-icons device-panel-file-download" title="${_('remote.file_download')}">download</span>`}
            </div>`;
        }).join('');
        return `<div class="device-panel-file-browser">
            <div class="device-panel-file-path">
                ${parent ? `<button class="btn btn-secondary btn-sm" data-fb-up="${Utils.escapeHtml(parent)}">
                    <span class="material-icons">arrow_upward</span>
                </button>` : ''}
                <span>${Utils.escapeHtml(path)}</span>
            </div>
            <div class="device-panel-file-list">${rows}</div>
        </div>`;
    }

    function _attachFileBrowserEvents(pane) {
        pane.querySelectorAll('[data-fb-up]').forEach(btn => {
            btn.addEventListener('click', () => _browseFiles(btn.dataset.fbUp));
        });
        pane.querySelectorAll('.device-panel-file-row').forEach(row => {
            row.addEventListener('dblclick', () => {
                if (row.dataset.isDir === '1') _browseFiles(row.dataset.path);
            });
            row.addEventListener('contextmenu', function (event) {
                event.preventDefault();
                if (row.dataset.isDir !== '1') _downloadFile(row.dataset.path);
            });
            row.querySelector('.device-panel-file-download')?.addEventListener('click', function (event) {
                event.stopPropagation();
                _downloadFile(row.dataset.path);
            });
        });
    }

    async function _downloadFile(path) {
        if (!device?.id || !path) return;
        try {
            const response = await Utils.api(`/api/devices/${encodeURIComponent(device.id)}/files/read`, {
                method: 'POST',
                body: JSON.stringify({ path, offset: 0, length: 1024 * 1024 })
            });
            const data = response?.data || response;
            if (data?.pending) {
                Notifications.success(_('device_detail.download_queued'));
                return;
            }
            const fileData = data?.data;
            if (!fileData) throw new Error(_('device_detail.file_data_missing'));
            const bytes = Uint8Array.from(atob(fileData), character => character.charCodeAt(0));
            const blob = new Blob([bytes], { type: 'application/octet-stream' });
            const link = document.createElement('a');
            link.href = URL.createObjectURL(blob);
            link.download = path.split(/[\\/]/).pop() || 'download';
            link.click();
            URL.revokeObjectURL(link.href);
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }

    async function _browseFiles(path) {
        if (!device || !device.id) return;
        const pane = overlayEl?.querySelector('[data-agent-pane="files"]');
        if (!pane) return;
        pane.innerHTML = `<div class="device-panel-agent-loading"><span class="material-icons spinning">autorenew</span><div>${_('common.loading')}</div></div>`;
        try {
            const resp = await Utils.api(`/api/devices/${encodeURIComponent(device.id)}/files/browse`, {
                method: 'POST',
                body: JSON.stringify({ path, show_hidden: false })
            });
            pane.innerHTML = _renderFileBrowser(resp?.data || resp, path);
            _attachFileBrowserEvents(pane);
        } catch (err) {
            pane.innerHTML = _agentErrorHTML(err, 'files');
            pane.querySelector('[data-retry-tab]')?.addEventListener('click', function () {
                _agentTabLoaded['files'] = false;
                _loadAgentTab('files');
            });
        }
    }

    function _formatBytes(n) {
        if (!n) return '0 B';
        const k = 1024;
        const units = ['B', 'KB', 'MB', 'GB', 'TB'];
        const i = Math.min(units.length - 1, Math.floor(Math.log(n) / Math.log(k)));
        return (n / Math.pow(k, i)).toFixed(i === 0 ? 0 : 1) + ' ' + units[i];
    }

    // ── Tags ──

    function _attachTagEvents(panel) {
        const addBtn = panel.querySelector('#dp-tag-add-btn');
        const input = panel.querySelector('#dp-tag-input');

        _loadTagSuggestions(panel);

        if (addBtn && input) {
            addBtn.addEventListener('click', function () { _addTag(input.value.trim()); });
            input.addEventListener('keydown', function (e) {
                if (e.key === 'Enter') { e.preventDefault(); _addTag(input.value.trim()); }
            });
        }

        panel.querySelectorAll('.device-panel-tag-remove').forEach(function (btn) {
            btn.addEventListener('click', function () { _removeTag(btn.dataset.tag); });
        });
    }

    async function _addTag(tag) {
        if (!tag || !device) return;
        const tags = [...(device.tags || [])];
        if (tags.includes(tag)) {
            Notifications.warning(_('device_detail.tag_exists'));
            return;
        }
        tags.push(tag);
        await _saveTags(tags);
    }

    async function _removeTag(tag) {
        if (!device) return;
        const tags = (device.tags || []).filter(function (t) { return t !== tag; });
        await _saveTags(tags);
    }

    async function _saveTags(tags) {
        try {
            await Utils.api('/api/devices/' + encodeURIComponent(device.id) + '/tags', {
                method: 'PUT',
                body: { tags: tags }
            });
            device.tags = tags;
            availableTags = Array.from(new Set(availableTags.concat(tags))).sort(function (a, b) {
                return a.localeCompare(b);
            });
            _render();
            _switchTab('tags');
            _notifyChanged();
            Notifications.success(_('common.saved'));
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }

    function _tagSuggestionOptions(currentTags) {
        const current = new Set(currentTags || []);
        return (availableTags || [])
            .filter(function (tag) { return tag && !current.has(tag); })
            .map(function (tag) { return `<option value="${Utils.escapeHtml(tag)}"></option>`; })
            .join('');
    }

    function _updateTagSuggestions(panel) {
        const list = panel.querySelector('#dp-tag-suggestions');
        if (!list || !device) return;
        list.innerHTML = _tagSuggestionOptions(device.tags || []);
    }

    async function _loadTagSuggestions(panel) {
        if (availableTagsLoaded) {
            _updateTagSuggestions(panel);
            return;
        }

        try {
            const response = await Utils.api('/api/tags');
            availableTags = response.tags || [];
        } catch (_) {
            availableTags = [];
        }

        availableTagsLoaded = true;
        _updateTagSuggestions(panel);
    }

    // ── Notes ──

    async function _saveNotes() {
        if (!device) return;
        const textarea = overlayEl.querySelector('#dp-notes-textarea');
        if (!textarea) return;
        const note = textarea.value.trim();

        try {
            await Utils.api('/api/devices/' + encodeURIComponent(device.id), {
                method: 'PATCH',
                body: { note: note }
            });
            device.note = note;
            _notifyChanged();
            Notifications.success(_('common.saved'));
        } catch (err) {
            Notifications.error(err.message || _('errors.server_error'));
        }
    }

    // ── Actions ──

    async function _handleAction(action) {
        if (!device) return;

        switch (action) {
            case 'edit':
                if (window.BetterDeskDevices && typeof window.BetterDeskDevices.showEditModal === 'function') {
                    window.BetterDeskDevices.showEditModal(device.id);
                } else {
                    Notifications.error(_('errors.server_error'));
                }
                break;

            case 'connect-desktop':
                window.open('rustdesk://' + encodeURIComponent(device.id), '_blank');
                break;

            case 'connect-web':
                // Unified web remote client: always /remote/:id
                window.open('/remote/' + encodeURIComponent(device.id), '_blank');
                break;

            case 'change-id':
                await _changeId();
                break;

            case 'toggle-ban':
                await _toggleBan();
                break;

            case 'delete':
                await _deleteDevice();
                break;

            case 'restore':
                await _restoreDevice();
                break;

            case 'permanent-delete':
                await _permanentDeleteDevice();
                break;
        }
    }

    async function _changeId() {
        // Capture device ID before async operation — panel close sets device=null
        const deviceId = device && device.id;
        if (!deviceId) return;

        if (device.online) {
            const proceed = await Modal.confirm({
                title: _('devices.change_id_title'),
                message: _('devices.change_id_online_warn'),
                confirmLabel: _('devices.change_id'),
                danger: false
            });
            if (!proceed) return;
        }

        const newId = await Modal.prompt({
            title: _('devices.change_id_title'),
            label: _('devices.new_id'),
            placeholder: 'NEWID123',
            hint: _('devices.change_id_hint')
        });
        if (!newId) return;
        if (newId.length < 6 || newId.length > 16) {
            Notifications.error(_('devices.id_length_error'));
            return;
        }
        if (!/^[A-Z0-9_-]+$/i.test(newId)) {
            Notifications.error(_('devices.id_format_error'));
            return;
        }
        try {
            await Utils.api('/api/devices/' + encodeURIComponent(deviceId) + '/change-id', {
                method: 'POST',
                body: { newId }
            });
            Notifications.success(_('devices.change_id_success'));
            close();
            _notifyChanged();
        } catch (err) {
            Notifications.error(err.message || _('errors.change_id_failed'));
        }
    }

    async function _toggleBan() {
        // Capture before async — panel close sets device=null
        const deviceId = device && device.id;
        const isBanned = device && device.banned;
        if (!deviceId) return;

        const action = isBanned ? 'unban' : 'ban';
        const confirmed = await Modal.confirm({
            title: _('devices.' + action + '_title'),
            message: _('devices.' + action + '_confirm', { id: deviceId }),
            confirmLabel: _(isBanned ? 'actions.unban' : 'actions.ban'),
            danger: !isBanned
        });
        if (!confirmed) return;
        try {
            await Utils.api('/api/devices/' + encodeURIComponent(deviceId) + '/' + action, { method: 'POST' });
            Notifications.success(_('devices.' + action + '_success'));
            // Refresh panel if still open
            if (overlayEl) {
                device = await Utils.api('/api/devices/' + encodeURIComponent(deviceId));
                _render();
                _switchTab('actions');
            }
            _notifyChanged();
        } catch (err) {
            Notifications.error(err.message || _('errors.' + action + '_failed'));
        }
    }

    async function _restoreDevice() {
        const deviceId = device && device.id;
        if (!deviceId) return;

        const confirmed = await Modal.confirm({
            title: _('devices.restore_title'),
            message: _('devices.restore_confirm', { id: deviceId }),
            confirmLabel: _('devices.restore_action'),
            danger: false
        });
        if (!confirmed) return;

        try {
            await Utils.api('/api/devices/' + encodeURIComponent(deviceId) + '/restore', { method: 'POST' });
            Notifications.success(_('devices.restore_success'));
            device = await Utils.api('/api/devices/' + encodeURIComponent(deviceId));
            _render();
            _notifyChanged();
        } catch (err) {
            Notifications.error(err.message || _('devices.restore_failed'));
        }
    }

    async function _permanentDeleteDevice() {
        const deviceId = device && device.id;
        if (!deviceId) return;

        const confirmed = await Modal.confirm({
            title: _('devices.permanent_delete_title'),
            message: _('devices.permanent_delete_confirm', { id: deviceId }),
            confirmLabel: _('actions.delete'),
            danger: true
        });
        if (!confirmed) return;

        try {
            await Utils.api('/api/devices/' + encodeURIComponent(deviceId) + '?hard=true', { method: 'DELETE' });
            Notifications.success(_('devices.permanent_delete_success'));
            close();
            _notifyChanged();
        } catch (err) {
            Notifications.error(err.message || _('errors.delete_failed'));
        }
    }

    async function _deleteDevice() {
        // Capture before async — panel close sets device=null
        const deviceId = device && device.id;
        if (!deviceId) return;

        const releaseIdInput = Utils.generateId();
        const deleteChoice = await new Promise((resolve) => {
            Modal.show({
                title: _('devices.delete_title'),
                content: `
                    <p>${Utils.escapeHtml(_('devices.delete_confirm', { id: deviceId }))}</p>
                    <p class="form-hint">${Utils.escapeHtml(_('devices.delete_reserved_hint'))}</p>
                    <label class="form-check" for="${releaseIdInput}">
                        <input type="checkbox" id="${releaseIdInput}">
                        <span>${Utils.escapeHtml(_('devices.delete_hard_option'))}</span>
                    </label>
                    <p class="form-hint">${Utils.escapeHtml(_('devices.delete_hard_hint'))}</p>
                `,
                buttons: [
                    {
                        label: _('actions.cancel'),
                        class: 'btn-secondary',
                        onClick: () => {
                            Modal.close();
                            resolve(null);
                        }
                    },
                    {
                        label: _('actions.delete'),
                        class: 'btn-danger',
                        icon: 'delete',
                        onClick: () => {
                            const hard = !!document.getElementById(releaseIdInput)?.checked;
                            Modal.close();
                            resolve({ hard });
                        }
                    }
                ],
                closable: true,
                onClose: () => resolve(null)
            });
        });
        if (!deleteChoice) return;
        try {
            const query = deleteChoice.hard ? '?hard=true' : '';
            await Utils.api('/api/devices/' + encodeURIComponent(deviceId) + query, { method: 'DELETE' });
            Notifications.success(
                deleteChoice.hard
                    ? _('devices.permanent_delete_success')
                    : _('devices.delete_soft_success_hint')
            );
            close();
            _notifyChanged();
        } catch (err) {
            Notifications.error(err.message || _('errors.delete_failed'));
        }
    }

    // ──────────────────────────────────────────────────────────────────────
    // Auto-refresh
    // ──────────────────────────────────────────────────────────────────────

    function _startRefresh(deviceId) {
        _stopRefresh();
        refreshTimer = setInterval(async function () {
            try {
                const updated = await Utils.api('/api/devices/' + encodeURIComponent(deviceId));
                if (updated && overlayEl) {
                    device = updated;
                    // Only re-render header status (minimal update, avoid losing form state)
                    const statusBar = overlayEl.querySelector('.device-panel-status-bar');
                    if (statusBar) {
                        const statusInfo = _resolveDeviceStatus(device);
                        const badge = statusBar.querySelector('.device-panel-status-badge');
                        if (badge) {
                            badge.className = 'device-panel-status-badge ' + statusInfo.className;
                            if (statusInfo.title) {
                                badge.title = statusInfo.title;
                            } else {
                                badge.removeAttribute('title');
                            }
                            badge.innerHTML = '<span class="status-dot"></span>' + statusInfo.label;
                        }
                    }
                }
            } catch (e) {
                // Silent — device may have been deleted
            }
        }, 15000);
    }

    function _stopRefresh() {
        if (refreshTimer) {
            clearInterval(refreshTimer);
            refreshTimer = null;
        }
    }

    // ──────────────────────────────────────────────────────────────────────
    // Notify parent (devices table) of changes
    // ──────────────────────────────────────────────────────────────────────

    function _notifyChanged() {
        document.dispatchEvent(new CustomEvent('deviceDetail:changed'));
    }

    // ──────────────────────────────────────────────────────────────────────
    // Cleanup on navigation
    // ──────────────────────────────────────────────────────────────────────
    window.addEventListener('beforeunload', function () {
        _stopRefresh();
    });

    return { open: open, close: close };
})();

window.DeviceDetail = DeviceDetail;
