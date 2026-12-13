package media

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts"
	tscodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mpegts/codecs"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
	"github.com/ghoti-cat/owl/internal/procutil"
)

const (
	defaultTranscodeBitrateKbps = 2000
	ffmpegWaitDelay             = 1500 * time.Millisecond
	maxPendingInitVideoFrames   = 30
	defaultRTSPFFmpegTimeoutUS  = "10000000" // 10s in microseconds (FFmpeg 5/6/7/8 -timeout)
	mpegtsPCRTimestampOffset    = int64(90000)
	hwRapidFailWindow           = 10 * time.Second
)

var errDirectFFmpegFallback = errors.New("media: direct ffmpeg fallback required")

type transcodePlan struct {
	inputURL          string
	inputPipe         bool
	transport         string
	videoCopy         bool
	audioMode         string // "copy" | "aac" | "none"
	backend           string // HWAccelVAAPI | HWAccelVAAPIQP | HWAccelVideoToolbox | HWAccelNVENC | HWAccelQSV | HWAccelSoftware
	vaapiDevice       string
	targetWidth       int
	targetHeight      int
	targetBitrateKbps int
}

func buildTranscodeArgs(plan transcodePlan) []string {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin"}

	if !plan.videoCopy {
		args = append(args, hwInputArgs(plan.backend, plan.vaapiDevice)...)
	}

	args = append(args, "-fflags", "+nobuffer+genpts")
	if plan.inputPipe {
		args = append(args, "-analyzeduration", "500000", "-probesize", "524288", "-f", "mpegts", "-i", "pipe:0")
	} else {
		if isRTSPURL(plan.inputURL) {
			transport := "tcp"
			if strings.EqualFold(plan.transport, "udp") {
				transport = "udp"
			}
			args = append(args, "-rtsp_transport", transport, "-timeout", defaultRTSPFFmpegTimeoutUS)
		}
		args = append(args, "-i", plan.inputURL)
	}

	args = append(args, "-map", "0:v:0")
	if !strings.EqualFold(plan.audioMode, AudioTranscodeNone) {
		args = append(args, "-map", "0:a:0?")
	}

	if plan.videoCopy {
		args = append(args, "-c:v", "copy")
	} else {
		args = append(args, videoEncodeArgs(plan)...)
	}

	switch strings.ToLower(plan.audioMode) {
	case AudioTranscodeNone:
		args = append(args, "-an")
	case AudioTranscodeAAC:
		args = append(args, "-c:a", "aac", "-ar", "16000", "-ac", "1", "-b:a", "64k")
	default:
		args = append(args, "-c:a", "copy")
	}

	args = append(args, "-flush_packets", "1", "-muxdelay", "0", "-muxpreload", "0", "-max_interleave_delta", "200000", "-f", "mpegts", "pipe:1")
	return args
}

func hwInputArgs(backend, vaapiDevice string) []string {
	dev := vaapiDevice
	if dev == "" {
		dev = defaultVAAPIDevice
	}
	switch backend {
	case HWAccelVAAPI:
		return []string{"-hwaccel", "vaapi", "-hwaccel_device", dev, "-hwaccel_output_format", "vaapi"}
	case HWAccelVAAPIQP:
		return []string{"-init_hw_device", "vaapi=va:" + dev, "-filter_hw_device", "va"}
	case HWAccelQSV:
		return []string{"-hwaccel", "qsv", "-qsv_device", dev, "-hwaccel_output_format", "qsv"}
	case HWAccelNVENC:
		return []string{"-hwaccel", "cuda", "-hwaccel_output_format", "cuda"}
	case HWAccelVideoToolbox:
		return []string{"-hwaccel", "videotoolbox"}
	default:
		return nil
	}
}

func videoEncodeArgs(plan transcodePlan) []string {
	bitrateKbps := plan.targetBitrateKbps
	if bitrateKbps <= 0 {
		bitrateKbps = defaultTranscodeBitrateKbps
	}
	bitrateStr := strconv.Itoa(bitrateKbps) + "k"
	scaleW, scaleH, hasScale := resolveScaleDimensions(plan.targetWidth, plan.targetHeight)

	switch plan.backend {
	case HWAccelVAAPI:
		vf := "scale_vaapi=format=nv12"
		if hasScale {
			vf = fmt.Sprintf("scale_vaapi=w=%d:h=%d:format=nv12", scaleW, scaleH)
		}
		return []string{"-vf", vf, "-c:v", "h264_vaapi", "-b:v", bitrateStr, "-bf", "0", "-g", "50"}
	case HWAccelVAAPIQP:
		vf := "format=nv12,hwupload"
		if hasScale {
			vf = fmt.Sprintf("scale=%d:%d,format=nv12,hwupload", scaleW, scaleH)
		}
		return []string{"-vf", vf, "-c:v", "h264_vaapi", "-qp", "26", "-bf", "0", "-g", "50"}
	case HWAccelQSV:
		vf := "scale_qsv=format=nv12"
		if hasScale {
			vf = fmt.Sprintf("scale_qsv=w=%d:h=%d:format=nv12", scaleW, scaleH)
		}
		return []string{"-vf", vf, "-c:v", "h264_qsv", "-b:v", bitrateStr, "-bf", "0", "-g", "50"}
	case HWAccelNVENC:
		vf := "scale_cuda=format=nv12"
		if hasScale {
			vf = fmt.Sprintf("scale_cuda=%d:%d:format=nv12", scaleW, scaleH)
		}
		return []string{"-vf", vf, "-c:v", "h264_nvenc", "-preset", "p4", "-tune", "ll", "-b:v", bitrateStr, "-bf", "0", "-g", "50"}
	case HWAccelVideoToolbox:
		var args []string
		if hasScale {
			args = append(args, "-vf", fmt.Sprintf("scale=%d:%d", scaleW, scaleH))
		}
		return append(args, "-c:v", "h264_videotoolbox", "-realtime", "1", "-b:v", bitrateStr, "-bf", "0", "-g", "50")
	default: // software libx264
		var args []string
		if hasScale {
			args = append(args, "-vf", fmt.Sprintf("scale=%d:%d", scaleW, scaleH))
		}
		return append(args, "-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-b:v", bitrateStr, "-bf", "0", "-g", "50")
	}
}

func resolveScaleDimensions(w, h int) (outW, outH int, ok bool) {
	switch {
	case w > 0 && h > 0:
		return w, h, true
	case w > 0:
		return w, -2, true
	case h > 0:
		return -2, h, true
	default:
		return 0, 0, false
	}
}

// transcodeRelayFanout packetizes demuxed MPEG-TS video and AAC audio frames into RTP
// for downstream :8554 RTSP relay subscribers.
type transcodeRelayFanout struct {
	mu          sync.Mutex
	relay       *rtsp.RelayServer
	streamPaths []string
	h264Pkt     *rtsp.H264Packetizer
	h265Pkt     *rtsp.H265Packetizer
	aacPkt      *rtsp.AACPacketizer

	videoCodec string
	vps        []byte
	sps        []byte
	pps        []byte
	hasAudio   bool
	audioRate  uint32
	audioCh    uint16
	audioCfg   []byte
	published  bool
}

func newTranscodeRelayFanout(relay *rtsp.RelayServer, streamPaths []string) *transcodeRelayFanout {
	if relay == nil || len(streamPaths) == 0 {
		return nil
	}
	return &transcodeRelayFanout{
		relay:       relay,
		streamPaths: streamPaths,
		h264Pkt:     rtsp.NewH264Packetizer(96, 0x0B1D1001, 1200),
		h265Pkt:     rtsp.NewH265Packetizer(96, 0x0B1D1002, 1200),
		aacPkt:      rtsp.NewAACPacketizer(97, 0x0B1D1003),
	}
}

func (f *transcodeRelayFanout) pushVideo(au rtsp.AccessUnit, rawNALUs [][]byte) {
	if f == nil || len(rawNALUs) == 0 {
		return
	}
	f.mu.Lock()
	needPublish := !f.published
	if au.Codec != "" && f.videoCodec != au.Codec {
		f.videoCodec = au.Codec
		needPublish = true
	}
	if len(au.SPS) > 0 && !bytes.Equal(f.sps, au.SPS) {
		f.sps = bytes.Clone(au.SPS)
		needPublish = true
	}
	if len(au.PPS) > 0 && !bytes.Equal(f.pps, au.PPS) {
		f.pps = bytes.Clone(au.PPS)
		needPublish = true
	}
	if len(au.VPS) > 0 && !bytes.Equal(f.vps, au.VPS) {
		f.vps = bytes.Clone(au.VPS)
		needPublish = true
	}
	if needPublish && len(f.sps) > 0 && len(f.pps) > 0 {
		f.publishSDPLocked()
	}

	var pkts []rtsp.RTPPacket
	if f.videoCodec == "h265" {
		pkts = f.h265Pkt.Packetize(rawNALUs, au.PTS90k)
	} else {
		pkts = f.h264Pkt.Packetize(rawNALUs, au.PTS90k)
	}
	f.mu.Unlock()

	for _, pkt := range pkts {
		for _, path := range f.streamPaths {
			f.relay.PushRTP(path, 0, pkt.Raw)
		}
	}
}

func (f *transcodeRelayFanout) pushAudio(au rtsp.AACAccessUnit) {
	if f == nil || len(au.Data) == 0 {
		return
	}
	f.mu.Lock()
	if !f.hasAudio || f.audioRate != au.SampleRate || f.audioCh != au.Channels {
		f.hasAudio = true
		f.audioRate = au.SampleRate
		f.audioCh = au.Channels
		f.audioCfg = bytes.Clone(au.AudioConfig)
		if len(f.sps) > 0 && len(f.pps) > 0 {
			f.publishSDPLocked()
		}
	}
	pkt := f.aacPkt.Packetize(au.Data, au.PTS)
	f.mu.Unlock()

	for _, path := range f.streamPaths {
		f.relay.PushRTP(path, 2, pkt.Raw)
	}
}

func (f *transcodeRelayFanout) publishSDPLocked() {
	tracks := []rtsp.MediaTrack{
		{
			Type:        "video",
			Codec:       f.videoCodec,
			PayloadType: 96,
			ClockRate:   90000,
			ControlURL:  "trackID=0",
			VPS:         f.vps,
			SPS:         f.sps,
			PPS:         f.pps,
		},
	}
	if f.hasAudio {
		tracks = append(tracks, rtsp.MediaTrack{
			Type:        "audio",
			Codec:       "aac",
			PayloadType: 97,
			ClockRate:   f.audioRate,
			Channels:    f.audioCh,
			ControlURL:  "trackID=1",
			AudioConfig: f.audioCfg,
		})
	}
	sdp := rtsp.BuildSDP("Owl Transcoded Stream", tracks)
	for _, path := range f.streamPaths {
		f.relay.PublishStream(path, sdp)
	}
	f.published = true
}

func (p *streamPipeline) effectiveHWBackend(hw HWAccelStatus) string {
	p.mu.RLock()
	sticky := p.stickyHWBackend
	p.mu.RUnlock()
	if sticky != "" {
		return sticky
	}
	return hw.SelectedBackend
}

func nextHWFallbackBackend(current string, available []string) (string, bool) {
	switch current {
	case HWAccelVAAPI:
		if len(available) == 0 || slices.Contains(available, HWAccelVAAPIQP) {
			return HWAccelVAAPIQP, true
		}
		return HWAccelSoftware, true
	case HWAccelVAAPIQP, HWAccelVideoToolbox, HWAccelNVENC, HWAccelQSV:
		return HWAccelSoftware, true
	default:
		return "", false
	}
}

func (p *streamPipeline) maybeDowngradeHWBackend(
	hw HWAccelStatus,
	backend string,
	frames int,
	ffmpegErr error,
	sessionDur time.Duration,
) (nextBackend string, retryNow bool) {
	if ffmpegErr == nil || backend == "" || backend == HWAccelSoftware || backend == HWAccelUnavailable {
		return "", false
	}

	if frames == 0 {
		next, ok := nextHWFallbackBackend(backend, hw.AvailableBackends)
		if !ok {
			return "", false
		}
		p.mu.Lock()
		p.stickyHWBackend = next
		p.hwRapidFailCount = 0
		p.lastHWFailAt = time.Time{}
		p.mu.Unlock()
		p.logger.Warn("hardware ffmpeg transcode failed before first frame, downgrading backend",
			"camera_id", p.cfg.cameraID, "variant", p.cfg.variant,
			"from_backend", backend, "to_backend", next, "err", ffmpegErr)
		return next, true
	}

	if sessionDur >= hwRapidFailWindow {
		p.mu.Lock()
		p.hwRapidFailCount = 0
		p.lastHWFailAt = time.Time{}
		p.mu.Unlock()
		return "", false
	}

	now := time.Now()
	p.mu.Lock()
	if !p.lastHWFailAt.IsZero() && now.Sub(p.lastHWFailAt) < hwRapidFailWindow {
		p.hwRapidFailCount++
	} else {
		p.hwRapidFailCount = 1
	}
	p.lastHWFailAt = now
	count := p.hwRapidFailCount
	if count < 2 {
		p.mu.Unlock()
		return "", false
	}
	next, ok := nextHWFallbackBackend(backend, hw.AvailableBackends)
	if !ok {
		p.mu.Unlock()
		return "", false
	}
	p.stickyHWBackend = next
	p.hwRapidFailCount = 0
	p.lastHWFailAt = time.Time{}
	p.mu.Unlock()

	p.logger.Warn("hardware ffmpeg transcode failed repeatedly within 10s, downgrading backend",
		"camera_id", p.cfg.cameraID, "variant", p.cfg.variant,
		"from_backend", backend, "to_backend", next, "frames", frames, "err", ffmpegErr)
	return next, true
}

func (p *streamPipeline) runRTSPVideoTranscodeOnce(ctx context.Context, audioMode string) error {
	hw := p.hwStatus()
	if !hw.FFmpegAvailable || hw.FFmpegPath == "" {
		return errors.New("media: ffmpeg binary not available for transcoding")
	}

	backend := p.effectiveHWBackend(hw)
	if backend == HWAccelUnavailable || backend == "" {
		return errors.New("media: no working H.264 encoder available")
	}

	plan := transcodePlan{
		inputPipe:         true,
		audioMode:         AudioTranscodeNone,
		backend:           backend,
		vaapiDevice:       hw.Device,
		targetWidth:       p.cfg.targetWidth,
		targetHeight:      p.cfg.targetHeight,
		targetBitrateKbps: p.cfg.targetBitrateKbps,
	}

	for {
		attemptStart := time.Now()
		frames, ffmpegFailed, err := p.execPipedRTSPTranscode(ctx, hw.FFmpegPath, plan, audioMode)
		if errors.Is(err, rtsp.ErrUnsupportedVideoCodec) || errors.Is(err, errDirectFFmpegFallback) {
			return p.runFFmpegOnce(ctx, false, audioMode)
		}
		if ffmpegFailed && ctx.Err() == nil {
			if next, retry := p.maybeDowngradeHWBackend(hw, plan.backend, frames, err, time.Since(attemptStart)); retry {
				plan.backend = next
				continue
			}
		}
		return err
	}
}

func (p *streamPipeline) dialPipedRTSPClient(ctx context.Context, audioMode string) (*rtsp.Client, *rtsp.SDP, *rtsp.MediaTrack, error) {
	client, err := rtsp.Dial(ctx, p.cfg.streamURL, rtsp.ClientOptions{
		Transport:             p.cfg.transport,
		Username:              p.cfg.username,
		Password:              p.cfg.password,
		TLSInsecureSkipVerify: true,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	sdp := client.SDP()
	p.recordSourceCodecs(sdp)
	vt := sdp.VideoTrack()
	if vt == nil {
		_ = client.Close()
		return nil, nil, nil, rtsp.ErrUnsupportedVideoCodec
	}
	if audioMode == AudioTranscodeAAC {
		if at := sdp.AnyAudioTrack(); at != nil && at.Codec != "aac" && at.Codec != "pcma" && at.Codec != "pcmu" {
			_ = client.Close()
			return nil, nil, nil, errDirectFFmpegFallback
		}
	}
	return client, sdp, vt, nil
}

func startPipedFFmpegCmd(
	pipeCtx context.Context,
	ffmpegPath string,
	plan transcodePlan,
) (cmd *exec.Cmd, stdin io.WriteCloser, stdout io.ReadCloser, stderr *procutil.TailBuffer, started bool, err error) {
	cmd = exec.CommandContext(pipeCtx, ffmpegPath, buildTranscodeArgs(plan)...)
	cmd.WaitDelay = ffmpegWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	stdin, err = cmd.StdinPipe()
	if err != nil {
		return nil, nil, nil, nil, false, fmt.Errorf("media: ffmpeg stdin pipe: %w", err)
	}
	stdout, err = cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, nil, nil, nil, false, fmt.Errorf("media: ffmpeg stdout pipe: %w", err)
	}
	stderr = procutil.NewTailBuffer(procutil.DefaultTailLimit)
	cmd.Stderr = stderr
	if err = cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, nil, nil, nil, true, fmt.Errorf("media: start ffmpeg: %w", err)
	}
	return cmd, stdin, stdout, stderr, false, nil
}

func classifyPipedTranscodeResult(
	ctx context.Context,
	frames int,
	watchdogFired bool,
	waitErr, demuxErr, rtspErr error,
	stderr *procutil.TailBuffer,
) (int, bool, error) {
	if ctx.Err() != nil {
		return frames, false, ctx.Err()
	}
	if watchdogFired {
		return frames, false, errVideoFrameStarvation
	}
	if waitErr != nil {
		if msg := stderr.String(); msg != "" {
			return frames, true, fmt.Errorf("media: ffmpeg exited (%w): %s", waitErr, msg)
		}
		return frames, true, fmt.Errorf("media: ffmpeg exited: %w", waitErr)
	}
	if demuxErr != nil {
		return frames, false, demuxErr
	}
	if rtspErr != nil && !errors.Is(rtspErr, context.Canceled) {
		return frames, false, rtspErr
	}
	return frames, false, io.EOF
}

func (p *streamPipeline) execPipedRTSPTranscode(
	ctx context.Context,
	ffmpegPath string,
	plan transcodePlan,
	audioMode string,
) (frames int, ffmpegFailed bool, err error) {
	client, sdp, vt, err := p.dialPipedRTSPClient(ctx, audioMode)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = client.Close() }()

	p.beginSession()
	defer p.flushPendingLive()

	sessionCtx, stopWatchdog, watchdogTriggered := p.startVideoFrameWatchdog(ctx, "ffmpeg-pipe")
	defer stopWatchdog()
	pipeCtx, cancelPipe := context.WithCancel(sessionCtx)
	defer cancelPipe()

	fanout := newTranscodeRelayFanout(p.relay, p.relayPaths())
	audioCh, hasAudio := client.AudioChannel()
	aacDep, audioTx := p.setupPipedTranscodeAudio(ctx, pipeCtx, client, sdp, hasAudio, audioMode, ffmpegPath, fanout)
	if audioTx != nil {
		defer audioTx.Close()
	}

	p.markTranscodeConnecting(plan.backend)

	cmd, stdin, stdout, stderr, startFailed, err := startPipedFFmpegCmd(pipeCtx, ffmpegPath, plan)
	if err != nil {
		return 0, startFailed, err
	}

	rtspErrCh := make(chan error, 1)
	go func() {
		rtspErrCh <- p.feedRTSPToMPEGTSPipe(ctx, pipeCtx, cancelPipe, client, vt, aacDep, audioCh, stdin, fanout)
	}()

	frames, demuxErr := p.demuxMPEGTSStreamWithFanout(ctx, stdout, false, true, fanout)
	cancelPipe()
	_ = stdout.Close()
	rtspErr := <-rtspErrCh
	waitErr := cmd.Wait()
	if audioTx != nil {
		audioTx.Close()
	}
	return classifyPipedTranscodeResult(ctx, frames, watchdogTriggered(), waitErr, demuxErr, rtspErr, stderr)
}

func (p *streamPipeline) markTranscodeConnecting(backend string) {
	p.mu.Lock()
	prevState := p.state
	p.state = "connecting"
	p.transcodeActive = true
	p.hwaccelBackend = backend
	p.mu.Unlock()
	if prevState != "connecting" {
		p.notifyStateChange()
	}
}

func (p *streamPipeline) setupPipedTranscodeAudio(
	parentCtx, pipeCtx context.Context,
	client *rtsp.Client,
	sdp *rtsp.SDP,
	hasAudio bool,
	audioMode string,
	ffmpegPath string,
	fanout *transcodeRelayFanout,
) (*rtsp.AACDepacketizer, *pcmAACTranscoder) {
	if audioMode != AudioTranscodeNone && hasAudio {
		if at := sdp.AudioTrack(); at != nil {
			dep := rtsp.NewAACDepacketizer(at.ClockRate, at.Channels, at.AudioConfig, at.FMTP)
			p.mu.Lock()
			p.setAudioTrackLocked(dep.SampleRate(), dep.Channels(), dep.AudioConfig())
			p.mu.Unlock()
			return dep, nil
		}
	}
	if audioMode == AudioTranscodeAAC {
		if _, g711Rate, g711Ch, hasG711 := client.G711Audio(); hasG711 {
			asc := rtsp.BuildAudioSpecificConfig(aacTranscodeSampleRate, aacTranscodeChannels)
			audioTx, err := startPCMAACTranscoder(pipeCtx, ffmpegPath, g711Rate, g711Ch, func(au rtsp.AACAccessUnit) {
				fanout.pushAudio(au)
				p.handleAudioUnit(parentCtx, au)
			}, p.logger)
			if err != nil {
				p.logger.Warn("failed to start audio-only G.711->AAC transcoder alongside piped video transcode",
					"camera_id", p.cfg.cameraID, "variant", p.cfg.variant, "err", err)
			} else {
				p.mu.Lock()
				p.setAudioTrackLocked(aacTranscodeSampleRate, aacTranscodeChannels, asc)
				p.mu.Unlock()
				client.OnG711Audio = func(_ uint64, mulaw bool, _ uint32, _ uint16, payload []byte) {
					audioTx.PushG711(payload, mulaw)
				}
				return nil, audioTx
			}
		}
	}
	p.mu.Lock()
	p.clearAudioTrackLocked()
	p.mu.Unlock()
	return nil, nil
}

type mpegtsPipeFeeder struct {
	bw           *bufio.Writer
	tsWriter     *mpegts.Writer
	tsTrack      *mpegts.Track
	sentKeyframe bool
	lastDTS      int64
}

func newMPEGTSPipeFeeder(stdin io.Writer, codec string) (*mpegtsPipeFeeder, error) {
	var tsTrack *mpegts.Track
	if codec == fmp4.CodecH265 {
		tsTrack = &mpegts.Track{Codec: &tscodecs.H265{}}
	} else {
		tsTrack = &mpegts.Track{Codec: &tscodecs.H264{}}
	}
	bw := bufio.NewWriterSize(stdin, 32*1024)
	tsWriter := &mpegts.Writer{W: bw, Tracks: []*mpegts.Track{tsTrack}}
	if err := tsWriter.Initialize(); err != nil {
		return nil, err
	}
	return &mpegtsPipeFeeder{
		bw:       bw,
		tsWriter: tsWriter,
		tsTrack:  tsTrack,
		lastDTS:  -1,
	}, nil
}

func (f *mpegtsPipeFeeder) writeAU(au rtsp.AccessUnit) error {
	if !f.sentKeyframe && !canStartMPEGTSKey(au) {
		return nil
	}
	nalus := ensureRelayKeyframeParams(au)
	if len(nalus) == 0 {
		return nil
	}

	dts := int64(au.DTS90k) + mpegtsPCRTimestampOffset
	pts := int64(au.PTS90k) + mpegtsPCRTimestampOffset
	if f.lastDTS >= 0 && dts <= f.lastDTS {
		dts = f.lastDTS + 1
	}
	if pts < dts {
		pts = dts
	}
	f.lastDTS = dts

	var err error
	if au.Codec == fmp4.CodecH265 {
		err = f.tsWriter.WriteH265(f.tsTrack, pts, dts, nalus)
	} else {
		err = f.tsWriter.WriteH264(f.tsTrack, pts, dts, nalus)
	}
	if err == nil {
		err = f.bw.Flush()
	}
	if err != nil {
		return err
	}
	f.sentKeyframe = true
	return nil
}

func canStartMPEGTSKey(au rtsp.AccessUnit) bool {
	if !au.IsKeyframe || len(au.SPS) == 0 || len(au.PPS) == 0 {
		return false
	}
	return au.Codec != fmp4.CodecH265 || len(au.VPS) > 0
}

func (p *streamPipeline) feedRTSPToMPEGTSPipe(
	parentCtx, pipeCtx context.Context,
	cancelPipe context.CancelFunc,
	client *rtsp.Client,
	vt *rtsp.MediaTrack,
	aacDep *rtsp.AACDepacketizer,
	audioCh uint8,
	stdin io.WriteCloser,
	fanout *transcodeRelayFanout,
) error {
	defer func() { _ = stdin.Close() }()

	feeder, err := newMPEGTSPipeFeeder(stdin, vt.Codec)
	if err != nil {
		cancelPipe()
		return err
	}

	var h264Dep *rtsp.H264Depacketizer
	var h265Dep *rtsp.H265Depacketizer
	if vt.Codec == fmp4.CodecH265 {
		h265Dep = rtsp.NewH265Depacketizer(vt.VPS, vt.SPS, vt.PPS)
	} else {
		h264Dep = rtsp.NewH264Depacketizer(vt.SPS, vt.PPS)
	}

	videoCh := client.VideoChannel()
	var pipeWriteErr error
	runErr := client.Run(pipeCtx, func(ch uint8, pkt rtsp.RTPPacket) {
		if aacDep != nil && ch == audioCh {
			for _, audioAU := range aacDep.Push(pkt) {
				fanout.pushAudio(audioAU)
				p.handleAudioUnit(parentCtx, audioAU)
			}
			return
		}
		if ch != videoCh || pipeWriteErr != nil {
			return
		}
		var aus []rtsp.AccessUnit
		if h265Dep != nil {
			aus = h265Dep.Push(pkt)
		} else {
			aus = h264Dep.Push(pkt)
		}
		for _, au := range aus {
			if wErr := feeder.writeAU(au); wErr != nil {
				pipeWriteErr = wErr
				_ = stdin.Close()
				cancelPipe()
				return
			}
		}
	})
	_ = feeder.bw.Flush()
	if pipeWriteErr != nil {
		return pipeWriteErr
	}
	return runErr
}

func (p *streamPipeline) runFFmpegOnce(ctx context.Context, videoCopy bool, audioMode string) error {
	hw := p.hwStatus()
	if !hw.FFmpegAvailable || hw.FFmpegPath == "" {
		return errors.New("media: ffmpeg binary not available for transcoding")
	}

	backend := p.effectiveHWBackend(hw)
	if videoCopy {
		backend = HWAccelSoftware
	} else if backend == HWAccelUnavailable || backend == "" {
		return errors.New("media: no working H.264 encoder available")
	}

	plan := transcodePlan{
		inputURL:          httputil.InjectURLCredentials(p.cfg.streamURL, p.cfg.username, p.cfg.password),
		transport:         p.cfg.transport,
		videoCopy:         videoCopy,
		audioMode:         audioMode,
		backend:           backend,
		vaapiDevice:       hw.Device,
		targetWidth:       p.cfg.targetWidth,
		targetHeight:      p.cfg.targetHeight,
		targetBitrateKbps: p.cfg.targetBitrateKbps,
	}

	for {
		attemptStart := time.Now()
		frames, ffmpegFailed, err := p.execFFmpegPlan(ctx, hw.FFmpegPath, plan)
		if !videoCopy && ffmpegFailed && ctx.Err() == nil {
			if next, retry := p.maybeDowngradeHWBackend(hw, plan.backend, frames, err, time.Since(attemptStart)); retry {
				plan.backend = next
				continue
			}
		}
		return err
	}
}

func (p *streamPipeline) execFFmpegPlan(ctx context.Context, ffmpegPath string, plan transcodePlan) (int, bool, error) {
	p.beginSession()
	defer p.flushPendingLive()
	p.mu.Lock()
	prevState := p.state
	p.state = "connecting"
	p.transcodeActive = true
	p.hwaccelBackend = plan.backend
	// Always start clean and let the MPEG-TS PMT + first ADTS AAC header determine
	// whether Track 2 is present and its exact sample rate / channels / AudioSpecificConfig.
	p.clearAudioTrackLocked()
	p.mu.Unlock()
	if prevState != "connecting" {
		p.notifyStateChange()
	}

	sessionCtx, stopWatchdog, watchdogTriggered := p.startVideoFrameWatchdog(ctx, "ffmpeg")
	defer stopWatchdog()

	args := buildTranscodeArgs(plan)
	cmd := exec.CommandContext(sessionCtx, ffmpegPath, args...)
	cmd.WaitDelay = ffmpegWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return 0, false, fmt.Errorf("media: ffmpeg stdout pipe: %w", err)
	}
	stderr := procutil.NewTailBuffer(procutil.DefaultTailLimit)
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return 0, true, fmt.Errorf("media: start ffmpeg: %w", err)
	}

	frames, demuxErr := p.demuxMPEGTSStreamWithFanout(ctx, stdout, !strings.EqualFold(plan.audioMode, AudioTranscodeNone), false, nil)
	_ = stdout.Close()
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		return frames, false, ctx.Err()
	}
	if watchdogTriggered() {
		return frames, false, errVideoFrameStarvation
	}
	if demuxErr != nil {
		return frames, waitErr != nil, demuxErr
	}
	if waitErr != nil {
		if msg := stderr.String(); msg != "" {
			return frames, true, fmt.Errorf("media: ffmpeg exited (%w): %s", waitErr, msg)
		}
		return frames, true, fmt.Errorf("media: ffmpeg exited: %w", waitErr)
	}
	return frames, false, io.EOF
}

type bufferedTSVideo struct {
	au       rtsp.AccessUnit
	rawNALUs [][]byte
}

func (p *streamPipeline) demuxMPEGTSStream(ctx context.Context, r io.Reader, allowAudio bool) (int, error) {
	return p.demuxMPEGTSStreamWithFanout(ctx, r, allowAudio, false, nil)
}

func (p *streamPipeline) demuxMPEGTSStreamWithFanout(
	ctx context.Context,
	r io.Reader,
	allowAudio bool,
	externalAudio bool,
	fanout *transcodeRelayFanout,
) (int, error) {
	if fanout == nil {
		fanout = newTranscodeRelayFanout(p.relay, p.relayPaths())
	}
	videoFrames := 0

	var (
		awaitingAudioConfig bool
		haveAudioConfig     bool
		emittedVideo        bool
		pendingVideo        []bufferedTSVideo
		pendingAudio        []rtsp.AACAccessUnit
	)

	emitAudio := func(au rtsp.AACAccessUnit) {
		fanout.pushAudio(au)
		p.handleAudioUnit(ctx, au)
	}

	flushPendingAudio := func() {
		for _, au := range pendingAudio {
			emitAudio(au)
		}
		pendingAudio = pendingAudio[:0]
	}

	emitVideo := func(au rtsp.AccessUnit, rawNALUs [][]byte) {
		videoFrames++
		fanout.pushVideo(au, rawNALUs)
		p.handleAccessUnit(ctx, au)
		if !emittedVideo {
			emittedVideo = true
			flushPendingAudio()
		}
	}

	flushPendingVideo := func() {
		for _, item := range pendingVideo {
			emitVideo(item.au, item.rawNALUs)
		}
		pendingVideo = pendingVideo[:0]
	}

	clearOwnedAudio := func() {
		if externalAudio {
			return
		}
		p.mu.Lock()
		p.clearAudioTrackLocked()
		p.mu.Unlock()
	}

	demuxer := newMPEGTSDemuxer(
		func(hasAudio bool) {
			if !allowAudio || !hasAudio {
				awaitingAudioConfig = false
				clearOwnedAudio()
				flushPendingVideo()
				return
			}
			if !haveAudioConfig {
				awaitingAudioConfig = true
			}
		},
		func(au rtsp.AccessUnit, rawNALUs [][]byte) {
			if !awaitingAudioConfig {
				emitVideo(au, rawNALUs)
				return
			}
			pendingVideo = append(pendingVideo, bufferedTSVideo{au: au, rawNALUs: rawNALUs})
			if len(pendingVideo) < maxPendingInitVideoFrames {
				return
			}
			// Safety valve: PMT advertised an AAC PID but no ADTS frame arrived in time; proceed video-only.
			awaitingAudioConfig = false
			clearOwnedAudio()
			flushPendingVideo()
		},
		func(au rtsp.AACAccessUnit) {
			if !allowAudio {
				return
			}
			if !haveAudioConfig {
				haveAudioConfig = true
				awaitingAudioConfig = false
				p.mu.Lock()
				p.setAudioTrackLocked(au.SampleRate, au.Channels, au.AudioConfig)
				p.mu.Unlock()
				flushPendingVideo()
			}
			if !emittedVideo {
				if len(pendingAudio) < maxPendingInitVideoFrames {
					pendingAudio = append(pendingAudio, au)
				}
				return
			}
			emitAudio(au)
		},
	)
	err := demuxer.Demux(r)
	if len(pendingVideo) > 0 {
		awaitingAudioConfig = false
		clearOwnedAudio()
		flushPendingVideo()
	}
	return videoFrames, err
}
