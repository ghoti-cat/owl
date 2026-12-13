package retry

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestBackoffSequenceAndReset(t *testing.T) {
	b := Backoff{
		Initial: 100 * time.Millisecond,
		Max:     350 * time.Millisecond,
	}
	want := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		350 * time.Millisecond,
		350 * time.Millisecond,
	}
	for i, w := range want {
		if got := b.Next(); got != w {
			t.Fatalf("step %d: Next() = %v, want %v", i, got, w)
		}
	}

	b.Reset()
	if got := b.Next(); got != 100*time.Millisecond {
		t.Fatalf("after Reset: Next() = %v, want 100ms", got)
	}
}

func TestBackoffWaitSuccessAndCancel(t *testing.T) {
	b := Backoff{
		Initial: 5 * time.Millisecond,
		Max:     20 * time.Millisecond,
	}
	if err := b.Wait(context.Background()); err != nil {
		t.Fatalf("Wait(background) = %v, want nil", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.Wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait(already canceled) = %v, want context.Canceled", err)
	}

	slow := Backoff{
		Initial: 5 * time.Second,
		Max:     10 * time.Second,
	}
	tctx, tcancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer tcancel()
	if err := slow.Wait(tctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait(timeout) = %v, want context.DeadlineExceeded", err)
	}
}
