// Buffer reuse for the relay hot path.
//
// Every relay session runs two io.Copy calls. Without an explicit buffer each
// io.Copy allocates a 32 KiB slice on entry and drops it when the session ends,
// which is pure garbage pressure when a host cycles through many short remote
// sessions. A pool keeps that allocation out of the steady state.
//
// The pool is only used for buffers at or below copyBufSize. Anything larger
// (a 16 MiB peer frame, for example) is allocated normally so a burst of huge
// transfers cannot pin tens of megabytes in the pool forever.
package relay

import (
	"io"
	"sync"
)

const copyBufSize = 32 * 1024

var copyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, copyBufSize)
		return &buf
	},
}

func getCopyBuf() *[]byte {
	return copyBufPool.Get().(*[]byte)
}

func putCopyBuf(buf *[]byte) {
	if buf == nil || cap(*buf) != copyBufSize {
		return
	}
	copyBufPool.Put(buf)
}

// copyWithPool copies src into dst using a pooled buffer. It is a drop-in
// replacement for io.Copy on a relay pair.
func copyWithPool(dst io.Writer, src io.Reader) (int64, error) {
	buf := getCopyBuf()
	defer putCopyBuf(buf)
	return io.CopyBuffer(dst, src, *buf)
}
