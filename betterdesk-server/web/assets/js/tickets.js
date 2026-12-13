/* BetterDesk Go console — tickets & help requests. */
(function () {
    'use strict';

    var page = document.getElementById('tickets-page');
    if (!page) return;

    var canWrite = page.getAttribute('data-can-write') === 'true';
    var self = page.getAttribute('data-self') || '';
    var state = { tickets: [], current: null };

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
                row.appendChild(el('td', null, '#' + ticket.id));
                var titleCell = el('td');
                titleCell.appendChild(el('div', 'cell-primary', ticket.title || '-'));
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
                row.appendChild(el('td', null, ticket.assigned_to || '-'));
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
            state.current = payload.ticket || null;
            if (!state.current) return;
            var ticket = state.current;
            text('ticket-detail-id', '#' + ticket.id);
            text('ticket-detail-creator', ticket.created_by);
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
            renderAttachments(payload.attachments || []);
            renderComments(payload.comments || []);
            var error = document.getElementById('ticket-detail-error');
            if (error) { error.hidden = true; error.textContent = ''; }
            openModal('ticket-detail-modal');
        }).catch(function (err) {
            toast(err.message || 'Could not load ticket', 'error');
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
            var link = el('a', null, attachment.filename || ('attachment-' + attachment.id));
            link.href = '/api/panel/ticket-attachments/' + attachment.id;
            link.target = '_blank';
            link.rel = 'noopener noreferrer';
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
            host.appendChild(el('p', 'tickets-muted', 'No comments yet'));
            return;
        }
        comments.forEach(function (comment) {
            var item = el('div', 'tickets-comment');
            var head = el('div', 'tickets-comment-head');
            head.appendChild(el('span', 'tickets-comment-author', comment.author || 'unknown'));
            head.appendChild(el('span', null, formatDate(comment.created_at)));
            if (comment.is_internal) head.appendChild(el('span', 'tickets-comment-internal', 'internal'));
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
            closeModal('ticket-detail-modal');
            loadStats();
            loadTickets();
        }).catch(function (err) {
            if (error) { error.textContent = err.message || 'Could not update ticket'; error.hidden = false; }
        });
    }

    function deleteTicket () {
        if (!state.current) return;
        if (!window.confirm('Delete ticket #' + state.current.id + '?')) return;
        api('/api/panel/tickets/' + state.current.id, { method: 'DELETE' }).then(function () {
            toast('Ticket deleted');
            closeModal('ticket-detail-modal');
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
        if (!body) return;
        var internal = document.getElementById('ticket-comment-internal');
        var submit = document.getElementById('ticket-comment-submit');
        if (submit) submit.disabled = true;
        api('/api/panel/tickets/' + state.current.id + '/comments', {
            method: 'POST',
            body: { body: body, is_internal: Boolean(internal && internal.checked) }
        }).then(function () {
            if (field) field.value = '';
            if (internal) internal.checked = false;
            toast('Comment added');
            return api('/api/panel/tickets/' + state.current.id);
        }).then(function (payload) {
            if (payload) {
                state.current = payload.ticket || state.current;
                renderComments(payload.comments || []);
                renderAttachments(payload.attachments || []);
            }
        }).catch(function (err) {
            toast(err.message || 'Could not add comment', 'error');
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
        if (detailClose) detailClose.addEventListener('click', function () { closeModal('ticket-detail-modal'); });
        var detailCloseBtn = document.getElementById('ticket-detail-close-btn');
        if (detailCloseBtn) detailCloseBtn.addEventListener('click', function () { closeModal('ticket-detail-modal'); });
        var save = document.getElementById('ticket-detail-save');
        if (save) save.addEventListener('click', saveDetail);
        var remove = document.getElementById('ticket-detail-delete');
        if (remove) remove.addEventListener('click', deleteTicket);
        var commentForm = document.getElementById('ticket-comment-form');
        if (commentForm) commentForm.addEventListener('submit', submitComment);
        if (!canWrite) {
            ['ticket-detail-status', 'ticket-detail-priority', 'ticket-detail-category', 'ticket-detail-assignee'].forEach(function (id) {
                var node = document.getElementById(id);
                if (node) node.disabled = true;
            });
        }

        var helpRefresh = document.getElementById('help-refresh');
        if (helpRefresh) helpRefresh.addEventListener('click', loadHelpRequests);
        var helpStatus = document.getElementById('help-filter-status');
        if (helpStatus) helpStatus.addEventListener('change', loadHelpRequests);

        ['ticket-create-modal', 'ticket-detail-modal'].forEach(function (id) {
            var modal = document.getElementById(id);
            if (!modal) return;
            modal.addEventListener('click', function (event) {
                if (event.target === modal) closeModal(id);
            });
        });
        document.addEventListener('keydown', function (event) {
            if (event.key !== 'Escape') return;
            closeModal('ticket-create-modal');
            closeModal('ticket-detail-modal');
        });
    }

    bind();
    if (document.getElementById('tickets-body')) {
        loadStats();
        loadTickets();
    }
    if (document.getElementById('help-requests-body')) {
        loadHelpRequests();
    }
})();
