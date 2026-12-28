package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/media/fmp4"
	"github.com/ghoti-cat/owl/internal/media/rtsp"
)

const (
	probeRTPReadWindow  = 1200 * time.Millisecond
	probeTargetPackets  = 25
	probeMinFPSFrames   = 4
	probeFFprobeTimeout = 5 * time.Second
)

// ProbeStream inspects a camera stream URL (mock://, rtsp://, rtsps://, or HTTP/other via ffprobe)
// and returns detected video/audio codecs, dimensions, FPS, bitrate, and transcoding hints.
func ProbeStream(ctx context.Context, rawURL string, opts ProbeOptions) (StreamProbeInfo, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return StreamProbeInfo{}, errors.New("media: empty stream url")
	}

	if isMockURL(trimmed) {
		fps, _ := parseMockParams(trimmed)
		return StreamProbeInfo{
			VideoCodec:          "H264",
			VideoProfile:        "Baseline",
			Width:               320,
			Height:              180,
			FPS:                 fps,
			BitrateBps:          200_000,
			NeedsVideoTranscode: false,
			NeedsAudioTranscode: false,
		}, nil
	}

	if isRTSPURL(trimmed) {
		return probeRTSPStream(ctx, trimmed, opts)
	}

	info, err := probeWithFFprobe(ctx, trimmed, opts)
	if err != nil {
		return StreamProbeInfo{}, err
	}
	finalizeProbeFlags(&info)
	return info, nil
}

func probeRTSPStream(ctx context.Context, rawURL string, opts ProbeOptions) (StreamProbeInfo, error) {
	rtspOpts := rtsp.ClientOptions{
		Transport:             opts.Transport,
		Username:              opts.Username,
		Password:              opts.Password,
		DialTimeout:           5 * time.Second,
		ReadTimeout:           3 * time.Second,
		TLSInsecureSkipVerify: true,
	}

	client, err := rtsp.Dial(ctx, rawURL, rtspOpts)
	if err != nil {
		if errors.Is(err, rtsp.ErrUnsupportedVideoCodec) {
			return probeUnsupportedRTSP(ctx, rawURL, rtspOpts, opts)
		}
		return StreamProbeInfo{}, err
	}
	defer func() { _ = client.Close() }()

	sdp := client.SDP()
	info := extractSDPProbeInfo(sdp)
	vt := sdp.VideoTrack()
	if vt != nil {
		if err := sniffRTSPPackets(ctx, client, vt, &info); err != nil {
			return StreamProbeInfo{}, err
		}
	}

	finalizeProbeFlags(&info)
	return info, nil
}

func probeUnsupportedRTSP(ctx context.Context, rawURL string, rtspOpts rtsp.ClientOptions, opts ProbeOptions) (StreamProbeInfo, error) {
	sdp, err := rtsp.Describe(ctx, rawURL, rtspOpts)
	if err != nil {
		return StreamProbeInfo{}, err
	}
	info := extractSDPProbeInfo(sdp)
	if ffInfo, ffErr := probeWithFFprobe(ctx, rawURL, opts); ffErr == nil {
		mergeProbeFallback(&info, ffInfo)
	}
	finalizeProbeFlags(&info)
	return info, nil
}

func extractSDPProbeInfo(sdp *rtsp.SDP) StreamProbeInfo {
	var info StreamProbeInfo
	if sdp == nil {
		return info
	}
	if vt := sdp.AnyVideoTrack(); vt != nil {
		info.VideoCodec = strings.ToUpper(fmp4.CanonicalCodec(vt.Codec))
		applyVideoSPS(&info, vt.Codec, vt.SPS)
		if vt.Framerate > 0 {
			info.FPS = int(math.Round(vt.Framerate))
		}
		bw := vt.BandwidthKbps
		if bw <= 0 {
			bw = sdp.BandwidthKbps
		}
		if bw > 0 {
			info.BitrateBps = int64(bw) * 1000
		}
	}
	if at := sdp.AnyAudioTrack(); at != nil {
		info.AudioCodec = strings.ToUpper(fmp4.CanonicalCodec(at.Codec))
		info.AudioSampleRate = int(at.ClockRate)
		info.AudioChannels = int(at.Channels)
		if at.Codec == "aac" && len(at.AudioConfig) >= 2 {
			if sr, ch, ok := rtsp.ParseAudioSpecificConfig(at.AudioConfig); ok {
				if info.AudioSampleRate == 0 {
					info.AudioSampleRate = int(sr)
				}
				if info.AudioChannels == 0 {
					info.AudioChannels = int(ch)
				}
			}
		}
		if info.AudioChannels == 0 && (info.AudioCodec == "PCMA" || info.AudioCodec == "PCMU") {
			info.AudioChannels = 1
		}
	}
	return info
}

func sniffRTSPPackets(ctx context.Context, client *rtsp.Client, vt *rtsp.MediaTrack, info *StreamProbeInfo) error {
	readCtx, cancel := context.WithTimeout(ctx, probeRTPReadWindow)
	defer cancel()

	videoCh := client.VideoChannel()
	var h264Dep *rtsp.H264Depacketizer
	var h265Dep *rtsp.H265Depacketizer
	if vt.Codec == "h265" {
		h265Dep = rtsp.NewH265Depacketizer(vt.VPS, vt.SPS, vt.PPS)
	} else {
		h264Dep = rtsp.NewH264Depacketizer(vt.SPS, vt.PPS)
	}

	haveSPS := len(vt.SPS) > 0
	var (
		videoPackets int
		totalBytes   int64
		firstPktAt   time.Time
		lastPktAt    time.Time
		framePTS     []uint64
		hasLastPTS   bool
		lastPTS      uint64
	)

	err := client.Run(readCtx, func(ch uint8, pkt rtsp.RTPPacket) {
		now := time.Now()
		if firstPktAt.IsZero() {
			firstPktAt = now
		}
		lastPktAt = now
		totalBytes += int64(len(pkt.Payload))

		if ch != videoCh {
			return
		}
		videoPackets++

		var aus []rtsp.AccessUnit
		if h265Dep != nil {
			aus = h265Dep.Push(pkt)
		} else {
			aus = h264Dep.Push(pkt)
		}
		for _, au := range aus {
			if len(au.SPS) > 0 {
				haveSPS = true
				applyVideoSPS(info, au.Codec, au.SPS)
			}
			if !hasLastPTS || au.PTS90k != lastPTS {
				framePTS = append(framePTS, au.PTS90k)
				lastPTS = au.PTS90k
				hasLastPTS = true
			}
		}

		if haveSPS && videoPackets >= probeTargetPackets && len(framePTS) >= probeMinFPSFrames && now.Sub(firstPktAt) >= 150*time.Millisecond {
			cancel()
		}
	})

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if videoPackets == 0 && err != nil {
		return err
	}

	if estFPS := estimateFPSFromPTS(framePTS); estFPS > 0 {
		info.FPS = estFPS
	}
	if info.BitrateBps == 0 && totalBytes > 0 {
		if elapsed := lastPktAt.Sub(firstPktAt); elapsed >= 50*time.Millisecond {
			info.BitrateBps = int64(float64(totalBytes*8) / elapsed.Seconds())
		}
	}
	return nil
}

func applyVideoSPS(info *StreamProbeInfo, codec string, sps []byte) {
	if len(sps) == 0 {
		return
	}
	switch codec {
	case "h264":
		if w, h, ok := rtsp.ParseH264SPS(sps); ok {
			info.Width = w
			info.Height = h
		}
		if p := rtsp.ParseH264Profile(sps); p != "" {
			info.VideoProfile = p
		}
	case "h265":
		if w, h, ok := rtsp.ParseH265SPS(sps); ok {
			info.Width = w
			info.Height = h
		}
		if p := rtsp.ParseH265Profile(sps); p != "" {
			info.VideoProfile = p
		}
	}
}

func estimateFPSFromPTS(ptsList []uint64) int {
	if len(ptsList) < 2 {
		return 0
	}
	var sum uint64
	var count int
	for i := 1; i < len(ptsList); i++ {
		if ptsList[i] <= ptsList[i-1] {
			continue
		}
		delta := ptsList[i] - ptsList[i-1]
		// Ignore outliers outside 1..120 fps range (750..90000 ticks at 90kHz).
		if delta >= 750 && delta <= 90000 {
			sum += delta
			count++
		}
	}
	if count == 0 || sum == 0 {
		return 0
	}
	avgDelta := float64(sum) / float64(count)
	fps := int(math.Round(90000.0 / avgDelta))
	return max(1, min(fps, 120))
}

func mergeProbeFallback(dst *StreamProbeInfo, src StreamProbeInfo) {
	if dst.VideoCodec == "" {
		dst.VideoCodec = src.VideoCodec
	}
	if dst.VideoProfile == "" {
		dst.VideoProfile = src.VideoProfile
	}
	if dst.Width == 0 {
		dst.Width = src.Width
	}
	if dst.Height == 0 {
		dst.Height = src.Height
	}
	if dst.FPS == 0 {
		dst.FPS = src.FPS
	}
	if dst.BitrateBps == 0 {
		dst.BitrateBps = src.BitrateBps
	}
	if dst.AudioCodec == "" {
		dst.AudioCodec = src.AudioCodec
	}
	if dst.AudioSampleRate == 0 {
		dst.AudioSampleRate = src.AudioSampleRate
	}
	if dst.AudioChannels == 0 {
		dst.AudioChannels = src.AudioChannels
	}
}

func finalizeProbeFlags(info *StreamProbeInfo) {
	info.NeedsVideoTranscode = info.VideoCodec != "H264" && info.VideoCodec != "H265"
	info.NeedsAudioTranscode = info.AudioCodec != "" && info.AudioCodec != "AAC"
}

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
}

type ffprobeStream struct {
	CodecType    string `json:"codec_type"`
	CodecName    string `json:"codec_name"`
	Profile      string `json:"profile"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	AvgFrameRate string `json:"avg_frame_rate"`
	RFrameRate   string `json:"r_frame_rate"`
	BitRate      string `json:"bit_rate"`
	SampleRate   string `json:"sample_rate"`
	Channels     int    `json:"channels"`
}

func probeWithFFprobe(ctx context.Context, rawURL string, opts ProbeOptions) (StreamProbeInfo, error) {
	bin := strings.TrimSpace(opts.FFprobeBinary)
	if bin == "" {
		bin = "ffprobe"
	}
	binPath, err := exec.LookPath(bin)
	if err != nil {
		return StreamProbeInfo{}, fmt.Errorf("media: ffprobe not available: %w", err)
	}

	probeURL := httputil.InjectURLCredentials(rawURL, opts.Username, opts.Password)
	ffCtx, cancel := context.WithTimeout(ctx, probeFFprobeTimeout)
	defer cancel()

	args := []string{"-v", "quiet", "-print_format", "json", "-show_streams"}
	if isRTSPURL(rawURL) {
		transport := "tcp"
		if strings.EqualFold(opts.Transport, "udp") {
			transport = "udp"
		}
		args = append(args, "-timeout", "4000000", "-rtsp_transport", transport)
	}
	args = append(args, probeURL)

	cmd := exec.CommandContext(ffCtx, binPath, args...)
	cmd.WaitDelay = time.Second
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return StreamProbeInfo{}, fmt.Errorf("media: ffprobe failed: %w", err)
	}
	return parseFFprobeJSON(stdout.Bytes())
}

func parseFFprobeJSON(data []byte) (StreamProbeInfo, error) {
	var parsed ffprobeOutput
	if err := json.Unmarshal(data, &parsed); err != nil {
		return StreamProbeInfo{}, fmt.Errorf("media: parse ffprobe json: %w", err)
	}
	var info StreamProbeInfo
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			if info.VideoCodec != "" {
				continue
			}
			info.VideoCodec = strings.ToUpper(fmp4.CanonicalCodec(s.CodecName))
			info.VideoProfile = s.Profile
			info.Width = s.Width
			info.Height = s.Height
			if fps := parseFFprobeRate(s.AvgFrameRate); fps > 0 {
				info.FPS = fps
			} else if fps := parseFFprobeRate(s.RFrameRate); fps > 0 {
				info.FPS = fps
			}
			if br, err := strconv.ParseInt(s.BitRate, 10, 64); err == nil && br > 0 {
				info.BitrateBps = br
			}
		case "audio":
			if info.AudioCodec != "" {
				continue
			}
			info.AudioCodec = strings.ToUpper(fmp4.CanonicalCodec(s.CodecName))
			if sr, err := strconv.Atoi(s.SampleRate); err == nil && sr > 0 {
				info.AudioSampleRate = sr
			}
			info.AudioChannels = s.Channels
		}
	}
	if info.VideoCodec == "" && info.AudioCodec == "" {
		return StreamProbeInfo{}, errors.New("media: ffprobe found no media streams")
	}
	return info, nil
}

func parseFFprobeRate(rate string) int {
	numStr, denStr, ok := strings.Cut(strings.TrimSpace(rate), "/")
	if !ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(rate), 64)
		if err != nil || f <= 0 {
			return 0
		}
		return int(math.Round(f))
	}
	num, err1 := strconv.ParseFloat(numStr, 64)
	den, err2 := strconv.ParseFloat(denStr, 64)
	if err1 != nil || err2 != nil || den <= 0 || num <= 0 {
		return 0
	}
	return int(math.Round(num / den))
}

func isRTSPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "rtsp://") || strings.HasPrefix(lower, "rtsps://")
}
