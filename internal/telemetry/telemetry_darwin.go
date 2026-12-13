//go:build darwin

package telemetry

import (
	"context"
	"time"
)

type darwinCollector struct {
	hostCollector
}

func newPlatformCollector() platformCollector {
	return &darwinCollector{
		hostCollector: newHostCollector(),
	}
}

func (c *darwinCollector) prime(ctx context.Context) {
	c.primeHost(ctx)
}

func (c *darwinCollector) sample(ctx context.Context) sampleData {
	return sampleData{
		cpu:       c.sampleCPU(ctx),
		gpu:       GPUMetrics{Available: false},
		memory:    sampleHostMemory(ctx),
		sampledAt: time.Now().UTC(),
	}
}
