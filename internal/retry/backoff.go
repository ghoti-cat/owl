// Package retry provides context-aware exponential backoff helpers.
package retry

import (
	"context"
	"math"
	"time"
)

const (
	defaultInitialBackoff = 500 * time.Millisecond
	defaultMultiplier     = 2.0
)

// Backoff tracks exponential backoff delays capped at Max.
// A zero-value Backoff uses a 500ms initial delay and a 2x multiplier.
type Backoff struct {
	Initial    time.Duration
	Max        time.Duration
	Multiplier float64

	current time.Duration
}

// Next returns the next delay and advances the internal backoff state.
func (b *Backoff) Next() time.Duration {
	initial := b.Initial
	if initial <= 0 {
		initial = defaultInitialBackoff
	}
	maxDelay := b.Max
	if maxDelay <= 0 || maxDelay < initial {
		maxDelay = initial
	}
	mult := b.Multiplier
	if mult <= 1 || math.IsNaN(mult) || math.IsInf(mult, 0) {
		mult = defaultMultiplier
	}

	delay := b.current
	if delay <= 0 {
		delay = initial
	}
	delay = min(delay, maxDelay)

	scaled := float64(delay) * mult
	if scaled >= float64(maxDelay) || scaled >= float64(math.MaxInt64) {
		b.current = maxDelay
	} else {
		b.current = max(time.Duration(scaled), delay)
	}
	return delay
}

// Reset restores the backoff sequence to its initial delay.
func (b *Backoff) Reset() {
	b.current = 0
}

// Wait sleeps for the next backoff duration or returns early with ctx.Err()
// if ctx is canceled.
func (b *Backoff) Wait(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	timer := time.NewTimer(b.Next())
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
