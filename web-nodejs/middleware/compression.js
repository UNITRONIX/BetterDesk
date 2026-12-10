/**
 * BetterDesk Console — response compression
 *
 * The console serves ~2.3 MB of browser JavaScript (of which protos-static.js
 * alone is 1.9 MB) and ~950 KB of CSS. None of it was compressed: `express.static`
 * sets caching headers but no Content-Encoding, and express has no built-in
 * compressor. A first visit therefore transferred the full uncompressed weight.
 *
 * This module is a thin policy layer over the `compression` package. Four
 * hand-written versions preceded it and all four were wrong in a different way,
 * which is the reason the dependency exists — the response lifecycle in Node and
 * express has too many implicit paths to reimplement safely:
 *
 *   - streaming gzip started on the first write that crossed the threshold:
 *     committed headers before express reached send(), any route attempting a
 *     second send threw ERR_HTTP_HEADERS_SENT, and every authenticated page
 *     failed on betterdesk-test while static files kept working;
 *   - buffering the body and adding the header only at end(): express calls
 *     writeHead from send() first, so Content-Encoding could not be added and
 *     rendered HTML went out uncompressed (283 929 B, no encoding);
 *   - deferring writeHead and replaying it at end(): malformed header block;
 *   - deciding in writeHead only: express 4 never calls it for rendered views,
 *     so the header announced gzip over a plain body.
 *
 * What this layer decides is only the policy: which types are worth compressing
 * and how small a response may be. The mechanics belong to the package.
 */

'use strict';

// The package is optional at load time on purpose. A failed `npm install` must
// not take the whole console down: the panel is the only way an operator can
// recover from a bad update, so a missing compressor degrades to identity
// responses instead of a crash on boot.
let compression = null;
let compressionLoadError = null;
try {
    // eslint-disable-next-line global-require
    compression = require('compression');
} catch (err) {
    compressionLoadError = err;
}

let warnedMissingCompression = false;

// Compress only text-ish responses above a size where the header overhead and
// CPU cost are clearly repaid.
const MIN_BYTES = 1024;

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

/**
 * Decide whether a response type is worth compressing.
 * Binary payloads (images, archives) stay identity: they are already compressed.
 */
function shouldCompressType(contentType) {
    if (!contentType) return false;
    const base = String(contentType).split(';')[0].trim().toLowerCase();
    if (base.includes('event-stream')) return false;
    return COMPRESSIBLE_TYPES.has(base);
}

/**
 * Express middleware.
 *
 * `compression` skips HEAD and responses that already set Content-Encoding, and
 * it negotiates the encoding from Accept-Encoding itself. The filter narrows
 * that to the text types the console actually serves.
 *
 * When the package is not installed the middleware is a no-op: pages still
 * render, just uncompressed, and the operator can run `npm install` from the
 * panel instead of being locked out of it.
 */
function compressionMiddleware(req, res, next) {
    if (typeof compression !== 'function') {
        if (!warnedMissingCompression) {
            warnedMissingCompression = true;
            const reason = compressionLoadError ? compressionLoadError.message : 'module not found';
            console.warn(
                `[compression] disabled — the 'compression' package is unavailable (${reason}). `
                + 'The console keeps serving uncompressed responses; run npm install to restore it.'
            );
        }
        return next();
    }
    return compression({
        threshold: MIN_BYTES,
        filter: (request, response) => shouldCompressType(response.getHeader('Content-Type')),
    })(req, res, next);
}

/** True when the compression package loaded and responses can be compressed. */
function isCompressionAvailable() {
    return typeof compression === 'function';
}

module.exports = {
    compressionMiddleware,
    MIN_BYTES,
    shouldCompressType,
    isCompressionAvailable,
};
