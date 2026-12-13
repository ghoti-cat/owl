package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

func TestBuildTranscodeArgsMatrix(t *testing.T) {
	tests := []struct {
		name      string
		plan      transcodePlan
		wantParts []string
		denyParts []string
	}{
		{
			name: "audio_only_copy_aac",
			plan: transcodePlan{
				inputURL:  "rtsp://127.0.0.1:554/stream1",
				transport: "tcp",
				videoCopy: true,
				audioMode: AudioTranscodeAAC,
			},
			wantParts: []string{
				"-fflags", "+nobuffer+genpts", "-rtsp_transport", "tcp", "-timeout", "10000000",
				"-c:v", "copy", "-c:a", "aac", "-ar", "16000", "-ac", "1", "-b:a", "64k",
				"-flush_packets", "1", "-muxdelay", "0", "-muxpreload", "0", "-f", "mpegts", "pipe:1",
			},
			denyParts: []string{"-hwaccel", "libx264", "h264_vaapi", "-stimeout"},
		},
		{
			name: "piped_mpegts_stdin_vaapi",
			plan: transcodePlan{
				inputPipe:         true,
				backend:           HWAccelVAAPI,
				vaapiDevice:       "/dev/dri/renderD128",
				audioMode:         AudioTranscodeNone,
				targetWidth:       1280,
				targetBitrateKbps: 2000,
			},
			wantParts: []string{"-hwaccel", "vaapi", "-f", "mpegts", "-i", "pipe:0", "h264_vaapi", "-an"},
			denyParts: []string{"-rtsp_transport", "-timeout", "-stimeout"},
		},
		{
			name: "vaapi_full_hw_scaled",
			plan: transcodePlan{
				inputURL:          "rtsp://127.0.0.1:554/stream1",
				backend:           HWAccelVAAPI,
				vaapiDevice:       "/dev/dri/renderD128",
				audioMode:         AudioTranscodeAAC,
				targetWidth:       1280,
				targetBitrateKbps: 2500,
			},
			wantParts: []string{"-hwaccel", "vaapi", "-hwaccel_output_format", "vaapi", "scale_vaapi=w=1280:h=-2:format=nv12", "h264_vaapi", "-b:v", "2500k", "-bf", "0", "-g", "50"},
		},
		{
			name: "vaapi_qp_foss_ihd_fallback",
			plan: transcodePlan{
				inputURL:    "rtsp://127.0.0.1:554/stream1",
				backend:     HWAccelVAAPIQP,
				vaapiDevice: "/dev/dri/renderD128",
				audioMode:   AudioTranscodeNone,
				targetWidth: 1280,
			},
			wantParts: []string{"-init_hw_device", "vaapi=va:/dev/dri/renderD128", "scale=1280:-2,format=nv12,hwupload", "h264_vaapi", "-qp", "26", "-an"},
			denyParts: []string{"-b:v"},
		},
		{
			name: "videotoolbox_macos",
			plan: transcodePlan{
				inputURL:    "rtsp://127.0.0.1:554/stream1",
				backend:     HWAccelVideoToolbox,
				audioMode:   AudioTranscodeCopy,
				targetWidth: 1280,
			},
			wantParts: []string{"-hwaccel", "videotoolbox", "h264_videotoolbox", "-realtime", "1", "-c:a", "copy"},
		},
		{
			name: "nvenc_cuda",
			plan: transcodePlan{
				inputURL:    "rtsp://127.0.0.1:554/stream1",
				backend:     HWAccelNVENC,
				audioMode:   AudioTranscodeAAC,
				targetWidth: 1280,
			},
			wantParts: []string{"-hwaccel", "cuda", "scale_cuda=1280:-2:format=nv12", "h264_nvenc", "-preset", "p4", "-tune", "ll"},
		},
		{
			name: "qsv_intel",
			plan: transcodePlan{
				inputURL:    "rtsp://127.0.0.1:554/stream1",
				backend:     HWAccelQSV,
				vaapiDevice: "/dev/dri/renderD128",
				audioMode:   AudioTranscodeAAC,
				targetWidth: 1280,
			},
			wantParts: []string{"-hwaccel", "qsv", "scale_qsv=w=1280:h=-2:format=nv12", "h264_qsv"},
		},
		{
			name: "software_libx264_http_mjpeg",
			plan: transcodePlan{
				inputURL:    "http://127.0.0.1:8080/mjpeg",
				backend:     HWAccelSoftware,
				audioMode:   AudioTranscodeNone,
				targetWidth: 640,
			},
			wantParts: []string{"scale=640:-2", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-b:v", "2000k", "-bf", "0", "-an"},
			denyParts: []string{"-rtsp_transport"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := buildTranscodeArgs(tc.plan)
			for _, w := range tc.wantParts {
				if !slices.Contains(args, w) {
					t.Errorf("args %v missing %q", args, w)
				}
			}
			for _, d := range tc.denyParts {
				if slices.Contains(args, d) {
					t.Errorf("args %v should not contain %q", args, d)
				}
			}
			// Verify low-latency input flags precede -i and muxer flush flags precede output -f mpegts.
			fflagsIdx := slices.Index(args, "-fflags")
			inputIdx := slices.Index(args, "-i")
			flushIdx := slices.Index(args, "-flush_packets")
			outFmtIdx := -1
			for i := flushIdx + 1; i < len(args); i++ {
				if args[i] == "-f" {
					outFmtIdx = i
					break
				}
			}
			if fflagsIdx < 0 || inputIdx < 0 || fflagsIdx >= inputIdx {
				t.Errorf("expected -fflags before -i in %v", args)
			}
			if flushIdx < 0 || outFmtIdx < 0 || flushIdx >= outFmtIdx {
				t.Errorf("expected -flush_packets before output -f mpegts in %v", args)
			}
			if isRTSPURL(tc.plan.inputURL) && !tc.plan.inputPipe {
				timeoutIdx := slices.Index(args, "-timeout")
				if timeoutIdx < 0 || timeoutIdx >= inputIdx {
					t.Errorf("expected -timeout before -i for RTSP URL in %v", args)
				}
			}
		})
	}
}

func TestDualTrackNativeRTSPWithAACAndAudioStrip(t *testing.T) {
	camSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
		FPS:        25,
		GOPSize:    5,
		AudioCodec: "aac",
	})
	if err != nil {
		t.Fatalf("NewTestServer: %v", err)
	}
	defer func() { _ = camSrv.Close() }()

	cat := &memoryCatalog{}
	hub, err := NewHub(cat, HubOptions{
		RecordingsDir:   t.TempDir(),
		SegmentDuration: 15 * time.Minute,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	defer func() { _ = hub.Close() }()

	// Native AAC + AudioTranscodeAAC must stay on the zero-FFmpeg pure-Go fast path!
	hub.SyncCamera(CameraSpec{
		ID:             "cam-aac",
		Name:           "Porch Audio",
		Slug:           "porch-audio",
		Mode:           ModeContinuous,
		MainStreamURL:  camSrv.URL(),
		VideoTranscode: VideoTranscodeCopy,
		AudioTranscode: AudioTranscodeAAC,
	})

	mime, vCodec, aCodec, err := hub.StreamCodecInfo("cam-aac", "main")
	if err != nil {
		t.Fatalf("StreamCodecInfo: %v", err)
	}
	if mime != "avc1.42E01E, mp4a.40.2" || vCodec != "h264" || aCodec != "AAC" {
		t.Fatalf("StreamCodecInfo = (%q, %q, %q), want (avc1.42E01E, mp4a.40.2, h264, AAC)", mime, vCodec, aCodec)
	}

	st := hub.Stats("cam-aac")
	if st.TranscodeActive {
		t.Errorf("native H264+AAC should run on pure-Go fast path (TranscodeActive=false), got %+v", st)
	}
	if st.SourceVideoCodec != "H264" || st.SourceAudioCodec != "AAC" {
		t.Errorf("unexpected source codecs: %+v", st)
	}

	// Collect live fMP4 bytes and verify both video (track 1) and audio (track 2) fragments appear.
	var liveBuf bytes.Buffer
	streamCtx, streamCancel := context.WithTimeout(ctx, 3*time.Second)
	defer streamCancel()
	flushes := 0
	if err := hub.StreamLiveFMP4(streamCtx, "cam-aac", "main", &liveBuf, func() {
		flushes++
		if flushes >= 12 {
			streamCancel()
		}
	}); err != nil {
		t.Fatalf("StreamLiveFMP4: %v", err)
	}
	tracksSeen := collectFragmentTrackIDs(t, liveBuf.Bytes())
	if !tracksSeen[1] || !tracksSeen[2] {
		t.Fatalf("live fMP4 missing dual tracks: seen=%v", tracksSeen)
	}

	// Finalize recording and verify recorded .mp4 has both video + audio tracks and AudioCodec="AAC".
	hub.RemoveCamera("cam-aac")
	segs := cat.completedCopy()
	if len(segs) == 0 {
		t.Fatalf("expected finalized dual-track recording segment")
	}
	if segs[0].AudioCodec != "AAC" {
		t.Errorf("recorded segment AudioCodec = %q, want AAC", segs[0].AudioCodec)
	}
	recBytes, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read recorded segment: %v", err)
	}
	recTracks := collectFragmentTrackIDs(t, recBytes)
	if !recTracks[1] || !recTracks[2] {
		t.Errorf("recorded segment missing track 1 or track 2 fragments: seen=%v", recTracks)
	}

	// Now verify AudioTranscode="none" strips audio completely.
	hub.SyncCamera(CameraSpec{
		ID:             "cam-mute",
		Name:           "Muted",
		Slug:           "muted",
		Mode:           ModeWatchOnly,
		MainStreamURL:  camSrv.URL(),
		AudioTranscode: AudioTranscodeNone,
	})
	mime2, _, aCodec2, err := hub.StreamCodecInfo("cam-mute", "main")
	if err != nil {
		t.Fatalf("StreamCodecInfo muted: %v", err)
	}
	if aCodec2 != "" || strings.Contains(mime2, "mp4a") {
		t.Errorf("AudioTranscode=none should strip audio: mime=%q audioCodec=%q", mime2, aCodec2)
	}
}

func TestSyntheticMPEGTSPipeToRecorderAndRelay(t *testing.T) {
	ctx := t.Context()
	relay := rtsp.NewRelayServer(rtsp.RelayOptions{ListenAddr: "127.0.0.1:0"})
	if err := relay.Start(ctx); err != nil {
		t.Fatalf("relay.Start: %v", err)
	}
	defer func() { _ = relay.Close() }()

	cat := &memoryCatalog{}
	rec := newSegmentRecorder(t.TempDir(), "cam-ts", 15*time.Minute, cat, nil)
	p := newStreamPipeline(streamConfig{
		cameraID:       "cam-ts",
		slug:           "cam-ts",
		variant:        "main",
		mode:           ModeContinuous,
		audioTranscode: AudioTranscodeAAC,
	}, relay, rec, func() (string, bool) {
		return TriggerContinuous, true
	}, nil)

	p.beginSession()
	p.mu.Lock()
	p.setAudioTrackLocked(16000, 1, rtsp.BuildAudioSpecificConfig(16000, 1))
	p.mu.Unlock()

	tsData := buildSyntheticMPEGTS(t)
	frames, err := p.demuxMPEGTSStream(ctx, bytes.NewReader(tsData), true)
	if err != nil {
		t.Fatalf("demuxMPEGTSStream: %v", err)
	}
	if frames != 2 {
		t.Fatalf("demuxMPEGTSStream frames = %d, want 2", frames)
	}
	rec.Finalize()

	segs := cat.completedCopy()
	if len(segs) != 1 || segs[0].AudioCodec != "AAC" || segs[0].VideoCodec != "h264" {
		t.Fatalf("unexpected MPEG-TS recorded segment: %+v", segs)
	}
	data, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read segment: %v", err)
	}
	tracks := collectFragmentTrackIDs(t, data)
	if !tracks[1] || !tracks[2] {
		t.Errorf("MPEG-TS recorded segment missing track 1 or 2: seen=%v", tracks)
	}
}

func TestFFmpegTranscodeEndToEndPipeline(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed on PATH")
	}

	// Generate a real 1.5s MP4 with H.264 video + PCM (non-AAC) audio to exercise real single-process FFmpeg transcode.
	srcFile := filepath.Join(t.TempDir(), "source_pcm.mkv")
	genCmd := exec.CommandContext(t.Context(), ffmpegPath,
		"-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc=size=640x360:rate=15:duration=1.5",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=8000:duration=1.5",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-g", "15",
		"-c:a", "pcm_alaw", "-ar", "8000", "-ac", "1",
		srcFile,
	)
	if out, err := genCmd.CombinedOutput(); err != nil {
		t.Fatalf("generate source_pcm.mkv: %v (%s)", err, string(out))
	}

	cat := &memoryCatalog{}
	hub, err := NewHub(cat, HubOptions{
		RecordingsDir:    t.TempDir(),
		SegmentDuration:  15 * time.Minute,
		RTSPRelayEnabled: true,
		RTSPListenAddr:   "127.0.0.1:0",
		FFmpegBinary:     ffmpegPath,
		HWAccel:          HWAccelNone, // deterministic software libx264 on any CI host
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}

	hub.SyncCamera(CameraSpec{
		ID:                "cam-ff",
		Name:              "FFmpeg Test",
		Slug:              "ffmpeg-test",
		Mode:              ModeContinuous,
		MainStreamURL:     srcFile,
		VideoTranscode:    VideoTranscodeH264,
		AudioTranscode:    AudioTranscodeAAC,
		TargetWidth:       320,
		TargetBitrateKbps: 400,
	})

	mime, vCodec, aCodec, err := hub.StreamCodecInfo("cam-ff", "main")
	if err != nil {
		t.Fatalf("StreamCodecInfo ffmpeg transcode: %v", err)
	}
	if vCodec != "h264" || aCodec != "AAC" || !strings.Contains(mime, "avc1.") || !strings.Contains(mime, "mp4a.40.2") {
		t.Fatalf("unexpected transcoded codec info: mime=%q video=%q audio=%q", mime, vCodec, aCodec)
	}

	st := hub.Stats("cam-ff")
	if !st.TranscodeActive || st.HWAccelBackend != HWAccelSoftware || st.Width != 320 || st.Height != 180 {
		t.Errorf("unexpected transcoded runtime stats: %+v", st)
	}

	// Allow recording to capture both video and audio fragments before graceful close.
	time.Sleep(400 * time.Millisecond)
	if err := hub.Close(); err != nil {
		t.Fatalf("hub.Close: %v", err)
	}

	segs := cat.completedCopy()
	if len(segs) == 0 {
		t.Fatalf("expected >=1 finalized transcoded recording segment")
	}
	recBytes, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read transcoded recording: %v", err)
	}
	tracks := collectFragmentTrackIDs(t, recBytes)
	if !tracks[1] || !tracks[2] {
		t.Fatalf("transcoded recording missing video/audio tracks: seen=%v", tracks)
	}

	// Verify the recorded dual-track fMP4 segment parses cleanly with real ffprobe if available.
	if ffprobePath, err := exec.LookPath("ffprobe"); err == nil {
		probed, err := ProbeStream(t.Context(), segs[0].Path, ProbeOptions{FFprobeBinary: ffprobePath})
		if err != nil {
			t.Fatalf("ffprobe on recorded transcoded fMP4 failed: %v", err)
		}
		if probed.VideoCodec != "H264" || probed.Width != 320 || probed.Height != 180 || probed.AudioCodec != "AAC" {
			t.Errorf("ffprobe on recorded fMP4 mismatch: %+v", probed)
		}
	}
}

func TestAudioDTSContinuityAcrossReconnect(t *testing.T) {
	p := newStreamPipeline(streamConfig{
		cameraID:       "cam-audio-dts",
		slug:           "cam-audio-dts",
		variant:        "main",
		mode:           ModeContinuous,
		audioTranscode: AudioTranscodeAAC,
	}, nil, nil, nil, nil)

	avcc := binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264IDR)))
	avcc = append(avcc, rtsp.SyntheticH264IDR...)
	keyAU := rtsp.AccessUnit{
		PTS90k:     0,
		DataAVCC:   avcc,
		IsKeyframe: true,
		Codec:      "h264",
		SPS:        rtsp.SyntheticH264SPS,
		PPS:        rtsp.SyntheticH264PPS,
		Width:      320,
		Height:     180,
	}

	makeAudio := func(pts uint64) rtsp.AACAccessUnit {
		return rtsp.AACAccessUnit{
			PTS:         pts,
			Duration:    1024,
			Data:        rtsp.SyntheticAACFrame,
			SampleRate:  16000,
			Channels:    1,
			AudioConfig: rtsp.BuildAudioSpecificConfig(16000, 1),
		}
	}

	p.beginSession()
	p.mu.Lock()
	p.setAudioTrackLocked(16000, 1, rtsp.BuildAudioSpecificConfig(16000, 1))
	p.mu.Unlock()
	if _, _, _, _, _, ok := p.processAccessUnit(keyAU); !ok {
		t.Fatalf("initial video AU failed")
	}

	var audioFrags [][]byte
	for i := range uint64(4) {
		_, frag, ok := p.processAudioUnit(makeAudio(i * 1024))
		if !ok {
			t.Fatalf("session 1 audio %d failed", i)
		}
		if len(frag) > 0 {
			audioFrags = append(audioFrags, frag)
		}
	}

	// Simulate reconnect resetting audio RTP timestamps back to 0.
	p.beginSession()
	for i := range uint64(4) {
		_, frag, ok := p.processAudioUnit(makeAudio(i * 1024))
		if !ok {
			t.Fatalf("session 2 audio %d failed", i)
		}
		if len(frag) > 0 {
			audioFrags = append(audioFrags, frag)
		}
	}

	if len(audioFrags) != 8 {
		t.Fatalf("expected 8 single-frame audio fragments, got %d", len(audioFrags))
	}
	var prevEnd uint64
	for i, frag := range audioFrags {
		tfdt, dur := extractFragmentTiming(t, frag)
		if i == 0 && tfdt != 0 {
			t.Errorf("first audio fragment tfdt = %d, want 0", tfdt)
		}
		if i > 0 && tfdt != prevEnd {
			t.Errorf("audio fragment[%d] gap/overlap across reconnect: tfdt=%d != prevEnd=%d", i, tfdt, prevEnd)
		}
		prevEnd = tfdt + dur
	}
}

func TestMPEGTSVideoOnlyWithAudioAACOmitsTrack2(t *testing.T) {
	// Build a video-only MPEG-TS stream (PMT declares H.264 only, no audio PID).
	stream := buildSyntheticVideoOnlyMPEGTS(t)

	cat := &memoryCatalog{}
	rec := newSegmentRecorder(t.TempDir(), "cam-video-only", 15*time.Minute, cat, nil)
	p := newStreamPipeline(streamConfig{
		cameraID:       "cam-video-only",
		slug:           "cam-video-only",
		variant:        "main",
		mode:           ModeContinuous,
		videoTranscode: VideoTranscodeH264,
		audioTranscode: AudioTranscodeAAC,
	}, nil, rec, func() (string, bool) {
		return TriggerContinuous, true
	}, nil)

	// Even if audio track had been previously enabled, onPMT(false) must clear Track 2 before initSeg is built.
	p.beginSession()
	p.mu.Lock()
	p.setAudioTrackLocked(16000, 1, rtsp.BuildAudioSpecificConfig(16000, 1))
	p.mu.Unlock()

	frames, err := p.demuxMPEGTSStream(t.Context(), bytes.NewReader(stream), true)
	if err != nil {
		t.Fatalf("demuxMPEGTSStream video-only: %v", err)
	}
	if frames != 1 {
		t.Fatalf("frames = %d, want 1", frames)
	}
	rec.Finalize()

	st := p.stats()
	if st.AudioCodec != "" || strings.Contains(st.MimeCodec, "mp4a") {
		t.Fatalf("video-only TS with audio_transcode=aac must omit Track 2: stats=%+v", st)
	}
	segs := cat.completedCopy()
	if len(segs) != 1 || segs[0].AudioCodec != "" {
		t.Fatalf("unexpected video-only segment: %+v", segs)
	}
	data, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read video-only segment: %v", err)
	}
	if bytes.Contains(data, []byte("mp4a")) {
		t.Errorf("video-only init segment unexpectedly declared mp4a Track 2")
	}
	tracks := collectFragmentTrackIDs(t, data)
	if !tracks[1] || tracks[2] {
		t.Errorf("video-only recording tracks = %v, want track 1 only", tracks)
	}
}

func TestMPEGTSAudioCopyBuildsDualTrackInitBeforeFirstFrameAndRecorderGuard(t *testing.T) {
	// Exercise video_transcode="h264" + audio_transcode="copy" WITHOUT pre-seeding audio track:
	// video keyframe arrives first in TS, followed by ADTS AAC. Demuxer must wait for ADTS
	// before building the first initSeg so live MSE and recorder never see a 1-track -> 2-track mismatch.
	cat := &memoryCatalog{}
	rec := newSegmentRecorder(t.TempDir(), "cam-copy-audio", 15*time.Minute, cat, nil)
	p := newStreamPipeline(streamConfig{
		cameraID:       "cam-copy-audio",
		slug:           "cam-copy-audio",
		variant:        "main",
		mode:           ModeContinuous,
		videoTranscode: VideoTranscodeH264,
		audioTranscode: AudioTranscodeCopy,
	}, nil, rec, func() (string, bool) {
		return TriggerContinuous, true
	}, nil)

	p.beginSession()
	// Note: audioEnabled starts false (matching execFFmpegPlan).
	tsData := buildSyntheticMPEGTS(t)
	frames, err := p.demuxMPEGTSStream(t.Context(), bytes.NewReader(tsData), true)
	if err != nil {
		t.Fatalf("demuxMPEGTSStream audio_copy: %v", err)
	}
	if frames != 2 {
		t.Fatalf("frames = %d, want 2", frames)
	}
	rec.Finalize()

	st := p.stats()
	if st.AudioCodec != "AAC" || st.MimeCodec != "avc1.42E01E, mp4a.40.2" {
		t.Fatalf("unexpected audio_copy stats: %+v", st)
	}
	segs := cat.completedCopy()
	if len(segs) != 1 {
		t.Fatalf("expected exactly 1 dual-track segment (no mid-stream rotation), got %d", len(segs))
	}
	if segs[0].AudioCodec != "AAC" {
		t.Errorf("segment AudioCodec = %q, want AAC", segs[0].AudioCodec)
	}
	data, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read segment: %v", err)
	}
	tracks := collectFragmentTrackIDs(t, data)
	if !tracks[1] || !tracks[2] {
		t.Errorf("expected both track 1 and track 2 in single segment, got %v", tracks)
	}

	// Verify segmentRecorder refuses Track 2 audio writes when open segment was initialized video-only.
	voCat := &memoryCatalog{}
	voRec := newSegmentRecorder(t.TempDir(), "cam-vo-guard", 15*time.Minute, voCat, nil)
	voInit, err := fmp4.BuildInitSegment([]fmp4.TrackConfig{{
		TrackID:   1,
		Codec:     fmp4.CodecH264,
		Timescale: fmp4.VideoTimescale,
		Width:     320,
		Height:    180,
		SPS:       rtsp.SyntheticH264SPS,
		PPS:       rtsp.SyntheticH264PPS,
	}})
	if err != nil {
		t.Fatalf("BuildInitSegment: %v", err)
	}
	avcc := binary.BigEndian.AppendUint32(nil, uint32(len(rtsp.SyntheticH264IDR)))
	avcc = append(avcc, rtsp.SyntheticH264IDR...)
	if err := voRec.WriteSample(t.Context(), fmp4.VideoSample{
		PTS90k:      0,
		Duration90k: 3000,
		DataAVCC:    avcc,
		IsKeyframe:  true,
	}, voInit, streamMeta{videoCodec: "h264", audioCodec: "", width: 320, height: 180}, TriggerContinuous); err != nil {
		t.Fatalf("WriteSample video-only: %v", err)
	}
	if err := voRec.WriteAudioSample(fmp4.AudioSample{PTS: 0, Duration: 1024, Data: rtsp.SyntheticAACFrame}); err != nil {
		t.Fatalf("WriteAudioSample: %v", err)
	}
	voRec.Finalize()

	voSegs := voCat.completedCopy()
	if len(voSegs) != 1 {
		t.Fatalf("expected 1 video-only segment, got %d", len(voSegs))
	}
	voBytes, err := os.ReadFile(voSegs[0].Path)
	if err != nil {
		t.Fatalf("read video-only guarded segment: %v", err)
	}
	voTracks := collectFragmentTrackIDs(t, voBytes)
	if !voTracks[1] || voTracks[2] {
		t.Errorf("video-only segment must not contain Track 2 fragments: seen=%v", voTracks)
	}
}

func TestHubStatsFallsBackToSubStreamInWatchOnlyMode(t *testing.T) {
	subSrv, err := rtsp.NewTestServer(rtsp.TestServerOptions{
		FPS:        25,
		GOPSize:    5,
		AudioCodec: "aac",
		StreamPath: "sub",
	})
	if err != nil {
		t.Fatalf("NewTestServer sub: %v", err)
	}
	defer func() { _ = subSrv.Close() }()

	hub, err := NewHub(nil, HubOptions{
		RecordingsDir:    t.TempDir(),
		WatchIdleTimeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}
	defer func() { _ = hub.Close() }()

	hub.SyncCamera(CameraSpec{
		ID:            "cam-dual-watch",
		Name:          "Dual Watch",
		Slug:          "dual-watch",
		Mode:          ModeWatchOnly,
		MainStreamURL: "mock://synthetic?fps=10&gop=5",
		SubStreamURL:  subSrv.URL(),
	})

	// Initially both main and sub are idle/offline.
	if st := hub.Stats("cam-dual-watch"); st.State != "offline" {
		t.Fatalf("initial state = %q, want offline", st.State)
	}

	// Open a live viewer strictly on the sub stream while main remains offline.
	streamCtx, streamCancel := context.WithTimeout(ctx, 3*time.Second)
	defer streamCancel()
	var buf bytes.Buffer
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		flushes := 0
		done <- hub.StreamLiveFMP4(streamCtx, "cam-dual-watch", "sub", &buf, func() {
			flushes++
			if flushes == 2 {
				close(ready)
			}
		})
	}()

	select {
	case <-ready:
	case <-streamCtx.Done():
		t.Fatalf("timed out waiting for sub stream live fMP4")
	}

	st := hub.Stats("cam-dual-watch")
	streamCancel()
	if err := <-done; err != nil {
		t.Fatalf("StreamLiveFMP4 sub: %v", err)
	}

	if st.State != "online" {
		t.Errorf("Hub.Stats state while watching sub = %q, want online", st.State)
	}
	if st.AudioCodec != "AAC" {
		t.Errorf("Hub.Stats AudioCodec while watching sub = %q, want AAC", st.AudioCodec)
	}
	if st.Viewers < 1 {
		t.Errorf("Hub.Stats Viewers while watching sub = %d, want >= 1", st.Viewers)
	}
	if st.Width != 320 || st.Height != 180 {
		t.Errorf("Hub.Stats dimensions while watching sub = %dx%d, want 320x180", st.Width, st.Height)
	}
}

func collectFragmentTrackIDs(t *testing.T, fmp4Data []byte) map[uint32]bool {
	t.Helper()
	boxes, err := fmp4.ParseBoxes(fmp4Data)
	if err != nil {
		t.Fatalf("ParseBoxes: %v", err)
	}
	tracks := make(map[uint32]bool)
	for _, b := range boxes {
		if b.Type != "moof" {
			continue
		}
		moof := fmp4Data[b.Offset+b.Header : b.Offset+b.Size]
		traf, err := fmp4.FindBox(moof, "traf")
		if err != nil {
			t.Fatalf("FindBox traf: %v", err)
		}
		tfhd, err := fmp4.FindBox(traf, "tfhd")
		if err != nil {
			t.Fatalf("FindBox tfhd: %v", err)
		}
		if len(tfhd) < 8 {
			t.Fatalf("tfhd too short: %d", len(tfhd))
		}
		tracks[binary.BigEndian.Uint32(tfhd[4:8])] = true
	}
	return tracks
}

type realVideoRTSPServer struct {
	server     *gortsplib.Server
	stream     *gortsplib.ServerStream
	videoMedia *description.Media
	audioMedia *description.Media
	addr       string
	playCount  atomic.Int32
	stopCh     chan struct{}
	wg         sync.WaitGroup
}

func (s *realVideoRTSPServer) OnDescribe(_ *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

func (s *realVideoRTSPServer) OnSetup(_ *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

func (s *realVideoRTSPServer) OnPlay(_ *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	s.playCount.Add(1)
	return &base.Response{StatusCode: base.StatusOK}, nil
}

func splitAnnexBNALUs(raw []byte) [][]byte {
	var out [][]byte
	i := 0
	for i < len(raw) {
		start := -1
		scLen := 0
		for j := i; j <= len(raw)-3; j++ {
			if raw[j] == 0 && raw[j+1] == 0 {
				if raw[j+2] == 1 {
					start, scLen = j, 3
					break
				}
				if j+3 < len(raw) && raw[j+2] == 0 && raw[j+3] == 1 {
					start, scLen = j, 4
					break
				}
			}
		}
		if start < 0 {
			break
		}
		nalStart := start + scLen
		next := len(raw)
		for j := nalStart; j <= len(raw)-3; j++ {
			if raw[j] == 0 && raw[j+1] == 0 && (raw[j+2] == 1 || (j+3 < len(raw) && raw[j+2] == 0 && raw[j+3] == 1)) {
				next = j
				break
			}
		}
		if next > nalStart {
			out = append(out, raw[nalStart:next])
		}
		i = next
	}
	return out
}

func TestPipedRTSPVideoTranscodeEndToEnd(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not installed on PATH")
	}

	// Generate a real decodable 160x120 H.264 Annex-B elementary stream (15 fps, GOP=5) to stream over RTSP.
	genCmd := exec.CommandContext(t.Context(), ffmpegPath,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=size=160x120:rate=15:duration=1.0",
		"-c:v", "libx264", "-preset", "ultrafast", "-profile:v", "baseline", "-pix_fmt", "yuv420p", "-g", "5", "-bf", "0",
		"-f", "h264", "pipe:1",
	)
	rawH264, err := genCmd.Output()
	if err != nil {
		t.Fatalf("generate real H.264 stream: %v", err)
	}
	nalus := splitAnnexBNALUs(rawH264)
	var sps, pps []byte
	var frames [][][]byte
	var curFrame [][]byte
	for _, n := range nalus {
		if len(n) == 0 {
			continue
		}
		nt := n[0] & 0x1F
		switch nt {
		case 7:
			sps = n
		case 8:
			pps = n
		case 5:
			if len(curFrame) > 0 {
				frames = append(frames, curFrame)
			}
			curFrame = [][]byte{sps, pps, n}
		case 1:
			if len(curFrame) > 0 {
				frames = append(frames, curFrame)
			}
			curFrame = [][]byte{n}
		}
	}
	if len(curFrame) > 0 {
		frames = append(frames, curFrame)
	}
	if len(sps) == 0 || len(pps) == 0 || len(frames) < 5 {
		t.Fatalf("failed to extract real H.264 frames: sps=%d pps=%d frames=%d", len(sps), len(pps), len(frames))
	}

	videoMedia := &description.Media{
		Type:    description.MediaTypeVideo,
		Control: "trackID=0",
		Formats: []format.Format{
			&format.H264{PayloadTyp: 96, PacketizationMode: 1, SPS: sps, PPS: pps},
		},
	}
	audioMedia := &description.Media{
		Type:    description.MediaTypeAudio,
		Control: "trackID=1",
		Formats: []format.Format{
			&format.MPEG4Audio{
				PayloadTyp:     97,
				ProfileLevelID: 1,
				Config: &mpeg4audio.AudioSpecificConfig{
					Type:          mpeg4audio.ObjectTypeAACLC,
					SampleRate:    16000,
					ChannelConfig: 1,
				},
				SizeLength:       13,
				IndexLength:      3,
				IndexDeltaLength: 3,
			},
		},
	}

	rs := &realVideoRTSPServer{
		videoMedia: videoMedia,
		audioMedia: audioMedia,
		stopCh:     make(chan struct{}),
	}
	var boundAddr string
	srv := &gortsplib.Server{
		RTSPAddress:  "127.0.0.1:0",
		Handler:      rs,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		Listen: func(network, address string) (net.Listener, error) {
			ln, err := net.Listen(network, address)
			if err != nil {
				return nil, err
			}
			boundAddr = ln.Addr().String()
			return ln, nil
		},
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("rtsp server start: %v", err)
	}
	st := &gortsplib.ServerStream{
		Server: srv,
		Desc:   &description.Session{Title: "Real H264 Cam", Medias: []*description.Media{videoMedia, audioMedia}},
	}
	if err := st.Initialize(); err != nil {
		srv.Close()
		t.Fatalf("stream init: %v", err)
	}
	rs.server = srv
	rs.stream = st
	rs.addr = boundAddr
	defer func() {
		close(rs.stopCh)
		rs.wg.Wait()
		st.Close()
		srv.Close()
	}()

	rs.wg.Go(func() {
		vPkt := rtsp.NewH264Packetizer(96, 0x0B1D4444, 1200)
		aPkt := rtsp.NewAACPacketizer(97, 0x0B1D5555)
		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		var idx uint64
		var aPTS uint64
		for {
			select {
			case <-rs.stopCh:
				return
			case <-ticker.C:
				au := frames[idx%uint64(len(frames))]
				vPTS := idx * 6000 // 15 fps in 90kHz
				idx++
				for _, rawPkt := range vPkt.Packetize(au, vPTS) {
					var pkt rtp.Packet
					if err := pkt.Unmarshal(rawPkt.Raw); err == nil {
						_ = st.WritePacketRTP(videoMedia, &pkt)
					}
				}
				rawA := aPkt.Packetize(rtsp.SyntheticAACFrame, aPTS)
				aPTS += 1024
				var pkt rtp.Packet
				if err := pkt.Unmarshal(rawA.Raw); err == nil {
					_ = st.WritePacketRTP(audioMedia, &pkt)
				}
			}
		}
	})

	cat := &memoryCatalog{}
	hub, err := NewHub(cat, HubOptions{
		RecordingsDir:    t.TempDir(),
		SegmentDuration:  15 * time.Minute,
		RTSPRelayEnabled: true,
		RTSPListenAddr:   "127.0.0.1:0",
		FFmpegBinary:     ffmpegPath,
		HWAccel:          HWAccelNone,
	})
	if err != nil {
		t.Fatalf("NewHub: %v", err)
	}
	ctx := t.Context()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("hub.Start: %v", err)
	}

	hub.SyncCamera(CameraSpec{
		ID:                "cam-piped",
		Name:              "Piped Cam",
		Slug:              "piped-cam",
		Mode:              ModeContinuous,
		MainStreamURL:     "rtsp://" + rs.addr + "/stream1",
		RTSPTransport:     "tcp",
		VideoTranscode:    VideoTranscodeH264,
		AudioTranscode:    AudioTranscodeCopy,
		TargetWidth:       320,
		TargetBitrateKbps: 400,
	})

	mime, vCodec, aCodec, err := hub.StreamCodecInfo("cam-piped", "main")
	if err != nil {
		t.Fatalf("StreamCodecInfo piped transcode: %v", err)
	}
	if vCodec != "h264" || aCodec != "AAC" || !strings.Contains(mime, "avc1.") || !strings.Contains(mime, "mp4a.40.2") {
		t.Fatalf("unexpected piped transcode codecs: mime=%q video=%q audio=%q", mime, vCodec, aCodec)
	}

	stats := hub.Stats("cam-piped")
	if !stats.TranscodeActive || stats.Width != 320 || stats.Height != 240 {
		t.Errorf("unexpected piped transcode stats: %+v", stats)
	}
	if plays := rs.playCount.Load(); plays != 1 {
		t.Errorf("expected exactly 1 RTSP PLAY session (pure-Go gortsplib -> mpegts pipe), got %d", plays)
	}

	time.Sleep(350 * time.Millisecond)
	if err := hub.Close(); err != nil {
		t.Fatalf("hub.Close: %v", err)
	}

	segs := cat.completedCopy()
	if len(segs) == 0 {
		t.Fatalf("expected >=1 finalized recording segment from piped RTSP transcode")
	}
	recBytes, err := os.ReadFile(segs[0].Path)
	if err != nil {
		t.Fatalf("read piped recording: %v", err)
	}
	tracks := collectFragmentTrackIDs(t, recBytes)
	if !tracks[1] || !tracks[2] {
		t.Fatalf("piped recording missing track 1 or track 2: seen=%v", tracks)
	}
}

func TestStickyThreeTierHWAccelFallbackAndRapidCrashDowngrade(t *testing.T) {
	tmpDir := t.TempDir()
	tsPath := filepath.Join(tmpDir, "one_frame.ts")
	if err := os.WriteFile(tsPath, buildSyntheticVideoOnlyMPEGTS(t), 0o600); err != nil {
		t.Fatalf("write one_frame.ts: %v", err)
	}
	logPath := filepath.Join(tmpDir, "invocations.log")
	fakeFFmpeg := filepath.Join(tmpDir, "fake-hw-ffmpeg.sh")

	// Behavior:
	// - vaapi (-hwaccel vaapi): fails immediately with 0 frames (exit 1)
	// - vaapi_qp (-qp 26): emits 1 valid MPEG-TS frame, then crashes (exit 1) -> must downgrade after 2 crashes in <10s!
	// - software (libx264): emits 1 valid MPEG-TS frame and exits 0 (clean EOF)
	script := `#!/bin/sh
case "$*" in
  *"-hwaccel vaapi"*)
    printf 'vaapi\n' >> "` + logPath + `"
    echo "vaapi decode unsupported" >&2
    exit 1
    ;;
  *"-qp 26"*)
    printf 'vaapi_qp\n' >> "` + logPath + `"
    cat "` + tsPath + `"
    echo "vaapi_qp encode fault" >&2
    exit 1
    ;;
  *"libx264"*)
    printf 'software\n' >> "` + logPath + `"
    cat "` + tsPath + `"
    exit 0
    ;;
esac
printf 'unknown\n' >> "` + logPath + `"
exit 1
`
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake-hw-ffmpeg.sh: %v", err)
	}

	p := newStreamPipeline(streamConfig{
		cameraID:       "cam-hw-tiers",
		slug:           "cam-hw-tiers",
		variant:        "main",
		streamURL:      "http://127.0.0.1:8080/live.mjpeg",
		videoTranscode: VideoTranscodeH264,
		audioTranscode: AudioTranscodeNone,
		hwStatusFn: func() HWAccelStatus {
			return HWAccelStatus{
				FFmpegAvailable:   true,
				FFmpegPath:        fakeFFmpeg,
				SelectedBackend:   HWAccelVAAPI,
				Device:            "/dev/dri/renderD128",
				AvailableBackends: []string{HWAccelVAAPI, HWAccelVAAPIQP, HWAccelSoftware},
			}
		},
	}, nil, nil, nil, nil)

	// Call 1: VAAPI fails (0 frames) -> immediately downgrades sticky to VAAPIQP -> VAAPIQP emits 1 frame & crashes (#1).
	if err := p.runFFmpegOnce(t.Context(), false, AudioTranscodeNone); err == nil {
		t.Fatalf("expected error on first VAAPIQP crash")
	}
	if got := p.effectiveHWBackend(p.hwStatus()); got != HWAccelVAAPIQP {
		t.Fatalf("after 0-frame VAAPI failure, sticky backend = %q, want %q", got, HWAccelVAAPIQP)
	}

	// Call 2 (reconnect within <10s): starts directly at sticky VAAPIQP (skips VAAPI!) -> emits 1 frame & crashes (#2)
	// -> immediately downgrades sticky to Software and succeeds!
	err := p.runFFmpegOnce(t.Context(), false, AudioTranscodeNone)
	if !errors.Is(err, os.ErrClosed) && err != nil && !strings.Contains(err.Error(), "EOF") {
		t.Fatalf("unexpected error on second attempt after downgrade to software: %v", err)
	}
	if got := p.effectiveHWBackend(p.hwStatus()); got != HWAccelSoftware {
		t.Fatalf("after 2nd VAAPIQP rapid crash, sticky backend = %q, want %q", got, HWAccelSoftware)
	}

	// Call 3 (another reconnect): stays sticky on Software without ever retrying VAAPI or VAAPIQP!
	_ = p.runFFmpegOnce(t.Context(), false, AudioTranscodeNone)

	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read invocations.log: %v", err)
	}
	gotOrder := strings.Fields(string(rawLog))
	wantOrder := []string{"vaapi", "vaapi_qp", "vaapi_qp", "software", "software"}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("HWAccel fallback invocation order = %v, want %v", gotOrder, wantOrder)
	}
}

func TestFFmpegHungOutputWatchdog(t *testing.T) {
	tmpDir := t.TempDir()
	fakeFFmpeg := filepath.Join(tmpDir, "hung-ffmpeg.sh")
	script := `#!/bin/sh
trap 'exit 0' TERM INT
sleep 30
`
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatalf("write hung-ffmpeg.sh: %v", err)
	}

	p := newStreamPipeline(streamConfig{
		cameraID:             "cam-hung-ff",
		slug:                 "cam-hung-ff",
		variant:              "main",
		streamURL:            "http://127.0.0.1:8080/live.mjpeg",
		videoTranscode:       VideoTranscodeH264,
		audioTranscode:       AudioTranscodeNone,
		frameWatchdogTimeout: 150 * time.Millisecond,
		hwStatusFn: func() HWAccelStatus {
			return HWAccelStatus{
				FFmpegAvailable: true,
				FFmpegPath:      fakeFFmpeg,
				SelectedBackend: HWAccelSoftware,
			}
		},
	}, nil, nil, nil, nil)

	start := time.Now()
	err := p.runFFmpegOnce(t.Context(), false, AudioTranscodeNone)
	elapsed := time.Since(start)
	if !errors.Is(err, errVideoFrameStarvation) {
		t.Fatalf("runFFmpegOnce hung err = %v, want %v", err, errVideoFrameStarvation)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("hung FFmpeg watchdog took too long: %v", elapsed)
	}
}
