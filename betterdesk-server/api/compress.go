// Response compression for the HTTP API.
//
// The panel's device list and peer payloads are JSON, which compresses about
// 5-8x. Before this middleware existed the API sent them uncompressed: 500
// peers produced ~830 KB of allocations and a proportionally large body over
// the wire on every list refresh.
//
// Deliberately hand-written: the server ships a single static binary with a
// minimal dependency set, and a gzip writer with a size threshold is ~100 lines.
// brotli is not implemented because the stdlib has no encoder; the browser
// falls back to gzip, which is what the panel used before anyway (nothing).
package api

import (
	"bufio"
	"compress/gzip"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const (
	// compressMinBytes is the threshold below which compression costs more than
	// it saves. Small JSON replies stay identity.
	compressMinBytes = 1024
)

// compressibleTypes lists the response types worth compressing. Binary payloads
// (images, protobuf, archives) and already-compressed formats are excluded.
var compressibleTypes = []string{
	"application/json",
	"text/plain",
	"text/html",
	"text/css",
	"application/javascript",
	"text/javascript",
	"application/xml",
	"image/svg+xml",
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, err := gzip.NewWriterLevel(nil, gzip.BestSpeed)
		if err != nil {
			// BestSpeed is a valid level, so this cannot happen.
			return nil
		}
		return w
	},
}

func acceptsGzip(r *http.Request) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		enc := strings.TrimSpace(part)
		if i := strings.IndexByte(enc, ';'); i != -1 {
			enc = enc[:i]
		}
		if strings.EqualFold(strings.TrimSpace(enc), "gzip") {
			return true
		}
	}
	return false
}

func isCompressibleType(contentType string) bool {
	if contentType == "" {
		return false
	}
	base := contentType
	if i := strings.IndexByte(base, ';'); i != -1 {
		base = base[:i]
	}
	base = strings.ToLower(strings.TrimSpace(base))
	for _, want := range compressibleTypes {
		if base == want {
			return true
		}
	}
	return false
}

// isStreamingResponse reports whether the handler is expected to hold the
// connection open. Streaming chunks must never be buffered for compression:
// the client would see nothing until the transfer ended.
func isStreamingResponse(r *http.Request) bool {
	if r.URL.Query().Get("stream") == "1" {
		return true
	}
	return strings.HasPrefix(r.URL.Path, "/api/cdap/devices/")
}

// compressMiddleware compresses eligible responses with gzip. It buffers the
// response up to compressMinBytes before deciding, so small replies are sent
// with their original Content-Length.
func (s *Server) compressMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !acceptsGzip(r) || isStreamingResponse(r) {
			next.ServeHTTP(w, r)
			return
		}
		// HEAD has no body to compress, and the wrapper would replace the
		// handler's Content-Length with the length of the (always empty)
		// buffered body.
		if r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		// WebSocket upgrades are hijacked; the wrapper must not interfere.
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			next.ServeHTTP(w, r)
			return
		}

		cw := &compressResponseWriter{
			ResponseWriter: w,
			status:         http.StatusOK,
			request:        r,
		}
		next.ServeHTTP(cw, r)
		cw.finish()
	})
}

// compressResponseWriter buffers the head of a response and switches to gzip
// once the body crosses compressMinBytes.
type compressResponseWriter struct {
	http.ResponseWriter
	request *http.Request

	status      int
	wroteHeader bool
	committed   bool // headers/body already flushed to the client

	buf      []byte
	gz       *gzip.Writer
	closed   bool
	hijacked bool
}

func (w *compressResponseWriter) WriteHeader(status int) {
	if w.wroteHeader || w.committed {
		return
	}
	w.wroteHeader = true
	w.status = status
}

func (w *compressResponseWriter) Write(p []byte) (int, error) {
	if w.hijacked {
		return 0, http.ErrHijacked
	}
	if w.committed {
		if w.gz != nil {
			return w.gz.Write(p)
		}
		header := w.ResponseWriter.Header()
		if header.Get("Content-Type") == "" && len(p) > 0 {
			header.Set("Content-Type", http.DetectContentType(p))
		}
		return w.ResponseWriter.Write(p)
	}

	// A single Write that already clears the threshold is compressed in place.
	// Buffering it first held the body twice, which showed up as ~750 KB extra
	// allocated per device-list request when the client sent Accept-Encoding.
	if len(w.buf) == 0 && len(p) >= compressMinBytes && w.mayCompress() {
		if err := w.startGzip(); err == nil {
			return w.gz.Write(p)
		}
		// The pool was exhausted: send this response as identity.
	}

	w.buf = append(w.buf, p...)
	if len(w.buf) < compressMinBytes {
		// Still below the threshold: keep buffering, report success so the
		// handler is not blocked or tricked into a short write.
		return len(p), nil
	}
	return len(p), w.commit(true)
}

// mayCompress reports whether this response is eligible for gzip, ignoring size.
func (w *compressResponseWriter) mayCompress() bool {
	header := w.ResponseWriter.Header()
	if header.Get("Content-Encoding") != "" || header.Get("Content-Range") != "" {
		return false
	}
	return isCompressibleType(header.Get("Content-Type"))
}

// startGzip switches the response to a gzip stream and emits the headers.
// The writer is acquired before the headers are written, so a pool miss leaves
// the response untouched instead of half-committed.
func (w *compressResponseWriter) startGzip() error {
	gz := gzipWriterPool.Get()
	if gz == nil {
		return errNoGzipWriter
	}
	writer := gz.(*gzip.Writer)

	header := w.ResponseWriter.Header()
	header.Del("Content-Length")
	header.Set("Content-Encoding", "gzip")
	// Vary must include Accept-Encoding or a shared cache would serve the
	// gzip body to a client that did not ask for it.
	appendVary(header, "Accept-Encoding")
	w.ResponseWriter.WriteHeader(w.status)
	w.committed = true

	writer.Reset(w.ResponseWriter)
	w.gz = writer
	return nil
}

// errNoGzipWriter means the pool handed back nothing usable. The response falls
// back to identity; it is not an error the caller has to handle.
var errNoGzipWriter = errors.New("api: no gzip writer available")

// commit flushes the buffered head. It is called either when the threshold is
// crossed or when the handler returns.
func (w *compressResponseWriter) commit(compress bool) error {
	if w.committed {
		return nil
	}
	w.committed = true

	header := w.ResponseWriter.Header()
	contentType := header.Get("Content-Type")

	// A handler may have set its own encoding (or length) already.
	if header.Get("Content-Encoding") != "" || header.Get("Content-Range") != "" {
		compress = false
	}
	if !isCompressibleType(contentType) {
		compress = false
	}
	// Never compress responses the caller asked to keep identity-sized.
	if header.Get("Content-Length") != "" && !compress {
		header.Del("Content-Encoding")
	}

	if header.Get("Content-Type") == "" && len(w.buf) > 0 {
		header.Set("Content-Type", http.DetectContentType(w.buf))
	}
	header.Del("Content-Length")
	if compress {
		header.Set("Content-Encoding", "gzip")
		// Vary must include Accept-Encoding or a shared cache would serve the
		// gzip body to a client that did not ask for it.
		appendVary(header, "Accept-Encoding")
		w.ResponseWriter.WriteHeader(w.status)
		gz := gzipWriterPool.Get()
		if gz == nil {
			// Pool exhausted or misconfigured: send identity rather than fail.
			header.Del("Content-Encoding")
			if header.Get("Content-Type") == "" && len(w.buf) > 0 {
				header.Set("Content-Type", http.DetectContentType(w.buf))
			}
			_, err := w.ResponseWriter.Write(w.buf)
			w.buf = nil
			return err
		}
		writer := gz.(*gzip.Writer)
		writer.Reset(w.ResponseWriter)
		w.gz = writer
		_, err := writer.Write(w.buf)
		w.buf = nil
		return err
	}

	header.Set("Content-Length", strconv.Itoa(len(w.buf)))
	w.ResponseWriter.WriteHeader(w.status)
	_, err := w.ResponseWriter.Write(w.buf)
	w.buf = nil
	return err
}

// finish ends the response: flushes any buffered body and releases the pooled
// gzip writer.
func (w *compressResponseWriter) finish() {
	if w.closed || w.hijacked {
		return
	}
	w.closed = true

	if !w.committed {
		// The handler produced less than compressMinBytes (or nothing at all).
		if err := w.commit(false); err != nil {
			return
		}
	}
	if w.gz != nil {
		_ = w.gz.Close()
		w.gz.Reset(nil)
		gzipWriterPool.Put(w.gz)
		w.gz = nil
	}
}

// Flush supports handlers that stream deliberately.
//
// The buffered head must be committed first: flushing the underlying writer
// before the buffer is written sent the client an empty block and then the body
// out of order. A deliberate flush is treated as "the handler wants this out
// now", so the buffered head is compressed when the type allows it.
func (w *compressResponseWriter) Flush() {
	if w.hijacked {
		return
	}
	if !w.committed {
		if err := w.commit(true); err != nil {
			return
		}
	}
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack lets WebSocket upgrades and raw connections pass through untouched.
func (w *compressResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := w.ResponseWriter.(http.Hijacker); ok {
		w.hijacked = true
		w.buf = nil
		return hj.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func appendVary(header http.Header, value string) {
	for _, existing := range header.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return
			}
		}
	}
	header.Add("Vary", value)
}
