// Package procutil provides subprocess output utilities.
package procutil

import (
	"strings"
	"sync"
)

// DefaultTailLimit is the default maximum number of trailing bytes retained
// by TailBuffer when a non-positive limit is provided.
const DefaultTailLimit = 4096

// TailBuffer is a concurrency-safe bounded io.Writer that retains the most
// recent limit bytes written to it (suitable for capturing subprocess stderr
// without unbounded memory growth or blocking the child process).
type TailBuffer struct {
	mu   sync.Mutex
	buf  []byte
	pos  int
	full bool
}

// NewTailBuffer constructs a TailBuffer retaining up to limit trailing bytes.
// When limit <= 0, DefaultTailLimit (4 KiB) is used.
func NewTailBuffer(limit int) *TailBuffer {
	if limit <= 0 {
		limit = DefaultTailLimit
	}
	return &TailBuffer{buf: make([]byte, limit)}
}

// Write appends p to the ring buffer, overwriting the oldest bytes once the
// configured limit is exceeded. It always returns len(p), nil.
func (b *TailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.buf) == 0 {
		b.buf = make([]byte, DefaultTailLimit)
	}
	n := len(p)
	capLen := len(b.buf)
	if n == 0 {
		return 0, nil
	}
	if n >= capLen {
		copy(b.buf, p[n-capLen:])
		b.pos = 0
		b.full = true
		return n, nil
	}
	first := min(n, capLen-b.pos)
	copy(b.buf[b.pos:], p[:first])
	if first < n {
		copy(b.buf[0:], p[first:])
		b.full = true
	}
	b.pos = (b.pos + n) % capLen
	if b.pos == 0 {
		b.full = true
	}
	return n, nil
}

// String returns the retained tail bytes in chronological order with leading
// and trailing whitespace trimmed.
func (b *TailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if len(b.buf) == 0 {
		return ""
	}
	if !b.full {
		return strings.TrimSpace(string(b.buf[:b.pos]))
	}
	out := make([]byte, len(b.buf))
	tail := copy(out, b.buf[b.pos:])
	copy(out[tail:], b.buf[:b.pos])
	return strings.TrimSpace(string(out))
}
