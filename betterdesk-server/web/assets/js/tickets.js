/* BetterDesk Go console — tickets & help requests. */
(function () {
    'use strict';

    var page = document.getElementById('tickets-page');
    if (!page) return;

    var canWrite = page.getAttribute('data-can-write') === 'true';
    var self = page.getAttribute('data-self') || '';
    var state = {
        tickets: [], current: null, caps: null, timer: null,
        viewerRole: page.getAttribute('data-role') || '',
        comments: [], unread: {}, ws: null, wsConnected: false,
        wsRetry: 1000, wsOpenedOnce: false, pollTimer: null, pollTick: 0
    };

    var messages = {};
    try {
        var rawI18n = document.getElementById('tickets-i18n');
        if (rawI18n) messages = JSON.parse(rawI18n.textContent || '{}');
    } catch (e) { messages = {}; }

    function msg (key, fallback, params) {
        var translated = messages[key] || '';
        if (!translated && typeof window._ === 'function') {
            var fromGlobal = window._(key);
            if (fromGlobal && fromGlobal !== key) translated = fromGlobal;
        }
        var text = translated || fallback || key;
        if (params) {
            Object.keys(params).forEach(function (name) {
                text = text.split('{' + name + '}').join(String(params[name]));
            });
        }
        return text;
    }

    function storageGet (key) {
        try { return window.localStorage.getItem(key) || ''; } catch (e) { return ''; }
    }

    function storageSet (key, value) {
        try { window.localStorage.setItem(key, value); } catch (e) { /* ignore */ }
    }

    function seenKey (id) { return 'tickets_seen:' + (self || '') + ':' + id; }

    function isTicketUnread (ticket) {
        if (!ticket) return false;
        if (state.unread[String(ticket.id)]) return true;
        var seen = storageGet(seenKey(ticket.id));
        return !!seen && !!ticket.updated_at && String(ticket.updated_at) > seen;
    }

    function markTicketSeen (ticket) {
        if (!ticket) return;
        storageSet(seenKey(ticket.id), ticket.updated_at || new Date().toISOString());
        delete state.unread[String(ticket.id)];
        updateRowUnread(ticket.id, false);
        clearTitleUnread();
    }

    function clearTitleUnread () {
        if (document.title.indexOf('New message · ') === 0) {
            document.title = document.title.slice('New message · '.length);
        }
    }

    function updateRowUnread (id, unread) {
        var rows = document.querySelectorAll('#tickets-body tr');
        for (var i = 0; i < rows.length; i++) {
            var row = rows[i];
            if (!row.dataset || String(row.dataset.ticketId) !== String(id)) continue;
            row.classList.toggle('tickets-row-unread', !!unread);
            var primary = row.querySelector('.cell-primary');
            if (!primary) continue;
            var existing = primary.querySelector('.tickets-unread-badge');
            if (unread && !existing) {
                primary.appendChild(el('span', 'tickets-unread-badge', msg('tickets.chat_unread', 'New')));
            } else if (!unread && existing) {
                existing.remove();
            }
        }
    }

    function setTicketChatStatus (mode) {
        var node = document.getElementById('ticket-chat-status');
        if (!node) return;
        if (mode === 'live') {
            node.textContent = '· ' + msg('tickets.chat_live', 'Live updates');
            node.classList.add('is-live');
        } else {
            node.textContent = '· ' + msg('tickets.chat_polling', 'Updates refresh automatically');
            node.classList.remove('is-live');
        }
    }

    function csrf () {
        return (window.BetterDesk && window.BetterDesk.csrfToken) || '';
    }

    function api (path, options) {
        options = options || {};
        var headers = { 'Accept': 'application/json' };
        if (options.body) headers['Content-Type'] = 'application/json';
        if (options.method && options.method !== 'GET') headers['X-CSRF-Token'] = csrf();
        return fetch(path, {
            method: options.method || 'GET',
            credentials: 'same-origin',
            headers: headers,
            body: options.body ? JSON.stringify(options.body) : undefined
        }).then(function (response) {
            return response.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (!response.ok) {
                    var error = new Error((data && (data.error || data.message)) || ('HTTP ' + response.status));
                    error.status = response.status;
                    throw error;
                }
                return data;
            });
        });
    }

    function toast (message, kind) {
        var host = document.getElementById('toast-container');
        if (!host) return;
        var item = document.createElement('div');
        item.className = 'toast toast-' + (kind || 'info');
        item.setAttribute('role', 'status');
        item.textContent = message;
        item.style.cssText = 'padding:10px 14px;margin-top:8px;border-radius:8px;background:var(--bg-elevated,#222);border:1px solid var(--border-color,#333);color:var(--text-primary,#eee);box-shadow:0 8px 24px rgba(0,0,0,.25)';
        host.appendChild(item);
        window.setTimeout(function () { item.remove(); }, 3200);
    }

    function el (tag, className, content) {
        var node = document.createElement(tag);
        if (className) node.className = className;
        if (content !== undefined && content !== null) node.textContent = String(content);
        return node;
    }

    function formatDate (value) {
        if (!value) return '-';
        var date = new Date(value);
        return isNaN(date.getTime()) ? '-' : date.toLocaleString();
    }

    function emptyRow (colspan, message) {
        var row = el('tr');
        var cell = el('td', 'tickets-muted', message);
        cell.colSpan = colspan;
        cell.style.textAlign = 'center';
        cell.style.padding = '24px';
        row.appendChild(cell);
        return row;
    }

    function statusBadge (status) {
        var map = {
            open: 'no_signal', in_progress: 'no_signal', resolved: 'online', closed: 'offline',
            pending: 'no_signal', acknowledged: 'online', cancelled: 'offline'
        };
        var badge = el('span', 'status-badge ' + (map[status] || ''));
        badge.appendChild(el('span', 'status-dot'));
        badge.appendChild(document.createTextNode(statusLabel(status)));
        return badge;
    }

    function statusLabel (status) {
        return ({
            open: 'Open', in_progress: 'In Progress', resolved: 'Resolved', closed: 'Closed',
            pending: 'Pending', acknowledged: 'Accepted', cancelled: 'Cancelled'
        })[status] || status || '-';
    }

    function actionButton (icon, label, handler) {
        var button = el('button', 'btn-icon');
        button.type = 'button';
        button.title = label;
        button.setAttribute('aria-label', label);
        button.appendChild(el('span', 'material-icons', icon));
        button.addEventListener('click', handler);
        return button;
    }

    function openModal (id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = false;
        modal.classList.add('open');
        modal.classList.add('is-open');
    }

    function closeModal (id) {
        var modal = document.getElementById(id);
        if (!modal) return;
        modal.hidden = true;
        modal.classList.remove('open');
        modal.classList.remove('is-open');
    }

    /* ── Tickets tab ─────────────────────────────────────── */

    function loadStats () {
        var ids = {
            total: 'ticket-stat-total', open: 'ticket-stat-open', in_progress: 'ticket-stat-in-progress',
            resolved: 'ticket-stat-resolved', closed: 'ticket-stat-closed'
        };
        api('/api/panel/tickets/stats').then(function (stats) {
            Object.keys(ids).forEach(function (key) {
                var node = document.getElementById(ids[key]);
                if (node) node.textContent = String((stats && stats[key]) || 0);
            });
        }).catch(function () {
            Object.keys(ids).forEach(function (key) {
                var node = document.getElementById(ids[key]);
                if (node) node.textContent = '-';
            });
        });
    }

    function ticketFilters () {
        var params = new URLSearchParams();
        var search = document.getElementById('tickets-search');
        var status = document.getElementById('tickets-filter-status');
        var priority = document.getElementById('tickets-filter-priority');
        if (search && search.value.trim()) params.set('search', search.value.trim());
        if (status && status.value) params.set('status', status.value);
        if (priority && priority.value) params.set('priority', priority.value);
        var query = params.toString();
        return '/api/panel/tickets' + (query ? '?' + query : '');
    }

    function loadTickets () {
        var body = document.getElementById('tickets-body');
        if (!body) return;
        api(ticketFilters()).then(function (payload) {
            state.tickets = (payload && payload.tickets) || [];
            body.innerHTML = '';
            if (!state.tickets.length) {
                body.appendChild(emptyRow(8, 'No tickets found'));
                return;
            }
            state.tickets.forEach(function (ticket) {
                var row = el('tr');
                row.dataset.ticketId = String(ticket.id);
                var unread = isTicketUnread(ticket);
                if (unread) row.classList.add('tickets-row-unread');
                row.appendChild(el('td', null, '#' + ticket.id));
                var titleCell = el('td');
                var primary = el('div', 'cell-primary', ticket.title || '-');
                if (unread) primary.appendChild(el('span', 'tickets-unread-badge', msg('tickets.chat_unread', 'New')));
                titleCell.appendChild(primary);
                if (ticket.description) {
                    var summary = ticket.description.length > 90 ? ticket.description.slice(0, 90) + '…' : ticket.description;
                    titleCell.appendChild(el('div', 'cell-secondary', summary));
                }
                row.appendChild(titleCell);
                var statusCell = el('td');
                statusCell.appendChild(statusBadge(ticket.status));
                row.appendChild(statusCell);
                var priorityCell = el('td');
                priorityCell.appendChild(el('span', 'ticket-priority ticket-priority-' + (ticket.priority || 'medium'), ticket.priority || '-'));
                row.appendChild(priorityCell);
                row.appendChild(el('td', null, ticket.category || '-'));
                var assigneeCell = el('td');
                assigneeCell.appendChild(document.createTextNode(ticket.assigned_to || '-'));
                if (ticket.lead) {
                    var leadChip = el('span', 'tag');
                    leadChip.appendChild(el('span', 'material-icons', 'account_circle'));
                    leadChip.appendChild(el('span', 'tag-text', ticket.lead));
                    leadChip.title = msg('tickets.lead', 'Lead') + ': ' + ticket.lead;
                    assigneeCell.appendChild(document.createTextNode(' '));
                    assigneeCell.appendChild(leadChip);
                }
                row.appendChild(assigneeCell);
                row.appendChild(el('td', null, formatDate(ticket.created_at)));
                var actions = el('td', 'col-actions');
                actions.appendChild(actionButton('visibility', 'Open', function () { openDetail(ticket.id); }));
                row.appendChild(actions);
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(8, error.status === 403 ? 'No ticket permission.' : 'Ticket storage is unavailable.'));
        });
    }

    function openCreate () {
        ['ticket-create-title-input', 'ticket-create-description', 'ticket-create-device', 'ticket-create-assignee'].forEach(function (id) {
            var node = document.getElementById(id);
            if (node) node.value = '';
        });
        var priority = document.getElementById('ticket-create-priority');
        if (priority) priority.value = 'medium';
        var category = document.getElementById('ticket-create-category');
        if (category) category.value = 'general';
        var error = document.getElementById('ticket-create-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        openModal('ticket-create-modal');
        var input = document.getElementById('ticket-create-title-input');
        if (input) input.focus();
    }

    function submitCreate (event) {
        event.preventDefault();
        var error = document.getElementById('ticket-create-error');
        var submit = document.getElementById('ticket-create-submit');
        var title = document.getElementById('ticket-create-title-input').value.trim();
        if (!title) {
            if (error) { error.textContent = 'Title is required'; error.hidden = false; }
            return;
        }
        var device = document.getElementById('ticket-create-device').value.trim();
        var assignee = document.getElementById('ticket-create-assignee').value.trim();
        var body = {
            title: title,
            description: document.getElementById('ticket-create-description').value,
            priority: document.getElementById('ticket-create-priority').value,
            category: document.getElementById('ticket-create-category').value,
            device_id: device || null,
            assigned_to: assignee || null
        };
        if (error) { error.hidden = true; error.textContent = ''; }
        if (submit) submit.disabled = true;
        api('/api/panel/tickets', { method: 'POST', body: body }).then(function () {
            toast('Ticket created');
            closeModal('ticket-create-modal');
            loadStats();
            loadTickets();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not create ticket'; error.hidden = false; }
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    function openDetail (id) {
        api('/api/panel/tickets/' + id).then(function (payload) {
            renderDetail(payload, true);
            openModal('ticket-detail-modal');
            if (state.current) markTicketSeen(state.current);
        }).catch(function (err) {
            toast(err.message || 'Could not load ticket', 'error');
        });
    }

    function reloadDetail (options) {
        if (!state.current) return Promise.resolve();
        var silent = Boolean(options && options.silent);
        return api('/api/panel/tickets/' + state.current.id).then(function (payload) {
            renderDetail(payload, false);
        }).catch(function (err) {
            if (!silent) toast(err.message || 'Could not load ticket', 'error');
        });
    }

    function renderDetail (payload, viewing) {
        var ticket = (payload && payload.ticket) || null;
        stopWorkTimer();
        state.current = ticket;
        if (!ticket) return;
        state.comments = (payload.comments || []).slice();
        var caps = payload.capabilities || null;
        state.caps = caps;
        text('ticket-detail-id', '#' + ticket.id);
        text('ticket-detail-creator', ticket.created_by);
        text('ticket-detail-company', ticket.company_name || ticket.company_guid || '—');
        text('ticket-detail-reporter', ticket.reporter_name || '—');
        text('ticket-detail-lead', ticket.lead || '—');
        text('ticket-detail-preferred', formatPreferredWindow(ticket));
        text('ticket-detail-device', ticket.device_id);
        text('ticket-detail-sla', ticket.sla_due_at ? formatDate(ticket.sla_due_at) : '-');
        text('ticket-detail-created', formatDate(ticket.created_at));
        text('ticket-detail-updated', formatDate(ticket.updated_at));
        text('ticket-detail-subject', ticket.title || '-');
        var description = document.getElementById('ticket-detail-description');
        if (description) description.textContent = ticket.description || '';
        var status = document.getElementById('ticket-detail-status');
        if (status) status.value = ticket.status || 'open';
        var priority = document.getElementById('ticket-detail-priority');
        if (priority) priority.value = ticket.priority || 'medium';
        var category = document.getElementById('ticket-detail-category');
        if (category) category.value = ticket.category || 'general';
        var assignee = document.getElementById('ticket-detail-assignee');
        if (assignee) assignee.value = ticket.assigned_to || '';
        renderVerification(ticket, caps);
        renderHelpers(ticket, caps);
        renderWorkflowActions(ticket, caps);
        renderAttachments(payload.attachments || []);
        renderComments(state.comments);
        renderHistory(payload.history || []);
        var commentForm = document.getElementById('ticket-comment-form');
        if (commentForm) commentForm.hidden = caps ? !caps.comment : false;
        var notice = document.getElementById('ticket-chat-readonly');
        if (notice) {
            var noticeText = '';
            if (ticket.status === 'closed') noticeText = msg('tickets.chat_closed_notice', 'This ticket is closed. The conversation is read-only.');
            else if (ticket.status === 'resolved') noticeText = msg('tickets.chat_resolved_notice', 'This ticket is resolved. Replies are disabled until it is reopened.');
            notice.hidden = !noticeText;
            notice.textContent = noticeText;
        }
        if (viewing) markTicketSeen(ticket);
        var error = document.getElementById('ticket-detail-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        startWorkTimer(ticket, payload.time);
    }

    function renderVerification (ticket, caps) {
        var select = document.getElementById('ticket-detail-verification');
        if (select) {
            select.value = ticket.verification || 'unverified';
            select.disabled = caps ? !caps.write : !canWrite;
        }
        var hint = document.getElementById('ticket-detail-verified-hint');
        if (hint) {
            hint.textContent = ticket.verified_by
                ? msg('tickets.verified_by', 'Verified by') + ' ' + ticket.verified_by + ' · ' + formatDate(ticket.verified_at)
                : '';
        }
    }

    function renderHelpers (ticket, caps) {
        var host = document.getElementById('ticket-detail-helpers');
        if (!host) return;
        host.innerHTML = '';
        var helpers = ticket.helpers || [];
        if (!helpers.length) {
            host.appendChild(el('span', 'tickets-muted', msg('tickets.no_helpers', 'No helpers assigned')));
            return;
        }
        helpers.forEach(function (username) {
            var chip = el('span', 'tag');
            chip.appendChild(el('span', 'tag-text', username));
            if (caps && caps.assign) {
                chip.appendChild(actionButton('close', msg('tickets.remove_helper', 'Remove helper'), function () {
                    setHelper(username, true);
                }));
            }
            host.appendChild(chip);
        });
    }

    function renderWorkflowActions (ticket, caps) {
        var start = document.getElementById('ticket-btn-start');
        if (start) start.hidden = !(caps && caps.start);
        var finish = document.getElementById('ticket-btn-finish');
        if (finish) finish.hidden = !(caps && caps.finish);
        var reopen = document.getElementById('ticket-btn-reopen');
        if (reopen) {
            reopen.hidden = !(caps && caps.status && (ticket.status === 'resolved' || ticket.status === 'closed'));
        }
        var addHelper = document.getElementById('ticket-detail-add-helper');
        if (addHelper) addHelper.hidden = !(caps && caps.assign);
    }

    function renderHistory (history) {
        var block = document.getElementById('ticket-detail-activity');
        var list = document.getElementById('ticket-detail-history');
        if (!block || !list) return;
        list.innerHTML = '';
        var latest = history.slice(-15).reverse();
        block.hidden = !latest.length;
        block.open = false;
        latest.forEach(function (entry) {
            var item = el('li');
            var field = entry.field || '-';
            if (field === 'message' || field === 'internal_note') {
                item.appendChild(el('span', null, (entry.actor || '-') + ': ' + msg('tickets.history_' + field, field)));
            } else {
                item.appendChild(el('span', null,
                    (entry.actor || '-') + ': ' + msg('tickets.history_' + field, field) + ' ' +
                    (entry.old_value || '—') + ' → ' + (entry.new_value || '—')));
            }
            item.appendChild(el('span', 'tickets-muted', ' ' + formatDate(entry.created_at)));
            list.appendChild(item);
        });
    }

    function formatPreferredWindow (ticket) {
        var from = ticket.preferred_from ? new Date(ticket.preferred_from) : null;
        var to = ticket.preferred_to ? new Date(ticket.preferred_to) : null;
        if (from && isNaN(from.getTime())) from = null;
        if (to && isNaN(to.getTime())) to = null;
        if (!from && !to) return '—';
        if (from && to && typeof Intl !== 'undefined' && Intl.DateTimeFormat && Intl.DateTimeFormat.prototype.formatRange) {
            try {
                return new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).formatRange(from, to);
            } catch (e) { /* fall back to the plain listing below */ }
        }
        return (from ? from.toLocaleString() : '—') + ' → ' + (to ? to.toLocaleString() : '—');
    }

    function formatDuration (value) {
        var total = Math.max(0, Math.floor(Number(value) || 0));
        var hours = Math.floor(total / 3600000);
        var minutes = Math.floor(total / 60000) % 60;
        var seconds = Math.floor(total / 1000) % 60;
        return hours + 'h ' + minutes + 'm ' + seconds + 's';
    }

    function stopWorkTimer () {
        if (state.timer) {
            window.clearInterval(state.timer);
            state.timer = null;
        }
    }

    function startWorkTimer (ticket, time) {
        var node = document.getElementById('ticket-detail-work-time');
        if (!node) return;
        var elapsed = Number(time && time.elapsed_ms);
        if (isNaN(elapsed)) elapsed = Number(ticket.handling_ms) || 0;
        var live = Boolean(ticket.work_started_at) && ticket.status === 'in_progress';
        if (!live) {
            node.textContent = formatDuration(elapsed);
            return;
        }
        var base = elapsed;
        var anchor = time && time.server_now ? new Date(time.server_now).getTime() : Date.now();
        if (isNaN(anchor)) anchor = Date.now();
        var tick = function () {
            node.textContent = formatDuration(base + (Date.now() - anchor));
        };
        tick();
        state.timer = window.setInterval(tick, 1000);
    }

    function closeDetail () {
        stopWorkTimer();
        closeModal('ticket-detail-modal');
    }

    /* ── Workflow mutations ──────────────────────────────── */

    function patchTicket (body) {
        if (!state.current) return;
        api('/api/panel/tickets/' + state.current.id, { method: 'PATCH', body: body }).then(function () {
            loadStats();
            loadTickets();
            return reloadDetail();
        }).catch(function (err) {
            toast(err.status === 409 ? msg('tickets.workflow_conflict', 'Another operator already leads this ticket or it is closed.') : (err.message || 'Could not update ticket'), 'error');
            loadTickets();
            return reloadDetail();
        });
    }

    function startWork () {
        if (!state.current) return;
        api('/api/panel/tickets/' + state.current.id + '/start', { method: 'POST', body: {} }).then(function () {
            loadStats();
            loadTickets();
            return reloadDetail();
        }).catch(function (err) {
            toast(err.status === 409 ? msg('tickets.workflow_conflict', 'Another operator already leads this ticket or it is closed.') : (err.message || 'Could not start work'), 'error');
            return reloadDetail();
        });
    }

    function reopenTicket () {
        if (!state.current) return;
        var next = state.current.status === 'closed' ? 'open' : (state.current.lead ? 'in_progress' : 'open');
        patchTicket({ status: next });
    }

    function setHelper (username, remove) {
        if (!state.current) return;
        api('/api/panel/tickets/' + state.current.id + '/helpers', {
            method: 'POST',
            body: { username: username, remove: Boolean(remove) }
        }).then(function () {
            loadStats();
            loadTickets();
            return reloadDetail();
        }).catch(function (err) {
            toast(err.status === 409 ? msg('tickets.workflow_conflict', 'Another operator already leads this ticket or it is closed.') : (err.message || 'Could not update helpers'), 'error');
            return reloadDetail();
        });
    }

    function openHelperPicker () {
        if (!state.current) return;
        var error = document.getElementById('ticket-helper-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        api('/api/panel/tickets/operators').then(function (payload) {
            var select = document.getElementById('ticket-helper-select');
            var submit = document.getElementById('ticket-helper-submit');
            if (!select) return;
            select.innerHTML = '';
            var taken = {};
            if (state.current.lead) taken[state.current.lead] = true;
            (state.current.helpers || []).forEach(function (username) { taken[username] = true; });
            var options = (payload && payload.operators || []).filter(function (operator) {
                return operator && operator.username && !taken[operator.username];
            });
            if (!options.length) {
                select.appendChild(el('option', null, msg('tickets.no_helpers', 'No helpers available')));
                select.disabled = true;
                if (submit) submit.disabled = true;
            } else {
                select.disabled = false;
                if (submit) submit.disabled = false;
                options.forEach(function (operator) {
                    var option = el('option', null, operator.username);
                    option.value = operator.username;
                    select.appendChild(option);
                });
            }
            openModal('ticket-helper-modal');
        }).catch(function (err) {
            toast(err.message || 'Could not load operators', 'error');
        });
    }

    function submitHelper () {
        var select = document.getElementById('ticket-helper-select');
        var username = select ? select.value : '';
        if (!username || select.disabled) return;
        closeModal('ticket-helper-modal');
        setHelper(username, false);
    }

    function changeVerification (event) {
        var select = event.currentTarget;
        var previous = (state.current && state.current.verification) || 'unverified';
        if (!state.current) return;
        api('/api/panel/tickets/' + state.current.id, { method: 'PATCH', body: { verification: select.value } })
            .then(function () {
                loadStats();
                loadTickets();
                return reloadDetail();
            })
            .catch(function (err) {
                select.value = previous;
                toast(err.message || 'Could not update ticket', 'error');
            });
    }

    function text (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value === undefined || value === null || value === '' ? '-' : String(value);
    }

    function renderAttachments (attachments) {
        var list = document.getElementById('ticket-detail-attachments');
        if (!list) return;
        list.innerHTML = '';
        if (!attachments.length) {
            var empty = el('li', 'tickets-muted', 'No attachments');
            list.appendChild(empty);
            return;
        }
        attachments.forEach(function (attachment) {
            var item = el('li');
            var label = attachment.filename || ('attachment-' + attachment.id);
            var link = el('a', null, label);
            if (attachment.public_id) {
                link.href = '/api/panel/ticket-attachments/' + encodeURIComponent(attachment.public_id) + '/download';
                link.download = label;
            } else {
                link.href = '/api/panel/ticket-attachments/' + attachment.id;
                link.target = '_blank';
            }
            link.rel = 'noopener noreferrer';
            link.title = msg('tickets.download_attachment', 'Download attachment');
            item.appendChild(link);
            item.appendChild(document.createTextNode(' · ' + formatBytes(attachment.size_bytes) + ' · ' + formatDate(attachment.created_at)));
            list.appendChild(item);
        });
    }

    function renderComments (comments) {
        var host = document.getElementById('ticket-detail-comments');
        if (!host) return;
        host.innerHTML = '';
        if (!comments.length) {
            host.appendChild(el('p', 'tickets-muted', msg('tickets.chat_empty', 'No messages yet')));
            return;
        }
        var creator = state.current && state.current.created_by ? state.current.created_by : '';
        comments.forEach(function (comment) {
            var own = Boolean(self && comment.author === self);
            var kind = comment.author_kind || (comment.author && comment.author === creator ? 'customer' : 'agent');
            var isCustomer = kind === 'customer';
            var classes = 'tickets-comment' + (isCustomer ? ' is-customer' : ' is-agent') + (comment.is_internal ? ' is-internal' : '');
            var item = el('div', classes);
            if (comment.public_id) item.dataset.publicId = comment.public_id;
            var head = el('div', 'tickets-comment-head');
            head.appendChild(el('span', 'tickets-comment-author', comment.author || 'unknown'));
            head.appendChild(el('span', 'tickets-comment-role', isCustomer
                ? msg('tickets.chat_customer', 'Customer')
                : msg('tickets.chat_operator', 'Operator')));
            if (own) head.appendChild(el('span', 'tickets-comment-own', msg('tickets.chat_you', 'You')));
            head.appendChild(el('span', null, formatDate(comment.created_at)));
            if (comment.is_internal) head.appendChild(el('span', 'tickets-comment-internal', msg('tickets.chat_internal_badge', 'Internal note')));
            item.appendChild(head);
            item.appendChild(el('div', 'tickets-comment-body', comment.body || ''));
            host.appendChild(item);
        });
        host.scrollTop = host.scrollHeight;
    }

    function formatBytes (value) {
        var bytes = Number(value) || 0;
        if (bytes < 1024) return bytes + ' B';
        if (bytes < 1024 * 1024) return (bytes / 1024).toFixed(1) + ' KB';
        return (bytes / (1024 * 1024)).toFixed(1) + ' MB';
    }

    function saveDetail () {
        if (!state.current) return;
        var assignee = document.getElementById('ticket-detail-assignee').value.trim();
        var body = {
            status: document.getElementById('ticket-detail-status').value,
            priority: document.getElementById('ticket-detail-priority').value,
            category: document.getElementById('ticket-detail-category').value,
            assigned_to: assignee || null
        };
        var error = document.getElementById('ticket-detail-error');
        if (error) { error.hidden = true; error.textContent = ''; }
        api('/api/panel/tickets/' + state.current.id, { method: 'PATCH', body: body }).then(function () {
            toast('Ticket updated');
            loadStats();
            loadTickets();
            return reloadDetail();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not update ticket'; error.hidden = false; }
        });
    }

    function deleteTicket () {
        if (!state.current) return;
        if (!window.confirm('Delete ticket #' + state.current.id + '?')) return;
        api('/api/panel/tickets/' + state.current.id, { method: 'DELETE' }).then(function () {
            toast('Ticket deleted');
            closeDetail();
            state.current = null;
            loadStats();
            loadTickets();
        }).catch(function (err) {
            toast(err.message || 'Could not delete ticket', 'error');
        });
    }

    function submitComment (event) {
        event.preventDefault();
        if (!state.current) return;
        var field = document.getElementById('ticket-comment-body');
        var body = field ? field.value.trim() : '';
        if (!body) {
            toast(msg('tickets.chat_message_required', 'Write a message first.'), 'error');
            return;
        }
        var internal = document.getElementById('ticket-comment-internal');
        var submit = document.getElementById('ticket-comment-submit');
        if (submit) submit.disabled = true;
        api('/api/panel/tickets/' + state.current.id + '/comments', {
            method: 'POST',
            body: { body: body, is_internal: Boolean(internal && internal.checked) }
        }).then(function () {
            if (field) field.value = '';
            if (internal) internal.checked = false;
            toast(msg('tickets.chat_sent', 'Message sent'));
            return reloadDetail();
        }).catch(function (err) {
            if (err && err.status === 409) {
                reloadDetail();
            }
            if (err && err.status === 429) {
                toast(msg('tickets.chat_rate_limited', 'You are sending messages too fast. Please wait a moment.'), 'error');
                return;
            }
            toast(err.message || msg('tickets.chat_send_failed', 'Could not send the message.'), 'error');
        }).finally(function () {
            if (submit) submit.disabled = false;
        });
    }

    /* ── Help requests tab ───────────────────────────────── */

    function loadHelpRequests () {
        var body = document.getElementById('help-requests-body');
        if (!body) return;
        var status = document.getElementById('help-filter-status');
        var query = status && status.value ? '?status=' + encodeURIComponent(status.value) + '&limit=200' : '?limit=200';
        api('/api/help/requests' + query).then(function (payload) {
            var requests = (payload && payload.requests) || [];
            body.innerHTML = '';
            if (!requests.length) {
                body.appendChild(emptyRow(7, 'No help requests'));
                return;
            }
            requests.forEach(function (request) {
                var row = el('tr');
                row.appendChild(el('td', null, request.device_id || '-'));
                row.appendChild(el('td', null, request.hostname || '-'));
                var messageCell = el('td');
                messageCell.appendChild(el('span', null, request.message || '-'));
                messageCell.title = request.message || '';
                row.appendChild(messageCell);
                var statusCell = el('td');
                statusCell.appendChild(statusBadge(request.status));
                row.appendChild(statusCell);
                row.appendChild(el('td', null, formatDate(request.created_at)));
                row.appendChild(el('td', null, request.handled_by || '-'));
                var actions = el('td', 'col-actions');
                if (request.status === 'pending') {
                    actions.appendChild(actionButton('pan_tool', 'Acknowledge', function () {
                        updateHelp(request, 'acknowledge');
                    }));
                }
                if (request.status !== 'resolved' && request.status !== 'cancelled') {
                    actions.appendChild(actionButton('task_alt', 'Resolve', function () {
                        updateHelp(request, 'resolve');
                    }));
                }
                row.appendChild(actions);
                body.appendChild(row);
            });
        }).catch(function (error) {
            body.innerHTML = '';
            body.appendChild(emptyRow(7, error.status === 403 ? 'No help-request permission.' : 'Help requests are unavailable.'));
        });
    }

    function updateHelp (request, action) {
        api('/api/help/requests/' + request.id + '/' + action, { method: 'POST', body: {} }).then(function () {
            toast(action === 'acknowledge' ? 'Request acknowledged' : 'Request resolved');
            loadHelpRequests();
        }).catch(function (err) {
            toast(err.message || 'Could not update request', 'error');
        });
    }

    /* ── Realtime ticket chat ────────────────────────────── */

    function appendIncomingComment (message, ticketId) {
        if (!state.current || String(state.current.id) !== String(ticketId)) return false;
        var key = message.public_id || ('id:' + message.id);
        for (var i = 0; i < state.comments.length; i++) {
            var existing = state.comments[i];
            if ((existing.public_id || ('id:' + existing.id)) === key) return false;
        }
        state.comments.push(message);
        renderComments(state.comments);
        if (message.created_at) {
            state.current.updated_at = message.created_at;
            text('ticket-detail-updated', formatDate(message.created_at));
        }
        return true;
    }

    function handleTicketChatFrame (frame) {
        if (!frame || frame.type !== 'ticket_chat' || !frame.message) return;
        if (frame.message.is_internal && state.viewerRole === 'viewer') return;
        var ticketId = frame.ticket_id;
        if (!ticketId) return;
        var modal = document.getElementById('ticket-detail-modal');
        var viewing = modal && !modal.hidden && document.visibilityState !== 'hidden';
        var isCurrent = state.current && String(state.current.id) === String(ticketId);
        var ownMessage = frame.message.author === self;

        if (isCurrent) {
            appendIncomingComment(frame.message, ticketId);
            if (viewing) {
                markTicketSeen(state.current);
            } else if (!ownMessage) {
                state.unread[String(ticketId)] = true;
                updateRowUnread(ticketId, true);
                if (document.hidden && !ownMessage && document.title.indexOf('New message · ') !== 0) {
                    document.title = 'New message · ' + document.title;
                }
            }
            return;
        }
        if (ownMessage) return;
        state.unread[String(ticketId)] = true;
        updateRowUnread(ticketId, true);
        var found = false;
        for (var i = 0; i < state.tickets.length; i++) {
            if (String(state.tickets[i].id) === String(ticketId)) {
                state.tickets[i].updated_at = frame.message.created_at || state.tickets[i].updated_at;
                found = true;
                break;
            }
        }
        if (!found) loadTickets();
    }

    function scheduleTicketChatReconnect () {
        if (state.wsTimer) return;
        state.wsTimer = window.setTimeout(function () {
            state.wsTimer = null;
            connectTicketChat();
        }, state.wsRetry);
        state.wsRetry = Math.min(state.wsRetry * 2, 15000);
    }

    function ensureTicketChatPolling () {
        if (state.pollTimer) return;
        state.pollTimer = window.setInterval(function () {
            state.pollTick++;
            if (state.wsConnected) return;
            var modal = document.getElementById('ticket-detail-modal');
            if (state.current && modal && !modal.hidden && document.visibilityState !== 'hidden') {
                reloadDetail({ silent: true });
            }
            if (state.pollTick % 3 === 0) loadTickets();
        }, 5000);
    }

    function connectTicketChat () {
        if (typeof WebSocket !== 'function') {
            setTicketChatStatus('polling');
            ensureTicketChatPolling();
            return;
        }
        if (!document.getElementById('tickets-body')) return;
        var proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
        var socket;
        try {
            socket = new WebSocket(proto + '//' + window.location.host + '/ws/ticket-chat');
        } catch (e) {
            setTicketChatStatus('polling');
            scheduleTicketChatReconnect();
            ensureTicketChatPolling();
            return;
        }
        state.ws = socket;
        socket.onopen = function () {
            state.wsConnected = true;
            state.wsRetry = 1000;
            setTicketChatStatus('live');
            if (state.wsOpenedOnce) {
                loadTickets();
                if (state.current && state.current.id) reloadDetail({ silent: true });
            }
            state.wsOpenedOnce = true;
        };
        socket.onmessage = function (event) {
            var frame;
            try { frame = JSON.parse(event.data); } catch (e) { return; }
            handleTicketChatFrame(frame);
        };
        socket.onclose = function () {
            state.wsConnected = false;
            setTicketChatStatus('polling');
            scheduleTicketChatReconnect();
            ensureTicketChatPolling();
        };
        socket.onerror = function () {
            try { if (socket) socket.close(); } catch (e) { /* already closing */ }
        };
    }

    /* ── Bindings ────────────────────────────────────────── */

    function bind () {
        var add = document.getElementById('tickets-add');
        if (add) add.addEventListener('click', openCreate);
        var createForm = document.getElementById('ticket-create-form');
        if (createForm) createForm.addEventListener('submit', submitCreate);
        var createCancel = document.getElementById('ticket-create-cancel');
        if (createCancel) createCancel.addEventListener('click', function () { closeModal('ticket-create-modal'); });
        var createClose = document.getElementById('ticket-create-close');
        if (createClose) createClose.addEventListener('click', function () { closeModal('ticket-create-modal'); });

        var refresh = document.getElementById('tickets-refresh');
        if (refresh) refresh.addEventListener('click', function () { loadStats(); loadTickets(); });
        ['tickets-filter-status', 'tickets-filter-priority'].forEach(function (id) {
            var node = document.getElementById(id);
            if (node) node.addEventListener('change', loadTickets);
        });
        var search = document.getElementById('tickets-search');
        if (search) {
            var timer = null;
            search.addEventListener('input', function () {
                window.clearTimeout(timer);
                timer = window.setTimeout(loadTickets, 300);
            });
        }

        var detailClose = document.getElementById('ticket-detail-close');
        if (detailClose) detailClose.addEventListener('click', closeDetail);
        var detailCloseBtn = document.getElementById('ticket-detail-close-btn');
        if (detailCloseBtn) detailCloseBtn.addEventListener('click', closeDetail);
        var save = document.getElementById('ticket-detail-save');
        if (save) save.addEventListener('click', saveDetail);
        var remove = document.getElementById('ticket-detail-delete');
        if (remove) remove.addEventListener('click', deleteTicket);
        var commentForm = document.getElementById('ticket-comment-form');
        if (commentForm) commentForm.addEventListener('submit', submitComment);
        var startButton = document.getElementById('ticket-btn-start');
        if (startButton) startButton.addEventListener('click', startWork);
        var finishButton = document.getElementById('ticket-btn-finish');
        if (finishButton) finishButton.addEventListener('click', function () { patchTicket({ status: 'resolved' }); });
        var reopenButton = document.getElementById('ticket-btn-reopen');
        if (reopenButton) reopenButton.addEventListener('click', reopenTicket);
        var addHelper = document.getElementById('ticket-detail-add-helper');
        if (addHelper) addHelper.addEventListener('click', openHelperPicker);
        var helperClose = document.getElementById('ticket-helper-close');
        if (helperClose) helperClose.addEventListener('click', function () { closeModal('ticket-helper-modal'); });
        var helperCancel = document.getElementById('ticket-helper-cancel');
        if (helperCancel) helperCancel.addEventListener('click', function () { closeModal('ticket-helper-modal'); });
        var helperSubmit = document.getElementById('ticket-helper-submit');
        if (helperSubmit) helperSubmit.addEventListener('click', submitHelper);
        var verification = document.getElementById('ticket-detail-verification');
        if (verification) verification.addEventListener('change', changeVerification);
        if (!canWrite) {
            ['ticket-detail-status', 'ticket-detail-priority', 'ticket-detail-category', 'ticket-detail-assignee', 'ticket-detail-verification'].forEach(function (id) {
                var node = document.getElementById(id);
                if (node) node.disabled = true;
            });
        }

        var helpRefresh = document.getElementById('help-refresh');
        if (helpRefresh) helpRefresh.addEventListener('click', loadHelpRequests);
        var helpStatus = document.getElementById('help-filter-status');
        if (helpStatus) helpStatus.addEventListener('change', loadHelpRequests);

        ['ticket-create-modal', 'ticket-helper-modal'].forEach(function (id) {
            var modal = document.getElementById(id);
            if (!modal) return;
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeModal(id);
            });
        });
        var detailModal = document.getElementById('ticket-detail-modal');
        if (detailModal) detailModal.addEventListener('click', function (event) {
            if (event.target === detailModal) closeDetail();
        });
        document.addEventListener('keydown', function (event) {
            if (event.key !== 'Escape') return;
            closeModal('ticket-create-modal');
            closeModal('ticket-helper-modal');
            closeDetail();
        });
    }

    document.addEventListener('visibilitychange', function () {
        if (document.hidden) return;
        clearTitleUnread();
        var modal = document.getElementById('ticket-detail-modal');
        if (state.current && modal && !modal.hidden) {
            markTicketSeen(state.current);
            if (!state.wsConnected) reloadDetail({ silent: true });
        }
    });
    window.addEventListener('focus', function () {
        var modal = document.getElementById('ticket-detail-modal');
        if (state.current && modal && !modal.hidden) markTicketSeen(state.current);
    });

    bind();
    if (document.getElementById('tickets-body')) {
        loadStats();
        loadTickets();
        connectTicketChat();
    }
    if (document.getElementById('help-requests-body')) {
        loadHelpRequests();
    }
})();
