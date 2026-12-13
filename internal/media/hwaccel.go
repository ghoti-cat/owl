package media

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"
)

const (
	defaultVAAPIDevice = "/dev/dri/renderD128"
	hwProbeTimeout     = 3 * time.Second
)

type hwProbeRunner func(ctx context.Context, binPath string, args []string) error

type hwProbeEnv struct {
	goos        string
	lookPath    func(file string) (string, error)
	checkDevice func(path string) bool
	runProbe    hwProbeRunner
}

func defaultHWProbeEnv() hwProbeEnv {
	return hwProbeEnv{
		goos:        runtime.GOOS,
		lookPath:    exec.LookPath,
		checkDevice: deviceAccessible,
		runProbe:    runFFmpegProbeCmd,
	}
}

func deviceAccessible(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func runFFmpegProbeCmd(ctx context.Context, binPath string, args []string) error {
	pCtx, cancel := context.WithTimeout(ctx, hwProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(pCtx, binPath, args...)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	}
	return nil
}

func probeHWAccel(ctx context.Context, ffmpegBinary, configured, vaapiDevice string) HWAccelStatus {
	return probeHWAccelWithEnv(ctx, ffmpegBinary, configured, vaapiDevice, defaultHWProbeEnv())
}

func probeHWAccelWithEnv(ctx context.Context, ffmpegBinary, configured, vaapiDevice string, env hwProbeEnv) HWAccelStatus {
	bin := strings.TrimSpace(ffmpegBinary)
	if bin == "" {
		bin = "ffmpeg"
	}
	cfg := strings.ToLower(strings.TrimSpace(configured))
	if cfg == "" {
		cfg = HWAccelAuto
	}
	dev := strings.TrimSpace(vaapiDevice)
	if dev == "" {
		dev = defaultVAAPIDevice
	}

	status := HWAccelStatus{
		Configured:        cfg,
		SelectedBackend:   HWAccelUnavailable,
		AvailableBackends: []string{},
	}

	binPath, err := env.lookPath(bin)
	if err != nil {
		status.Detail = "ffmpeg binary not found in PATH"
		return status
	}
	status.FFmpegAvailable = true
	status.FFmpegPath = binPath

	candidates := buildHWProbeCandidates(cfg, dev, env)
	var details []string
	for _, cand := range candidates {
		if err := env.runProbe(ctx, binPath, cand.args); err == nil {
			status.AvailableBackends = append(status.AvailableBackends, cand.name)
		} else {
			details = append(details, fmt.Sprintf("%s: unavailable", cand.name))
		}
	}

	selected, detail := selectHWBackend(cfg, status.AvailableBackends, details)
	status.SelectedBackend = selected
	status.Detail = detail
	if selected == HWAccelVAAPI || selected == HWAccelVAAPIQP || selected == HWAccelQSV {
		status.Device = dev
	}
	return status
}

type hwProbeCandidate struct {
	name string
	args []string
}

func buildHWProbeCandidates(cfg, dev string, env hwProbeEnv) []hwProbeCandidate {
	var cands []hwProbeCandidate
	switch env.goos {
	case "darwin":
		if cfg == HWAccelAuto || cfg == HWAccelVideoToolbox {
			cands = append(cands, hwProbeCandidate{
				name: HWAccelVideoToolbox,
				args: probeArgsForBackend(HWAccelVideoToolbox, dev),
			})
		}
	case "linux":
		if cfg != HWAccelNone {
			hasDRI := env.checkDevice(dev)
			if (cfg == HWAccelAuto || cfg == HWAccelVAAPI) && hasDRI {
				cands = append(cands,
					hwProbeCandidate{name: HWAccelVAAPI, args: probeArgsForBackend(HWAccelVAAPI, dev)},
					hwProbeCandidate{name: HWAccelVAAPIQP, args: probeArgsForBackend(HWAccelVAAPIQP, dev)},
				)
			}
			if cfg == HWAccelNVENC || (cfg == HWAccelAuto && env.checkDevice("/dev/nvidiactl")) {
				cands = append(cands, hwProbeCandidate{name: HWAccelNVENC, args: probeArgsForBackend(HWAccelNVENC, dev)})
			}
			if (cfg == HWAccelQSV || cfg == HWAccelAuto) && hasDRI {
				cands = append(cands, hwProbeCandidate{name: HWAccelQSV, args: probeArgsForBackend(HWAccelQSV, dev)})
			}
		}
	}
	cands = append(cands, hwProbeCandidate{
		name: HWAccelSoftware,
		args: probeArgsForBackend(HWAccelSoftware, dev),
	})
	return cands
}

func probeArgsForBackend(backend, dev string) []string {
	commonInput := []string{"-f", "lavfi", "-i", "color=black:s=128x128:d=0.1"}
	commonOut := []string{"-frames:v", "1", "-f", "null", "-"}
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin"}

	switch backend {
	case HWAccelVAAPI:
		// Tests both VAEntrypointVideoProc (scale_vaapi) and CBR/VBR bitrate control (-b:v) on Intel/AMD VAAPI.
		args = append(args, "-init_hw_device", "vaapi=va:"+dev, "-filter_hw_device", "va")
		args = append(args, commonInput...)
		args = append(args, "-vf", "format=nv12,hwupload,scale_vaapi=w=128:h=-2:format=nv12", "-c:v", "h264_vaapi", "-b:v", "500k")
		return append(args, commonOut...)
	case HWAccelVAAPIQP:
		// Fallback for FOSS iHD driver lacking scale_vaapi and bitrate control (requires CQP -qp 26).
		args = append(args, "-init_hw_device", "vaapi=va:"+dev, "-filter_hw_device", "va")
		args = append(args, commonInput...)
		args = append(args, "-vf", "format=nv12,hwupload", "-c:v", "h264_vaapi", "-qp", "26")
		return append(args, commonOut...)
	case HWAccelVideoToolbox:
		args = append(args, commonInput...)
		args = append(args, "-c:v", "h264_videotoolbox", "-b:v", "500k")
		return append(args, commonOut...)
	case HWAccelNVENC:
		args = append(args, commonInput...)
		args = append(args, "-c:v", "h264_nvenc", "-b:v", "500k")
		return append(args, commonOut...)
	case HWAccelQSV:
		args = append(args, "-init_hw_device", "qsv=hw:"+dev, "-filter_hw_device", "hw")
		args = append(args, commonInput...)
		args = append(args, "-vf", "format=nv12,hwupload=extra_hw_frames=64", "-c:v", "h264_qsv", "-b:v", "500k")
		return append(args, commonOut...)
	default: // software
		args = append(args, commonInput...)
		args = append(args, "-c:v", "libx264", "-preset", "veryfast", "-pix_fmt", "yuv420p", "-b:v", "500k")
		return append(args, commonOut...)
	}
}

func selectHWBackend(cfg string, available, details []string) (selected, detail string) {
	if len(available) == 0 {
		return HWAccelUnavailable, "no working H.264 encoder detected"
	}
	if cfg == HWAccelNone {
		if slices.Contains(available, HWAccelSoftware) {
			return HWAccelSoftware, "hardware acceleration disabled by configuration"
		}
		return HWAccelUnavailable, "software libx264 encoder unavailable"
	}

	if cfg != HWAccelAuto {
		if slices.Contains(available, cfg) {
			return cfg, fmt.Sprintf("using configured %s hardware encoder", cfg)
		}
		if cfg == HWAccelVAAPI && slices.Contains(available, HWAccelVAAPIQP) {
			return HWAccelVAAPIQP, "full vaapi unavailable; using vaapi_qp CQP fallback"
		}
		if slices.Contains(available, HWAccelSoftware) {
			return HWAccelSoftware, fmt.Sprintf("configured backend %s unavailable; falling back to software libx264", cfg)
		}
		return HWAccelUnavailable, strings.Join(details, "; ")
	}

	// Priority order for auto selection.
	priority := []string{
		HWAccelVAAPI,
		HWAccelVideoToolbox,
		HWAccelNVENC,
		HWAccelQSV,
		HWAccelVAAPIQP,
		HWAccelSoftware,
	}
	for _, b := range priority {
		if slices.Contains(available, b) {
			if b == HWAccelSoftware {
				return b, "no hardware encoder available; using software libx264"
			}
			return b, fmt.Sprintf("auto-selected %s hardware encoder", b)
		}
	}
	return HWAccelUnavailable, strings.Join(details, "; ")
}
