/**
 * BetterDesk Console - Helpdesk Tickets Script
 * Ticket views, client-side filtering/sorting/pagination, detail drawer,
 * create form, comments and attachments.
 */

(function () {
    'use strict';

    const page = document.getElementById('helpdesk-tickets-page');
    if (!page) return;

    const view = page.dataset.view || 'all';
    const canWrite = page.dataset.canWrite === 'true';
    const self = page.dataset.self || (window.BetterDesk && window.BetterDesk.user && window.BetterDesk.user.username) || '';
    const csrfToken = (window.BetterDesk && window.BetterDesk.csrfToken) || '';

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

    function showToast(message, type) {
        if (window.BetterDesk && window.BetterDesk.notify) { window.BetterDesk.notify(message, type); return; }
        const container = document.getElementById('toast-container');
        if (!container) return;
        const toast = document.createElement('div');
        toast.className = `toast toast-${type || 'info'}`;
        toast.textContent = message;
        container.appendChild(toast);
        setTimeout(() => toast.remove(), 4000);
    }

    function parseDate(value) {
        if (!value) return null;
        let text = String(value).trim();
        if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(text)) {
            text = text.replace(' ', 'T') + 'Z';
        } else if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}[+-]\d{2}(:?\d{2})?$/.test(text)) {
            text = text.replace(' ', 'T');
        }
        const date = new Date(text);
        return Number.isNaN(date.getTime()) ? null : date;
    }

    function formatDate(value) {
        const date = parseDate(value);
        if (!date) return '—';
        return date.toLocaleString(undefined, {
            year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit'
        });
    }

    function formatTimeAgo(value) {
        const date = parseDate(value);
        if (!date) return '—';
        const diff = Math.floor((Date.now() - date.getTime()) / 1000);
        if (diff < 60) return t('time.seconds_ago', '{count} seconds ago').replace('{count}', String(Math.max(0, diff)));
        if (diff < 3600) return t('time.minutes_ago', '{count} minutes ago').replace('{count}', String(Math.floor(diff / 60)));
        if (diff < 86400) return t('time.hours_ago', '{count} hours ago').replace('{count}', String(Math.floor(diff / 3600)));
        if (diff < 2592000) return t('time.days_ago', '{count} days ago').replace('{count}', String(Math.floor(diff / 86400)));
        return date.toLocaleDateString();
    }

    function formatSize(bytes) {
        const value = Number(bytes) || 0;
        if (value >= 1048576) return `${(value / 1048576).toFixed(1)} MB`;
        if (value >= 1024) return `${(value / 1024).toFixed(1)} KB`;
        return `${value} B`;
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

    function formatWorkTime(ms) {
        const total = Math.max(0, Math.floor((Number(ms) || 0) / 1000));
        const hours = Math.floor(total / 3600);
        const mins = Math.floor((total % 3600) / 60);
        const secs = total % 60;
        if (hours > 0) return `${hours}h ${mins}m ${secs}s`;
        if (mins > 0) return `${mins}m ${secs}s`;
        return `${secs}s`;
    }

    function formatPreferredWindow(from, to) {
        const start = parseDate(from);
        const end = parseDate(to);
        if (!start && !end) return '—';
        const fmt = new Intl.DateTimeFormat(undefined, {
            year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit'
        });
        if (start && end) return `${fmt.format(start)} – ${fmt.format(end)}`;
        return fmt.format(start || end);
    }

    const HISTORY_FIELDS = {
        lead: ['history_lead', 'lead'],
        status: ['history_status', 'status'],
        priority: ['history_priority', 'priority'],
        assigned_to: ['history_assigned_to', 'assigned to'],
        verification: ['history_verification', 'verification'],
        helper_added: ['history_helper_added', 'helper added'],
        helper_removed: ['history_helper_removed', 'helper removed'],
        sla_due_at: ['history_sla_due_at', 'SLA deadline'],
        title: ['history_title', 'subject'],
        message: ['history_message', 'message added'],
        internal_note: ['history_internal_note', 'internal note added']
    };

    function historyFieldLabel(field) {
        const known = HISTORY_FIELDS[field];
        if (known) return t(`helpdesk.${known[0]}`, known[1]);
        return String(field || '');
    }

    function isOpenStatus(status) {
        return status === 'open' || status === 'in_progress';
    }

    function isSlaOverdue(ticket, now) {
        if (!ticket.sla_due_at || !isOpenStatus(ticket.status)) return false;
        const due = parseDate(ticket.sla_due_at);
        return !!due && due.getTime() < now;
    }

    function slaInfo(ticket, now) {
        if (!ticket.sla_due_at) return null;
        if (!isOpenStatus(ticket.status)) return { text: '—', overdue: false };
        const due = parseDate(ticket.sla_due_at);
        if (!due) return null;
        const diff = due.getTime() - now;
        if (diff < 0) {
            return { text: `${formatDuration(-diff)} ${t('tickets.sla_overdue') || 'overdue'}`, overdue: true };
        }
        return { text: `${formatDuration(diff)} ${t('helpdesk.sla_left') || 'left'}`, overdue: false };
    }

    function statusLabel(status) {
        return t(`tickets.status_${status}`, status || '—');
    }

    function priorityLabel(priority) {
        return t(`tickets.priority_${priority}`, priority || '—');
    }

    function categoryLabel(category) {
        return t(`tickets.category_${category}`, category || '—');
    }

    const STATUS_ORDER = { open: 0, in_progress: 1, resolved: 2, closed: 3 };
    const PRIORITY_ORDER = { critical: 0, high: 1, medium: 2, low: 3 };

    const state = {
        tickets: [],
        search: '',
        priority: '',
        category: '',
        sortKey: 'updated_at',
        sortDir: 'desc',
        page: 1,
        pageSize: 10,
        currentTicket: null,
        operators: null,
        unread: {},
        ws: null,
        wsConnected: false,
        wsRetry: 1000,
        wsOpenedOnce: false,
        pollTimer: null,
        pollTick: 0
    };

    function storageGet(key) {
        try { return window.localStorage.getItem(key) || ''; } catch (_) { return ''; }
    }
    function storageSet(key, value) {
        try { window.localStorage.setItem(key, value); } catch (_) { /* ignore */ }
    }
    function seenKey(id) { return `tickets_seen:${self || ''}:${id}`; }
    function isTicketUnread(ticket) {
        if (!ticket) return false;
        if (state.unread[String(ticket.id)]) return true;
        const seen = storageGet(seenKey(ticket.id));
        return !!seen && !!ticket.updated_at && String(ticket.updated_at) > seen;
    }
    function clearTitleUnread() {
        if (document.title.startsWith('New message · ')) {
            document.title = document.title.slice('New message · '.length);
        }
    }
    function markTicketSeen(ticket) {
        if (!ticket) return;
        storageSet(seenKey(ticket.id), ticket.updated_at || new Date().toISOString());
        delete state.unread[String(ticket.id)];
        updateRowUnread(ticket.id, false);
        clearTitleUnread();
    }
    function updateRowUnread(id, unread) {
        if (!tbody) return;
        const row = tbody.querySelector(`tr[data-id="${CSS.escape(String(id))}"]`);
        if (!row) return;
        row.classList.toggle('is-unread', !!unread);
        const cell = row.querySelector('.hd-ticket-cell');
        if (!cell) return;
        const existing = cell.querySelector('.hd-unread-pill');
        if (unread && !existing) {
            const pill = document.createElement('span');
            pill.className = 'hd-unread-pill';
            pill.textContent = t('tickets.chat_unread', 'New');
            cell.appendChild(pill);
        } else if (!unread && existing) {
            existing.remove();
        }
    }
    function setChatStatus(mode) {
        const node = document.getElementById('hd-chat-status');
        if (!node) return;
        if (mode === 'live') {
            node.textContent = '· ' + t('tickets.chat_live', 'Live updates');
            node.classList.add('is-live');
        } else {
            node.textContent = '· ' + t('tickets.chat_polling', 'Updates refresh automatically');
            node.classList.remove('is-live');
        }
    }

    const tbody = document.getElementById('hd-tickets-body');
    const drawer = document.getElementById('hd-drawer');
    const drawerOverlay = document.getElementById('hd-drawer-overlay');
    const drawerContent = document.getElementById('hd-drawer-content');
    const createModal = document.getElementById('hd-create-modal');
    const searchInput = document.getElementById('hd-search');
    const priorityFilter = document.getElementById('hd-filter-priority');
    const categoryFilter = document.getElementById('hd-filter-category');
    const clearFiltersBtn = document.getElementById('hd-clear-filters');
    const pageSizeSelect = document.getElementById('hd-page-size');
    const prevBtn = document.getElementById('hd-prev-btn');
    const nextBtn = document.getElementById('hd-next-btn');
    const rangeLabel = document.getElementById('hd-range');
    const pageInfo = document.getElementById('hd-page-info');

    async function apiFetch(url, options = {}) {
        const headers = Object.assign({ 'Accept': 'application/json' }, options.headers || {});
        if (options.body !== undefined) headers['Content-Type'] = 'application/json';
        if (csrfToken && options.method && options.method !== 'GET') headers['x-csrf-token'] = csrfToken;
        const resp = await fetch(url, Object.assign({ credentials: 'same-origin' }, options, { headers }));
        const body = await resp.json().catch(() => ({}));
        if (!resp.ok || body.error) {
            const error = new Error(body.error || `${t('errors.request_failed', 'Request failed')} (${resp.status})`);
            error.status = resp.status;
            throw error;
        }
        return body;
    }

    /* ---------- filtering & sorting ---------- */

    function matchesView(ticket, viewKey, now) {
        switch (viewKey) {
            case 'my': return !!self && ticket.assigned_to === self;
            case 'unassigned': return !ticket.assigned_to && isOpenStatus(ticket.status);
            case 'open':
            case 'in_progress':
            case 'resolved':
            case 'closed':
                return ticket.status === viewKey;
            case 'escalated':
                return ticket.priority === 'critical' || isSlaOverdue(ticket, now);
            default:
                return true;
        }
    }

    function matchesSearch(ticket) {
        if (!state.search) return true;
        const haystack = `${ticket.id} ${ticket.title || ''} ${ticket.description || ''} ${ticket.created_by || ''} ${ticket.device_id || ''}`.toLowerCase();
        return haystack.includes(state.search);
    }

    function matchesFilters(ticket) {
        if (state.priority && ticket.priority !== state.priority) return false;
        if (state.category && ticket.category !== state.category) return false;
        return true;
    }

    function compareTickets(a, b) {
        const dir = state.sortDir === 'asc' ? 1 : -1;
        switch (state.sortKey) {
            case 'title': return dir * String(a.title || '').localeCompare(String(b.title || ''));
            case 'status': return dir * ((STATUS_ORDER[a.status] ?? 9) - (STATUS_ORDER[b.status] ?? 9));
            case 'priority': return dir * ((PRIORITY_ORDER[a.priority] ?? 9) - (PRIORITY_ORDER[b.priority] ?? 9));
            case 'sla_due_at': {
                const aDate = parseDate(a.sla_due_at);
                const bDate = parseDate(b.sla_due_at);
                if (!aDate && !bDate) return 0;
                if (!aDate) return 1;
                if (!bDate) return -1;
                return dir * (aDate.getTime() - bDate.getTime());
            }
            case 'updated_at':
            default: {
                const aTime = parseDate(a.updated_at || a.created_at)?.getTime() || 0;
                const bTime = parseDate(b.updated_at || b.created_at)?.getTime() || 0;
                return dir * (aTime - bTime);
            }
        }
    }

    function visibleTickets() {
        const now = Date.now();
        return state.tickets
            .filter((ticket) => matchesView(ticket, view, now) && matchesSearch(ticket) && matchesFilters(ticket))
            .sort(compareTickets);
    }

    /* ---------- rendering ---------- */

    function setText(id, value) {
        const el = document.getElementById(id);
        if (el) el.textContent = value;
    }

    function renderStats() {
        const now = Date.now();
        const tickets = state.tickets;
        setText('hd-stat-open', String(tickets.filter((tk) => tk.status === 'open').length));
        setText('hd-stat-progress', String(tickets.filter((tk) => tk.status === 'in_progress').length));
        setText('hd-stat-unassigned', String(tickets.filter((tk) => !tk.assigned_to && isOpenStatus(tk.status)).length));
        setText('hd-stat-overdue', String(tickets.filter((tk) => isSlaOverdue(tk, now)).length));
        for (const badge of document.querySelectorAll('[data-view-count]')) {
            const key = badge.dataset.viewCount;
            badge.textContent = String(tickets.filter((ticket) => matchesView(ticket, key, now)).length);
        }
    }

    function renderRows() {
        if (!tbody) return;
        const sorted = visibleTickets();
        const totalPages = Math.max(1, Math.ceil(sorted.length / state.pageSize));
        if (state.page > totalPages) state.page = totalPages;
        const start = (state.page - 1) * state.pageSize;
        const pageItems = sorted.slice(start, start + state.pageSize);
        const now = Date.now();

        if (sorted.length === 0) {
            tbody.innerHTML = `<tr><td colspan="10" class="hd-empty-cell">
                <div class="hd-empty-state">
                    <span class="material-icons" aria-hidden="true">confirmation_number</span>
                    <p>${escapeHtml(t('tickets.no_tickets') || 'No tickets found')}</p>
                </div>
            </td></tr>`;
            if (rangeLabel) rangeLabel.textContent = t('helpdesk.showing_zero', 'No tickets to show');
            if (pageInfo) pageInfo.textContent = '';
            if (prevBtn) prevBtn.disabled = true;
            if (nextBtn) nextBtn.disabled = true;
            return;
        }

        tbody.innerHTML = pageItems.map((ticket) => {
            const sla = slaInfo(ticket, now);
            const viewKey = view === 'all' ? '' : view;
            const href = `/tickets${viewKey ? `?tab=${encodeURIComponent(viewKey)}&` : '?'}ticket=${ticket.id}`;
            const unread = isTicketUnread(ticket);
            return `<tr data-id="${ticket.id}" class="hd-row-clickable${unread ? ' is-unread' : ''}">
                <td>
                    <div class="hd-ticket-cell">
                        <a href="${href}" class="hd-ticket-link" data-open-ticket="${ticket.id}"><span class="hd-ticket-title">${escapeHtml(ticket.title)}</span>${unread ? `<span class="hd-unread-pill">${escapeHtml(t('tickets.chat_unread', 'New'))}</span>` : ''}</a>
                        <span class="hd-ticket-sub">#${ticket.id} · ${escapeHtml(ticket.created_by || '—')}${ticket.device_id ? ` · ${escapeHtml(ticket.device_id)}` : ''}</span>
                    </div>
                </td>
                <td><span class="hd-badge ${escapeHtml(ticket.status)}">${escapeHtml(statusLabel(ticket.status))}</span></td>
                <td><span class="hd-badge priority-${escapeHtml(ticket.priority)}">${escapeHtml(priorityLabel(ticket.priority))}</span></td>
                <td>${escapeHtml(categoryLabel(ticket.category))}</td>
                <td>${escapeHtml(ticket.assigned_to || t('helpdesk.unassigned') || 'Unassigned')}</td>
                <td>${ticket.lead ? `<span class="hd-badge">${escapeHtml(ticket.lead)}</span>` : '<span class="hd-muted">—</span>'}</td>
                <td>${escapeHtml(ticket.device_id || '—')}</td>
                <td><span class="hd-sla${sla && sla.overdue ? ' is-overdue' : ''}">${escapeHtml(sla ? sla.text : '—')}</span></td>
                <td class="time-cell"><span class="hd-time">${escapeHtml(formatTimeAgo(ticket.updated_at || ticket.created_at))}</span></td>
                <td><button type="button" class="btn btn-sm btn-secondary" data-open-ticket="${ticket.id}" title="${escapeHtml(t('tickets.detail') || 'Details')}">
                    <span class="material-icons" style="font-size:16px">visibility</span>
                </button></td>
            </tr>`;
        }).join('');

        if (rangeLabel) {
            const end = start + pageItems.length;
            rangeLabel.textContent = t('helpdesk.showing_range', 'Showing {from}-{to} of {total}')
                .replace('{from}', String(start + 1))
                .replace('{to}', String(end))
                .replace('{total}', String(sorted.length));
        }
        if (pageInfo) pageInfo.textContent = t('helpdesk.page_info', 'Page {page} of {pages}')
            .replace('{page}', String(state.page))
            .replace('{pages}', String(totalPages));
        if (prevBtn) prevBtn.disabled = state.page <= 1;
        if (nextBtn) nextBtn.disabled = state.page >= totalPages;
    }

    function renderSortIndicators() {
        document.querySelectorAll('.hd-sort').forEach((btn) => {
            const active = btn.dataset.sort === state.sortKey;
            btn.classList.toggle('is-asc', active && state.sortDir === 'asc');
            btn.classList.toggle('is-desc', active && state.sortDir === 'desc');
            btn.setAttribute('aria-pressed', active ? 'true' : 'false');
        });
    }

    async function loadTickets() {
        try {
            const result = await apiFetch('/api/tickets');
            state.tickets = Array.isArray(result.tickets) ? result.tickets : [];
            renderStats();
            renderRows();
        } catch (err) {
            if (tbody) {
                tbody.innerHTML = `<tr><td colspan="10" class="hd-empty-cell">${escapeHtml(err.message || 'Could not load tickets.')}</td></tr>`;
            }
        }
    }

    /* ---------- drawer detail ---------- */

    function setTicketParam(id) {
        const url = new URL(window.location.href);
        if (id) url.searchParams.set('ticket', String(id));
        else url.searchParams.delete('ticket');
        window.history.replaceState({}, '', url.toString());
    }

    let workTimer = null;

    function stopWorkTimer() {
        if (workTimer) { clearInterval(workTimer); workTimer = null; }
    }

    function startWorkTimer() {
        stopWorkTimer();
        const el = document.getElementById('hd-work-time');
        if (!el || el.dataset.live !== '1') return;
        const elapsed = Number(el.dataset.elapsed) || 0;
        const serverNow = parseDate(el.dataset.serverNow);
        const offset = serverNow ? elapsed + Math.max(0, Date.now() - serverNow.getTime()) : elapsed;
        const startedAt = Date.now();
        const tick = () => { el.textContent = formatWorkTime(offset + (Date.now() - startedAt)); };
        tick();
        workTimer = setInterval(tick, 1000);
    }

    function showDrawerAlert(message) {
        if (!drawerContent) return;
        const existing = document.getElementById('hd-drawer-alert');
        if (existing) existing.remove();
        const box = document.createElement('div');
        box.className = 'hd-alert hd-alert-error';
        box.id = 'hd-drawer-alert';
        box.setAttribute('role', 'alert');
        box.textContent = message;
        drawerContent.prepend(box);
    }

    function closeDrawer() {
        stopWorkTimer();
        if (drawer) drawer.hidden = true;
        if (drawerOverlay) drawerOverlay.hidden = true;
        document.body.classList.remove('hd-drawer-open');
        state.currentTicket = null;
        setTicketParam(null);
        clearTitleUnread();
    }

    function openDrawerShell() {
        if (drawer) drawer.hidden = false;
        if (drawerOverlay) drawerOverlay.hidden = false;
        document.body.classList.add('hd-drawer-open');
    }

    async function openDetail(id) {
        openDrawerShell();
        setTicketParam(id);
        stopWorkTimer();
        if (drawerContent) drawerContent.innerHTML = `<p class="hd-muted">${escapeHtml(t('common.loading'))}</p>`;
        try {
            const ticket = await apiFetch(`/api/tickets/${encodeURIComponent(id)}`);
            state.currentTicket = ticket;
            renderDetail(ticket);
            markTicketSeen(ticket);
        } catch (err) {
            if (drawerContent) drawerContent.innerHTML = `<div class="hd-alert hd-alert-error">${escapeHtml(err.message || 'Could not load ticket.')}</div>`;
        }
    }

    async function refreshCurrentDetail(silent) {
        if (!state.currentTicket) return;
        try {
            const ticket = await apiFetch(`/api/tickets/${encodeURIComponent(state.currentTicket.id)}`);
            if (!state.currentTicket || Number(ticket.id) !== Number(state.currentTicket.id)) return;
            state.currentTicket = ticket;
            renderDetail(ticket);
        } catch (err) {
            if (!silent) showToast(err.message, 'error');
        }
    }

    function commentKind(comment, ticket) {
        if (comment.author_kind === 'customer' || comment.author_kind === 'agent') return comment.author_kind;
        if (ticket && ticket.created_by && comment.author === ticket.created_by) return 'customer';
        return 'agent';
    }

    function renderCommentHtml(comment, ticket) {
        const isCustomer = commentKind(comment, ticket) === 'customer';
        const own = !!self && comment.author === self;
        const key = comment.public_id || ('id:' + comment.id);
        const roleLabel = isCustomer ? t('tickets.chat_customer', 'Customer') : t('tickets.chat_operator', 'Operator');
        return `<div class="hd-comment${comment.is_internal ? ' is-internal' : ''}${isCustomer ? ' is-customer' : ' is-agent'}" data-comment-id="${escapeHtml(key)}">
            <div class="hd-comment-head">
                <span class="hd-comment-author">${escapeHtml(comment.author || '—')}</span>
                <span class="hd-comment-role">${escapeHtml(roleLabel)}</span>
                ${own ? `<span class="hd-you-pill">${escapeHtml(t('tickets.chat_you', 'You'))}</span>` : ''}
                <span class="hd-comment-badges">
                    ${comment.is_internal ? `<span class="hd-internal-pill">${escapeHtml(t('tickets.chat_internal_badge', 'Internal note'))}</span>` : ''}
                    <span class="hd-comment-time">${escapeHtml(formatDate(comment.created_at))}</span>
                </span>
            </div>
            <div class="hd-comment-body">${escapeHtml(comment.body || '')}</div>
        </div>`;
    }

    function renderHistoryEntry(entry) {
        const isMessage = entry.field === 'message' || entry.field === 'internal_note';
        const entryText = isMessage
            ? `${entry.actor || '—'}: ${historyFieldLabel(entry.field)}`
            : `${entry.actor || '—'} ${t('helpdesk.changed', 'changed')} ${historyFieldLabel(entry.field)}: ${entry.old_value || '—'} → ${entry.new_value || '—'}`;
        return `<div class="hd-attachment">
                            <span>${escapeHtml(entryText)}</span>
                            <span class="hd-comment-time">${escapeHtml(formatTimeAgo(entry.created_at))}</span>
                        </div>`;
    }

    function renderDetail(ticket) {
        if (!drawerContent) return;
        stopWorkTimer();
        const now = Date.now();
        const sla = slaInfo(ticket, now);
        const comments = Array.isArray(ticket.comments) ? ticket.comments : [];
        const attachments = Array.isArray(ticket.attachments) ? ticket.attachments : [];
        const history = Array.isArray(ticket.history) ? ticket.history : null;
        const helpers = Array.isArray(ticket.helpers) ? ticket.helpers : null;
        const caps = ticket.capabilities && typeof ticket.capabilities === 'object' ? ticket.capabilities : null;
        const timeInfo = ticket.time && typeof ticket.time === 'object' ? ticket.time : null;
        const isAssignedToSelf = !!self && ticket.assigned_to === self;
        const canComment = caps ? !!caps.comment : canWrite;
        const canInternal = caps ? !!caps.write : canWrite;
        const canAssignHelpers = !!(caps && caps.assign);

        const hasWorkTime = !!timeInfo || typeof ticket.work_started_at === 'string' || typeof ticket.handling_ms === 'number';
        const workElapsed = Number((timeInfo && timeInfo.elapsed_ms) ?? ticket.handling_ms ?? 0) || 0;
        const liveWork = !!timeInfo && !!ticket.work_started_at && ticket.status === 'in_progress';

        const statusOptions = ['open', 'in_progress', 'resolved', 'closed'].map((value) =>
            `<option value="${value}"${ticket.status === value ? ' selected' : ''}>${escapeHtml(statusLabel(value))}</option>`).join('');
        const priorityOptions = ['low', 'medium', 'high', 'critical'].map((value) =>
            `<option value="${value}"${ticket.priority === value ? ' selected' : ''}>${escapeHtml(priorityLabel(value))}</option>`).join('');
        const categoryOptions = ['general', 'hardware', 'software', 'network', 'access', 'other'].map((value) =>
            `<option value="${value}"${ticket.category === value ? ' selected' : ''}>${escapeHtml(categoryLabel(value))}</option>`).join('');

        const commentsHtml = comments.length
            ? comments.map((comment) => renderCommentHtml(comment, ticket)).join('')
            : `<p class="hd-muted hd-comments-empty">${escapeHtml(t('tickets.chat_empty', 'No messages yet'))}</p>`;

        const attachmentsHtml = attachments.length
            ? attachments.map((att) => `<div class="hd-attachment">
                    <span>
                        <span class="hd-comment-author">${escapeHtml(att.filename || '—')}</span>
                        <span class="hd-muted"> · ${escapeHtml(formatSize(att.size_bytes))}${att.mimetype ? ` · ${escapeHtml(att.mimetype)}` : ''}${att.uploaded_by ? ` · ${escapeHtml(att.uploaded_by)}` : ''}</span>
                    </span>
                    ${att.public_id ? `<a class="hd-link" href="/api/tickets/attachments/${encodeURIComponent(att.public_id)}/download">${escapeHtml(t('helpdesk.download_attachment', 'Download'))}</a>` : ''}
                </div>`).join('')
            : `<p class="hd-muted">${escapeHtml(t('tickets.no_attachments') || 'No attachments')}</p>`;

        const historyHtml = history && history.length
            ? `<div class="hd-detail-section">
                <details>
                    <summary class="hd-card-title">${escapeHtml(t('helpdesk.activity', 'Activity'))}</summary>
                    <div class="hd-comments" id="hd-ticket-history">
                        ${history.slice(0, 15).map(renderHistoryEntry).join('')}
                    </div>
                </details>
            </div>` : '';

        const helpersHtml = helpers !== null ? `<div class="hd-prop">
                    <label>${escapeHtml(t('helpdesk.helpers', 'Helpers'))}</label>
                    <div class="hd-comment-badges" style="flex-wrap:wrap">
                        ${helpers.length
                            ? helpers.map((name) => `<span class="hd-badge">${escapeHtml(name)}${canAssignHelpers ? `<button type="button" class="btn-icon" data-hd-action="remove-helper" data-username="${escapeHtml(name)}" title="${escapeHtml(t('helpdesk.remove_helper', 'Remove helper'))}" aria-label="${escapeHtml(t('helpdesk.remove_helper', 'Remove helper'))}"><span class="material-icons" aria-hidden="true" style="font-size:14px">close</span></button>` : ''}</span>`).join('')
                            : `<span class="hd-muted">${escapeHtml(t('helpdesk.no_helpers', 'No helpers yet'))}</span>`}
                        ${canAssignHelpers ? `<button type="button" class="btn btn-secondary btn-sm" data-hd-action="toggle-helper-picker">${escapeHtml(t('helpdesk.add_helper', 'Add helper'))}</button>` : ''}
                    </div>
                    ${canAssignHelpers ? `<div class="hd-upload-row" id="hd-helper-picker" hidden>
                        <select class="form-input form-input-sm" id="hd-helper-select" aria-label="${escapeHtml(t('helpdesk.add_helper', 'Add helper'))}"></select>
                        <button type="button" class="btn btn-primary btn-sm" data-hd-action="add-helper">${escapeHtml(t('helpdesk.add_helper', 'Add helper'))}</button>
                    </div>
                    ${canAssignHelpers ? `<span class="hd-hint">${escapeHtml(t('helpdesk.assignee_writers_only', 'Only operators with helpdesk write access can be assigned'))}</span>` : ''}` : ''}
                </div>` : '';

        const verificationHtml = typeof ticket.verification === 'string' ? `<div class="hd-prop">
                    <label for="hd-prop-verification">${escapeHtml(t('helpdesk.verification', 'Verification'))}</label>
                    <select class="form-input" id="hd-prop-verification"${canWrite ? '' : ' disabled'}>
                        <option value="unverified"${ticket.verification === 'unverified' ? ' selected' : ''}>${escapeHtml(t('helpdesk.verification_unverified', 'Unverified'))}</option>
                        <option value="confirmed"${ticket.verification === 'confirmed' ? ' selected' : ''}>${escapeHtml(t('helpdesk.verification_confirmed', 'Problem confirmed fixed'))}</option>
                        <option value="not_reproduced"${ticket.verification === 'not_reproduced' ? ' selected' : ''}>${escapeHtml(t('helpdesk.verification_not_reproduced', 'Could not reproduce'))}</option>
                    </select>
                    ${ticket.verified_by ? `<span class="hd-hint">${escapeHtml(t('helpdesk.verified_by', 'Verified by'))}: ${escapeHtml(ticket.verified_by)} · ${escapeHtml(formatDate(ticket.verified_at))}</span>` : ''}
                </div>` : '';

        const workflowButtons = [];
        if (caps) {
            if (caps.start && ticket.lead !== self) {
                workflowButtons.push(`<button type="button" class="btn btn-secondary btn-sm" data-hd-action="start-work">${escapeHtml(t('helpdesk.start_work', 'Start work'))}</button>`);
            }
            if (caps.finish) {
                workflowButtons.push(`<button type="button" class="btn btn-secondary btn-sm" data-hd-action="finish-work">${escapeHtml(t('helpdesk.finish_work', 'Finish work'))}</button>`);
            }
            if (caps.status && (ticket.status === 'resolved' || ticket.status === 'closed')) {
                workflowButtons.push(`<button type="button" class="btn btn-secondary btn-sm" data-hd-action="reopen-ticket">${escapeHtml(t('helpdesk.reopen', 'Reopen'))}</button>`);
            }
        }

        drawerContent.innerHTML = `
            <div class="hd-drawer-head">
                <div>
                    <div class="hd-drawer-head-meta">
                        <span class="hd-ticket-sub">#${ticket.id}</span>
                        <span class="hd-badge ${escapeHtml(ticket.status)}">${escapeHtml(statusLabel(ticket.status))}</span>
                        <span class="hd-badge priority-${escapeHtml(ticket.priority)}">${escapeHtml(priorityLabel(ticket.priority))}</span>
                        ${sla ? `<span class="hd-sla${sla.overdue ? ' is-overdue' : ''}">${escapeHtml(sla.text)}</span>` : ''}
                    </div>
                    <h2 id="hd-drawer-title">${escapeHtml(ticket.title)}</h2>
                </div>
                <button type="button" class="btn-icon" data-hd-action="close" aria-label="${escapeHtml(t('actions.close') || 'Close')}">
                    <span class="material-icons" aria-hidden="true">close</span>
                </button>
            </div>

            <div class="hd-props">
                <div class="hd-prop">
                    <label for="hd-prop-status">${escapeHtml(t('tickets.status'))}</label>
                    <select class="form-input" id="hd-prop-status"${canWrite ? '' : ' disabled'}>${statusOptions}</select>
                </div>
                <div class="hd-prop">
                    <label for="hd-prop-priority">${escapeHtml(t('tickets.priority'))}</label>
                    <select class="form-input" id="hd-prop-priority"${canWrite ? '' : ' disabled'}>${priorityOptions}</select>
                </div>
                <div class="hd-prop">
                    <label for="hd-prop-category">${escapeHtml(t('tickets.category'))}</label>
                    <select class="form-input" id="hd-prop-category"${canWrite ? '' : ' disabled'}>${categoryOptions}</select>
                </div>
                <div class="hd-prop">
                    <label for="hd-prop-assignee">${escapeHtml(t('tickets.assigned_to'))}</label>
                    <input type="text" class="form-input" id="hd-prop-assignee" value="${escapeHtml(ticket.assigned_to || '')}" placeholder="${escapeHtml(t('helpdesk.assignee_placeholder') || 'Username')}"${canWrite ? '' : ' disabled'}>
                </div>
                ${typeof ticket.lead === 'string' ? `<div class="hd-prop">
                    <label>${escapeHtml(t('helpdesk.lead', 'Lead'))}</label>
                    <span class="hd-muted">${escapeHtml(ticket.lead || '—')}</span>
                </div>` : ''}
                ${helpersHtml}
                ${verificationHtml}
                ${hasWorkTime ? `<div class="hd-prop">
                    <label>${escapeHtml(t('helpdesk.work_time', 'Work time'))}</label>
                    <span class="hd-muted" id="hd-work-time"${liveWork ? ` data-live="1" data-elapsed="${workElapsed}" data-server-now="${escapeHtml(timeInfo && timeInfo.server_now ? timeInfo.server_now : '')}"` : ''}>${escapeHtml(formatWorkTime(workElapsed))}</span>
                </div>` : ''}
                ${(typeof ticket.company_name === 'string' || typeof ticket.company_guid === 'string') ? `<div class="hd-prop">
                    <label>${escapeHtml(t('users.company', 'Company'))}</label>
                    <span class="hd-muted">${escapeHtml(ticket.company_name || ticket.company_guid || '—')}</span>
                </div>` : ''}
                ${typeof ticket.reporter_name === 'string' ? `<div class="hd-prop">
                    <label>${escapeHtml(t('helpdesk.reporter', 'Reporter'))}</label>
                    <span class="hd-muted">${escapeHtml(ticket.reporter_name || '—')}</span>
                </div>` : ''}
                ${(typeof ticket.preferred_from === 'string' || typeof ticket.preferred_to === 'string') ? `<div class="hd-prop">
                    <label>${escapeHtml(t('helpdesk.preferred_window', 'Preferred help time'))}</label>
                    <span class="hd-muted">${escapeHtml(formatPreferredWindow(ticket.preferred_from, ticket.preferred_to))}</span>
                </div>` : ''}
                <div class="hd-prop">
                    <label>${escapeHtml(t('tickets.created_by'))}</label>
                    <span class="hd-muted">${escapeHtml(ticket.created_by || '—')} · ${escapeHtml(formatDate(ticket.created_at))}</span>
                </div>
                <div class="hd-prop">
                    <label>${escapeHtml(t('tickets.sla_due'))}</label>
                    <span class="hd-muted">${escapeHtml(ticket.sla_due_at ? formatDate(ticket.sla_due_at) : '—')}</span>
                </div>
                <div class="hd-prop">
                    <label>${escapeHtml(t('tickets.device'))}</label>
                    <span class="hd-muted">${escapeHtml(ticket.device_id || '—')}</span>
                </div>
                <div class="hd-prop">
                    <label>${escapeHtml(t('helpdesk.updated') || 'Updated')}</label>
                    <span class="hd-muted">${escapeHtml(formatDate(ticket.updated_at))}</span>
                </div>
            </div>

            <div class="hd-detail-section">
                <h4>${escapeHtml(t('tickets.description'))}</h4>
                <div class="hd-description-box">${escapeHtml(ticket.description || '—')}</div>
            </div>

            ${historyHtml}

            <div class="hd-detail-section">
                <h4>${escapeHtml(t('tickets.attachments'))}</h4>
                <div class="hd-attachments" id="hd-attachments">${attachmentsHtml}</div>
                ${canWrite ? `<div class="hd-upload-row">
                    <input type="file" id="hd-attachment-input" aria-label="${escapeHtml(t('tickets.upload_attachment') || 'Upload attachment')}">
                    <span class="hd-hint" id="hd-attachment-status"></span>
                </div>` : ''}
            </div>

            <div class="hd-detail-section">
                <h4>${escapeHtml(t('tickets.comments'))} <span class="hd-chat-status${state.wsConnected ? ' is-live' : ''}" id="hd-chat-status">${escapeHtml(state.wsConnected ? '· ' + t('tickets.chat_live', 'Live updates') : '· ' + t('tickets.chat_polling', 'Updates refresh automatically'))}</span></h4>
                ${ticket.status === 'closed' ? `<div class="hd-chat-readonly">${escapeHtml(t('tickets.chat_closed_notice', 'This ticket is closed. The conversation is read-only.'))}</div>`
                    : ticket.status === 'resolved' ? `<div class="hd-chat-readonly">${escapeHtml(t('tickets.chat_resolved_notice', 'This ticket is resolved. Replies are disabled until it is reopened.'))}</div>`
                    : (!canComment ? `<div class="hd-chat-readonly">${escapeHtml(t('tickets.chat_reply_hint', 'Replies are visible to the customer.'))}</div>` : '')}
                <div class="hd-comments" id="hd-ticket-comments">${commentsHtml}</div>
                ${canComment ? `<div class="hd-comment-form">
                    <label class="sr-only" for="hd-comment-body">${escapeHtml(t('tickets.add_comment'))}</label>
                    <textarea id="hd-comment-body" class="form-input" maxlength="2000" placeholder="${escapeHtml(t('tickets.comment_placeholder') || 'Write a comment...')}"></textarea>
                    <div class="hd-comment-actions">
                        ${canInternal ? `<label class="hd-check">
                            <input type="checkbox" id="hd-comment-internal">
                            <span>${escapeHtml(t('tickets.internal_note') || 'Internal note')}</span>
                        </label>` : '<span></span>'}
                        <button type="button" class="btn btn-primary btn-sm" data-hd-action="add-comment">${escapeHtml(t('tickets.add_comment') || 'Add comment')}</button>
                    </div>
                </div>` : ''}
            </div>

            ${(canWrite || workflowButtons.length) ? `<div class="hd-drawer-actions">
                <div class="hd-drawer-actions-group">
                    ${canWrite ? `<button type="button" class="btn btn-secondary btn-sm" data-hd-action="delete-ticket">${escapeHtml(t('tickets.delete') || 'Delete')}</button>` : ''}
                </div>
                <div class="hd-drawer-actions-group">
                    ${workflowButtons.join('')}
                    ${canWrite && !isAssignedToSelf ? `<button type="button" class="btn btn-secondary btn-sm" data-hd-action="assign-me">${escapeHtml(t('tickets.assign_to_me') || 'Assign to me')}</button>` : ''}
                    ${canWrite ? `<button type="button" class="btn btn-primary btn-sm" data-hd-action="save-ticket">${escapeHtml(t('common.save') || 'Save')}</button>` : ''}
                </div>
            </div>` : ''}
        `;
        startWorkTimer();
    }

    async function refreshAfterChange(ticketId) {
        state.operators = null;
        await loadTickets();
        if (ticketId && state.currentTicket && state.currentTicket.id === Number(ticketId)) {
            await openDetail(ticketId);
        }
    }

    async function saveTicket() {
        const current = state.currentTicket;
        if (!current) return;
        const payload = {
            status: document.getElementById('hd-prop-status')?.value,
            priority: document.getElementById('hd-prop-priority')?.value,
            category: document.getElementById('hd-prop-category')?.value,
            assigned_to: (document.getElementById('hd-prop-assignee')?.value || '').trim() || null
        };
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}`, {
                method: 'PATCH',
                body: JSON.stringify(payload)
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function assignToMe() {
        const current = state.currentTicket;
        if (!current || !self) return;
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}`, {
                method: 'PATCH',
                body: JSON.stringify({ assigned_to: self })
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function startWork() {
        const current = state.currentTicket;
        if (!current) return;
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}/start`, {
                method: 'POST',
                body: JSON.stringify({})
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            if (err.status === 409) {
                await openDetail(current.id);
                showDrawerAlert(t('helpdesk.workflow_conflict', 'Another operator already leads this ticket'));
            } else {
                showToast(err.message, 'error');
            }
        }
    }

    async function finishWork() {
        const current = state.currentTicket;
        if (!current) return;
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}`, {
                method: 'PATCH',
                body: JSON.stringify({ status: 'resolved' })
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function reopenTicket() {
        const current = state.currentTicket;
        if (!current) return;
        const target = current.lead ? 'in_progress' : 'open';
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}`, {
                method: 'PATCH',
                body: JSON.stringify({ status: target })
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function setVerification(value) {
        const current = state.currentTicket;
        if (!current) return;
        const previous = current.verification || 'unverified';
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}`, {
                method: 'PATCH',
                body: JSON.stringify({ verification: value })
            });
            await refreshAfterChange(current.id);
        } catch (err) {
            const select = document.getElementById('hd-prop-verification');
            if (select) select.value = previous;
            showToast(err.message, 'error');
        }
    }

    async function loadOperators() {
        if (Array.isArray(state.operators)) return state.operators;
        const result = await apiFetch('/api/tickets/operators');
        state.operators = Array.isArray(result.operators) ? result.operators : [];
        return state.operators;
    }

    async function toggleHelperPicker() {
        const picker = document.getElementById('hd-helper-picker');
        const select = document.getElementById('hd-helper-select');
        if (!picker || !select) return;
        if (!picker.hidden) { picker.hidden = true; return; }
        try {
            const current = state.currentTicket || {};
            const helpers = Array.isArray(current.helpers) ? current.helpers : [];
            const exclude = new Set([current.lead, ...helpers].filter(Boolean));
            const operators = await loadOperators();
            const names = operators.map((op) => op && op.username).filter((name) => name && !exclude.has(name));
            select.innerHTML = names.length
                ? names.map((name) => `<option value="${escapeHtml(name)}">${escapeHtml(name)}</option>`).join('')
                : `<option value="">—</option>`;
            picker.hidden = false;
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function addHelper() {
        const current = state.currentTicket;
        const select = document.getElementById('hd-helper-select');
        const username = select ? select.value : '';
        if (!current || !username) return;
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}/helpers`, {
                method: 'POST',
                body: JSON.stringify({ username })
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function removeHelper(username) {
        const current = state.currentTicket;
        if (!current || !username) return;
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}/helpers`, {
                method: 'POST',
                body: JSON.stringify({ username, remove: true })
            });
            showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function deleteCurrentTicket() {
        const current = state.currentTicket;
        if (!current) return;
        const message = (t('tickets.delete_confirm') || 'Delete ticket #{id}?').replace('{id}', String(current.id));
        if (!window.confirm(message)) return;
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}`, { method: 'DELETE' });
            showToast(t('tickets.delete_success') || 'Ticket deleted', 'success');
            closeDrawer();
            await loadTickets();
        } catch (err) {
            showToast(err.message, 'error');
        }
    }

    async function addComment() {
        const current = state.currentTicket;
        if (!current) return;
        const textarea = document.getElementById('hd-comment-body');
        const internal = document.getElementById('hd-comment-internal');
        const body = textarea ? textarea.value.trim() : '';
        if (!body) {
            showToast(t('tickets.chat_message_required', 'Write a message first.'), 'error');
            return;
        }
        try {
            await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}/comments`, {
                method: 'POST',
                body: JSON.stringify({ body, is_internal: !!(internal && internal.checked) })
            });
            showToast(t('tickets.chat_sent', 'Message sent'), 'success');
            await refreshAfterChange(current.id);
        } catch (err) {
            if (err.status === 409) {
                await refreshCurrentDetail(true);
            }
            if (err.status === 429) {
                showToast(t('tickets.chat_rate_limited', 'You are sending messages too fast. Please wait a moment.'), 'error');
                return;
            }
            showToast(err.message || t('tickets.chat_send_failed', 'Could not send the message.'), 'error');
        }
    }

    async function uploadAttachment(input) {
        const current = state.currentTicket;
        const file = input && input.files && input.files[0];
        if (!current || !file) return;
        const status = document.getElementById('hd-attachment-status');
        if (file.size > 25 * 1024 * 1024) {
            showToast(t('errors.file_too_large', 'File is too large'), 'error');
            input.value = '';
            return;
        }
        if (status) status.textContent = t('common.loading');
        const reader = new FileReader();
        reader.onload = async () => {
            try {
                const dataUrl = String(reader.result || '');
                const base64 = dataUrl.includes(',') ? dataUrl.slice(dataUrl.indexOf(',') + 1) : dataUrl;
                await apiFetch(`/api/tickets/${encodeURIComponent(current.id)}/attachments`, {
                    method: 'POST',
                    body: JSON.stringify({ filename: file.name, mimetype: file.type || 'application/octet-stream', data: base64 })
                });
                showToast(t('tickets.updated_success') || 'Ticket updated', 'success');
                await refreshAfterChange(current.id);
            } catch (err) {
                showToast(err.message, 'error');
                if (status) status.textContent = '';
            }
        };
        reader.onerror = () => {
            showToast(t('errors.file_read_failed', 'Could not read the file'), 'error');
            if (status) status.textContent = '';
        };
        reader.readAsDataURL(file);
    }

    /* ---------- create modal ---------- */

    const SLA_HOURS = { low: 72, medium: 24, high: 8, critical: 4 };

    function updateCreateSla() {
        const checked = document.querySelector('input[name="hd-priority"]:checked');
        const priority = checked ? checked.value : 'medium';
        const hours = SLA_HOURS[priority] || SLA_HOURS.medium;
        const el = document.getElementById('hd-create-sla');
        if (el) {
            el.textContent = t('helpdesk.create_sla_preview', 'First response target: {hours} hours from creation.')
                .replace('{hours}', String(hours));
        }
    }

    function openCreateModal() {
        if (!createModal) return;
        const form = document.getElementById('hd-create-form');
        if (form) form.reset();
        const errorBox = document.getElementById('hd-create-error');
        if (errorBox) { errorBox.hidden = true; errorBox.textContent = ''; }
        const counter = document.getElementById('hd-create-desc-count');
        if (counter) counter.textContent = '0';
        const medium = document.querySelector('input[name="hd-priority"][value="medium"]');
        if (medium) medium.checked = true;
        updateCreateSla();
        createModal.hidden = false;
        const title = document.getElementById('hd-create-ticket-title');
        if (title) title.focus();
    }

    function closeCreateModal() {
        if (createModal) createModal.hidden = true;
        const url = new URL(window.location.href);
        if (url.searchParams.has('new')) {
            url.searchParams.delete('new');
            window.history.replaceState({}, '', url.toString());
        }
    }

    async function submitCreate(event) {
        event.preventDefault();
        const errorBox = document.getElementById('hd-create-error');
        const submit = document.getElementById('hd-create-submit');
        const title = (document.getElementById('hd-create-ticket-title')?.value || '').trim();
        const description = (document.getElementById('hd-create-description')?.value || '').trim();
        const checked = document.querySelector('input[name="hd-priority"]:checked');
        const payload = {
            title,
            description,
            priority: checked ? checked.value : 'medium',
            category: document.getElementById('hd-create-category')?.value || 'general',
            assigned_to: (document.getElementById('hd-create-assignee')?.value || '').trim() || undefined,
            device_id: (document.getElementById('hd-create-device')?.value || '').trim() || undefined
        };
        if (errorBox) { errorBox.hidden = true; errorBox.textContent = ''; }
        if (!title) {
            if (errorBox) { errorBox.textContent = t('tickets.title_required') || 'Title is required'; errorBox.hidden = false; }
            return;
        }
        if (!description) {
            if (errorBox) { errorBox.textContent = t('helpdesk.description_required', 'Description is required'); errorBox.hidden = false; }
            return;
        }
        if (submit) submit.disabled = true;
        try {
            const result = await apiFetch('/api/tickets', { method: 'POST', body: JSON.stringify(payload) });
            const created = result.ticket || result;
            closeCreateModal();
            showToast(t('tickets.created_success') || 'Ticket created', 'success');
            await loadTickets();
            if (created && created.id) await openDetail(created.id);
        } catch (err) {
            if (errorBox) { errorBox.textContent = err.message; errorBox.hidden = false; }
        } finally {
            if (submit) submit.disabled = false;
        }
    }

    /* ---------- realtime ticket chat ---------- */

    function handleTicketChatFrame(frame) {
        if (!frame || frame.type !== 'ticket_chat' || !frame.message) return;
        if (frame.message.is_internal && (window.BetterDesk && window.BetterDesk.user && window.BetterDesk.user.role === 'viewer')) return;
        const ticketId = frame.ticket_id;
        if (!ticketId) return;
        const ownMessage = !!self && frame.message.author === self;
        const current = state.currentTicket;
        const drawerOpen = drawer && !drawer.hidden && document.visibilityState !== 'hidden';
        if (current && Number(current.id) === Number(ticketId)) {
            const comments = Array.isArray(current.comments) ? current.comments.slice() : [];
            const key = frame.message.public_id || ('id:' + frame.message.id);
            if (comments.some((comment) => (comment.public_id || ('id:' + comment.id)) === key)) return;
            comments.push(frame.message);
            current.comments = comments;
            if (frame.message.created_at) current.updated_at = frame.message.created_at;
            if (drawerOpen) {
                const host = document.getElementById('hd-ticket-comments');
                if (host) {
                    const empty = host.querySelector('.hd-comments-empty');
                    if (empty) empty.remove();
                    host.insertAdjacentHTML('beforeend', renderCommentHtml(frame.message, current));
                    host.scrollTop = host.scrollHeight;
                    const history = Array.isArray(current.history) ? current.history : null;
                    if (history) {
                        history.push({
                            actor: frame.message.author || '',
                            field: frame.message.is_internal ? 'internal_note' : 'message',
                            old_value: '',
                            new_value: frame.message.public_id || '',
                            created_at: frame.message.created_at || new Date().toISOString(),
                        });
                        const historyHost = document.getElementById('hd-ticket-history');
                        if (historyHost) {
                            historyHost.insertAdjacentHTML('beforeend', renderHistoryEntry(history[history.length - 1]));
                        }
                    }
                } else {
                    renderDetail(current);
                }
                markTicketSeen(current);
            } else if (!ownMessage) {
                state.unread[String(ticketId)] = true;
                updateRowUnread(ticketId, true);
                if (document.hidden && !document.title.startsWith('New message · ')) {
                    document.title = 'New message · ' + document.title;
                }
            }
            return;
        }
        if (ownMessage) return;
        state.unread[String(ticketId)] = true;
        const existing = state.tickets.find((ticket) => Number(ticket.id) === Number(ticketId));
        if (existing) {
            existing.updated_at = frame.message.created_at || existing.updated_at;
            updateRowUnread(ticketId, true);
        } else {
            loadTickets().catch(() => {});
        }
    }

    function scheduleTicketChatReconnect() {
        if (state.wsTimer) return;
        state.wsTimer = window.setTimeout(() => {
            state.wsTimer = null;
            connectTicketChat();
        }, state.wsRetry);
        state.wsRetry = Math.min(state.wsRetry * 2, 15000);
    }

    function ensureTicketChatPolling() {
        if (state.pollTimer) return;
        state.pollTimer = window.setInterval(() => {
            state.pollTick += 1;
            if (state.wsConnected) return;
            if (state.currentTicket && drawer && !drawer.hidden && document.visibilityState !== 'hidden') {
                refreshCurrentDetail(true);
            }
            if (state.pollTick % 3 === 0) loadTickets().catch(() => {});
        }, 5000);
    }

    function connectTicketChat() {
        if (typeof WebSocket !== 'function') {
            setChatStatus('polling');
            ensureTicketChatPolling();
            return;
        }
        const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        let socket;
        try {
            socket = new WebSocket(`${proto}//${window.location.host}/ws/ticket-chat`);
        } catch (_) {
            setChatStatus('polling');
            scheduleTicketChatReconnect();
            ensureTicketChatPolling();
            return;
        }
        state.ws = socket;
        socket.onopen = () => {
            state.wsConnected = true;
            state.wsRetry = 1000;
            setChatStatus('live');
            if (state.wsOpenedOnce) {
                loadTickets().catch(() => {});
                if (state.currentTicket) refreshCurrentDetail(true);
            }
            state.wsOpenedOnce = true;
        };
        socket.onmessage = (event) => {
            let frame;
            try { frame = JSON.parse(event.data); } catch (_) { return; }
            handleTicketChatFrame(frame);
        };
        socket.onclose = () => {
            state.wsConnected = false;
            setChatStatus('polling');
            scheduleTicketChatReconnect();
            ensureTicketChatPolling();
        };
        socket.onerror = () => {
            try { if (socket) socket.close(); } catch (_) { /* already closing */ }
        };
    }

    document.addEventListener('visibilitychange', () => {
        if (document.hidden) return;
        clearTitleUnread();
        if (state.currentTicket && drawer && !drawer.hidden) {
            markTicketSeen(state.currentTicket);
            if (!state.wsConnected) refreshCurrentDetail(true);
        }
    });
    window.addEventListener('focus', () => {
        if (state.currentTicket && drawer && !drawer.hidden) markTicketSeen(state.currentTicket);
    });

    /* ---------- events ---------- */

    if (tbody) {
        tbody.addEventListener('click', (event) => {
            const trigger = event.target.closest('[data-open-ticket]');
            if (trigger) {
                event.preventDefault();
                openDetail(trigger.dataset.openTicket);
                return;
            }
            const row = event.target.closest('tr[data-id]');
            if (row) openDetail(row.dataset.id);
        });
    }

    document.querySelectorAll('.hd-sort').forEach((btn) => {
        btn.addEventListener('click', () => {
            const key = btn.dataset.sort;
            if (state.sortKey === key) {
                state.sortDir = state.sortDir === 'asc' ? 'desc' : 'asc';
            } else {
                state.sortKey = key;
                state.sortDir = key === 'updated_at' ? 'desc' : 'asc';
            }
            state.page = 1;
            renderSortIndicators();
            renderRows();
        });
    });

    let searchTimer = null;
    searchInput?.addEventListener('input', () => {
        clearTimeout(searchTimer);
        searchTimer = setTimeout(() => {
            state.search = searchInput.value.trim().toLowerCase();
            state.page = 1;
            renderRows();
        }, 180);
    });
    priorityFilter?.addEventListener('change', () => {
        state.priority = priorityFilter.value;
        state.page = 1;
        renderRows();
    });
    categoryFilter?.addEventListener('change', () => {
        state.category = categoryFilter.value;
        state.page = 1;
        renderRows();
    });
    clearFiltersBtn?.addEventListener('click', () => {
        state.search = '';
        state.priority = '';
        state.category = '';
        state.page = 1;
        if (searchInput) searchInput.value = '';
        if (priorityFilter) priorityFilter.value = '';
        if (categoryFilter) categoryFilter.value = '';
        renderRows();
    });
    pageSizeSelect?.addEventListener('change', () => {
        state.pageSize = Number(pageSizeSelect.value) || 10;
        state.page = 1;
        renderRows();
    });
    prevBtn?.addEventListener('click', () => {
        if (state.page > 1) { state.page -= 1; renderRows(); }
    });
    nextBtn?.addEventListener('click', () => {
        state.page += 1;
        renderRows();
    });

    drawerOverlay?.addEventListener('click', closeDrawer);
    document.addEventListener('keydown', (event) => {
        if (event.key === 'Escape') {
            if (drawer && !drawer.hidden) closeDrawer();
            else if (createModal && !createModal.hidden) closeCreateModal();
        }
    });

    if (drawerContent) {
        drawerContent.addEventListener('click', (event) => {
            const actionEl = event.target.closest('[data-hd-action]');
            if (!actionEl) return;
            switch (actionEl.dataset.hdAction) {
                case 'close': closeDrawer(); break;
                case 'save-ticket': saveTicket(); break;
                case 'assign-me': assignToMe(); break;
                case 'delete-ticket': deleteCurrentTicket(); break;
                case 'add-comment': addComment(); break;
                case 'start-work': startWork(); break;
                case 'finish-work': finishWork(); break;
                case 'reopen-ticket': reopenTicket(); break;
                case 'toggle-helper-picker': toggleHelperPicker(); break;
                case 'add-helper': addHelper(); break;
                case 'remove-helper': removeHelper(actionEl.dataset.username); break;
                default: break;
            }
        });
        drawerContent.addEventListener('change', (event) => {
            if (event.target && event.target.id === 'hd-attachment-input') uploadAttachment(event.target);
            else if (event.target && event.target.id === 'hd-prop-verification') setVerification(event.target.value);
        });
    }

    document.getElementById('hd-new-ticket')?.addEventListener('click', openCreateModal);
    document.getElementById('hd-create-close')?.addEventListener('click', closeCreateModal);
    document.getElementById('hd-create-cancel')?.addEventListener('click', closeCreateModal);
    document.getElementById('hd-create-form')?.addEventListener('submit', submitCreate);
    document.getElementById('hd-create-description')?.addEventListener('input', (event) => {
        const counter = document.getElementById('hd-create-desc-count');
        if (counter) counter.textContent = String((event.target.value || '').length);
    });
    document.querySelectorAll('input[name="hd-priority"]').forEach((radio) => {
        radio.addEventListener('change', updateCreateSla);
    });
    createModal?.addEventListener('click', (event) => {
        if (event.target === createModal) closeCreateModal();
    });

    /* ---------- init ---------- */

    renderSortIndicators();
    connectTicketChat();
    (async function init() {
        await loadTickets();
        const params = new URLSearchParams(window.location.search);
        const ticketParam = params.get('ticket');
        if (ticketParam && /^\d+$/.test(ticketParam)) {
            openDetail(ticketParam);
        } else if (params.get('new') === '1' && canWrite) {
            openCreateModal();
        }
    })();
})();
