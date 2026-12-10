/**
 * BetterDesk Console — response compression
 *
 * The console serves ~2.3 MB of browser JavaScript (of which protos-static.js
 * alone is 1.9 MB) and ~950 KB of CSS. None of it was compressed: `express.static`
 * sets caching headers but no Content-Encoding, and express has no built-in
 * compressor. A first visit therefore transferred the full uncompressed weight.
 *
 * Dependency-free on purpose: the console's dependency list is deliberately
 * small, and gzip for a static file server is a few dozen lines.
 */

'use strict';

const zlib = require('zlib');
const path = require('path');

// Compress only text-ish responses above a size where the header overhead and
// CPU cost are clearly repaid.
const MIN_BYTES = 1024;

const COMPRESSIBLE_EXTENSIONS = new Set([
    '.js', '.mjs', '.css', '.html', '.htm', '.json', '.map',
    '.svg', '.txt', '.xml', '.webmanifest',
]);

const COMPRESSIBLE_TYPES = new Set([
    'application/javascript',
    'application/json',
    'application/xml',
    'application/manifest+json',
    'image/svg+xml',
    'text/css',
    'text/html',
    'text/javascript',
    'text/plain',
    'text/xml',
]);

function acceptsGzip(req) {
    const header = String(req.headers['accept-encoding'] || '');
    return header.split(',').some((part) => {
        const encoding = part.split(';')[0].trim().toLowerCase();
        return encoding === 'gzip' || encoding === '*';
    });
}

function shouldCompress(req, res) {
    if (req.method === 'HEAD') return false;
    // Never touch a response that already chose an encoding.
    if (res.getHeader('Content-Encoding')) return false;
    // Streaming responses must not be buffered.
    const typeHeader = String(res.getHeader('Content-Type') || '');
    if (typeHeader.includes('text/event-stream')) return false;

    const type = typeHeader.split(';')[0].trim().toLowerCase();
    if (type && COMPRESSIBLE_TYPES.has(type)) return true;

    // `express.static` may not set a type until send() runs; fall back to the
    // requested path extension.
    const ext = path.extname(String(req.path || req.url || '')).toLowerCase();
    return COMPRESSIBLE_EXTENSIONS.has(ext);
}

function toBuffer(chunk, encoding) {
    if (Buffer.isBuffer(chunk)) return chunk;
    if (typeof chunk === 'string') {
        return Buffer.from(chunk, typeof encoding === 'string' ? encoding : 'utf8');
    }
    return Buffer.from(String(chunk));
}

/**
 * Express middleware.
 *
 * Buffers the first MIN_BYTES so a small JSON reply keeps its Content-Length,
 * then either replays the buffer untouched or sends the rest through one
 * streaming gzip compressor. One gzip stream per response matters: emitting one
 * gzip member per write() produces a body most browsers truncate to the first
 * member.
 */
function compressionMiddleware(req, res, next) {
    if (!acceptsGzip(req)) return next();

    const originalWrite = res.write.bind(res);
    const originalEnd = res.end.bind(res);

    let buffered = [];
    let bufferedLength = 0;
    let decided = false;
    let useGzip = false;
    let gzipStream = null;

    function startGzipStream() {
        if (gzipStream) return gzipStream;
        gzipStream = zlib.createGzip({ level: zlib.constants.Z_BEST_SPEED });
        gzipStream.on('data', (data) => originalWrite(data));
        return gzipStream;
    }

    function takeBuffered() {
        if (!buffered.length) return null;
        const joined = Buffer.concat(buffered);
        buffered = [];
        bufferedLength = 0;
        return joined;
    }

    function decide() {
        if (decided) return;
        decided = true;
        if (!shouldCompress(req, res)) {
            useGzip = false;
            return;
        }
        useGzip = bufferedLength >= MIN_BYTES;
        if (!useGzip) return;

        res.setHeader('Content-Encoding', 'gzip');
        // Caches must not serve the gzip body to a client without gzip.
        const vary = res.getHeader('Vary');
        if (!vary) res.setHeader('Vary', 'Accept-Encoding');
        else if (!String(vary).toLowerCase().includes('accept-encoding')) {
            res.setHeader('Vary', `${vary}, Accept-Encoding`);
        }
        res.removeHeader('Content-Length');
    }

    // Whether this response would be compressed at all, ignoring size. Used to
    // decide before buffering a write that already exceeds the threshold.
    function compressible() {
        return shouldCompress(req, res);
    }

    res.write = function write(chunk, encoding, callback) {
        if (decided) {
            if (useGzip) {
                const buf = toBuffer(chunk, encoding);
                const stream = startGzipStream();
                if (buf.length) stream.write(buf);
                if (typeof callback === 'function') callback();
                return true;
            }
            return originalWrite(chunk, encoding, callback);
        }

        const buf = toBuffer(chunk, encoding);

        // A single write that already clears the threshold (writeJSON marshals
        // the whole body into one slice) is compressed in place: buffering it
        // first would hold the body twice, which showed up as ~750 KB extra
        // allocated per device-list request.
        if (compressible() && bufferedLength + buf.length > MIN_BYTES) {
            const head = takeBuffered();
            decided = true;
            useGzip = true;
            res.setHeader('Content-Encoding', 'gzip');
            const vary = res.getHeader('Vary');
            if (!vary) res.setHeader('Vary', 'Accept-Encoding');
            else if (!String(vary).toLowerCase().includes('accept-encoding')) {
                res.setHeader('Vary', `${vary}, Accept-Encoding`);
            }
            res.removeHeader('Content-Length');

            const stream = startGzipStream();
            if (head) stream.write(head);
            if (buf.length) stream.write(buf);
            if (typeof callback === 'function') callback();
            return true;
        }

        buffered.push(buf);
        bufferedLength += buf.length;
        if (bufferedLength < MIN_BYTES) {
            if (typeof callback === 'function') callback();
            return true;
        }

        decide();
        if (!useGzip) {
            const joined = takeBuffered();
            if (joined) originalWrite(joined);
            if (typeof callback === 'function') callback();
            return true;
        }
        const joined = takeBuffered();
        const stream = startGzipStream();
        if (joined) stream.write(joined);
        if (typeof callback === 'function') callback();
        return true;
    };

    res.end = function end(chunk, encoding, callback) {
        if (chunk !== undefined && chunk !== null) {
            buffered.push(toBuffer(chunk, encoding));
            bufferedLength += buffered[buffered.length - 1].length;
        }
        decide();

        const joined = takeBuffered();

        if (!useGzip) {
            if (joined) return originalEnd(joined, undefined, callback);
            return originalEnd(undefined, undefined, callback);
        }

        const stream = startGzipStream();
        // The response finishes only after the compressor has flushed its final
        // block, so the real end() waits for the stream's 'end' event.
        stream.on('end', () => originalEnd(undefined, undefined, callback));
        if (joined) stream.write(joined);
        stream.end();
        return res;
    };

    // A flush during a still-undecided response means the caller streams on
    // purpose; hand everything over untouched and stop interfering.
    const originalFlush = res.flush;
    res.flush = function flush() {
        if (!decided) {
            decided = true;
            useGzip = false;
            const joined = takeBuffered();
            if (joined) originalWrite(joined);
        }
        if (gzipStream) gzipStream.flush();
        if (typeof originalFlush === 'function') return originalFlush.call(res);
        return res;
    };

    next();
}

module.exports = { compressionMiddleware, MIN_BYTES };
