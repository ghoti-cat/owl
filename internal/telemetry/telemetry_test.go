//go:build linux

package telemetry

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
)

func TestComputeCPUTimesUsagePercent(t *testing.T) {
	t.Parallel()

	s1 := cpu.TimesStat{User: 1000, Nice: 100, System: 300, Idle: 8000, Iowait: 500, Irq: 50, Softirq: 50}
	s2 := cpu.TimesStat{User: 1250, Nice: 100, System: 450, Idle: 8500, Iowait: 600, Irq: 50, Softirq: 50}

	// s1: total=10000, busy=1500
	// s2: total=11000, busy=1900 -> deltaTotal=1000, deltaBusy=400 -> 40.0%
	if got := computeCPUTimesUsagePercent(s1, s2); math.Abs(got-40.0) > 0.01 {
		t.Fatalf("computeCPUTimesUsagePercent = %.2f, want 40.0", got)
	}

	// Counter regression / zero delta must clamp to 0%.
	if got := computeCPUTimesUsagePercent(s2, s1); got != 0 {
		t.Fatalf("regression usage = %.2f, want 0", got)
	}
	if got := computeCPUTimesUsagePercent(s1, s1); got != 0 {
		t.Fatalf("zero delta usage = %.2f, want 0", got)
	}

	// 100% busy case.
	busy := s1
	busy.User += 500
	if got := computeCPUTimesUsagePercent(s1, busy); got != 100.0 {
		t.Fatalf("full busy usage = %.2f, want 100.0", got)
	}
}

func TestIntelI915SysfsRC6AndFDInfoDelta(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	procRoot := filepath.Join(root, "proc")
	sysRoot := filepath.Join(root, "sys")
	devRoot := filepath.Join(root, "dev")

	// Set up /proc/stat, /proc/cpuinfo, /proc/meminfo.
	writeTestFile(t, filepath.Join(procRoot, "stat"), "cpu  1000 0 500 8500 0 0 0 0 0 0\n")
	writeTestFile(t, filepath.Join(procRoot, "cpuinfo"), "model name : Intel(R) Core(TM) i7-7700 CPU @ 3.60GHz\n")
	writeTestFile(t, filepath.Join(procRoot, "meminfo"), "MemTotal: 16000000 kB\nMemAvailable: 12000000 kB\n")

	// Set up Intel HD Graphics 630 (0x5912, i915) on card0.
	card0 := filepath.Join(sysRoot, "class", "drm", "card0")
	writeTestFile(t, filepath.Join(card0, "device", "vendor"), "0x8086\n")
	writeTestFile(t, filepath.Join(card0, "device", "device"), "0x5912\n")
	writeTestFile(t, filepath.Join(card0, "device", "uevent"), "DRIVER=i915\nPCI_ID=8086:5912\n")
	writeTestFile(t, filepath.Join(card0, "gt_act_freq_mhz"), "950\n")
	writeTestFile(t, filepath.Join(card0, "gt_max_freq_mhz"), "1150\n")
	writeTestFile(t, filepath.Join(card0, "power", "rc6_residency_ms"), "10000\n")
	// Add a connector symlink/dir entry that must be ignored by card[0-9]* filter.
	writeTestFile(t, filepath.Join(sysRoot, "class", "drm", "card0-HDMI-A-1", "status"), "disconnected\n")

	// Set up /proc/<pid>/fdinfo/* with duplicated drm-client-id (42) across two FDs,
	// plus a second distinct client (99) for VAAPI video transcoding.
	fdClient42 := `pos:	0
flags:	02100002
drm-driver:	i915
drm-client-id:	42
drm-engine-render:	100000000 ns
drm-engine-video:	0 ns
`
	fdClient99 := `pos:	0
drm-driver:	i915
drm-client-id:	99
drm-engine-render:	0 ns
drm-engine-video:	200000000 ns
drm-engine-video-enhance:	50000000 ns
`
	writeTestFile(t, filepath.Join(procRoot, "101", "fdinfo", "5"), fdClient42)
	writeTestFile(t, filepath.Join(procRoot, "101", "fdinfo", "6"), fdClient42) // duplicate client-id must be deduplicated
	writeTestFile(t, filepath.Join(procRoot, "202", "fdinfo", "8"), fdClient99)
	writeTestFile(t, filepath.Join(procRoot, "202", "fdinfo", "9"), "pos:\t0\nflags:\t00\n") // non-drm fd

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	collector := newLinuxCollector(procRoot, sysRoot, devRoot, func() time.Time { return now }, nil)
	collector.prime(context.Background())

	// Advance wall clock by 1000ms.
	// RC6 advances by 600ms -> rc6BusyPct = 40.0%.
	// Client 42 render advances by 300ms (duplicated on fd 5 & 6) -> renderPct = 30.0% (NOT 60%!).
	// Client 99 video + video-enhance advances by 150ms + 50ms = 200ms -> videoPct = 20.0%.
	// engineSum = 50.0% > rc6BusyPct (40.0%) -> UsagePercent = 50.0%.
	now = now.Add(1 * time.Second)
	writeTestFile(t, filepath.Join(procRoot, "stat"), "cpu  1200 0 600 9200 0 0 0 0 0 0\n")
	writeTestFile(t, filepath.Join(card0, "power", "rc6_residency_ms"), "10600\n")
	fdClient42Next := `pos:	0
drm-driver:	i915
drm-client-id:	42
drm-engine-render:	400000000 ns
drm-engine-video:	0 ns
`
	fdClient99Next := `pos:	0
drm-driver:	i915
drm-client-id:	99
drm-engine-render:	0 ns
drm-engine-video:	350000000 ns
drm-engine-video-enhance:	100000000 ns
`
	writeTestFile(t, filepath.Join(procRoot, "101", "fdinfo", "5"), fdClient42Next)
	writeTestFile(t, filepath.Join(procRoot, "101", "fdinfo", "6"), fdClient42Next)
	writeTestFile(t, filepath.Join(procRoot, "202", "fdinfo", "8"), fdClient99Next)

	got := collector.sample(context.Background())

	if !got.gpu.Available {
		t.Fatal("expected Intel i915 GPU to be available")
	}
	if got.gpu.Name != "Intel HD Graphics 630" {
		t.Fatalf("gpu.Name = %q, want %q", got.gpu.Name, "Intel HD Graphics 630")
	}
	if got.gpu.Driver != "i915" {
		t.Fatalf("gpu.Driver = %q, want i915", got.gpu.Driver)
	}
	if got.gpu.FreqMHz != 950 || got.gpu.MaxFreqMHz != 1150 {
		t.Fatalf("gpu freq = %d/%d MHz, want 950/1150", got.gpu.FreqMHz, got.gpu.MaxFreqMHz)
	}
	if got.gpu.RenderPercent == nil || math.Abs(*got.gpu.RenderPercent-30.0) > 0.01 {
		t.Fatalf("gpu.RenderPercent = %v, want 30.0", got.gpu.RenderPercent)
	}
	if got.gpu.VideoPercent == nil || math.Abs(*got.gpu.VideoPercent-20.0) > 0.01 {
		t.Fatalf("gpu.VideoPercent = %v, want 20.0", got.gpu.VideoPercent)
	}
	if math.Abs(got.gpu.UsagePercent-50.0) > 0.01 {
		t.Fatalf("gpu.UsagePercent = %.2f, want 50.0 (max of rc6 40.0 and render+video 50.0)", got.gpu.UsagePercent)
	}

	// Second tick where RC6 busy (75%) exceeds fdinfo engine sum (10%).
	now = now.Add(1 * time.Second)
	writeTestFile(t, filepath.Join(card0, "power", "rc6_residency_ms"), "10850\n") // delta 250ms idle -> 75% busy
	fdClient42Third := `pos:	0
drm-driver:	i915
drm-client-id:	42
drm-engine-render:	500000000 ns
drm-engine-video:	0 ns
`
	writeTestFile(t, filepath.Join(procRoot, "101", "fdinfo", "5"), fdClient42Third)
	writeTestFile(t, filepath.Join(procRoot, "101", "fdinfo", "6"), fdClient42Third)

	got2 := collector.sample(context.Background())
	if math.Abs(got2.gpu.UsagePercent-75.0) > 0.01 {
		t.Fatalf("second tick gpu.UsagePercent = %.2f, want 75.0 (rc6 busy dominates)", got2.gpu.UsagePercent)
	}
	if got2.gpu.RenderPercent == nil || math.Abs(*got2.gpu.RenderPercent-10.0) > 0.01 {
		t.Fatalf("second tick gpu.RenderPercent = %v, want 10.0", got2.gpu.RenderPercent)
	}
	if got2.gpu.VideoPercent == nil || math.Abs(*got2.gpu.VideoPercent-0.0) > 0.01 {
		t.Fatalf("second tick gpu.VideoPercent = %v, want 0.0", got2.gpu.VideoPercent)
	}
}

func TestQEMUAndVirtualGPUExclusion(t *testing.T) {
	t.Parallel()

	t.Run("qemu_only_returns_unavailable", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		procRoot := filepath.Join(root, "proc")
		sysRoot := filepath.Join(root, "sys")
		devRoot := filepath.Join(root, "dev")

		card0 := filepath.Join(sysRoot, "class", "drm", "card0")
		writeTestFile(t, filepath.Join(card0, "device", "vendor"), "0x1234\n")
		writeTestFile(t, filepath.Join(card0, "device", "device"), "0x1111\n")
		writeTestFile(t, filepath.Join(card0, "device", "uevent"), "DRIVER=bochs-drm\n")

		card1 := filepath.Join(sysRoot, "class", "drm", "card1")
		writeTestFile(t, filepath.Join(card1, "device", "vendor"), "0x1af4\n")
		writeTestFile(t, filepath.Join(card1, "device", "device"), "0x1050\n")
		writeTestFile(t, filepath.Join(card1, "device", "uevent"), "DRIVER=virtio_gpu\n")

		card2 := filepath.Join(sysRoot, "class", "drm", "card2")
		writeTestFile(t, filepath.Join(card2, "device", "vendor"), "0x1a03\n")
		writeTestFile(t, filepath.Join(card2, "device", "device"), "0x2000\n")
		writeTestFile(t, filepath.Join(card2, "device", "uevent"), "DRIVER=ast\n")

		collector := newLinuxCollector(procRoot, sysRoot, devRoot, time.Now, nil)
		got := collector.sample(context.Background())
		if got.gpu.Available {
			t.Fatalf("expected virtual GPUs to be ignored, got %+v", got.gpu)
		}
	})

	t.Run("skips_qemu_card0_and_picks_intel_card1", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		procRoot := filepath.Join(root, "proc")
		sysRoot := filepath.Join(root, "sys")
		devRoot := filepath.Join(root, "dev")

		card0 := filepath.Join(sysRoot, "class", "drm", "card0")
		writeTestFile(t, filepath.Join(card0, "device", "vendor"), "0x1234\n")
		writeTestFile(t, filepath.Join(card0, "device", "device"), "0x1111\n")
		writeTestFile(t, filepath.Join(card0, "device", "uevent"), "DRIVER=bochs-drm\n")

		card1 := filepath.Join(sysRoot, "class", "drm", "card1")
		writeTestFile(t, filepath.Join(card1, "device", "vendor"), "0x8086\n")
		writeTestFile(t, filepath.Join(card1, "device", "device"), "0x3e92\n")
		writeTestFile(t, filepath.Join(card1, "device", "uevent"), "DRIVER=i915\n")
		writeTestFile(t, filepath.Join(card1, "gt", "gt0", "rps_act_freq_mhz"), "700\n")
		writeTestFile(t, filepath.Join(card1, "gt", "gt0", "rps_max_freq_mhz"), "1200\n")
		writeTestFile(t, filepath.Join(card1, "gt", "gt0", "rc6_residency_ms"), "5000\n")

		collector := newLinuxCollector(procRoot, sysRoot, devRoot, time.Now, nil)
		got := collector.sample(context.Background())
		if !got.gpu.Available || got.gpu.Name != "Intel UHD Graphics 630" || got.gpu.FreqMHz != 700 || got.gpu.MaxFreqMHz != 1200 {
			t.Fatalf("unexpected GPU metrics: %+v", got.gpu)
		}
	})
}

func TestAMDAndNvidiaGPU(t *testing.T) {
	t.Parallel()

	t.Run("amdgpu", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		sysRoot := filepath.Join(root, "sys")
		card0 := filepath.Join(sysRoot, "class", "drm", "card0")
		writeTestFile(t, filepath.Join(card0, "device", "vendor"), "0x1002\n")
		writeTestFile(t, filepath.Join(card0, "device", "device"), "0x1638\n")
		writeTestFile(t, filepath.Join(card0, "device", "uevent"), "DRIVER=amdgpu\n")
		writeTestFile(t, filepath.Join(card0, "device", "gpu_busy_percent"), "42\n")

		collector := newLinuxCollector(filepath.Join(root, "proc"), sysRoot, filepath.Join(root, "dev"), time.Now, nil)
		got := collector.sample(context.Background())
		if !got.gpu.Available || got.gpu.Driver != "amdgpu" || got.gpu.UsagePercent != 42.0 {
			t.Fatalf("unexpected amdgpu metrics: %+v", got.gpu)
		}
	})

	t.Run("nvidia_smi", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		devRoot := filepath.Join(root, "dev")
		writeTestFile(t, filepath.Join(devRoot, "nvidia0"), "")

		fakeNVSMI := func(_ context.Context) (string, error) {
			return "67, NVIDIA GeForce RTX 3060\n", nil
		}
		collector := newLinuxCollector(filepath.Join(root, "proc"), filepath.Join(root, "sys"), devRoot, time.Now, fakeNVSMI)
		got := collector.sample(context.Background())
		if !got.gpu.Available || got.gpu.Driver != "nvidia" || got.gpu.UsagePercent != 67.0 || got.gpu.Name != "NVIDIA GeForce RTX 3060" {
			t.Fatalf("unexpected nvidia metrics: %+v", got.gpu)
		}
	})
}

func TestIntelGPUNameFallback(t *testing.T) {
	t.Parallel()

	if got := intelGPUName("0x5912"); got != "Intel HD Graphics 630" {
		t.Fatalf("0x5912 = %q", got)
	}
	if got := intelGPUName("0x5916"); got != "Intel HD/UHD Graphics 620" {
		t.Fatalf("0x5916 = %q", got)
	}
	if got := intelGPUName("0x3e98"); got != "Intel UHD Graphics 630" {
		t.Fatalf("0x3e98 = %q", got)
	}
	if got := intelGPUName("0x9999"); got != "Intel Integrated Graphics [0x9999]" {
		t.Fatalf("fallback = %q", got)
	}
}

func TestDiskUsageFsidDeduplicationAndParentWalk(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	primaryDir := filepath.Join(root, "primary")
	camSubdir := filepath.Join(root, "primary", "cam-garage", "not-created-yet")
	hdd2Dir := filepath.Join(root, "hdd2")
	hdd2NewCam := filepath.Join(hdd2Dir, "cam-front")

	if err := os.MkdirAll(primaryDir, 0o755); err != nil {
		t.Fatalf("mkdir primary: %v", err)
	}
	if err := os.MkdirAll(hdd2Dir, 0o755); err != nil {
		t.Fatalf("mkdir hdd2: %v", err)
	}

	fakeStat := func(resolved string) (rawDiskStat, error) {
		switch resolved {
		case primaryDir:
			return rawDiskStat{
				deviceID:   "aaa111-bbb222",
				totalBytes: 1000 * 1024 * 1024,
				freeBytes:  250 * 1024 * 1024,
			}, nil
		case hdd2Dir:
			return rawDiskStat{
				deviceID:   "ccc333-ddd444",
				totalBytes: 2000 * 1024 * 1024,
				freeBytes:  1500 * 1024 * 1024,
			}, nil
		default:
			t.Fatalf("unexpected resolved path %q", resolved)
			return rawDiskStat{}, nil
		}
	}

	disks := diskUsageWithStat([]DiskTarget{
		{Path: "", Label: "IgnoredEmpty"},
		{Path: primaryDir, Label: "Primary"},
		{Path: camSubdir, Label: "Garage"}, // walks up to primaryDir, same Fsid -> deduplicated!
		{Path: hdd2NewCam, Label: "HDD2"},  // walks up to hdd2Dir, distinct Fsid -> kept!
	}, fakeStat)

	if len(disks) != 2 {
		t.Fatalf("len(disks) = %d, want 2: %+v", len(disks), disks)
	}
	if disks[0].Label != "Primary" || disks[0].DeviceID != "aaa111-bbb222" || disks[0].UsagePercent != 75.0 {
		t.Fatalf("disks[0] = %+v, want Primary 75%%", disks[0])
	}
	if disks[1].Label != "HDD2" || disks[1].Path != hdd2NewCam || disks[1].DeviceID != "ccc333-ddd444" || disks[1].UsagePercent != 25.0 {
		t.Fatalf("disks[1] = %+v, want HDD2 25%%", disks[1])
	}

	// Empty targets must return non-nil slice for clean JSON [].
	empty := DiskUsage(nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("DiskUsage(nil) = %#v, want non-nil empty slice", empty)
	}

	// Live statfs on two subdirs in the same TempDir deduplicates to 1 filesystem.
	liveDisks := DiskUsage([]DiskTarget{
		{Path: primaryDir, Label: "Primary"},
		{Path: filepath.Join(primaryDir, "future-camera"), Label: "Future"},
	})
	if len(liveDisks) != 1 {
		t.Fatalf("live DiskUsage len = %d, want 1: %+v", len(liveDisks), liveDisks)
	}
	if liveDisks[0].Label != "Primary" || liveDisks[0].TotalBytes == 0 || liveDisks[0].DeviceID == "" {
		t.Fatalf("unexpected live DiskMetrics: %+v", liveDisks[0])
	}
}

func TestSamplerLifecycleAndConcurrency(t *testing.T) {
	t.Parallel()

	// Closing without Start must be safe.
	unstarted := NewSampler(0)
	if unstarted.interval != DefaultInterval {
		t.Fatalf("default interval = %v, want %v", unstarted.interval, DefaultInterval)
	}
	unstarted.Close()
	unstarted.Close()

	// Custom fake collector to verify prime -> 40ms initial sample -> periodic updates -> Close.
	var mu sync.Mutex
	primed := false
	samples := 0
	fake := &fakeCollector{
		onPrime: func() {
			mu.Lock()
			primed = true
			mu.Unlock()
		},
		onSample: func() sampleData {
			mu.Lock()
			defer mu.Unlock()
			samples++
			render := 12.5
			video := 25.0
			return sampleData{
				cpu: CPUMetrics{
					UsagePercent: float64(samples) * 10,
					Cores:        8,
					Model:        "Synthetic CPU",
				},
				gpu: GPUMetrics{
					Available:     true,
					UsagePercent:  37.5,
					RenderPercent: &render,
					VideoPercent:  &video,
					Name:          "Intel HD Graphics 630",
					Driver:        "i915",
				},
				memory: MemoryMetrics{
					UsedBytes:      4 << 30,
					AvailableBytes: 12 << 30,
					TotalBytes:     16 << 30,
					UsagePercent:   25.0,
				},
				sampledAt: time.Now().UTC(),
			}
		},
	}

	s := newSamplerWithCollector(25*time.Millisecond, fake)
	ctx := t.Context()

	s.Start(ctx)
	s.Start(ctx) // idempotent

	dir := t.TempDir()
	snap := s.Snapshot([]DiskTarget{{Path: dir, Label: "Primary"}})

	mu.Lock()
	wasPrimed := primed
	mu.Unlock()
	if !wasPrimed {
		t.Fatal("expected Start to prime collector")
	}
	if snap.SampledAt.IsZero() || snap.CPU.UsagePercent == 0 {
		t.Fatalf("expected initial sample immediately after Start, got %+v", snap)
	}
	if len(snap.Disks) != 1 || snap.Disk.Label != "Primary" {
		t.Fatalf("unexpected snapshot disks: disk=%+v disks=%+v", snap.Disk, snap.Disks)
	}

	// Mutating returned GPU pointers must not affect subsequent snapshots.
	*snap.GPU.RenderPercent = 99.9
	snap2 := s.Snapshot(nil)
	if snap2.GPU.RenderPercent == nil || *snap2.GPU.RenderPercent == 99.9 {
		t.Fatalf("GPU RenderPercent pointer was aliased: %v", snap2.GPU.RenderPercent)
	}
	if snap2.Disks == nil {
		t.Fatal("Snapshot.Disks must be non-nil even when targets is nil")
	}

	// Verify JSON serialization matches contract field names.
	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("json.Marshal(snap) error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal error = %v", err)
	}
	for _, key := range []string{"cpu", "gpu", "memory", "disk", "disks", "sampled_at"} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("JSON missing expected key %q: %s", key, string(raw))
		}
	}

	// Concurrent snapshot calls during background ticking under -race.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 5 {
				_ = s.Snapshot([]DiskTarget{{Path: dir, Label: "Primary"}})
				time.Sleep(5 * time.Millisecond)
			}
		})
	}
	wg.Wait()

	s.Close()
	s.Close()

	// Live host smoke test.
	hostSampler := NewSampler(time.Second)
	hostSampler.Start(context.Background())
	hostSnap := hostSampler.Snapshot([]DiskTarget{{Path: dir, Label: "Primary"}})
	hostSampler.Close()
	if hostSnap.CPU.Cores <= 0 || hostSnap.Memory.TotalBytes == 0 || hostSnap.SampledAt.IsZero() {
		t.Fatalf("unexpected live host snapshot: %+v", hostSnap)
	}
}

type fakeCollector struct {
	onPrime  func()
	onSample func() sampleData
}

func (f *fakeCollector) prime(_ context.Context) {
	if f.onPrime != nil {
		f.onPrime()
	}
}

func (f *fakeCollector) sample(_ context.Context) sampleData {
	if f.onSample != nil {
		return f.onSample()
	}
	return sampleData{}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
