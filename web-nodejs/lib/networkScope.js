/**
 * Local/private network classification for the administrator panel scope.
 *
 * The administrator panel is reachable only from loopback or private LAN
 * ranges. Classification always uses the socket peer; forwarded headers are
 * consulted only when explicitly trusted, and then must also be local.
 */

'use strict';

const net = require('node:net');

function normalizeIpAddress(raw) {
    let value = String(raw || '').trim();
    if (!value) return '';
    if (value.startsWith('[') && value.endsWith(']')) {
        value = value.slice(1, -1);
    } else if (/^\d{1,3}(?:\.\d{1,3}){3}:\d+$/.test(value)) {
        value = value.slice(0, value.lastIndexOf(':'));
    } else if (/^\[[^\]]+\]:\d+$/.test(value)) {
        value = value.slice(1, value.indexOf(']'));
    }
    const zoneIndex = value.indexOf('%');
    if (zoneIndex !== -1) value = value.slice(0, zoneIndex);
    if (/^::ffff:/i.test(value)) {
        const mapped = value.slice(7);
        if (net.isIP(mapped) === 4) return mapped;
    }
    return value.toLowerCase();
}

function ipv4Octets(address) {
    if (net.isIP(address) !== 4) return null;
    const parts = address.split('.').map(Number);
    if (parts.length !== 4 || parts.some((part) => !Number.isInteger(part) || part < 0 || part > 255)) {
        return null;
    }
    return parts;
}

function isLoopbackAddress(raw) {
    const address = normalizeIpAddress(raw);
    const octets = ipv4Octets(address);
    if (octets) return octets[0] === 127;
    return address === '::1' || address === '0:0:0:0:0:0:0:1';
}

function ipv6FirstGroup(address) {
    if (net.isIP(address) !== 6) return null;
    if (address.startsWith('::')) return 0;
    const firstGroup = address.split(':')[0];
    if (!firstGroup) return 0;
    const value = parseInt(firstGroup, 16);
    return Number.isFinite(value) ? value : null;
}

/**
 * Private, loopback and link-local addresses only. Public/CGNAT addresses are
 * deliberately rejected: the administrator panel must stay on the local
 * network.
 */
function isLocalOrPrivateAddress(raw) {
    const address = normalizeIpAddress(raw);
    if (!address) return false;
    const octets = ipv4Octets(address);
    if (octets) {
        const [a, b] = octets;
        if (a === 127) return true;
        if (a === 10) return true;
        if (a === 172 && b >= 16 && b <= 31) return true;
        if (a === 192 && b === 168) return true;
        if (a === 169 && b === 254) return true;
        return false;
    }
    if (net.isIP(address) === 6) {
        if (address === '::1' || address === '0:0:0:0:0:0:0:1') return true;
        const firstGroup = ipv6FirstGroup(address);
        if (firstGroup === null) return false;
        // IPv6 unique local fc00::/7 and link-local fe80::/10.
        if ((firstGroup & 0xfe00) === 0xfc00) return true;
        if ((firstGroup & 0xffc0) === 0xfe80) return true;
        return false;
    }
    return false;
}

function parseAddressList(header) {
    if (!header) return [];
    return String(header)
        .split(',')
        .map((part) => normalizeIpAddress(part))
        .filter((part) => part !== '');
}

function socketRemoteAddress(req) {
    const socket = req && (req.socket || req.connection);
    if (socket && socket.remoteAddress) return normalizeIpAddress(socket.remoteAddress);
    return '';
}

/**
 * Decide whether an administrator-panel request originates on the local
 * network. Forwarded headers are only inspected when the deployment trusts a
 * reverse proxy, and every hop must then be local as well (so a local proxy
 * cannot accidentally expose the admin panel to a public client).
 */
function isAdminRequestAllowed(req, options = {}) {
    if (options.localOnly === false) return true;
    const peer = socketRemoteAddress(req);
    if (!peer || !isLocalOrPrivateAddress(peer)) return false;
    if (!options.trustProxy) return true;

    const forwarded = parseAddressList(req.headers && req.headers['x-forwarded-for']);
    for (const hop of forwarded) {
        if (!isLocalOrPrivateAddress(hop)) return false;
    }
    const realIp = normalizeIpAddress(req.headers && req.headers['x-real-ip']);
    if (realIp && !isLocalOrPrivateAddress(realIp)) return false;
    return true;
}

module.exports = {
    normalizeIpAddress,
    isLoopbackAddress,
    isLocalOrPrivateAddress,
    parseAddressList,
    socketRemoteAddress,
    isAdminRequestAllowed,
};
