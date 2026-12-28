/**
 * BetterDesk Console — Report Engine Service
 *
 * Generates aggregated reports from all data sources: devices, activity,
 * tickets, inventory, network monitoring, DLP events, and alerts.
 *
 * Each report type has a dedicated generator that queries the DB adapter
 * and returns structured data suitable for JSON API responses or CSV export.
 *
 * @author  UNITRONIX
 * @version 1.0.0
 */

'use strict';

const { getAdapter } = require('./dbAdapter');

// ---------------------------------------------------------------------------
//  Report type registry
// ---------------------------------------------------------------------------

const REPORT_TYPES = {
    devices:   { label: 'Device Summary',    generator: generateDeviceReport },
    activity:  { label: 'Activity Summary',  generator: generateActivityReport },
    security:  { label: 'Security Report',   generator: generateSecurityReport },
    tickets:   { label: 'Ticket Report',     generator: generateTicketReport },
    network:   { label: 'Network Report',    generator: generateNetworkReport },
    inventory: { label: 'Inventory Report',  generator: generateInventoryReport },
    alerts:    { label: 'Alert Report',      generator: generateAlertReport },
};

/**
 * Generate a report by type.
 * @param {string} type - One of the REPORT_TYPES keys.
 * @param {Object} [opts] - Filters: { from, to, device_id, limit }
 * @returns {Promise<Object>} Report payload.
 */
async function generateReport(type, opts = {}) {
    const entry = REPORT_TYPES[type];
    if (!entry) throw new Error(`Unknown report type: ${type}`);
    const data = await entry.generator(opts);
    return {
        type,
        label: entry.label,
        generated_at: new Date().toISOString(),
        filters: opts,
        data,
    };
}

/**
 * List available report types.
 */
function listReportTypes() {
    return Object.entries(REPORT_TYPES).map(([key, v]) => ({ type: key, label: v.label }));
}

function normalizeReportRange(opts = {}) {
    const fromRaw = typeof opts.from === 'string' ? opts.from.trim() : '';
    const toRaw = typeof opts.to === 'string' ? opts.to.trim() : '';
    if (!fromRaw && !toRaw) return null;

    const parseBound = (value, endOfDay) => {
        if (!value) return null;
        const dateOnly = /^\d{4}-\d{2}-\d{2}$/.test(value);
        const candidate = dateOnly
            ? `${value}T${endOfDay ? '23:59:59.999' : '00:00:00.000'}Z`
            : value;
        const date = new Date(candidate);
        return Number.isNaN(date.getTime()) ? null : date;
    };

    const fromDate = parseBound(fromRaw, false);
    const toDate = parseBound(toRaw, true);
    if (!fromDate && !toDate) return null;
    return {
        fromMs: fromDate ? fromDate.getTime() : -Infinity,
        toMs: toDate ? toDate.getTime() : Infinity,
        fromIso: fromDate ? fromDate.toISOString() : undefined,
        toIso: toDate ? toDate.toISOString() : undefined,
    };
}

function parseReportTimestamp(value) {
    if (value == null || value === '') return NaN;
    if (value instanceof Date) return value.getTime();
    if (typeof value === 'number') return value;
    let text = String(value).trim();
    if (/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}/.test(text)) {
        text = text.replace(' ', 'T');
        if (!/[zZ]|[+-]\d\d:?\d\d$/.test(text)) text += 'Z';
    }
    return Date.parse(text);
}

function inReportRange(value, range) {
    if (!range) return true;
    const ts = parseReportTimestamp(value);
    if (Number.isNaN(ts)) return false;
    return ts >= range.fromMs && ts <= range.toMs;
}

// ---------------------------------------------------------------------------
//  Generators
// ---------------------------------------------------------------------------

async function generateDeviceReport(opts) {
    const db = getAdapter();
    const peers = await db.getAllPeers();
    const stats = await db.getPeerStats();

    const platformCounts = {};
    let onlineCount = 0;
    let bannedCount = 0;

    for (const p of peers) {
        const plat = p.platform || 'Unknown';
        platformCounts[plat] = (platformCounts[plat] || 0) + 1;
        if (p.online) onlineCount++;
        if (p.banned) bannedCount++;
    }

    return {
        total_devices: peers.length,
        online: onlineCount,
        offline: peers.length - onlineCount,
        banned: bannedCount,
        platform_distribution: platformCounts,
        stats,
    };
}

async function generateActivityReport(opts) {
    const db = getAdapter();
    const range = normalizeReportRange(opts);
    const query = {};
    if (range?.fromIso) query.from = range.fromIso;
    if (range?.toIso) query.to = range.toIso;
    let summaries = await db.getAllActivitySummaries(query);
    if (opts.device_id) summaries = summaries.filter(s => s.device_id === opts.device_id);

    let totalActiveMs = 0;
    let totalIdleMs = 0;
    const appUsage = {};

    const addTopApps = (apps) => {
        if (!Array.isArray(apps)) return;
        for (const app of apps) {
            const name = app.app || app.app_name || app.name || 'Unknown';
            const ms = app.duration_ms ?? app.total_ms
                ?? (app.total_secs != null
                    ? app.total_secs * 1000
                    : (app.total_seconds != null ? app.total_seconds * 1000 : 0));
            appUsage[name] = (appUsage[name] || 0) + ms;
        }
    };

    for (const s of summaries) {
        const activeMs = s.total_active_ms ?? ((s.total_active_secs || 0) * 1000);
        const idleMs = s.total_idle_ms ?? ((s.idle_seconds || 0) * 1000);
        totalActiveMs += activeMs;
        totalIdleMs += idleMs;
        if (s.top_apps) {
            let apps = s.top_apps;
            if (typeof apps === 'string') {
                try { apps = JSON.parse(apps); } catch (_) { apps = []; }
            }
            addTopApps(apps);
        }
    }

    if (!Object.keys(appUsage).length && typeof db.getTopApps === 'function') {
        const deviceIds = [...new Set(summaries.map(s => s.device_id).filter(Boolean))];
        for (const deviceId of deviceIds) {
            try {
                const apps = await db.getTopApps(deviceId, {
                    from: range?.fromIso,
                    to: range?.toIso,
                });
                addTopApps(apps);
            } catch (_) { /* top-app detail is optional */ }
        }
    }

    // Sort top apps by usage
    const topApps = Object.entries(appUsage)
        .sort((a, b) => b[1] - a[1])
        .slice(0, 20)
        .map(([name, ms]) => ({ name, total_ms: ms }));

    return {
        total_devices_with_activity: summaries.length,
        total_active_ms: totalActiveMs,
        total_idle_ms: totalIdleMs,
        top_applications: topApps,
    };
}

async function generateSecurityReport(opts) {
    const db = getAdapter();
    const range = normalizeReportRange(opts);

    // DLP stats
    let dlpStats = { total: 0, blocked: 0, logged: 0, usb_events: 0, file_events: 0 };
    try {
        dlpStats = await db.getDlpEventStats();
    } catch (_) { /* DLP tables may not exist yet */ }

    // Recent DLP events
    let recentDlp = [];
    try {
        const eventQuery = { limit: 50 };
        if (range?.fromIso) eventQuery.from = range.fromIso;
        if (range?.toIso) eventQuery.to = range.toIso;
        if (opts.device_id) eventQuery.device_id = opts.device_id;
        recentDlp = await db.getDlpEvents(eventQuery);
        recentDlp = recentDlp
            .filter(e => !opts.device_id || e.device_id === opts.device_id)
            .map(e => ({
                ...e,
                details: typeof e.details === 'string' ? JSON.parse(e.details) : (e.details || {}),
            }));
    } catch (_) { /* ignore */ }

    // Banned devices
    const peers = await db.getAllPeers();
    const banned = peers.filter(p => p.banned);

    // Audit logs (last 100, optionally limited to the requested range)
    let auditLogs = [];
    try {
        auditLogs = await db.getAuditLogs();
        auditLogs = auditLogs.slice(0, 100).filter(row => inReportRange(row.created_at, range));
    } catch (_) { /* ignore */ }

    return {
        dlp: {
            stats: dlpStats,
            recent_events: recentDlp.slice(0, 20),
        },
        banned_devices: banned.map(p => ({
            id: p.id,
            hostname: p.hostname,
            ip: p.ip,
            ban_reason: p.ban_reason,
        })),
        audit_log_count: auditLogs.length,
        recent_audit: auditLogs.slice(0, 20),
    };
}

async function generateTicketReport(opts) {
    const db = getAdapter();
    const range = normalizeReportRange(opts);

    let tickets = [];
    try {
        const query = {};
        if (opts.device_id) query.device_id = opts.device_id;
        tickets = await db.getAllTickets(query);
        tickets = tickets.filter(t => (!opts.device_id || t.device_id === opts.device_id)
            && inReportRange(t.created_at, range));
    } catch (_) { /* ignore */ }

    const stats = { total: tickets.length, open: 0, closed: 0, in_progress: 0 };
    for (const t of tickets) {
        const st = String(t.status || 'open').toLowerCase();
        if (st === 'closed') stats.closed++;
        else if (st === 'in_progress' || st === 'in-progress' || st === 'resolved') stats.in_progress++;
        else stats.open++;
    }

    // Category distribution
    const categories = {};
    const priorities = {};
    for (const t of tickets) {
        const cat = t.category || 'uncategorized';
        categories[cat] = (categories[cat] || 0) + 1;
        const pri = t.priority || 'normal';
        priorities[pri] = (priorities[pri] || 0) + 1;
    }

    return {
        stats,
        total_tickets: tickets.length,
        category_distribution: categories,
        priority_distribution: priorities,
    };
}

async function generateNetworkReport(opts) {
    const db = getAdapter();
    let targets = [];
    try {
        targets = await db.getNetworkTargets();
    } catch (_) { /* ignore */ }

    let upCount = 0;
    let downCount = 0;
    let unknownCount = 0;

    for (const t of targets) {
        const s = (t.last_status || '').toLowerCase();
        if (s === 'up') upCount++;
        else if (s === 'down') downCount++;
        else unknownCount++;
    }

    return {
        total_targets: targets.length,
        up: upCount,
        down: downCount,
        unknown: unknownCount,
        targets: targets.map(t => ({
            id: t.id,
            name: t.name,
            host: t.host,
            check_type: t.check_type,
            last_status: t.last_status,
            last_rtt_ms: t.last_rtt_ms,
            last_check_at: t.last_check_at,
        })),
    };
}

async function generateInventoryReport(opts) {
    const db = getAdapter();
    let inventories = [];
    try {
        inventories = await db.getAllInventories();
    } catch (_) { /* ignore */ }

    const osCounts = {};
    let totalRamMb = 0;
    let deviceCount = inventories.length;

    for (const inv of inventories) {
        let data = inv;
        if (typeof inv.data === 'string') {
            try { data = { ...inv, ...JSON.parse(inv.data) }; } catch (_) {}
        }
        const os = data.os_name || data.os || 'Unknown';
        osCounts[os] = (osCounts[os] || 0) + 1;
        totalRamMb += data.ram_total_mb || 0;
    }

    return {
        total_inventoried: deviceCount,
        os_distribution: osCounts,
        avg_ram_mb: deviceCount > 0 ? Math.round(totalRamMb / deviceCount) : 0,
    };
}

async function generateAlertReport(opts) {
    const db = getAdapter();
    const range = normalizeReportRange(opts);

    let rules = [];
    try {
        rules = await db.getAlertRules();
    } catch (_) { /* ignore */ }

    let history = [];
    try {
        const query = {};
        if (opts.device_id) query.device_id = opts.device_id;
        history = await db.getAlertHistory(query);
        if (Array.isArray(history)) {
            history = history
                .filter(h => (!opts.device_id || h.device_id === opts.device_id)
                    && inReportRange(h.triggered_at || h.created_at, range))
                .slice(0, 200);
        } else {
            history = [];
        }
    } catch (_) { /* ignore */ }

    // Count alerts per rule
    const perRule = {};
    for (const h of history) {
        const rid = h.rule_id || 'unknown';
        perRule[rid] = (perRule[rid] || 0) + 1;
    }

    return {
        total_rules: rules.length,
        active_rules: rules.filter(r => r.enabled || r.active).length,
        total_alerts: history.length,
        alerts_per_rule: perRule,
        recent_alerts: history.slice(0, 20),
    };
}

// ---------------------------------------------------------------------------
//  CSV export helper
// ---------------------------------------------------------------------------

/**
 * Convert an array of objects to CSV string.
 * @param {Object[]} rows
 * @param {string[]} [columns] - Column order; defaults to keys of first row.
 * @returns {string}
 */
function toCsv(rows, columns) {
    if (!rows || rows.length === 0) return '';
    const cols = columns || Object.keys(rows[0]);
    const escape = (v) => {
        if (v === null || v === undefined) return '';
        const s = String(v);
        if (s.includes(',') || s.includes('"') || s.includes('\n')) {
            return '"' + s.replace(/"/g, '""') + '"';
        }
        return s;
    };
    const header = cols.map(escape).join(',');
    const lines = rows.map(r => cols.map(c => escape(r[c])).join(','));
    return [header, ...lines].join('\n');
}

module.exports = {
    generateReport,
    listReportTypes,
    toCsv,
    REPORT_TYPES,
};
