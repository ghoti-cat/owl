//go:build darwin

package telemetry

import (
	"context"
	"testing"
)

func TestDarwinCollectorSample(t *testing.T) {
	t.Parallel()

	c := newPlatformCollector()
	ctx := context.Background()
	c.prime(ctx)
	got := c.sample(ctx)
	if got.cpu.Cores <= 0 || got.memory.TotalBytes == 0 || got.sampledAt.IsZero() {
		t.Fatalf("unexpected darwin sample: %+v", got)
	}
}
