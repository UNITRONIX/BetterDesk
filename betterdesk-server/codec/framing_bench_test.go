package codec

import (
	"io"
	"net"
	"testing"
)

// copyConn copies every byte into a preallocated sink, the way a real socket
// write does. Without the copy a WriteTo against a counting stub measures
// nothing: the benchmark would report an impossibly fast result and hide the
// work the framing change actually removes (one full-frame user-space memcpy).
type copyConn struct {
	net.Conn
	sink []byte
	n    int
}

func (c *copyConn) Write(b []byte) (int, error) {
	n := copy(c.sink, b)
	c.n += n
	return n, nil
}

// WriteTo satisfies net.Buffers' fast path, still copying through the sink.
func (c *copyConn) WriteTo(buffers net.Buffers) (int64, error) {
	var total int64
	for _, buf := range buffers {
		n, err := c.Write(buf)
		total += int64(n)
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// BenchmarkWriteRawBytesMax measures writing a peer-sized frame. The relay
// bridges up to MaxPeerFrameSize (16 MiB) frames, so the per-frame allocation
// and copy here is the hot path for remote sessions.
func BenchmarkWriteRawBytesMax(b *testing.B) {
	sizes := []struct {
		name string
		size int
	}{
		{"64KB", 64 * 1024},
		{"1MB", 1024 * 1024},
	}

	for _, tc := range sizes {
		payload := make([]byte, tc.size)
		b.Run(tc.name, func(b *testing.B) {
			conn := &copyConn{sink: make([]byte, tc.size+8)}
			b.SetBytes(int64(tc.size))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if err := WriteRawBytesMax(conn, payload, MaxPeerFrameSize); err != nil {
					b.Fatalf("write: %v", err)
				}
			}
		})
	}
}

// BenchmarkReadRawBytesMax measures the read side of the same frame.
func BenchmarkReadRawBytesMax(b *testing.B) {
	const size = 64 * 1024
	payload := make([]byte, size)
	frame := append(encodeHeader(size), payload...)

	b.SetBytes(int64(size))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		conn := &readOnlyConn{data: frame}
		if _, err := ReadRawBytesMax(conn, 0, MaxPeerFrameSize); err != nil {
			b.Fatalf("read: %v", err)
		}
	}
}

type readOnlyConn struct {
	net.Conn
	data []byte
	off  int
}

func (c *readOnlyConn) Read(p []byte) (int, error) {
	if c.off >= len(c.data) {
		return 0, io.EOF
	}
	n := copy(p, c.data[c.off:])
	c.off += n
	return n, nil
}
