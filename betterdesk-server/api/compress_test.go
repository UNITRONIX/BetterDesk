package api

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gzipBody(t *testing.T, body io.Reader) string {
	t.Helper()
	zr, err := gzip.NewReader(body)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	return string(out)
}

func TestCompressMiddlewareCompressesJSON(t *testing.T) {
	s := &Server{}
	payload := map[string]any{"devices": strings.Repeat("peer-data-", 500)}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(payload)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/peers", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding: got %q, want gzip", got)
	}
	if got := rec.Header().Get("Vary"); !strings.Contains(got, "Accept-Encoding") {
		t.Fatalf("Vary must include Accept-Encoding, got %q", got)
	}
	if rec.Header().Get("Content-Length") != "" {
		t.Fatal("compressed response must not keep a Content-Length of the raw body")
	}

	decoded := gzipBody(t, rec.Body)
	if !strings.Contains(decoded, "peer-data-") {
		t.Fatalf("decoded body lost payload: %q", decoded[:min(80, len(decoded))])
	}
	if len(rec.Body.Bytes()) >= len(decoded) {
		t.Fatalf("compressed size %d is not smaller than raw %d", rec.Body.Len(), len(decoded))
	}
}

func TestCompressMiddlewareLeavesSmallRepliesIdentity(t *testing.T) {
	s := &Server{}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok"}`))
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("small reply must stay identity, got Content-Encoding %q", got)
	}
	if rec.Body.String() != `{"status":"ok"}` {
		t.Fatalf("body changed: %q", rec.Body.String())
	}
	if got, want := rec.Header().Get("Content-Length"), "15"; got != want {
		t.Fatalf("Content-Length: got %q, want %q", got, want)
	}
}

func TestCompressMiddlewareSkipsWithoutAcceptEncoding(t *testing.T) {
	s := &Server{}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(bytes.Repeat([]byte("x"), 4096))
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/peers", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("must not compress without Accept-Encoding, got %q", got)
	}
	if rec.Body.Len() != 4096 {
		t.Fatalf("body length: got %d, want 4096", rec.Body.Len())
	}
}

func TestCompressMiddlewareSkipsBinaryTypes(t *testing.T) {
	s := &Server{}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		w.Write(bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, 1024))
	}))

	req := httptest.NewRequest(http.MethodGet, "/uploads/logo.png", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("binary content must not be gzipped, got %q", got)
	}
	if rec.Body.Len() != 4096 {
		t.Fatalf("body length: got %d, want 4096", rec.Body.Len())
	}
}

func TestCompressMiddlewarePreservesStatus(t *testing.T) {
	s := &Server{}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":"not found"}`))
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/missing", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status: got %d, want 404", rec.Code)
	}
}

func TestCompressMiddlewareEmptyBodyHasNoContentLengthMismatch(t *testing.T) {
	s := &Server{}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodDelete, "/api/peers/X", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status: got %d, want 204", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("204 must have an empty body, got %d bytes", rec.Body.Len())
	}
}

func TestCompressMiddlewareLeavesHeadContentLength(t *testing.T) {
	s := &Server{}
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", "1234")
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodHead, "/api/peers", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	// A HEAD response has no body, so the buffered wrapper would rewrite the
	// handler's Content-Length to 0 (#568).
	if got := rec.Header().Get("Content-Length"); got != "1234" {
		t.Fatalf("Content-Length: got %q, want 1234", got)
	}
	if got := rec.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("HEAD must not be given a Content-Encoding, got %q", got)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD must not send a body, got %d bytes", rec.Body.Len())
	}
}

func TestCompressMiddlewareFlushKeepsBodyOrder(t *testing.T) {
	s := &Server{}
	const tail = "after-flush"
	handler := s.compressMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("first-chunk;"))
		// Below compressMinBytes: the buffered head is still pending here.
		w.(http.Flusher).Flush()
		w.Write([]byte(tail))
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/stream", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	want := "first-chunk;" + tail
	if got := rec.Header().Get("Content-Encoding"); got == "gzip" {
		if decoded := gzipBody(t, rec.Body); decoded != want {
			t.Fatalf("decoded body: got %q, want %q", decoded, want)
		}
		return
	}
	if got := rec.Body.String(); got != want {
		t.Fatalf("body: got %q, want %q", got, want)
	}
}

func TestAcceptsGzip(t *testing.T) {
	cases := map[string]bool{
		"":                     false,
		"gzip":                 true,
		"gzip, deflate, br":    true,
		"deflate, gzip;q=0.8":  true,
		"identity":             false,
		"br":                   false,
		"GZIP":                 true,
	}
	for header, want := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			req.Header.Set("Accept-Encoding", header)
		}
		if got := acceptsGzip(req); got != want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", header, got, want)
		}
	}
}
