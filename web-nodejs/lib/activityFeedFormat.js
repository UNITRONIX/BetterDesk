/**
 * Parse and enrich dashboard activity / audit-log rows into a stable shape
 * the UI can render as human-readable cards (device name, actor, summary).
 */

'use strict';

/**
 * @param {string} action
 * @param {string} details
 * @returns {{
 *   device_id: string,
 *   kind: string,
 *   from: string,
 *   to: string,
 *   reason: string,
 *   remainder: string
 * }}
 */
function parseAuditDetails(action, details) {
    const text = String(details || '').trim();
    const out = {
        device_id: '',
        kind: '',
        from: '',
        to: '',
        reason: '',
        remainder: text
    };

    let m = text.match(
        /^Device\s+(\S+)\s+connection mode\s+(\S+)\s*->\s*(\S+)\s*;\s*reason:\s*(.*?)\s*;\s*revision:/i
    );
    if (!m && (action === 'device_connection_mode' || /connection mode/i.test(text))) {
        m = text.match(/^Device\s+(\S+)\s+connection mode\s+(\S+)\s*->\s*(\S+)/i);
        if (m) {
            const reasonMatch = text.match(/;\s*reason:\s*(.*?)(?:\s*;\s*revision:|$)/i);
            out.reason = reasonMatch ? String(reasonMatch[1] || '').trim() : '';
        }
    }
    if (m) {
        out.device_id = m[1];
        out.from = m[2];
        out.to = m[3];
        if (m[4] !== undefined) out.reason = String(m[4] || '').trim();
        out.kind = 'connection_mode';
        out.remainder = '';
        return out;
    }

    m = text.match(/^Device\s+(\S+)\s+banned:\s*(.*)$/i);
    if (m || action === 'device_banned' || action === 'device_ban') {
        if (m) {
            out.device_id = m[1];
            out.reason = String(m[2] || '').trim();
        } else {
            const idMatch = text.match(/Device\s+(\S+)/i);
            if (idMatch) out.device_id = idMatch[1];
            out.reason = text.replace(/^Device\s+\S+\s+banned:\s*/i, '').trim();
        }
        out.kind = 'banned';
        out.remainder = '';
        return out;
    }

    m = text.match(/^Device\s+(\S+)\s+unbanned$/i);
    if (m || action === 'device_unbanned' || action === 'device_unban') {
        if (m) out.device_id = m[1];
        else {
            const idMatch = text.match(/Device\s+(\S+)/i);
            if (idMatch) out.device_id = idMatch[1];
        }
        out.kind = 'unbanned';
        out.remainder = '';
        return out;
    }

    m = text.match(/^Device\s+(\S+)\s+updated$/i);
    if (m || action === 'device_updated') {
        if (m) out.device_id = m[1];
        else {
            const idMatch = text.match(/Device\s+(\S+)/i);
            if (idMatch) out.device_id = idMatch[1];
        }
        out.kind = 'updated';
        out.remainder = '';
        return out;
    }

    m = text.match(/^Device\s+(\S+)\s+restored$/i);
    if (m || action === 'device_restored') {
        if (m) out.device_id = m[1];
        out.kind = 'restored';
        out.remainder = '';
        return out;
    }

    m = text.match(/^Device\s+(\S+)\b/i);
    if (m) {
        out.device_id = m[1];
    }

    return out;
}

function deviceDisplayName(device, fallbackId) {
    if (!device || typeof device !== 'object') {
        return fallbackId ? String(fallbackId) : '';
    }
    return String(
        device.display_name
        || device.hostname
        || device.note
        || device.name
        || device.id
        || fallbackId
        || ''
    ).trim();
}

/**
 * Build a feed event from an audit_log row (or Go audit entry).
 * @param {object} row
 * @param {{ deviceNameById?: Map<string,string>|Record<string,string> }} [opts]
 */
function buildActivityEvent(row, opts = {}) {
    const action = String(row.action || row.event || 'info');
    const details = String(row.details || row.message || row.details?.message || '');
    const parsed = parseAuditDetails(action, details);
    const deviceId = String(
        row.device_id || row.peer_id || parsed.device_id || row.details?.peer_id || ''
    ).trim();
    const nameMap = opts.deviceNameById || {};
    const mapped = typeof nameMap.get === 'function' ? nameMap.get(deviceId) : nameMap[deviceId];
    const deviceName = String(mapped || row.device_name || '').trim() || (deviceId || '');

    return {
        action,
        action_label: row.action_label || action,
        username: String(row.username || row.user || row.actor || row.operator_name || '').trim(),
        device_id: deviceId,
        device_name: deviceName,
        details,
        kind: parsed.kind || '',
        from_mode: parsed.from || '',
        to_mode: parsed.to || '',
        reason: parsed.reason || '',
        ip_address: String(row.ip_address || row.ip || '').trim(),
        timestamp: row.timestamp || row.created_at || null
    };
}

/**
 * Collect unique device ids that still need a display name.
 * @param {Array<object>} events
 * @returns {string[]}
 */
function collectDeviceIds(events) {
    const ids = new Set();
    for (const ev of events || []) {
        const id = String(ev.device_id || '').trim();
        if (id && !ev.device_name) ids.add(id);
        else if (id && ev.device_name === id) ids.add(id);
    }
    return [...ids];
}

module.exports = {
    parseAuditDetails,
    deviceDisplayName,
    buildActivityEvent,
    collectDeviceIds
};
