package telemetry

import (
	"context"
	"runtime"
	"strings"
	"sync"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
)

type hostCollector struct {
	cores     int
	modelOnce sync.Once
	cpuModel  string

	hasPrevCPU bool
	prevCPU    cpu.TimesStat
}

func newHostCollector() hostCollector {
	return hostCollector{
		cores: runtime.NumCPU(),
	}
}

func (h *hostCollector) primeHost(ctx context.Context) {
	h.getCPUModel(ctx)
	if times, err := cpu.TimesWithContext(ctx, false); err == nil && len(times) > 0 {
		h.prevCPU = times[0]
		h.hasPrevCPU = true
	}
}

func (h *hostCollector) getCPUModel(ctx context.Context) string {
	h.modelOnce.Do(func() {
		infos, err := cpu.InfoWithContext(ctx)
		if err != nil {
			return
		}
		var fallback string
		for _, info := range infos {
			if name := strings.TrimSpace(info.ModelName); name != "" {
				h.cpuModel = name
				return
			}
			if fallback == "" {
				fallback = strings.TrimSpace(info.Model)
			}
		}
		h.cpuModel = fallback
	})
	return h.cpuModel
}

func (h *hostCollector) sampleCPU(ctx context.Context) CPUMetrics {
	out := CPUMetrics{
		Cores: h.cores,
		Model: h.getCPUModel(ctx),
	}
	times, err := cpu.TimesWithContext(ctx, false)
	if err != nil || len(times) == 0 {
		return out
	}
	curr := times[0]
	if h.hasPrevCPU {
		out.UsagePercent = computeCPUTimesUsagePercent(h.prevCPU, curr)
	}
	h.prevCPU = curr
	h.hasPrevCPU = true
	return out
}

func sampleHostMemory(ctx context.Context) MemoryMetrics {
	vm, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil || vm == nil {
		return MemoryMetrics{}
	}
	total := vm.Total
	avail := min(vm.Available, total)
	used := total - avail
	var usagePct float64
	if total > 0 {
		usagePct = clampPercent(float64(used) / float64(total) * 100.0)
	}
	return MemoryMetrics{
		UsedBytes:      used,
		AvailableBytes: avail,
		TotalBytes:     total,
		UsagePercent:   usagePct,
	}
}

func computeCPUTimesUsagePercent(prev, curr cpu.TimesStat) float64 {
	prevTotal, prevBusy := cpuTimesTotalBusy(prev)
	currTotal, currBusy := cpuTimesTotalBusy(curr)
	if currTotal <= prevTotal || currBusy <= prevBusy {
		return 0
	}
	return clampPercent((currBusy - prevBusy) / (currTotal - prevTotal) * 100.0)
}

func cpuTimesTotalBusy(t cpu.TimesStat) (total, busy float64) {
	total = t.User + t.System + t.Idle + t.Nice + t.Iowait + t.Irq + t.Softirq + t.Steal
	busy = total - t.Idle - t.Iowait
	return total, busy
}
