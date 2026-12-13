package telemetry

import (
	"context"
	"sync"
	"time"
)

const (
	// DefaultInterval is the default background polling interval for Sampler.
	DefaultInterval = 2 * time.Second

	initialDeltaDelay = 40 * time.Millisecond
)

type sampleData struct {
	cpu       CPUMetrics
	gpu       GPUMetrics
	memory    MemoryMetrics
	sampledAt time.Time
}

type platformCollector interface {
	prime(ctx context.Context)
	sample(ctx context.Context) sampleData
}

// Sampler periodically collects host CPU, GPU, and memory metrics in the
// background and serves thread-safe snapshots merged with live disk usage.
type Sampler struct {
	interval  time.Duration
	collector platformCollector

	mu      sync.RWMutex
	latest  sampleData
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}

	sampleMu sync.Mutex
}

// NewSampler creates a Sampler with the requested polling interval.
// If interval <= 0, DefaultInterval (2s) is used.
func NewSampler(interval time.Duration) *Sampler {
	if interval <= 0 {
		interval = DefaultInterval
	}
	return newSamplerWithCollector(interval, newPlatformCollector())
}

func newSamplerWithCollector(interval time.Duration, collector platformCollector) *Sampler {
	if interval <= 0 {
		interval = DefaultInterval
	}
	return &Sampler{
		interval:  interval,
		collector: collector,
	}
}

// Start begins background sampling. On Linux it primes counters and waits
// briefly (40ms) for an initial two-point sample so the first Snapshot call
// already contains a fresh CPU/GPU utilization reading.
func (s *Sampler) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.started = true
	s.cancel = cancel
	s.done = done
	s.mu.Unlock()

	s.primeAndSample(runCtx)

	go s.loop(runCtx, done)
}

// Close stops background sampling and waits for the sampler goroutine to exit.
// Calling Close multiple times or before Start is safe.
func (s *Sampler) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	cancel := s.cancel
	done := s.done
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// Snapshot returns the latest sampled CPU, GPU, and memory metrics combined
// with live deduplicated filesystem usage for targets.
func (s *Sampler) Snapshot(targets []DiskTarget) Snapshot {
	s.mu.RLock()
	latest := s.latest
	s.mu.RUnlock()

	if latest.sampledAt.IsZero() {
		latest = s.collectOnce(context.Background())
	}

	disks := DiskUsage(targets)
	snap := Snapshot{
		CPU:       latest.cpu,
		GPU:       cloneGPUMetrics(latest.gpu),
		Memory:    latest.memory,
		Disks:     disks,
		SampledAt: latest.sampledAt,
	}
	if len(disks) > 0 {
		snap.Disk = disks[0]
	}
	return snap
}

func (s *Sampler) primeAndSample(ctx context.Context) {
	s.sampleMu.Lock()
	s.collector.prime(ctx)
	s.sampleMu.Unlock()

	timer := time.NewTimer(initialDeltaDelay)
	select {
	case <-ctx.Done():
		timer.Stop()
	case <-timer.C:
	}

	s.collectOnce(ctx)
}

func (s *Sampler) collectOnce(ctx context.Context) sampleData {
	s.sampleMu.Lock()
	data := s.collector.sample(ctx)
	s.sampleMu.Unlock()

	if data.sampledAt.IsZero() {
		data.sampledAt = time.Now().UTC()
	}

	s.mu.Lock()
	s.latest = data
	s.mu.Unlock()
	return data
}

func (s *Sampler) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.collectOnce(ctx)
		}
	}
}
