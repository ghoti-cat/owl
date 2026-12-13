package media

import (
	"context"
	"errors"
	"os/exec"
	"slices"
	"testing"
)

func TestProbeHWAccelSelectionMatrix(t *testing.T) {
	errFail := errors.New("probe failed")
	hasFlag := slices.Contains[[]string, string]

	tests := []struct {
		name         string
		goos         string
		configured   string
		hasFFmpeg    bool
		devices      map[string]bool
		passingArgs  func(args []string) bool
		wantSelected string
		wantDevice   string
		wantAvail    bool
	}{
		{
			name:         "missing_ffmpeg",
			goos:         "linux",
			configured:   HWAccelAuto,
			hasFFmpeg:    false,
			wantSelected: HWAccelUnavailable,
			wantAvail:    false,
		},
		{
			name:       "linux_full_vaapi_preferred",
			goos:       "linux",
			configured: HWAccelAuto,
			hasFFmpeg:  true,
			devices:    map[string]bool{defaultVAAPIDevice: true},
			passingArgs: func(args []string) bool {
				return hasFlag(args, "h264_vaapi") || hasFlag(args, "libx264")
			},
			wantSelected: HWAccelVAAPI,
			wantDevice:   defaultVAAPIDevice,
			wantAvail:    true,
		},
		{
			name:       "linux_foss_ihd_vaapi_qp_fallback",
			goos:       "linux",
			configured: HWAccelAuto,
			hasFFmpeg:  true,
			devices:    map[string]bool{defaultVAAPIDevice: true},
			passingArgs: func(args []string) bool {
				// Full VAAPI (-b:v with scale_vaapi) fails; CQP (-qp 26) and libx264 pass.
				return (hasFlag(args, "h264_vaapi") && hasFlag(args, "-qp")) || hasFlag(args, "libx264")
			},
			wantSelected: HWAccelVAAPIQP,
			wantDevice:   defaultVAAPIDevice,
			wantAvail:    true,
		},
		{
			name:       "linux_nvenc_selected_when_no_dri",
			goos:       "linux",
			configured: HWAccelAuto,
			hasFFmpeg:  true,
			devices:    map[string]bool{"/dev/nvidiactl": true},
			passingArgs: func(args []string) bool {
				return hasFlag(args, "h264_nvenc") || hasFlag(args, "libx264")
			},
			wantSelected: HWAccelNVENC,
			wantAvail:    true,
		},
		{
			name:       "linux_qsv_selected_when_vaapi_unavailable",
			goos:       "linux",
			configured: HWAccelAuto,
			hasFFmpeg:  true,
			devices:    map[string]bool{defaultVAAPIDevice: true},
			passingArgs: func(args []string) bool {
				return hasFlag(args, "h264_qsv") || hasFlag(args, "libx264")
			},
			wantSelected: HWAccelQSV,
			wantDevice:   defaultVAAPIDevice,
			wantAvail:    true,
		},
		{
			name:       "darwin_videotoolbox",
			goos:       "darwin",
			configured: HWAccelAuto,
			hasFFmpeg:  true,
			passingArgs: func(args []string) bool {
				return hasFlag(args, "h264_videotoolbox") || hasFlag(args, "libx264")
			},
			wantSelected: HWAccelVideoToolbox,
			wantAvail:    true,
		},
		{
			name:       "configured_none_forces_software",
			goos:       "linux",
			configured: HWAccelNone,
			hasFFmpeg:  true,
			devices:    map[string]bool{defaultVAAPIDevice: true},
			passingArgs: func(args []string) bool {
				return hasFlag(args, "libx264")
			},
			wantSelected: HWAccelSoftware,
			wantAvail:    true,
		},
		{
			name:       "configured_vaapi_falls_back_to_software",
			goos:       "linux",
			configured: HWAccelVAAPI,
			hasFFmpeg:  true,
			devices:    map[string]bool{},
			passingArgs: func(args []string) bool {
				return hasFlag(args, "libx264")
			},
			wantSelected: HWAccelSoftware,
			wantAvail:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := hwProbeEnv{
				goos: tc.goos,
				lookPath: func(string) (string, error) {
					if !tc.hasFFmpeg {
						return "", exec.ErrNotFound
					}
					return "/usr/bin/ffmpeg", nil
				},
				checkDevice: func(path string) bool {
					return tc.devices[path]
				},
				runProbe: func(_ context.Context, _ string, args []string) error {
					if tc.passingArgs != nil && tc.passingArgs(args) {
						return nil
					}
					return errFail
				},
			}

			st := probeHWAccelWithEnv(t.Context(), "ffmpeg", tc.configured, "", env)
			if st.FFmpegAvailable != tc.wantAvail {
				t.Errorf("FFmpegAvailable = %v, want %v", st.FFmpegAvailable, tc.wantAvail)
			}
			if st.SelectedBackend != tc.wantSelected {
				t.Errorf("SelectedBackend = %q, want %q (status=%+v)", st.SelectedBackend, tc.wantSelected, st)
			}
			if st.Device != tc.wantDevice {
				t.Errorf("Device = %q, want %q", st.Device, tc.wantDevice)
			}
		})
	}
}

func TestHubHWAccelStatusSmoke(t *testing.T) {
	hub, err := NewHub(nil, HubOptions{
		RecordingsDir: t.TempDir(),
		HWAccel:       HWAccelAuto,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	st := hub.HWAccelStatus()
	if _, lookErr := exec.LookPath("ffmpeg"); lookErr == nil {
		if !st.FFmpegAvailable || st.FFmpegPath == "" {
			t.Errorf("expected FFmpegAvailable=true when ffmpeg is on PATH: %+v", st)
		}
		if st.SelectedBackend == "" || st.SelectedBackend == HWAccelUnavailable {
			t.Errorf("expected a working encoder backend when ffmpeg is installed: %+v", st)
		}
	}
}
