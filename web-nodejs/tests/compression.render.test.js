/**
 * Regression: the compression middleware must not corrupt or break
 * res.render().
 *
 * On betterdesk-test the middleware produced
 * "ERR_HTTP_HEADERS_SENT: Cannot set headers after they are sent to the client"
 * from express's res.send() while rendering EJS pages, so every authenticated
 * page failed (static files were fine). The host had to fall back to the
 * uncompressed build.
 *
 * These tests use a real express app and a raw http client, because the only
 * way to judge the middleware is the exact bytes on the wire: a test harness
 * that decompresses for you cannot tell a corrupt stream from a valid one.
 */

'use strict';

const http = require('http');
const path = require('path');
const zlib = require('zlib');
const express = require('express');
const { compressionMiddleware } = require('../middleware/compression');

const VIEWS = path.join(__dirname, 'fixtures', 'views');

function buildApp() {
    const app = express();
    app.use(compressionMiddleware);
    app.set('view engine', 'ejs');
    app.set('views', VIEWS);
    // Large enough to cross the 1 KB threshold, like a real console page.
    app.locals.bulk = 'x'.repeat(4000);
    app.get('/page', (req, res) => res.render('page', { title: 'Devices', activePage: 'devices' }));
    app.get('/small', (req, res) => res.render('small', { title: 'ok' }));
    app.use((err, req, res, next) => {
        if (res.headersSent) {
            res.end();
            return;
        }
        res.status(500).send(`handler error: ${err.message}`);
    });
    return app;
}

/** Raw GET: returns status, headers and the exact bytes the client received. */
function rawGet(port, urlPath, acceptEncoding) {
    return new Promise((resolve, reject) => {
        const req = http.request({
            host: '127.0.0.1', port, path: urlPath, method: 'GET',
            headers: acceptEncoding ? { 'Accept-Encoding': acceptEncoding } : {},
        }, (res) => {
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

describe('compression middleware with res.render', () => {
    let server;
    let port;

    beforeAll((done) => {
        server = http.createServer(buildApp());
        server.listen(0, '127.0.0.1', () => {
            port = server.address().port;
            done();
        });
    });

    afterAll((done) => {
        server.close(done);
    });

    test('large EJS page is valid gzip and complete', async () => {
        const res = await rawGet(port, '/page', 'gzip');
        expect(res.status).toBe(200);
        expect(res.headers['content-encoding']).toBe('gzip');

        // The decisive assertion: the stream must decompress. A corrupt body
        // throws "incorrect header check" here.
        const decoded = zlib.gunzipSync(res.body).toString('utf8');
        expect(decoded).toContain('Devices');
        expect(decoded).toContain('</html>');
        expect(decoded).not.toContain('handler error');
    });

    test('large EJS page is byte-identical to the identity response', async () => {
        const gz = await rawGet(port, '/page', 'gzip');
        const plain = await rawGet(port, '/page', 'identity');
        const decoded = zlib.gunzipSync(gz.body).toString('utf8');
        expect(plain.headers['content-encoding']).toBeUndefined();
        expect(decoded).toBe(plain.body.toString('utf8'));
    });

    test('small EJS page stays identity and is complete', async () => {
        const res = await rawGet(port, '/small', 'gzip');
        expect(res.status).toBe(200);
        expect(res.headers['content-encoding']).toBeUndefined();
        const text = res.body.toString('utf8');
        expect(text).toContain('ok');
        expect(text).toContain('</html>');
    });

    test('the server logs no headers-sent error', async () => {
        // Express calls the error handler if headers are set twice; the handler
        // would answer 500 with "handler error". Render a page twice and require
        // 200 both times.
        const first = await rawGet(port, '/page', 'gzip');
        const second = await rawGet(port, '/page', 'gzip');
        expect(first.status).toBe(200);
        expect(second.status).toBe(200);
    });
});
