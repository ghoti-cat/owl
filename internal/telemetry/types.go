// Package telemetry collects pure-Go system resource metrics (CPU, iGPU/GPU,
// memory, and deduplicated filesystem disk capacity) on Linux and macOS.
package telemetry

import (
	"math"
	"time"
)

// CPUMetrics describes host CPU utilization and topology.
type CPUMetrics struct {
	UsagePercent float64 `json:"usage_percent"`
	Cores        int     `json:"cores"`
	Model        string  `json:"model,omitempty"`
}

// GPUMetrics describes host GPU/iGPU availability and utilization.
type GPUMetrics struct {
	Available     bool     `json:"available"`
	UsagePercent  float64  `json:"usage_percent"`
	RenderPercent *float64 `json:"render_percent,omitempty"`
	VideoPercent  *float64 `json:"video_percent,omitempty"`
	Name          string   `json:"name,omitempty"`
	Driver        string   `json:"driver,omitempty"`
	FreqMHz       int      `json:"freq_mhz,omitempty"`
	MaxFreqMHz    int      `json:"max_freq_mhz,omitempty"`
}

// MemoryMetrics describes host RAM utilization.
type MemoryMetrics struct {
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	TotalBytes     uint64  `json:"total_bytes"`
	UsagePercent   float64 `json:"usage_percent"`
}

// DiskTarget identifies a storage directory to measure with statfs.
type DiskTarget struct {
	Path  string
	Label string
}

// DiskMetrics describes filesystem capacity for a storage target.
type DiskMetrics struct {
	Path         string  `json:"path"`
	Label        string  `json:"label,omitempty"`
	DeviceID     string  `json:"device_id,omitempty"`
	UsedBytes    uint64  `json:"used_bytes"`
	FreeBytes    uint64  `json:"free_bytes"`
	TotalBytes   uint64  `json:"total_bytes"`
	UsagePercent float64 `json:"usage_percent"`
}

// Snapshot is a point-in-time view of host CPU, GPU, memory, and disk metrics.
type Snapshot struct {
	CPU       CPUMetrics    `json:"cpu"`
	GPU       GPUMetrics    `json:"gpu"`
	Memory    MemoryMetrics `json:"memory"`
	Disk      DiskMetrics   `json:"disk"`
	Disks     []DiskMetrics `json:"disks"`
	SampledAt time.Time     `json:"sampled_at"`
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	if v >= 100 {
		return 100
	}
	return math.Round(v*10) / 10
}

func float64Ptr(v float64) *float64 {
	c := v
	return &c
}

func cloneGPUMetrics(g GPUMetrics) GPUMetrics {
	out := g
	if g.RenderPercent != nil {
		out.RenderPercent = float64Ptr(*g.RenderPercent)
	}
	if g.VideoPercent != nil {
		out.VideoPercent = float64Ptr(*g.VideoPercent)
	}
	return out
}
