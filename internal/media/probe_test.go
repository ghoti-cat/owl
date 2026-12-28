package media

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestProbeStreamMock(t *testing.T) {
	info, err := ProbeStream(t.Context(), "mock://synthetic", ProbeOptions{})
	if err != nil {
		t.Fatalf("ProbeStream mock: %v", err)
	}
	if info.VideoCodec != "H264" || info.VideoProfile != "Baseline" || info.Width != 320 || info.Height != 180 || info.FPS != 10 || info.BitrateBps != 200_000 {
		t.Fatalf("unexpected mock probe info: %+v", info)
	}
	if info.NeedsVideoTranscode || info.NeedsAudioTranscode {
		t.Errorf("mock stream should not require transcoding: %+v", info)
	}

	info2, err := ProbeStream(t.Context(), "mock://synthetic?fps=25", ProbeOptions{})
	if err != nil {
		t.Fatalf("ProbeStream mock fps=25: %v", err)
	}
	if info2.FPS != 25 {
		t.Errorf("mock fps = %d, want 25", info2.FPS)
	}
}

func TestProbeStreamRejectsFailedPlay(t *testing.T) {
	srv, err := rtsp.NewTestServer(rtsp.TestServerOptions{RejectPlay: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if _, err := ProbeStream(t.Context(), srv.URL(), ProbeOptions{}); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("expected PLAY rejection, got %v", err)
	}
}

func TestProbeStreamRTSPWithAACAndPCMA(t *testing.T) {
	t.Run("h264_aac_with_bandwidth", func(t *testing.T) {
		srv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
			FPS:           25,
			GOPSize:       5,
			AudioCodec:    "aac",
			BandwidthKbps: 1200,
			Username:      "u",
			Password:      "p",
			UseDigest:     true,
		})
		if err != nil {
			t.Fatalf("NewTestServer: %v", err)
		}
		defer func() { _ = srv.Close() }()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		info, err := ProbeStream(ctx, srv.URL(), ProbeOptions{
			Username:  "u",
			Password:  "p",
			Transport: "tcp",
		})
		if err != nil {
			t.Fatalf("ProbeStream RTSP H264+AAC: %v", err)
		}
		if info.VideoCodec != "H264" || info.VideoProfile != "Baseline" || info.Width != 320 || info.Height != 180 {
			t.Errorf("unexpected video probe: %+v", info)
		}
		if info.FPS < 20 || info.FPS > 30 {
			t.Errorf("estimated FPS = %d, want ~25", info.FPS)
		}
		if info.BitrateBps != 1_200_000 {
			t.Errorf("BitrateBps = %d, want 1200000", info.BitrateBps)
		}
		if info.AudioCodec != "AAC" || info.AudioSampleRate != 16000 || info.AudioChannels != 1 {
			t.Errorf("unexpected audio probe: %+v", info)
		}
		if info.NeedsVideoTranscode || info.NeedsAudioTranscode {
			t.Errorf("H264+AAC should not need transcode: %+v", info)
		}
	})

	t.Run("h264_pcma_empirical_bitrate", func(t *testing.T) {
		srv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
			FPS:        30,
			GOPSize:    5,
			AudioCodec: "pcma",
		})
		if err != nil {
			t.Fatalf("NewTestServer: %v", err)
		}
		defer func() { _ = srv.Close() }()

		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		info, err := ProbeStream(ctx, srv.URL(), ProbeOptions{})
		if err != nil {
			t.Fatalf("ProbeStream RTSP H264+PCMA: %v", err)
		}
		if info.VideoCodec != "H264" || info.AudioCodec != "PCMA" || info.AudioSampleRate != 8000 || info.AudioChannels != 1 {
			t.Errorf("unexpected PCMA probe: %+v", info)
		}
		if info.NeedsVideoTranscode {
			t.Errorf("H264 should not need video transcode")
		}
		if !info.NeedsAudioTranscode {
			t.Errorf("PCMA must set NeedsAudioTranscode=true")
		}
		if info.BitrateBps <= 0 {
			t.Errorf("expected empirical BitrateBps > 0 when SDP b=AS absent, got %d", info.BitrateBps)
		}
	})
}

func TestParseFFprobeJSONAndRealFallback(t *testing.T) {
	rawJSON := `{
		"streams": [
			{
				"codec_type": "video",
				"codec_name": "mjpeg",
				"profile": "Baseline",
				"width": 1280,
				"height": 720,
				"avg_frame_rate": "30000/1001",
				"bit_rate": "2500000"
			},
			{
				"codec_type": "audio",
				"codec_name": "pcm_mulaw",
				"sample_rate": "8000",
				"channels": 1
			}
		]
	}`
	info, err := parseFFprobeJSON([]byte(rawJSON))
	if err != nil {
		t.Fatalf("parseFFprobeJSON: %v", err)
	}
	finalizeProbeFlags(&info)
	if info.VideoCodec != "MJPEG" || info.Width != 1280 || info.Height != 720 || info.FPS != 30 || info.BitrateBps != 2_500_000 {
		t.Errorf("unexpected parsed video info: %+v", info)
	}
	if info.AudioCodec != "PCMU" || info.AudioSampleRate != 8000 || info.AudioChannels != 1 {
		t.Errorf("unexpected parsed audio info: %+v", info)
	}
	if !info.NeedsVideoTranscode || !info.NeedsAudioTranscode {
		t.Errorf("MJPEG+PCMU must require both video and audio transcode: %+v", info)
	}

	// If real ffmpeg + ffprobe exist on PATH, probe a tiny generated file end-to-end.
	ffmpegPath, err1 := exec.LookPath("ffmpeg")
	ffprobePath, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		return
	}

	sampleFile := filepath.Join(t.TempDir(), "probe_sample.mp4")
	genCmd := exec.CommandContext(t.Context(), ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=15:duration=0.4",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=16000:duration=0.4",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ar", "16000", "-ac", "1",
		sampleFile,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate ffprobe sample mp4: %v (%s)", err, string(out))
	}

	probed, err := ProbeStream(t.Context(), sampleFile, ProbeOptions{FFprobeBinary: ffprobePath})
	if err != nil {
		t.Fatalf("ProbeStream via ffprobe: %v", err)
	}
	if probed.VideoCodec != "H264" || probed.Width != 320 || probed.Height != 240 || probed.FPS != 15 {
		t.Errorf("unexpected ffprobe video result: %+v", probed)
	}
	if probed.AudioCodec != "AAC" || probed.AudioSampleRate != 16000 || probed.AudioChannels != 1 {
		t.Errorf("unexpected ffprobe audio result: %+v", probed)
	}
	if probed.NeedsVideoTranscode || probed.NeedsAudioTranscode {
		t.Errorf("H264+AAC file should not require transcoding: %+v", probed)
	}
}
