/**
 * Response compression middleware.
 *
 * These tests exist because the middleware wraps res.write/res.end: a mistake
 * here truncates a page or corrupts a script, which is exactly the kind of
 * regression that only shows up in a browser.
 */

'use strict';

const zlib = require('zlib');
const { compressionMiddleware, MIN_BYTES } = require('../middleware/compression');

function makeReq(url, { method = 'GET', acceptEncoding = 'gzip' } = {}) {
    return { method, url, path: url.split('?')[0], headers: { 'accept-encoding': acceptEncoding } };
}

/** Minimal express-like response that records what reached the socket. */
function makeRes() {
    const headers = {};
    const chunks = [];
    let ended = false;
    let finishCallback = null;

    const res = {
        getHeader: (name) => headers[String(name).toLowerCase()],
        setHeader: (name, value) => { headers[String(name).toLowerCase()] = value; },
        removeHeader: (name) => { delete headers[String(name).toLowerCase()]; },
        get headers() { return headers; },
        get chunks() { return chunks; },
        write(chunk, _encoding, callback) {
            if (chunk !== undefined && chunk !== null) chunks.push(Buffer.from(chunk));
            if (typeof _encoding === 'function') _encoding();
            else if (typeof callback === 'function') callback();
            return true;
        },
        end(chunk, _encoding, callback) {
            if (chunk !== undefined && chunk !== null) chunks.push(Buffer.from(chunk));
            ended = true;
            const cb = typeof _encoding === 'function' ? _encoding : callback;
            if (typeof cb === 'function') finishCallback = cb;
        },
        get ended() { return ended; },
        get finishCallback() { return finishCallback; },
        body() { return Buffer.concat(chunks); },
    };
    return res;
}

function run(req, res, producer) {
    return new Promise((resolve) => {
        compressionMiddleware(req, res, () => {
            producer(res);
            // Wait for the stream to settle when a gzip stream is in play.
            const settle = () => {
                if (res.ended) resolve();
                else setTimeout(settle, 5);
            };
            settle();
        });
    });
}

describe('compression middleware', () => {
    test('compresses a large JavaScript response once, as a valid gzip stream', async () => {
        const payload = 'console.log("x");\n'.repeat(2000);
        const req = makeReq('/js/devices.js');
        const res = makeRes();
        res.setHeader('Content-Type', 'application/javascript; charset=utf-8');

        await run(req, res, (r) => {
            // Two writes: the middleware must produce one gzip member, not two.
            r.write(payload.slice(0, 100));
            r.write(payload.slice(100));
            r.end();
        });

        expect(res.headers['content-encoding']).toBe('gzip');
        expect(String(res.headers.vary || '')).toMatch(/accept-encoding/i);

        const decoded = zlib.gunzipSync(res.body()).toString('utf8');
        expect(decoded).toBe(payload);
        expect(decoded).toHaveLength(payload.length);
    });

    test('leaves a small reply uncompressed with its original body', async () => {
        const payload = JSON.stringify({ status: 'ok' });
        const req = makeReq('/api/health');
        const res = makeRes();
        res.setHeader('Content-Type', 'application/json');

        await run(req, res, (r) => r.end(payload));

        expect(res.headers['content-encoding']).toBeUndefined();
        expect(res.body().toString('utf8')).toBe(payload);
    });

    test('does nothing without Accept-Encoding: gzip', async () => {
        const payload = 'a'.repeat(MIN_BYTES * 2);
        const req = makeReq('/js/big.js', { acceptEncoding: 'identity' });
        const res = makeRes();
        res.setHeader('Content-Type', 'application/javascript');

        await run(req, res, (r) => r.end(payload));

        expect(res.headers['content-encoding']).toBeUndefined();
        expect(res.body().toString('utf8')).toBe(payload);
    });

    test('does not compress binary content', async () => {
        const payload = Buffer.alloc(MIN_BYTES * 2, 0x89);
        const req = makeReq('/uploads/logo.png');
        const res = makeRes();
        res.setHeader('Content-Type', 'image/png');

        await run(req, res, (r) => r.end(payload));

        expect(res.headers['content-encoding']).toBeUndefined();
        expect(res.body()).toEqual(payload);
    });

    test('respects an encoding the handler already chose', async () => {
        const payload = 'z'.repeat(MIN_BYTES * 2);
        const req = makeReq('/js/precompressed.js');
        const res = makeRes();
        res.setHeader('Content-Type', 'application/javascript');
        res.setHeader('Content-Encoding', 'br');

        await run(req, res, (r) => r.end(payload));

        expect(res.headers['content-encoding']).toBe('br');
        expect(res.body().toString('utf8')).toBe(payload);
    });

    test('skips HEAD requests', async () => {
        const payload = 'h'.repeat(MIN_BYTES * 2);
        const req = makeReq('/js/big.js', { method: 'HEAD' });
        const res = makeRes();
        res.setHeader('Content-Type', 'application/javascript');

        await run(req, res, (r) => r.end(payload));

        expect(res.headers['content-encoding']).toBeUndefined();
    });

    test('a flushed response below the threshold is handed over untouched', async () => {
        // Streaming handlers flush before the buffer is full. At that point the
        // decision must be "identity": buffering a live stream would stall it.
        const payload = 's'.repeat(100);
        const req = makeReq('/api/stream');
        const res = makeRes();
        res.setHeader('Content-Type', 'text/plain');

        await run(req, res, (r) => {
            r.write(payload);
            r.flush();
            r.end();
        });

        expect(res.headers['content-encoding']).toBeUndefined();
        expect(res.body().toString('utf8')).toBe(payload);
    });

    test('a large flushed response still streams as valid gzip', async () => {
        // Once the threshold is crossed the response is committed to gzip; a
        // later flush must still produce a decodable body.
        const payload = 's'.repeat(MIN_BYTES * 2);
        const req = makeReq('/api/stream');
        const res = makeRes();
        res.setHeader('Content-Type', 'text/plain');

        await run(req, res, (r) => {
            r.write(payload);
            r.flush();
            r.end();
        });

        expect(res.headers['content-encoding']).toBe('gzip');
        expect(zlib.gunzipSync(res.body()).toString('utf8')).toBe(payload);
    });
});
