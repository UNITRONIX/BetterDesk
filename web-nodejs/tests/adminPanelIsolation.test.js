'use strict';

/**
 * Administrator panel isolation: self-signed TLS generation and local-network
 * scope enforcement (BetterDesk Next 4.0, package 3).
 */

const crypto = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const express = require('express');
const request = require('supertest');

const {
    buildSelfSignedCertificate,
    ensureAdminPanelCertificate,
} = require('../lib/selfSignedCert');
const {
    normalizeIpAddress,
    isLocalOrPrivateAddress,
    isAdminRequestAllowed,
} = require('../lib/networkScope');
const {
    createAdminPanelScopeMiddleware,
} = require('../middleware/adminPanelScope');

describe('self-signed admin panel certificate', () => {
    it('issues a valid ECDSA certificate with localhost and loopback SANs', () => {
        const now = new Date('2026-12-18T12:00:00Z');
        const material = buildSelfSignedCertificate({
            dnsNames: ['localhost', 'console.lan'],
            ipAddresses: ['127.0.0.1', '::1', '192.168.10.20'],
            validityDays: 30,
            now,
        });

        const x509 = new crypto.X509Certificate(material.cert);
        expect(x509.checkPrivateKey(crypto.createPrivateKey(material.key))).toBe(true);
        expect(x509.checkHost('localhost')).toBe('localhost');
        expect(x509.checkHost('console.lan')).toBe('console.lan');
        expect(x509.checkIP('127.0.0.1')).toBe('127.0.0.1');
        expect(x509.checkIP('::1')).toBe('::1');
        expect(x509.checkIP('192.168.10.20')).toBe('192.168.10.20');
        expect(new Date(x509.validFrom).getTime()).toBeLessThanOrEqual(now.getTime());
        expect(new Date(x509.validTo).getTime()).toBeGreaterThan(now.getTime());
        expect(material.key).toContain('-----BEGIN PRIVATE KEY-----');
        expect(material.key).not.toContain('BEGIN CERTIFICATE');
        expect(x509.verify(x509.publicKey)).toBe(true);
    });

    it('writes the key privately, reuses valid material and regenerates when hosts change', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-admin-tls-'));
        try {
            const now = new Date('2026-12-18T12:00:00Z');
            const first = ensureAdminPanelCertificate({ dir, hostname: 'console.lan', now });
            expect(first.generated).toBe(true);
            expect(fs.existsSync(first.certPath)).toBe(true);
            expect(fs.existsSync(first.keyPath)).toBe(true);
            if (process.platform !== 'win32') {
                expect(fs.statSync(first.keyPath).mode & 0o777).toBe(0o600);
                expect(fs.statSync(dir).mode & 0o777).toBe(0o700);
            }
            expect(path.basename(first.certPath)).toBe('admin-panel.crt');
            expect(path.basename(first.keyPath)).toBe('admin-panel.key');

            const second = ensureAdminPanelCertificate({ dir, hostname: 'console.lan', now });
            expect(second.generated).toBe(false);
            expect(second.cert).toBe(first.cert);
            expect(second.fingerprint256).toBe(first.fingerprint256);

            // A new hostname requires a certificate whose SAN actually covers it.
            const third = ensureAdminPanelCertificate({ dir, hostname: 'console2.lan', now });
            expect(third.generated).toBe(true);
            expect(third.cert).not.toBe(first.cert);

            // Near-expiry certificates are rotated instead of served stale.
            const later = new Date(now.getTime() + 800 * 24 * 60 * 60 * 1000);
            const renewed = ensureAdminPanelCertificate({ dir, hostname: 'console2.lan', now: later });
            expect(renewed.generated).toBe(true);
            expect(renewed.fingerprint256).not.toBe(third.fingerprint256);
        } finally {
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });
});

describe('admin panel network scope', () => {
    it('accepts loopback and private LAN ranges only', () => {
        for (const ip of [
            '127.0.0.1',
            '127.5.6.7',
            '::1',
            '::ffff:127.0.0.1',
            '10.0.0.1',
            '172.16.0.1',
            '172.31.255.254',
            '192.168.1.10',
            '169.254.10.20',
            'fc00::1',
            'fd12:3456::1',
            'fe80::1',
        ]) {
            expect(isLocalOrPrivateAddress(ip)).toBe(true);
        }
        for (const ip of [
            '',
            '8.8.8.8',
            '1.1.1.1',
            '172.32.0.1',
            '172.15.255.255',
            '100.64.0.1',
            '203.0.113.10',
            '2001:db8::1',
            '::ffff:8.8.8.8',
        ]) {
            expect(isLocalOrPrivateAddress(ip)).toBe(false);
        }
        expect(normalizeIpAddress('[::ffff:192.168.1.5]:443')).toBe('192.168.1.5');
    });

    it('uses the socket peer and treats trusted forwarded headers as an extra requirement', () => {
        const localRequest = { socket: { remoteAddress: '::ffff:127.0.0.1' }, headers: {} };
        const publicRequest = { socket: { remoteAddress: '203.0.113.10' }, headers: {} };
        const proxiedPublic = {
            socket: { remoteAddress: '127.0.0.1' },
            headers: { 'x-forwarded-for': '203.0.113.10, 127.0.0.1' },
        };
        const proxiedPrivate = {
            socket: { remoteAddress: '127.0.0.1' },
            headers: { 'x-forwarded-for': '192.168.1.50' },
        };

        expect(isAdminRequestAllowed(localRequest, { localOnly: true })).toBe(true);
        expect(isAdminRequestAllowed(publicRequest, { localOnly: true })).toBe(false);
        expect(isAdminRequestAllowed(publicRequest, { localOnly: false })).toBe(true);
        expect(isAdminRequestAllowed(proxiedPublic, { localOnly: true, trustProxy: false })).toBe(true);
        expect(isAdminRequestAllowed(proxiedPublic, { localOnly: true, trustProxy: true })).toBe(false);
        expect(isAdminRequestAllowed(proxiedPrivate, { localOnly: true, trustProxy: true })).toBe(true);
        expect(isAdminRequestAllowed({ socket: {}, headers: {} }, { localOnly: true })).toBe(false);
    });

    it('rejects public peers before routing and returns JSON for API paths', async () => {
        const app = express();
        app.use((req, _res, next) => {
            Object.defineProperty(req, 'socket', {
                value: { remoteAddress: '203.0.113.10' },
                configurable: true,
            });
            next();
        });
        app.use(createAdminPanelScopeMiddleware({ localOnly: true }));
        app.get('/api/config', (_req, res) => res.json({ success: true }));
        app.get('/devices', (_req, res) => res.send('devices'));

        const api = await request(app).get('/api/config');
        expect(api.status).toBe(403);
        expect(api.headers['cache-control']).toBe('no-store');
        expect(api.body.code).toBe('admin_panel_local_only');
        expect(api.body.success).toBe(false);

        const page = await request(app).get('/devices');
        expect(page.status).toBe(403);
        expect(page.text).toContain('restricted to the local network');

        const localApp = express();
        localApp.use((req, _res, next) => {
            Object.defineProperty(req, 'socket', {
                value: { remoteAddress: '192.168.1.20' },
                configurable: true,
            });
            next();
        });
        localApp.use(createAdminPanelScopeMiddleware({ localOnly: true }));
        localApp.get('/api/config', (_req, res) => res.json({ success: true }));
        expect((await request(localApp).get('/api/config')).status).toBe(200);
    });

    it('accepts local requests by default through the middleware', async () => {
        const app = express();
        app.use(createAdminPanelScopeMiddleware({ localOnly: true }));
        app.get('/health', (_req, res) => res.send('ok'));
        expect((await request(app).get('/health')).status).toBe(200);
    });
});
