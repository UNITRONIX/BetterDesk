/**
 * Self-signed TLS certificate generation for the administrator panel.
 *
 * Node exposes no X.509 issuing API, so this module assembles the DER
 * structure directly and signs it with an ECDSA P-256 key through node:crypto.
 * The generated key never leaves the local filesystem and is written with
 * 0600 permissions; only the certificate path and fingerprint are logged.
 */

'use strict';

const crypto = require('node:crypto');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');

const CERT_FILE = 'admin-panel.crt';
const KEY_FILE = 'admin-panel.key';
const DEFAULT_VALIDITY_DAYS = 825;
const RENEW_BEFORE_DAYS = 30;

function derLength(length) {
    if (length < 0x80) return Buffer.from([length]);
    const bytes = [];
    let remaining = length;
    while (remaining > 0) {
        bytes.unshift(remaining & 0xff);
        remaining = Math.floor(remaining / 256);
    }
    return Buffer.from([0x80 | bytes.length, ...bytes]);
}

function derTag(tag, content) {
    const body = Buffer.isBuffer(content) ? content : Buffer.concat(content);
    return Buffer.concat([Buffer.from([tag]), derLength(body.length), body]);
}

const derSequence = (...items) => derTag(0x30, items);
const derSet = (...items) => derTag(0x31, items);
const derOid = (bytes) => derTag(0x06, bytes);
const derOctetString = (content) => derTag(0x04, content);
const derUtf8String = (value) => derTag(0x0c, Buffer.from(String(value), 'utf8'));
const derIA5String = (value) => derTag(0x16, Buffer.from(String(value), 'ascii'));

function derInteger(value) {
    let bytes = Buffer.isBuffer(value) ? Buffer.from(value) : Buffer.from([value]);
    while (bytes.length > 1 && bytes[0] === 0 && (bytes[1] & 0x80) === 0) {
        bytes = bytes.subarray(1);
    }
    if (bytes[0] & 0x80) {
        bytes = Buffer.concat([Buffer.from([0]), bytes]);
    }
    return derTag(0x02, bytes);
}

function derBoolean(value) {
    return derTag(0x01, Buffer.from([value ? 0xff : 0x00]));
}

function derBitString(content, unusedBits = 0) {
    return derTag(0x03, Buffer.concat([Buffer.from([unusedBits]), Buffer.from(content)]));
}

function derTime(date) {
    const pad = (n) => String(n).padStart(2, '0');
    const year = date.getUTCFullYear();
    const rest =
        pad(date.getUTCMonth() + 1) +
        pad(date.getUTCDate()) +
        pad(date.getUTCHours()) +
        pad(date.getUTCMinutes()) +
        pad(date.getUTCSeconds()) +
        'Z';
    if (year >= 1950 && year <= 2049) {
        return derTag(0x17, Buffer.from(String(year).slice(-2) + rest, 'ascii'));
    }
    return derTag(0x18, Buffer.from(String(year) + rest, 'ascii'));
}

const OID_CN = Buffer.from([0x55, 0x04, 0x03]);
const OID_O = Buffer.from([0x55, 0x04, 0x0a]);
const OID_ECDSA_SHA256 = Buffer.from([0x2a, 0x86, 0x48, 0xce, 0x3d, 0x04, 0x03, 0x02]);
const OID_BASIC_CONSTRAINTS = Buffer.from([0x55, 0x1d, 0x13]);
const OID_KEY_USAGE = Buffer.from([0x55, 0x1d, 0x0f]);
const OID_EXT_KEY_USAGE = Buffer.from([0x55, 0x1d, 0x25]);
const OID_SERVER_AUTH = Buffer.from([0x2b, 0x06, 0x01, 0x05, 0x05, 0x07, 0x03, 0x01]);
const OID_SUBJECT_ALT_NAME = Buffer.from([0x55, 0x1d, 0x11]);

function encodeName(commonName, organization) {
    const rdns = [];
    if (organization) {
        rdns.push(derSet(derSequence(derOid(OID_O), derUtf8String(organization))));
    }
    rdns.push(derSet(derSequence(derOid(OID_CN), derUtf8String(commonName))));
    return derSequence(...rdns);
}

function encodeIpv6(address) {
    const bare = address.split('%')[0];
    let input = bare;
    // Normalize IPv4-mapped suffix (e.g. ::ffff:192.0.2.1) to two hex groups.
    const v4Tail = input.match(/(\d{1,3}(?:\.\d{1,3}){3})$/);
    if (v4Tail) {
        const octets = v4Tail[1].split('.').map(Number);
        const hi = ((octets[0] << 8) | octets[1]).toString(16);
        const lo = ((octets[2] << 8) | octets[3]).toString(16);
        input = input.slice(0, v4Tail.index) + `${hi}:${lo}`;
    }
    const halves = input.split('::');
    const parseGroups = (part) => (part ? part.split(':').filter((g) => g !== '') : []);
    const left = parseGroups(halves[0]);
    const right = halves.length > 1 ? parseGroups(halves[1]) : [];
    const missing = 8 - left.length - right.length;
    if (halves.length > 2 || missing < 0) {
        throw new Error(`invalid IPv6 address: ${address}`);
    }
    const groups = halves.length > 1
        ? [...left, ...Array(missing).fill('0'), ...right]
        : left;
    if (groups.length !== 8) {
        throw new Error(`invalid IPv6 address: ${address}`);
    }
    const out = Buffer.alloc(16);
    groups.forEach((group, index) => {
        const parsed = parseInt(group, 16);
        if (!Number.isFinite(parsed) || parsed < 0 || parsed > 0xffff) {
            throw new Error(`invalid IPv6 address: ${address}`);
        }
        out.writeUInt16BE(parsed, index * 2);
    });
    return out;
}

function encodeIp(address) {
    const family = net.isIP(address);
    if (family === 4) {
        return Buffer.from(address.split('.').map((part) => Number(part)));
    }
    if (family === 6) {
        return encodeIpv6(address);
    }
    throw new Error(`invalid IP address: ${address}`);
}

function encodeGeneralNames(dnsNames, ipAddresses) {
    const entries = [];
    for (const name of dnsNames) {
        entries.push(derTag(0x82, Buffer.from(name, 'ascii')));
    }
    for (const address of ipAddresses) {
        entries.push(derTag(0x87, encodeIp(address)));
    }
    return derSequence(...entries);
}

function extension(oid, critical, valueDer) {
    const parts = [derOid(oid)];
    if (critical) parts.push(derBoolean(true));
    parts.push(derOctetString(valueDer));
    return derSequence(...parts);
}

function normalizeDnsNames(list) {
    const seen = new Set();
    const out = [];
    for (const raw of list) {
        const value = String(raw || '').trim().toLowerCase();
        if (!value || net.isIP(value)) continue;
        if (!/^[a-z0-9](?:[a-z0-9.-]{0,251}[a-z0-9])?$/.test(value)) continue;
        if (seen.has(value)) continue;
        seen.add(value);
        out.push(value);
    }
    return out;
}

function normalizeIpAddresses(list) {
    const seen = new Set();
    const out = [];
    for (const raw of list) {
        const value = String(raw || '').trim().replace(/^\[|\]$/g, '');
        if (!net.isIP(value)) continue;
        if (value === '0.0.0.0' || value === '::') continue;
        if (seen.has(value)) continue;
        seen.add(value);
        out.push(value);
    }
    return out;
}

function pemEncode(label, der) {
    const lines = der.toString('base64').match(/.{1,64}/g) || [];
    return `-----BEGIN ${label}-----\n${lines.join('\n')}\n-----END ${label}-----\n`;
}

/**
 * Generate a self-signed server certificate with SANs.
 *
 * @param {object} options
 * @param {string} [options.commonName]
 * @param {string} [options.organization]
 * @param {string[]} [options.dnsNames]
 * @param {string[]} [options.ipAddresses]
 * @param {number} [options.validityDays]
 * @param {Date} [options.now]
 * @returns {{ key: string, cert: string, fingerprint256: string, serialNumber: string, notBefore: Date, notAfter: Date, dnsNames: string[], ipAddresses: string[] }}
 */
function buildSelfSignedCertificate(options = {}) {
    const now = options.now instanceof Date ? options.now : new Date();
    const validityDays = Number.isFinite(options.validityDays) && options.validityDays > 0
        ? Math.floor(options.validityDays)
        : DEFAULT_VALIDITY_DAYS;
    const dnsNames = normalizeDnsNames(options.dnsNames || ['localhost']);
    const ipAddresses = normalizeIpAddresses(options.ipAddresses || ['127.0.0.1', '::1']);
    if (dnsNames.length === 0 && ipAddresses.length === 0) {
        dnsNames.push('localhost');
    }
    const commonName = String(options.commonName || dnsNames[0] || ipAddresses[0]).slice(0, 64);
    const organization = options.organization ? String(options.organization).slice(0, 64) : 'BetterDesk';

    const { privateKey, publicKey } = crypto.generateKeyPairSync('ec', { namedCurve: 'prime256v1' });
    const spkiDer = publicKey.export({ type: 'spki', format: 'der' });

    const serial = crypto.randomBytes(16);
    serial[0] &= 0x7f;
    if (serial.every((byte) => byte === 0)) serial[serial.length - 1] = 1;

    const notBefore = new Date(now.getTime() - 5 * 60 * 1000);
    const notAfter = new Date(now.getTime() + validityDays * 24 * 60 * 60 * 1000);

    const algorithm = derSequence(derOid(OID_ECDSA_SHA256));
    const name = encodeName(commonName, organization);

    const extensions = derSequence(
        extension(OID_BASIC_CONSTRAINTS, true, derSequence()),
        extension(OID_KEY_USAGE, true, derBitString([0x80], 7)),
        extension(OID_EXT_KEY_USAGE, false, derSequence(derOid(OID_SERVER_AUTH))),
        extension(OID_SUBJECT_ALT_NAME, false, encodeGeneralNames(dnsNames, ipAddresses))
    );

    const tbsCertificate = derSequence(
        derTag(0xa0, derInteger(2)),
        derInteger(serial),
        algorithm,
        name,
        derSequence(derTime(notBefore), derTime(notAfter)),
        name,
        spkiDer,
        derTag(0xa3, extensions)
    );

    const signature = crypto.sign('sha256', tbsCertificate, {
        key: privateKey,
        dsaEncoding: 'der',
    });
    const certificate = derSequence(tbsCertificate, algorithm, derBitString(signature, 0));
    const certPem = pemEncode('CERTIFICATE', certificate);
    const keyPem = privateKey.export({ type: 'pkcs8', format: 'pem' });
    const x509 = new crypto.X509Certificate(certPem);
    if (!x509.checkPrivateKey(privateKey)) {
        throw new Error('generated certificate does not match its private key');
    }

    return {
        key: keyPem,
        cert: certPem,
        fingerprint256: x509.fingerprint256,
        serialNumber: x509.serialNumber,
        notBefore,
        notAfter,
        dnsNames,
        ipAddresses,
    };
}

function canonicalIp(address) {
    const family = net.isIP(address);
    if (family === 4) return address;
    if (family === 6) return encodeIpv6(address).toString('hex');
    return String(address || '').trim().toLowerCase();
}

function parseSanList(sanString) {
    const dns = new Set();
    const ips = new Set();
    for (const entry of String(sanString || '').split(',')) {
        const value = entry.trim();
        if (value.startsWith('DNS:')) {
            dns.add(value.slice(4).trim().toLowerCase());
        } else if (value.startsWith('IP Address:')) {
            ips.add(canonicalIp(value.slice(11).trim()));
        }
    }
    return { dns, ips };
}

function certificateCoversHosts(x509, dnsNames, ipAddresses) {
    const san = parseSanList(x509.subjectAltName);
    for (const name of dnsNames) {
        if (!san.dns.has(name)) return false;
    }
    for (const address of ipAddresses) {
        if (!san.ips.has(canonicalIp(address))) return false;
    }
    return true;
}

function existingCertificateUsable(certPath, keyPath, dnsNames, ipAddresses, now) {
    try {
        if (!fs.existsSync(certPath) || !fs.existsSync(keyPath)) return false;
        const certPem = fs.readFileSync(certPath, 'utf8');
        const keyPem = fs.readFileSync(keyPath, 'utf8');
        const x509 = new crypto.X509Certificate(certPem);
        const privateKey = crypto.createPrivateKey(keyPem);
        if (!x509.checkPrivateKey(privateKey)) return false;
        const renewAt = now.getTime() + RENEW_BEFORE_DAYS * 24 * 60 * 60 * 1000;
        if (new Date(x509.validTo).getTime() <= renewAt) return false;
        if (new Date(x509.validFrom).getTime() > now.getTime() + 24 * 60 * 60 * 1000) return false;
        if (!certificateCoversHosts(x509, dnsNames, ipAddresses)) return false;
        return { key: keyPem, cert: certPem, fingerprint256: x509.fingerprint256 };
    } catch (_) {
        return false;
    }
}

function collectPanelHosts(hostname, extraHosts = []) {
    const dns = ['localhost'];
    const ips = ['127.0.0.1', '::1'];
    const host = String(hostname || '').trim();
    if (host) {
        if (net.isIP(host)) ips.push(host);
        else dns.push(host);
    }
    const machineHost = os.hostname();
    if (machineHost) dns.push(machineHost);
    for (const extra of extraHosts) {
        const value = String(extra || '').trim();
        if (!value) continue;
        if (net.isIP(value)) ips.push(value);
        else dns.push(value);
    }
    return {
        dnsNames: normalizeDnsNames(dns),
        ipAddresses: normalizeIpAddresses(ips),
    };
}

/**
 * Ensure an admin-panel self-signed certificate exists under `dir`.
 * Reuses a valid certificate that still covers the requested hosts.
 *
 * @param {object} options
 * @param {string} options.dir directory for cert/key material (private)
 * @param {string} [options.hostname] admin panel hostname or LAN IP
 * @param {string[]} [options.extraHosts]
 * @param {number} [options.validityDays]
 * @param {Date} [options.now]
 * @returns {{ key: string, cert: string, certPath: string, keyPath: string, generated: boolean, fingerprint256: string }}
 */
function ensureAdminPanelCertificate(options) {
    const dir = options && options.dir ? String(options.dir) : '';
    if (!dir) throw new Error('admin TLS directory is required');
    const now = options.now instanceof Date ? options.now : new Date();
    const { dnsNames, ipAddresses } = collectPanelHosts(options.hostname, options.extraHosts || []);
    const certPath = path.join(dir, CERT_FILE);
    const keyPath = path.join(dir, KEY_FILE);

    const reusable = existingCertificateUsable(certPath, keyPath, dnsNames, ipAddresses, now);
    if (reusable) {
        return {
            key: reusable.key,
            cert: reusable.cert,
            certPath,
            keyPath,
            generated: false,
            fingerprint256: reusable.fingerprint256,
        };
    }

    fs.mkdirSync(dir, { recursive: true, mode: 0o700 });
    try { fs.chmodSync(dir, 0o700); } catch (_) { /* Windows */ }

    const generated = buildSelfSignedCertificate({
        commonName: dnsNames[0] || ipAddresses[0],
        dnsNames,
        ipAddresses,
        validityDays: options.validityDays,
        now,
    });
    fs.writeFileSync(keyPath, generated.key, { encoding: 'utf8', mode: 0o600 });
    try { fs.chmodSync(keyPath, 0o600); } catch (_) { /* Windows */ }
    fs.writeFileSync(certPath, generated.cert, { encoding: 'utf8', mode: 0o644 });

    return {
        key: generated.key,
        cert: generated.cert,
        certPath,
        keyPath,
        generated: true,
        fingerprint256: generated.fingerprint256,
    };
}

module.exports = {
    CERT_FILE,
    KEY_FILE,
    DEFAULT_VALIDITY_DAYS,
    buildSelfSignedCertificate,
    ensureAdminPanelCertificate,
    certificateCoversHosts,
};
