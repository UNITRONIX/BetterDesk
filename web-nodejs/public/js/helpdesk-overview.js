/**
 * BetterDesk Console - Helpdesk Overview Script
 */

(function () {
    'use strict';

    const page = document.getElementById('helpdesk-overview-page');
    if (!page) return;

    function t(key, fallback) {
        const translations = window.BetterDesk && window.BetterDesk.translations;
        if (translations) {
            let value = translations;
            for (const part of key.split('.')) value = value ? value[part] : undefined;
            if (typeof value === 'string' && value) return value;
        }
        return fallback || key;
    }

    function escapeHtml(str) {
        const div = document.createElement('div');
        div.textContent = str === undefined || str === null ? '' : String(str);
        return div.innerHTML;
    }

    function parseDate(value) {
        if (!value) return null;
        const date = new Date(value);
        return Number.isNaN(date.getTime()) ? null : date;
    }

    function isOpenStatus(status) {
        return status === 'open' || status === 'in_progress';
    }

    function isSlaOverdue(ticket, now) {
        if (!ticket.sla_due_at || !isOpenStatus(ticket.status)) return false;
        const due = parseDate(ticket.sla_due_at);
        return !!due && due.getTime() < now;
    }

    function formatDuration(ms) {
        const minutes = Math.max(0, Math.round(ms / 60000));
        const days = Math.floor(minutes / 1440);
        const hours = Math.floor((minutes % 1440) / 60);
        const mins = minutes % 60;
        if (days > 0) return `${days}d ${hours}h`;
        if (hours > 0) return `${hours}h ${mins}m`;
        return `${mins}m`;
    }

    function slaText(ticket, now) {
        if (!ticket.sla_due_at || !isOpenStatus(ticket.status)) return '—';
        const due = parseDate(ticket.sla_due_at);
        if (!due) return '—';
        const diff = due.getTime() - now;
        if (diff < 0) return `${formatDuration(-diff)} ${t('tickets.sla_overdue') || 'overdue'}`;
        return `${formatDuration(diff)} ${t('helpdesk.sla_left') || 'left'}`;
    }

    async function apiGet(url) {
        const resp = await fetch(url, {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        });
        const body = await resp.json().catch(() => ({}));
        if (resp.status === 401 || resp.status === 403) {
            throw new Error(t('errors.unauthorized') || 'Not authorized');
        }
        if (!resp.ok || body.error) {
            throw new Error(body.error || `Request failed (${resp.status})`);
        }
        return body;
    }

    function setText(id, value) {
        const el = document.getElementById(id);
        if (el) el.textContent = value;
    }

    function renderSla(tickets, now) {
        const resolved = tickets.filter((tk) => (tk.status === 'resolved' || tk.status === 'closed') && tk.sla_due_at);
        const scored = resolved.filter((tk) => parseDate(tk.resolved_at || tk.updated_at));
        const percentEl = document.getElementById('hd-sla-percent');
        const meterEl = document.getElementById('hd-sla-meter');
        const fillEl = document.getElementById('hd-sla-fill');
        const detailEl = document.getElementById('hd-sla-detail');
        if (scored.length === 0) {
            if (percentEl) percentEl.textContent = '—';
            if (fillEl) fillEl.style.width = '0%';
            if (meterEl) meterEl.setAttribute('aria-valuenow', '0');
            if (detailEl) detailEl.textContent = t('helpdesk.sla_no_data', 'No completed tickets with an SLA target yet.');
            return;
        }
        let onTime = 0;
        for (const ticket of scored) {
            const due = parseDate(ticket.sla_due_at);
            const done = parseDate(ticket.resolved_at || ticket.updated_at);
            if (due && done && done.getTime() <= due.getTime()) onTime += 1;
        }
        const percent = Math.round((onTime / scored.length) * 100);
        if (percentEl) percentEl.textContent = `${percent}%`;
        if (fillEl) {
            fillEl.style.width = `${percent}%`;
            fillEl.classList.toggle('is-warn', percent < 90 && percent >= 70);
            fillEl.classList.toggle('is-danger', percent < 70);
        }
        if (meterEl) meterEl.setAttribute('aria-valuenow', String(percent));
        if (detailEl) {
            detailEl.textContent = `${onTime} / ${scored.length} ${t('helpdesk.sla_detail_suffix', 'resolved tickets answered within SLA')}`;
        }
        void now;
    }

    function renderResolvedBars(tickets, now) {
        const barsEl = document.getElementById('hd-resolved-bars');
        const labelsEl = document.getElementById('hd-resolved-labels');
        if (!barsEl || !labelsEl) return;
        const days = [];
        const buckets = new Map();
        const today = new Date(now);
        today.setHours(0, 0, 0, 0);
        for (let i = 6; i >= 0; i -= 1) {
            const day = new Date(today.getTime() - i * 86400000);
            const key = day.toDateString();
            days.push({ key, date: day, count: 0 });
            buckets.set(key, days[days.length - 1]);
        }
        for (const ticket of tickets) {
            if (ticket.status !== 'resolved' && ticket.status !== 'closed') continue;
            const done = parseDate(ticket.resolved_at || ticket.updated_at);
            if (!done) continue;
            const bucket = buckets.get(done.toDateString());
            if (bucket) bucket.count += 1;
        }
        const max = Math.max(1, ...days.map((d) => d.count));
        barsEl.innerHTML = '';
        labelsEl.innerHTML = '';
        for (const day of days) {
            const col = document.createElement('div');
            col.className = 'hd-bar-col';
            const value = document.createElement('span');
            value.className = 'hd-bar-value';
            value.textContent = String(day.count);
            const bar = document.createElement('span');
            bar.className = 'hd-bar';
            bar.style.height = `${Math.max(day.count > 0 ? 8 : 2, Math.round((day.count / max) * 100))}%`;
            col.appendChild(value);
            col.appendChild(bar);
            barsEl.appendChild(col);

            const label = document.createElement('span');
            label.textContent = day.date.toLocaleDateString(undefined, { weekday: 'short' });
            labelsEl.appendChild(label);
        }
    }

    function renderStatusBreakdown(tickets) {
        const container = document.getElementById('hd-status-breakdown');
        if (!container) return;
        const order = ['open', 'in_progress', 'resolved', 'closed'];
        const counts = { open: 0, in_progress: 0, resolved: 0, closed: 0 };
        for (const ticket of tickets) {
            if (counts[ticket.status] !== undefined) counts[ticket.status] += 1;
        }
        const max = Math.max(1, ...Object.values(counts));
        container.innerHTML = order.map((status) => {
            const count = counts[status];
            const width = Math.round((count / max) * 100);
            const label = t(`tickets.status_${status}`, status);
            return `<div class="hd-status-row">
                <div class="hd-status-row-head"><span>${escapeHtml(label)}</span><span>${count}</span></div>
                <div class="hd-status-track"><span class="${status}" style="width:${width}%"></span></div>
            </div>`;
        }).join('');
    }

    function renderTeam(tickets) {
        const tbody = document.getElementById('hd-team-body');
        if (!tbody) return;
        const rows = new Map();
        for (const ticket of tickets) {
            const key = ticket.assigned_to || '__unassigned__';
            if (!rows.has(key)) rows.set(key, { name: ticket.assigned_to || t('helpdesk.team_unassigned', 'Unassigned'), assigned: 0, resolved: 0 });
            const row = rows.get(key);
            row.assigned += 1;
            if (ticket.status === 'resolved' || ticket.status === 'closed') row.resolved += 1;
        }
        if (rows.size === 0) {
            tbody.innerHTML = `<tr><td colspan="3" class="hd-muted">${escapeHtml(t('tickets.no_tickets') || 'No tickets yet.')}</td></tr>`;
            return;
        }
        const sorted = Array.from(rows.values()).sort((a, b) => b.resolved - a.resolved || b.assigned - a.assigned || a.name.localeCompare(b.name));
        tbody.innerHTML = sorted.map((row) => `<tr>
            <td>${escapeHtml(row.name)}</td>
            <td class="hd-num">${row.assigned}</td>
            <td class="hd-num">${row.resolved}</td>
        </tr>`).join('');
    }

    function renderAttention(tickets, now) {
        const list = document.getElementById('hd-attention-list');
        const empty = document.getElementById('hd-attention-empty');
        if (!list) return;
        const urgent = tickets
            .filter((ticket) => isOpenStatus(ticket.status) && (ticket.priority === 'critical' || isSlaOverdue(ticket, now)))
            .sort((a, b) => {
                const aDue = parseDate(a.sla_due_at)?.getTime() || Number.MAX_SAFE_INTEGER;
                const bDue = parseDate(b.sla_due_at)?.getTime() || Number.MAX_SAFE_INTEGER;
                return aDue - bDue;
            })
            .slice(0, 5);
        if (urgent.length === 0) {
            list.innerHTML = '';
            if (empty) empty.hidden = false;
            return;
        }
        if (empty) empty.hidden = true;
        list.innerHTML = urgent.map((ticket) => {
            const overdue = isSlaOverdue(ticket, now);
            return `<a class="hd-attention-item" href="/tickets?tab=escalated&ticket=${encodeURIComponent(ticket.id)}">
                <span class="hd-attention-title">#${escapeHtml(ticket.id)} ${escapeHtml(ticket.title)}</span>
                <span class="hd-attention-meta">
                    <span class="hd-badge priority-${escapeHtml(ticket.priority)}">${escapeHtml(t(ticket.priority === 'critical' ? 'tickets.priority_critical' : `tickets.priority_${ticket.priority}`, ticket.priority))}</span>
                    <span class="hd-sla${overdue ? ' is-overdue' : ''}">${escapeHtml(slaText(ticket, now))}</span>
                </span>
            </a>`;
        }).join('');
    }

    function renderOverview(tickets) {
        const now = Date.now();
        const weekAgo = now - 7 * 86400000;
        setText('hd-kpi-open', String(tickets.filter((tk) => tk.status === 'open').length));
        setText('hd-kpi-progress', String(tickets.filter((tk) => tk.status === 'in_progress').length));
        setText('hd-kpi-unassigned', String(tickets.filter((tk) => !tk.assigned_to && isOpenStatus(tk.status)).length));
        setText('hd-kpi-overdue', String(tickets.filter((tk) => isSlaOverdue(tk, now)).length));
        setText('hd-kpi-resolved-week', String(tickets.filter((tk) => {
            if (tk.status !== 'resolved' && tk.status !== 'closed') return false;
            const done = parseDate(tk.resolved_at || tk.updated_at);
            return !!done && done.getTime() >= weekAgo;
        }).length));
        renderSla(tickets, now);
        renderResolvedBars(tickets, now);
        renderStatusBreakdown(tickets);
        renderTeam(tickets);
        renderAttention(tickets, now);
    }

    (async function init() {
        const errorBox = document.getElementById('hd-overview-error');
        try {
            const result = await apiGet('/api/tickets');
            renderOverview(Array.isArray(result.tickets) ? result.tickets : []);
        } catch (err) {
            if (errorBox) {
                errorBox.textContent = err.message || t('errors.generic', 'Could not load helpdesk data.');
                errorBox.hidden = false;
            }
        }
    })();
})();
