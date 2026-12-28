/**
 * BetterDesk Console — flat overview dashboard.
 * Shows what needs attention, quick actions, service status, recent events.
 */
(function () {
    'use strict';

    let rootEl = document;
    let initialized = false;
    let refreshTimer = null;
    let listeners = [];

    function t(key, fallback) {
        const fn = window._;
        if (typeof fn === 'function') {
            const value = fn(key);
            if (value && value !== key) return value;
        }
        return fallback || key;
    }

    function esc(value) {
        return String(value == null ? '' : value)
            .replace(/&/g, '&amp;').replace(/</g, '&lt;')
            .replace(/>/g, '&gt;').replace(/"/g, '&quot;');
    }

    function q(id) {
        if (rootEl && rootEl !== document && typeof rootEl.querySelector === 'function') {
            const scoped = rootEl.querySelector('#' + id);
            if (scoped) return scoped;
        }
        return document.getElementById(id);
    }

    function fmtTime(value) {
        if (!value) return '—';
        const d = new Date(value);
        if (Number.isNaN(d.getTime())) return String(value);
        return d.toLocaleString();
    }

    function setStat(id, key, cls) {
        const el = q(id);
        if (!el) return;
        el.textContent = t(key, key);
        el.classList.remove('is-ok', 'is-warn', 'is-bad');
        if (cls) el.classList.add(cls);
    }

    async function api(url, options) {
        return window.Utils.api(url, options || {});
    }

    function renderAttention(items) {
        const box = q('dashboard-attention');
        if (!box) return;
        if (!items.length) {
            box.innerHTML = `<div class="inline-note"><span class="material-icons" aria-hidden="true">check_circle</span><span>${esc(t('overview.all_ok', 'Everything is running.'))}</span></div>`;
            return;
        }
        box.innerHTML = `<div class="dashboard-attention-list">${items.map((item) => `
            <div class="dashboard-attention-item">
                <span class="dashboard-attention-text">${esc(item.text)}</span>
                <a class="btn btn-secondary btn-sm" href="${esc(item.href)}">${esc(item.action)}</a>
            </div>`).join('')}</div>`;
    }

    async function loadAttention(canApprove) {
        const items = [];
        const jobs = [];
        if (canApprove) {
            jobs.push(api('/api/registrations/count').then((res) => {
                const count = Number(res && (res.count ?? res.data?.count) || 0);
                if (count > 0) {
                    items.push({
                        text: t('overview.pending_registrations', '{count} devices are waiting for approval').replace('{count}', String(count)),
                        action: t('overview.approve', 'Approve'),
                        href: '/registrations'
                    });
                }
            }).catch(() => {}));
            jobs.push(api('/api/tickets/stats').then((res) => {
                const stats = (res && (res.data || res.stats)) || res || {};
                const count = Number(stats.unassigned || 0);
                if (count > 0) {
                    items.push({
                        text: t('overview.unassigned_tickets', '{count} tickets have no assignee').replace('{count}', String(count)),
                        action: t('overview.open', 'Open'),
                        href: '/tickets?tab=unassigned'
                    });
                }
            }).catch(() => {}));
        }
        await Promise.all(jobs);
        return items;
    }

    async function loadBackupIssue(canServerConfig, items) {
        if (!canServerConfig) return;
        try {
            const data = await api('/api/settings/backup/schedule');
            const status = data && data.status;
            if (status && status.lastError) {
                items.push({
                    text: t('overview.backup_failed', 'The last backup failed'),
                    action: t('overview.check', 'Check'),
                    href: '/settings#updates'
                });
            }
        } catch (_) { /* optional */ }
    }

    async function loadServices(canServerConfig) {
        try {
            const status = await api('/api/server/status');
            const setStatus = (id, portId, obj, port) => {
                const running = obj && (obj.status === 'running' || obj.online === true);
                const stopped = obj && (obj.status === 'stopped' || obj.online === false);
                setStat(id, running ? 'overview.status_running' : (stopped ? 'overview.status_stopped' : 'overview.status_unknown'),
                    running ? 'is-ok' : (stopped ? 'is-bad' : ''));
                const portEl = q(portId);
                if (portEl) portEl.textContent = port ? String(port) : '';
            };
            setStatus('svc-signal', 'svc-signal-port', status.signal, status.signal_port || status.hbbs_port);
            setStatus('svc-relay', 'svc-relay-port', status.hbbr, status.relay_port || status.hbbr_port);
            setStatus('svc-api', 'svc-api-port', status.hbbs, status.api_port);
            const streamRunning = status.hbbs && status.hbbs.status === 'running';
            setStat('svc-stream', streamRunning ? 'overview.status_running' : 'overview.status_unknown', streamRunning ? 'is-ok' : '');
            const streamPort = q('svc-stream-port');
            if (streamPort) streamPort.textContent = status.ws_signal_port ? String(status.ws_signal_port) : '';
        } catch (_) {
            ['svc-signal', 'svc-relay', 'svc-api', 'svc-stream'].forEach((id) => setStat(id, 'overview.status_unknown', ''));
        }
        if (canServerConfig) {
            try {
                const info = await api('/api/server-management/resources');
                const snap = (info && info.snapshot) || info || {};
                const disks = Array.isArray(snap.disks) ? snap.disks : [];
                const first = disks[0];
                const used = first && (first.usePercent ?? first.usedPercent ?? first.percent);
                if (typeof used === 'number') {
                    const diskEl = q('svc-disk');
                    if (diskEl) {
                        diskEl.textContent = `${Math.round(used)}%`;
                        diskEl.classList.add(used >= 90 ? 'is-bad' : (used >= 75 ? 'is-warn' : 'is-ok'));
                    }
                    const meta = q('svc-disk-meta');
                    if (meta) meta.textContent = first.mount || first.path || '';
                }
            } catch (_) { /* optional */ }
        } else {
            const diskEl = q('svc-disk');
            if (diskEl) diskEl.textContent = '—';
        }
    }

    async function loadFirstSteps(canServerConfig) {
        const section = q('dashboard-first-steps');
        if (!section || !canServerConfig) return;
        try {
            const data = await api('/api/settings/public-endpoints');
            const configured = !!(data && data.public_server_id);
            section.hidden = configured;
        } catch (_) {
            section.hidden = true;
        }
    }

    async function loadEvents() {
        const body = q('dashboard-events-body');
        if (!body) return;
        try {
            const res = await api('/api/dashboard/activity');
            const events = (res && res.events) || [];
            if (!events.length) {
                body.innerHTML = `<tr><td colspan="4">${esc(t('overview.no_events', 'No recent events.'))}</td></tr>`;
                return;
            }
            body.innerHTML = events.slice(0, 5).map((ev) => {
                const formatted = (window.Utils && typeof window.Utils.formatAuditEvent === 'function')
                    ? window.Utils.formatAuditEvent(ev)
                    : {
                        actionLabel: ev.action_label || ev.action || '—',
                        details: ev.details || ev.reason || ev.device_name || ''
                    };
                const details = formatted.details || ev.reason || ev.device_name || '—';
                return `<tr>
                    <td>${esc(fmtTime(ev.timestamp))}</td>
                    <td>${esc(formatted.actionLabel || '—')}</td>
                    <td>${esc(ev.username || '—')}</td>
                    <td>${esc(details)}</td>
                </tr>`;
            }).join('');
        } catch (_) {
            body.innerHTML = `<tr><td colspan="4">${esc(t('overview.no_events', 'No recent events.'))}</td></tr>`;
        }
    }

    async function refresh() {
        const page = q('dashboard-page');
        if (!page) return;
        const canApprove = page.getAttribute('data-can-approve') === '1';
        const canServerConfig = page.getAttribute('data-can-server-config') === '1';
        const [rawItems] = await Promise.all([
            loadAttention(canApprove),
            loadServices(canServerConfig),
            loadEvents(),
            loadFirstSteps(canServerConfig)
        ]);
        const items = Array.isArray(rawItems) ? rawItems : [];
        await loadBackupIssue(canServerConfig, items);
        renderAttention(items);
        const updated = q('dashboard-updated');
        if (updated) {
            updated.textContent = t('overview.updated', 'Last refreshed: {time}')
                .replace('{time}', new Date().toLocaleTimeString());
        }
    }

    async function onQuickBackup(event) {
        const btn = event.currentTarget;
        btn.disabled = true;
        btn.setAttribute('aria-busy', 'true');
        try {
            const result = await api('/api/settings/backup/schedule/run', { method: 'POST', body: {} });
            if (window.Toast && typeof window.Toast.success === 'function') {
                window.Toast.success(t('overview.backup_created', 'Backup created') + (result && result.filename ? ': ' + result.filename : ''));
            }
            refresh();
        } catch (err) {
            if (window.Notifications && typeof window.Notifications.error === 'function') {
                window.Notifications.error(err.message || t('errors.server_error', 'Request failed'));
            }
        } finally {
            btn.disabled = false;
            btn.removeAttribute('aria-busy');
        }
    }

    function destroy() {
        if (refreshTimer) clearInterval(refreshTimer);
        refreshTimer = null;
        listeners.forEach(([el, type, fn]) => el.removeEventListener(type, fn));
        listeners = [];
        initialized = false;
    }

    function init(root) {
        destroy();
        rootEl = root || document;
        const page = q('dashboard-page');
        if (!page) return;
        initialized = true;

        const refreshBtn = q('dashboard-refresh-btn');
        if (refreshBtn) {
            const fn = () => refresh();
            refreshBtn.addEventListener('click', fn);
            listeners.push([refreshBtn, 'click', fn]);
        }
        const backupBtn = q('dashboard-quick-backup');
        if (backupBtn) {
            backupBtn.addEventListener('click', onQuickBackup);
            listeners.push([backupBtn, 'click', onQuickBackup]);
        }
        refresh();
        refreshTimer = setInterval(refresh, 30000);
        window.addEventListener('beforeunload', destroy, { once: true });
    }

    window.BetterDeskPanelMounts = window.BetterDeskPanelMounts || {};
    window.BetterDeskPanelMounts.dashboard = {
        mount: init,
        destroy: destroy,
        refresh: refresh
    };

    if (document.readyState === 'loading') {
        document.addEventListener('DOMContentLoaded', () => {
            if (!window.BetterDeskPanelMounts || !window.BetterDeskPanelMounts._dispatcher) init(document);
        });
    } else if (!window.BetterDeskPanelMounts || !window.BetterDeskPanelMounts._dispatcher) {
        init(document);
    }
})();
