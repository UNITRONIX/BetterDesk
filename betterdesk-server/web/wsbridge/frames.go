package wsbridge

import "fmt"

// frameDecoder splits a raw RustDesk BytesCodec stream into complete payloads.
// The browser may split one frame across several WebSocket messages, so the
// decoder buffers until the declared payload length has arrived. It mirrors
// the Node proxy's createRelayFrameDecoder, including its growth cap.
type frameDecoder struct {
	buf []byte
	n   int
}

func (d *frameDecoder) feed(chunk []byte) ([][]byte, error) {
	needed := d.n + len(chunk)
	if needed > maxRelayFrameSize+4 {
		return nil, fmt.Errorf("frame buffer exceeds maximum size")
	}
	if needed > len(d.buf) {
		capacity := len(d.buf) * 2
		if capacity < needed {
			capacity = needed
		}
		if capacity < 4096 {
			capacity = 4096
		}
		if capacity > maxRelayFrameSize+4 {
			capacity = maxRelayFrameSize + 4
		}
		grown := make([]byte, capacity)
		copy(grown, d.buf[:d.n])
		d.buf = grown
	}
	copy(d.buf[d.n:], chunk)
	d.n += len(chunk)

	var frames [][]byte
	offset := 0
	for offset < d.n {
		headerLen := int(d.buf[offset]&0x03) + 1
		if d.n-offset < headerLen {
			break
		}
		var encoded uint64
		for i := 0; i < headerLen; i++ {
			encoded |= uint64(d.buf[offset+i]) << (8 * i)
		}
		payloadLen := int(encoded >> 2)
		if payloadLen > maxRelayFrameSize {
			return nil, fmt.Errorf("invalid relay payload length %d", payloadLen)
		}
		if d.n-offset-headerLen < payloadLen {
			break
		}
		start := offset + headerLen
		payload := make([]byte, payloadLen)
		copy(payload, d.buf[start:start+payloadLen])
		frames = append(frames, payload)
		offset = start + payloadLen
	}
	if offset > 0 {
		remaining := d.n - offset
		copy(d.buf, d.buf[offset:d.n])
		d.n = remaining
	}
	if d.n == 0 && len(d.buf) > 1<<20 {
		d.buf = nil
	}
	return frames, nil
}
