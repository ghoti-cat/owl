package procutil

import (
	"strings"
	"sync"
	"testing"
)

func TestTailBuffer(t *testing.T) {
	tb := NewTailBuffer(8)
	if got := tb.String(); got != "" {
		t.Fatalf("empty String() = %q, want empty", got)
	}

	_, _ = tb.Write([]byte("  abc "))
	if got := tb.String(); got != "abc" {
		t.Fatalf("partial write String() = %q, want %q", got, "abc")
	}

	// Wrap around the ring buffer.
	_, _ = tb.Write([]byte("12345"))
	if got := tb.String(); got != "bc 12345" {
		t.Fatalf("wrapped String() = %q, want %q", got, "bc 12345")
	}

	// Single write larger than capacity keeps trailing limit bytes.
	_, _ = tb.Write([]byte("0123456789ABCDEF"))
	if got := tb.String(); got != "89ABCDEF" {
		t.Fatalf("overflow write String() = %q, want %q", got, "89ABCDEF")
	}
}

func TestTailBufferZeroValueAndConcurrent(t *testing.T) {
	var tb TailBuffer
	if got := tb.String(); got != "" {
		t.Fatalf("zero-value String() = %q, want empty", got)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				_, _ = tb.Write([]byte("line-of-stderr\n"))
				_ = tb.String()
			}
		})
	}
	wg.Wait()

	if s := tb.String(); len(s) == 0 || len(s) > DefaultTailLimit {
		t.Fatalf("unexpected concurrent TailBuffer length: %d", len(s))
	}
	if !strings.Contains(tb.String(), "line-of-stderr") {
		t.Fatalf("expected stderr content in TailBuffer, got %q", tb.String())
	}
}
