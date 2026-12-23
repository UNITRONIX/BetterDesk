/* BetterDesk Go console — helpdesk overview (H-phase Gate A port of
   helpdesk-overview). Read-only aggregate over existing panel APIs:
   GET /api/panel/tickets/stats, GET /api/panel/tickets, GET /api/org.
   No mutations happen here; the "New ticket" affordance deep-links the
   tickets board, which owns creation. */
(function () {
    'use strict';

    var page = document.getElementById('helpdesk-page');
    if (!page) return;

    var messages = {};
    try {
        var rawI18n = document.getElementById('helpdesk-i18n');
        messages = JSON.parse(rawI18n ? rawI18n.textContent : '{}') || {};
    } catch (e) { messages = {}; }

    function msg (key, fallback) {
        var value = messages[key];
        if (!value && typeof window._ === 'function') {
            var fromGlobal = window._(key);
            if (fromGlobal && fromGlobal !== key) value = fromGlobal;
        }
        return value || fallback || key;
    }

    function escapeHtml (value) {
        return String(value === undefined || value === null ? '' : value)
            .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
            .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
    }

    function apiGet (path) {
        return fetch(path, {
            credentials: 'same-origin',
            headers: { 'Accept': 'application/json' }
        }).then(function (resp) {
            return resp.text().then(function (raw) {
                var data = null;
                try { data = raw ? JSON.parse(raw) : null; } catch (e) { data = null; }
                if (resp.status === 401 || resp.status === 403) {
                    throw new Error(msg('unauthorized', 'Not authorized'));
                }
                if (!resp.ok || !data || data.error) {
                    throw new Error((data && data.error) || ('HTTP ' + resp.status));
                }
                return data;
            });
        });
    }

    function setText (id, value) {
        var node = document.getElementById(id);
        if (node) node.textContent = value;
    }

    function showError (message) {
        var node = document.getElementById('hd-ov-error');
        if (node) {
            node.textContent = message;
            node.hidden = !message;
        }
    }

    function parseDate (value) {
        if (!value) return null;
        var date = new Date(value);
        return isNaN(date.getTime()) ? null : date;
    }

    function isOpen (ticket) {
        return ticket.status === 'open' || ticket.status === 'in_progress';
    }

    function formatDuration (ms) {
        var minutes = Math.max(0, Math.round(ms / 60000));
        var days = Math.floor(minutes / 1440);
        var hours = Math.floor((minutes % 1440) / 60);
        var mins = minutes % 60;
        if (days > 0) return days + 'd ' + hours + 'h';
        if (hours > 0) return hours + 'h ' + mins + 'm';
        return mins + 'm';
    }

    function slaText (ticket, now) {
        if (!ticket.sla_due_at || !isOpen(ticket)) return '—';
        var due = parseDate(ticket.sla_due_at);
        if (!due) return '—';
        var diff = due.getTime() - now;
        if (diff < 0) return formatDuration(-diff) + ' ' + msg('overdueSuffix', 'overdue');
        return formatDuration(diff) + ' ' + msg('leftSuffix', 'left');
    }

    /* KPIs come from the server-side stats query (authoritative), never from
       the possibly-truncated client list. */
    function renderKpis (stats) {
        setText('hd-kpi-open', String(stats.open !== undefined ? stats.open : '—'));
        setText('hd-kpi-progress', String(stats.in_progress !== undefined ? stats.in_progress : '—'));
        setText('hd-kpi-unassigned', String(stats.unassigned !== undefined ? stats.unassigned : '—'));
        setText('hd-kpi-overdue', String(stats.overdue !== undefined ? stats.overdue : '—'));
    }

    function renderStatusBreakdown (stats) {
        var host = document.getElementById('hd-status-breakdown');
        if (!host) return;
        var rows = [
            [msg('openStatus', 'Open'), stats.open],
            [msg('progressStatus', 'In progress'), stats.in_progress],
            [msg('resolvedStatus', 'Resolved'), stats.resolved],
            [msg('closedStatus', 'Closed'), stats.closed],
            [msg('unassignedLabel', 'Unassigned'), stats.unassigned]
        ];
        var total = Number(stats.total) || 0;
        host.innerHTML = rows.map(function (row) {
            var value = Number(row[1]) || 0;
            var share = total ? Math.round((value / total) * 100) : 0;
            return '<div class="hd-status-row">' +
                '<span class="hd-status-name">' + escapeHtml(row[0]) + '</span>' +
                '<span class="hd-status-bar"><i style="width:' + share + '%"></i></span>' +
                '<strong>' + value + '</strong></div>';
        }).join('');
    }

    function renderSla (tickets, now) {
        var resolved = tickets.filter(function (ticket) {
            return (ticket.status === 'resolved' || ticket.status === 'closed') && ticket.sla_due_at;
        });
        var percentEl = document.getElementById('hd-sla-percent');
        var fill = document.getElementById('hd-sla-fill');
        var meter = document.getElementById('hd-sla-meter');
        var detail = document.getElementById('hd-sla-detail');
        if (!resolved.length) {
            if (percentEl) percentEl.textContent = '—';
            if (fill) fill.style.width = '0%';
            if (meter) meter.setAttribute('aria-valuenow', '0');
            if (detail) detail.textContent = msg('slaNoData', '');
            return;
        }
        var onTime = 0;
        resolved.forEach(function (ticket) {
            var due = parseDate(ticket.sla_due_at);
            var done = parseDate(ticket.resolved_at || ticket.updated_at);
            if (due && done && done.getTime() <= due.getTime()) onTime += 1;
        });
        var percent = Math.round((onTime / resolved.length) * 100);
        if (percentEl) percentEl.textContent = percent + '%';
        if (fill) {
            fill.style.width = percent + '%';
            fill.classList.toggle('is-warn', percent < 90 && percent >= 70);
            fill.classList.toggle('is-danger', percent < 70);
        }
        if (meter) meter.setAttribute('aria-valuenow', String(percent));
        if (detail) detail.textContent = onTime + ' / ' + resolved.length + ' ' + msg('slaDetail', '');
    }

    function renderResolved (tickets, now) {
        var bars = document.getElementById('hd-resolved-bars');
        var labels = document.getElementById('hd-resolved-labels');
        if (!bars || !labels) return;
        var days = [];
        for (var i = 6; i >= 0; i--) {
            var day = new Date(now.getTime() - i * 86400000);
            day.setHours(0, 0, 0, 0);
            days.push(day);
        }
        var counts = days.map(function (day) {
            return tickets.filter(function (ticket) {
                if (ticket.status !== 'resolved' && ticket.status !== 'closed') return false;
                var done = parseDate(ticket.resolved_at || ticket.updated_at);
                return done && done.getTime() >= day.getTime() && done.getTime() < day.getTime() + 86400000;
            }).length;
        });
        var weekTotal = counts.reduce(function (sum, value) { return sum + value; }, 0);
        setText('hd-kpi-resolved-week', String(weekTotal));
        var max = Math.max(1, Math.max.apply(null, counts));
        bars.innerHTML = counts.map(function (value) {
            var height = Math.round((value / max) * 100);
            return '<span class="hd-bar" title="' + value + '"><i style="height:' + height + '%"></i></span>';
        }).join('');
        labels.innerHTML = days.map(function (day) {
            return '<span>' + day.toLocaleDateString(undefined, { weekday: 'short' }) + '</span>';
        }).join('');
    }

    function renderAttention (tickets, now) {
        var host = document.getElementById('hd-attention-list');
        var empty = document.getElementById('hd-attention-empty');
        if (!host) return;
        var items = tickets.filter(function (ticket) {
            if (!isOpen(ticket)) return false;
            var due = parseDate(ticket.sla_due_at);
            var overdue = due && due.getTime() < now.getTime();
            return overdue || ticket.priority === 'critical' || ticket.status === 'escalated';
        }).sort(function (a, b) {
            var da = parseDate(a.sla_due_at);
            var db = parseDate(b.sla_due_at);
            return (da ? da.getTime() : Infinity) - (db ? db.getTime() : Infinity);
        }).slice(0, 6);
        if (!items.length) {
            host.innerHTML = '';
            if (empty) empty.hidden = false;
            return;
        }
        if (empty) empty.hidden = true;
        host.innerHTML = items.map(function (ticket) {
            return '<a class="hd-attention-item" href="/tickets?ticket=' + escapeHtml(ticket.public_id || ticket.id) + '">' +
                '<span class="hd-attention-main"><strong>' + escapeHtml(ticket.subject || ticket.title || ('#' + ticket.id)) + '</strong>' +
                '<span class="hd-attention-meta">' + escapeHtml(ticket.status || '') + ' · ' +
                escapeHtml(ticket.assigned_to || msg('unassignedLabel', 'Unassigned')) + '</span></span>' +
                '<span class="hd-attention-sla">' + escapeHtml(slaText(ticket, now.getTime())) + '</span></a>';
        }).join('');
    }

    function renderTeam (tickets) {
        var body = document.getElementById('hd-team-body');
        if (!body) return;
        var byName = {};
        tickets.forEach(function (ticket) {
            var name = ticket.assigned_to || msg('unassignedLabel', 'Unassigned');
            var row = byName[name] || (byName[name] = { assigned: 0, resolved: 0 });
            if (isOpen(ticket)) row.assigned += 1;
            if (ticket.status === 'resolved' || ticket.status === 'closed') row.resolved += 1;
        });
        var names = Object.keys(byName).sort(function (a, b) {
            return (byName[b].assigned + byName[b].resolved) - (byName[a].assigned + byName[a].resolved);
        }).slice(0, 8);
        if (!names.length) {
            body.innerHTML = '<tr><td colspan="3" class="hd-muted">—</td></tr>';
            return;
        }
        body.innerHTML = names.map(function (name) {
            return '<tr><td>' + escapeHtml(name) + '</td>' +
                '<td class="hd-num">' + byName[name].assigned + '</td>' +
                '<td class="hd-num">' + byName[name].resolved + '</td></tr>';
        }).join('');
    }

    function renderOrganizations (orgs) {
        var host = document.getElementById('hd-org-list');
        var empty = document.getElementById('hd-org-empty');
        if (!host) return;
        var items = (orgs && (orgs.organizations || orgs.orgs || orgs.items)) || (Array.isArray(orgs) ? orgs : []);
        if (!items.length) {
            host.innerHTML = '';
            if (empty) empty.hidden = false;
            return;
        }
        if (empty) empty.hidden = true;
        host.innerHTML = items.slice(0, 6).map(function (org) {
            return '<div class="hd-org-row"><span class="material-icons" aria-hidden="true">corporate_fare</span>' +
                '<a href="/organizations?org=' + escapeHtml(org.guid || org.id) + '">' +
                escapeHtml(org.name || org.slug || ('#' + (org.id || ''))) + '</a></div>';
        }).join('') +
        '<p class="hd-muted">' + items.length + ' ' + escapeHtml(msg('orgsCount', 'organizations')) + '</p>';
    }

    Promise.all([
        apiGet('/api/panel/tickets/stats'),
        apiGet('/api/panel/tickets')
    ]).then(function (results) {
        var stats = results[0] || {};
        var tickets = (results[1] && results[1].tickets) || [];
        var now = new Date();
        showError('');
        renderKpis(stats);
        renderStatusBreakdown(stats);
        renderSla(tickets, now);
        renderResolved(tickets, now);
        renderAttention(tickets, now);
        renderTeam(tickets);
    }).catch(function (error) {
        showError((error && error.message) || msg('loadError', 'The helpdesk overview could not load.'));
    });

    // The organization slice is additive: its failure must not blank the
    // ticket KPIs, so it loads on its own chain. GET /api/org is the Go-served
    // canonical list (panel class, data-scoped in handleListOrgs); it returns
    // {organizations:[{id,name,slug,...}]} for every panel role.
    apiGet('/api/org').then(renderOrganizations).catch(function () {
        var empty = document.getElementById('hd-org-empty');
        if (empty) {
            empty.textContent = msg('loadError', '');
            empty.hidden = false;
        }
    });
})();
