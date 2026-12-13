//go:build linux || darwin

package telemetry

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/shirou/gopsutil/v4/disk"
)

type rawDiskStat struct {
	deviceID   string
	totalBytes uint64
	freeBytes  uint64
}

type diskStatFunc func(path string) (rawDiskStat, error)

// DiskUsage measures filesystem capacity for each target path, walking up to
// the nearest existing parent directory if a subdirectory does not exist yet.
// Targets sharing the same filesystem Fsid are deduplicated, keeping the first
// target's path and label. The returned slice is always non-nil.
func DiskUsage(targets []DiskTarget) []DiskMetrics {
	return diskUsageWithStat(targets, statfsPath)
}

func diskUsageWithStat(targets []DiskTarget, statFn diskStatFunc) []DiskMetrics {
	disks := make([]DiskMetrics, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))

	for _, target := range targets {
		cleanPath := strings.TrimSpace(target.Path)
		if cleanPath == "" {
			continue
		}
		cleanPath = filepath.Clean(cleanPath)

		resolved, err := nearestExistingDir(cleanPath)
		if err != nil {
			continue
		}
		raw, err := statFn(resolved)
		if err != nil {
			continue
		}

		if raw.deviceID != "" {
			if _, dup := seen[raw.deviceID]; dup {
				continue
			}
			seen[raw.deviceID] = struct{}{}
		}

		var used uint64
		if raw.totalBytes >= raw.freeBytes {
			used = raw.totalBytes - raw.freeBytes
		}
		var usagePct float64
		if raw.totalBytes > 0 {
			usagePct = clampPercent(float64(used) / float64(raw.totalBytes) * 100.0)
		}

		disks = append(disks, DiskMetrics{
			Path:         cleanPath,
			Label:        strings.TrimSpace(target.Label),
			DeviceID:     raw.deviceID,
			UsedBytes:    used,
			FreeBytes:    raw.freeBytes,
			TotalBytes:   raw.totalBytes,
			UsagePercent: usagePct,
		})
	}
	return disks
}

func nearestExistingDir(path string) (string, error) {
	cur := filepath.Clean(path)
	for {
		_, err := os.Stat(cur)
		if err == nil {
			return cur, nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		cur = parent
	}
}

func statfsPath(path string) (rawDiskStat, error) {
	usage, err := disk.UsageWithContext(context.Background(), path)
	if err != nil {
		return rawDiskStat{}, err
	}
	var devID string
	if info, statErr := os.Stat(path); statErr == nil {
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			devID = fmt.Sprintf("dev-%x", st.Dev)
		}
	}
	return rawDiskStat{
		deviceID:   devID,
		totalBytes: usage.Total,
		freeBytes:  usage.Free,
	}, nil
}
