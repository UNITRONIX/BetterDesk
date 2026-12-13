/**
 * Compression policy and behaviour.
 *
 * These tests cover the middleware through real http responses, because the
 * previous hand-written implementations passed their unit tests and still broke
 * production: the bugs lived in the interaction with express's response
 * lifecycle, not in the gzip call itself.
 */

'use strict';

const http = require('http');
const zlib = require('zlib');
const path = require('path');
const express = require('express');
const { compressionMiddleware, MIN_BYTES, shouldCompressType } = require('../middleware/compression');

const VIEWS = path.join(__dirname, 'fixtures', 'views');

function buildApp() {
    const app = express();
    app.use(compressionMiddleware);
    app.set('view engine', 'ejs');
    app.set('views', VIEWS);
    app.locals.bulk = 'x'.repeat(4000);

    app.get('/json-large', (req, res) => res.json({ items: Array.from({ length: 400 }, (_, i) => ({ id: i })) }));
    app.get('/json-small', (req, res) => res.json({ status: 'ok' }));
    app.get('/page', (req, res) => res.render('page', { title: 'Devices', activePage: 'devices' }));
    app.get('/text', (req, res) => { res.type('text/plain'); res.send('t'.repeat(4000)); });
    app.get('/binary', (req, res) => { res.type('image/png'); res.send(Buffer.alloc(4096, 0x89)); });
    app.get('/stream', (req, res) => {
        res.type('text/plain');
        res.write('streamed');
        res.end();
    });
    return app;
}

function rawGet(port, urlPath, acceptEncoding) {
    return new Promise((resolve, reject) => {
        const headers = acceptEncoding ? { 'Accept-Encoding': acceptEncoding } : {};
        const req = http.request({ host: '127.0.0.1', port, path: urlPath, headers }, (res) => {
            const chunks = [];
            res.on('data', (c) => chunks.push(c));
            res.on('end', () => resolve({
                status: res.statusCode,
                headers: res.headers,
                body: Buffer.concat(chunks),
            }));
        });
        req.on('error', reject);
        req.end();
    });
}

describe('compression policy', () => {
    test('compresses text types, not binary', () => {
        expect(shouldCompressType('text/html; charset=utf-8')).toBe(true);
        expect(shouldCompressType('application/javascript')).toBe(true);
        expect(shouldCompressType('application/json')).toBe(true);
        expect(shouldCompressType('image/svg+xml')).toBe(true);
        expect(shouldCompressType('image/png')).toBe(false);
        expect(shouldCompressType('application/octet-stream')).toBe(false);
        expect(shouldCompressType('text/event-stream')).toBe(false);
        expect(shouldCompressType('')).toBe(false);
    });
});

describe('compression over real responses', () => {
    let server;
    let port;

    beforeAll((done) => {
        server = http.createServer(buildApp());
        server.listen(0, '127.0.0.1', () => { port = server.address().port; done(); });
    });
    afterAll((done) => { server.close(done); });

    test('large JSON is gzip and decodes', async () => {
        const res = await rawGet(port, '/json-large', 'gzip');
        expect(res.status).toBe(200);
        expect(res.headers['content-encoding']).toBe('gzip');
        expect(String(res.headers.vary || '')).toMatch(/accept-encoding/i);
        const decoded = zlib.gunzipSync(res.body).toString('utf8');
        expect(JSON.parse(decoded).items).toHaveLength(400);
    });

    test('small JSON stays identity', async () => {
        const res = await rawGet(port, '/json-small', 'gzip');
        expect(res.headers['content-encoding']).toBeUndefined();
        expect(JSON.parse(res.body.toString('utf8'))).toEqual({ status: 'ok' });
    });

    test('rendered EJS page is gzip and complete', async () => {
        const res = await rawGet(port, '/page', 'gzip');
        expect(res.headers['content-encoding']).toBe('gzip');
        const decoded = zlib.gunzipSync(res.body).toString('utf8');
        expect(decoded).toContain('Devices');
        expect(decoded).toContain('</html>');
    });

    test('rendered EJS page matches the identity response', async () => {
        const gz = await rawGet(port, '/page', 'gzip');
        const plain = await rawGet(port, '/page', 'identity');
        expect(zlib.gunzipSync(gz.body).toString('utf8')).toBe(plain.body.toString('utf8'));
    });

    test('plain text is compressed', async () => {
        const res = await rawGet(port, '/text', 'gzip');
        expect(res.headers['content-encoding']).toBe('gzip');
        expect(zlib.gunzipSync(res.body).toString('utf8')).toBe('t'.repeat(4000));
    });

    test('binary is never compressed', async () => {
        const res = await rawGet(port, '/binary', 'gzip');
        expect(res.headers['content-encoding']).toBeUndefined();
        expect(res.body.length).toBe(4096);
    });

    test('no Accept-Encoding means identity', async () => {
        const res = await rawGet(port, '/json-large', null);
        expect(res.headers['content-encoding']).toBeUndefined();
        expect(res.body.length).toBeGreaterThan(MIN_BYTES);
    });

    test('a streamed response is not corrupted', async () => {
        const res = await rawGet(port, '/stream', 'gzip');
        expect(res.status).toBe(200);
        const body = res.headers['content-encoding'] === 'gzip'
            ? zlib.gunzipSync(res.body).toString('utf8')
            : res.body.toString('utf8');
        expect(body).toBe('streamed');
    });

    test('repeated renders stay healthy', async () => {
        for (let i = 0; i < 3; i += 1) {
            const res = await rawGet(port, '/page', 'gzip');
            expect(res.status).toBe(200);
            expect(res.body.length).toBeGreaterThan(0);
        }
    });
});
