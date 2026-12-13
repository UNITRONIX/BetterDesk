package relay

import (
	"io"
	"testing"
)

// plainWriter deliberately implements only io.Writer, with no ReaderFrom path.
// io.Copy then falls back to its generic loop and allocates its own 32 KiB
// buffer; a net.Conn with bandwidth limiting wrapped around it behaves the same
// way in production.
type plainWriter struct{ n int64 }

func (w *plainWriter) Write(p []byte) (int, error) {
	w.n += int64(len(p))
	return len(p), nil
}

// BenchmarkCopyWithPool measures a single relay direction with the pooled
// buffer. allocs/op is 0 after the pool is warm.
func BenchmarkCopyWithPool(b *testing.B) {
	src := &repeatReader{chunk: make([]byte, copyBufSize), remaining: 1 << 20}
	b.SetBytes(1 << 20)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.remaining = 1 << 20
		dst := &plainWriter{}
		if _, err := copyWithPool(dst, src); err != nil {
			b.Fatalf("copy: %v", err)
		}
	}
}

// BenchmarkCopyPlain is the io.Copy baseline the pool replaces: one 32 KiB
// allocation per relay direction, per session.
func BenchmarkCopyPlain(b *testing.B) {
	src := &repeatReader{chunk: make([]byte, copyBufSize), remaining: 1 << 20}
	b.SetBytes(1 << 20)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		src.remaining = 1 << 20
		dst := &plainWriter{}
		if _, err := io.Copy(dst, src); err != nil {
			b.Fatalf("copy: %v", err)
		}
	}
}

type repeatReader struct {
	chunk     []byte
	remaining int
}

func (r *repeatReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > len(r.chunk) {
		n = len(r.chunk)
	}
	if n > r.remaining {
		n = r.remaining
	}
	copy(p, r.chunk[:n])
	r.remaining -= n
	return n, nil
}
