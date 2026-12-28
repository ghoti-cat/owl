package rtsp

import (
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/auth"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/mpeg4audio"
	"github.com/pion/rtp"

	"github.com/ghoti-cat/owl/internal/media/fmp4"
)

// Synthetic H.264 Baseline Profile Level 3.0 stream (320x180) NALUs without Annex-B start codes.
var (
	// SyntheticH264SPS decodes cleanly to 320x180 Baseline Level 3.0 via ParseH264SPS.
	SyntheticH264SPS = []byte{0x67, 0x42, 0xE0, 0x1E, 0xDA, 0x05, 0x06, 0x7E, 0x74}
	// SyntheticH264PPS is a matching Baseline PPS referencing SPS 0.
	SyntheticH264PPS = []byte{0x68, 0xCE, 0x3C, 0x80}
	// SyntheticH264IDR is a minimal valid IDR slice NALU (type 5).
	SyntheticH264IDR = []byte{0x65, 0x88, 0x84, 0x00, 0x10, 0xFE, 0x3F, 0x00, 0x04, 0x00, 0x20, 0x08, 0x00, 0x80}
	// SyntheticH264PSlice is a minimal non-IDR P-slice NALU (type 1).
	SyntheticH264PSlice = []byte{0x41, 0x9A, 0x24, 0x6C, 0x41, 0xFF, 0x00, 0x10}
	// SyntheticAACFrame is a minimal valid silent AAC-LC mono 16kHz raw frame.
	SyntheticAACFrame = []byte{0x01, 0x40, 0x22, 0x80, 0xA3, 0x4E, 0xE6, 0x80, 0xBA, 0x08, 0x00, 0x00, 0x00, 0x1C}
)

// SyntheticFrame holds one generated H.264 video frame (RTP packets + AVCC access unit).
type SyntheticFrame struct {
	PTS90k     uint64
	RTPPackets []RTPPacket
	AccessUnit AccessUnit
}

// SyntheticGenerator emits deterministic synthetic H.264 Baseline frames (IDR + P-slices).
type SyntheticGenerator struct {
	fps        int
	gopSize    int
	fragmentFU bool
	pkt        *H264Packetizer
	frameIdx   uint64
}

// NewSyntheticGenerator creates a synthetic H.264 frame generator.
func NewSyntheticGenerator(fps, gopSize int, fragmentFU bool) *SyntheticGenerator {
	if fps <= 0 {
		fps = 10
	}
	if gopSize <= 0 {
		gopSize = fps
	}
	maxPayload := 1200
	if fragmentFU {
		// Force FU-A fragmentation on small synthetic slices when requested by tests.
		maxPayload = 8
	}
	return &SyntheticGenerator{
		fps:        fps,
		gopSize:    gopSize,
		fragmentFU: fragmentFU,
		pkt:        NewH264Packetizer(96, 0x0B1D0001, maxPayload),
	}
}

// SDP returns the SDP description for the synthetic H.264 stream.
func (g *SyntheticGenerator) SDP() string {
	return BuildSDP("Owl Synthetic Camera", []MediaTrack{
		{
			Type:        "video",
			Codec:       fmp4.CodecH264,
			PayloadType: 96,
			ClockRate:   90000,
			ControlURL:  "trackID=0",
			SPS:         SyntheticH264SPS,
			PPS:         SyntheticH264PPS,
		},
	})
}

// NextFrame produces the next H.264 frame as both RTP packets and an AVCC AccessUnit.
func (g *SyntheticGenerator) NextFrame() SyntheticFrame {
	pts := g.frameIdx * uint64(90000/g.fps)
	isKey := g.frameIdx%uint64(g.gopSize) == 0
	g.frameIdx++

	var nalus [][]byte
	if isKey {
		nalus = [][]byte{SyntheticH264SPS, SyntheticH264PPS, SyntheticH264IDR}
	} else {
		nalus = [][]byte{SyntheticH264PSlice}
	}

	pkts := g.pkt.Packetize(nalus, pts)
	var vps, sps, pps []byte
	sps, pps = SyntheticH264SPS, SyntheticH264PPS
	w, h := 320, 180
	au, _, _ := AssembleVideoAU(fmp4.CodecH264, nalus, pts, pts, &vps, &sps, &pps, &w, &h)

	return SyntheticFrame{
		PTS90k:     pts,
		RTPPackets: pkts,
		AccessUnit: au,
	}
}

// TestServerOptions configures an in-process localhost RTSP server for deterministic tests.
type TestServerOptions struct {
	FPS           int
	GOPSize       int
	FragmentFU    bool
	AudioCodec    string // "", "aac", "pcma", or "pcmu"
	BandwidthKbps int
	Username      string
	Password      string
	UseDigest     bool
	RejectPlay    bool
	StreamPath    string
}

// TestServer is a deterministic localhost RTSP camera simulator backed by gortsplib/v5.
type TestServer struct {
	opts       TestServerOptions
	server     *gortsplib.Server
	stream     *gortsplib.ServerStream
	videoMedia *description.Media
	audioMedia *description.Media
	addr       string

	stopCh    chan struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// NewTestServer starts a localhost RTSP server streaming synthetic H.264 (and optional AAC/PCMA).
func NewTestServer(opts TestServerOptions) (*TestServer, error) {
	if opts.FPS <= 0 {
		opts.FPS = 20
	}
	if opts.GOPSize <= 0 {
		opts.GOPSize = 10
	}
	if opts.StreamPath == "" {
		opts.StreamPath = "stream1"
	}

	videoMedia := &description.Media{
		Type:    description.MediaTypeVideo,
		Control: "trackID=0",
		Formats: []format.Format{
			&format.H264{
				PayloadTyp:        96,
				PacketizationMode: 1,
				SPS:               SyntheticH264SPS,
				PPS:               SyntheticH264PPS,
			},
		},
	}
	medias := []*description.Media{videoMedia}

	var audioMedia *description.Media
	audioCodec := strings.ToLower(strings.TrimSpace(opts.AudioCodec))
	switch audioCodec {
	case "aac":
		audioMedia = &description.Media{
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
		medias = append(medias, audioMedia)
	case "pcma":
		audioMedia = &description.Media{
			Type:    description.MediaTypeAudio,
			Control: "trackID=1",
			Formats: []format.Format{
				&format.G711{
					PayloadTyp:   8,
					MULaw:        false,
					SampleRate:   8000,
					ChannelCount: 1,
				},
			},
		}
		medias = append(medias, audioMedia)
	case "pcmu":
		audioMedia = &description.Media{
			Type:    description.MediaTypeAudio,
			Control: "trackID=1",
			Formats: []format.Format{
				&format.G711{
					PayloadTyp:   0,
					MULaw:        true,
					SampleRate:   8000,
					ChannelCount: 1,
				},
			},
		}
		medias = append(medias, audioMedia)
	}

	ts := &TestServer{
		opts:       opts,
		videoMedia: videoMedia,
		audioMedia: audioMedia,
		stopCh:     make(chan struct{}),
	}

	authMethods := []auth.Method{auth.MethodBasic}
	if opts.UseDigest {
		authMethods = []auth.Method{auth.MethodDigestMD5}
	}

	var boundAddr string
	srv := &gortsplib.Server{
		RTSPAddress:  "127.0.0.1:0",
		Handler:      ts,
		AuthMethods:  authMethods,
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
		return nil, fmt.Errorf("rtsp test server start: %w", err)
	}

	desc := &description.Session{
		Title:  "Owl Test Camera",
		Medias: medias,
	}
	st := &gortsplib.ServerStream{
		Server: srv,
		Desc:   desc,
	}
	if err := st.Initialize(); err != nil {
		srv.Close()
		return nil, fmt.Errorf("rtsp test server stream init: %w", err)
	}

	ts.server = srv
	ts.stream = st
	ts.addr = boundAddr

	ts.wg.Go(func() {
		ts.pumpLoop(audioCodec)
	})

	return ts, nil
}

// URL returns the rtsp:// URL of the synthetic test stream.
func (s *TestServer) URL() string {
	return fmt.Sprintf("rtsp://%s/%s", s.addr, strings.TrimPrefix(s.opts.StreamPath, "/"))
}

// Addr returns the host:port address of the test server.
func (s *TestServer) Addr() string {
	return s.addr
}

// Close stops the synthetic pump goroutine and shuts down the RTSP server.
func (s *TestServer) Close() error {
	s.closeOnce.Do(func() {
		close(s.stopCh)
		s.wg.Wait()
		if s.stream != nil {
			s.stream.Close()
		}
		if s.server != nil {
			s.server.Close()
		}
	})
	return nil
}

func (s *TestServer) pumpLoop(audioCodec string) {
	gen := NewSyntheticGenerator(s.opts.FPS, s.opts.GOPSize, s.opts.FragmentFU)
	aacPkt := NewAACPacketizer(97, 0x0B1D0002)
	var audioPTS uint64
	var g711Seq uint16
	var g711TS uint32
	g711ChunkLen := max(8000/s.opts.FPS, 160)
	pcmaSilence := make([]byte, g711ChunkLen)
	for i := range pcmaSilence {
		pcmaSilence[i] = 0xD5
	}
	pcmuSilence := make([]byte, g711ChunkLen)
	for i := range pcmuSilence {
		pcmuSilence[i] = 0xFF
	}

	interval := max(time.Second/time.Duration(s.opts.FPS), 10*time.Millisecond)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			frame := gen.NextFrame()
			for _, pkt := range frame.RTPPackets {
				_ = s.stream.WritePacketRTP(s.videoMedia, toPionRTP(pkt))
			}
			switch audioCodec {
			case "aac":
				apkt := aacPkt.Packetize(SyntheticAACFrame, audioPTS)
				audioPTS += mpeg4audio.SamplesPerAccessUnit
				_ = s.stream.WritePacketRTP(s.audioMedia, toPionRTP(apkt))
			case "pcma":
				g711Seq++
				g711TS += uint32(g711ChunkLen)
				_ = s.stream.WritePacketRTP(s.audioMedia, &rtp.Packet{
					Version:        2,
					PayloadType:    8,
					SequenceNumber: g711Seq,
					Timestamp:      g711TS,
					SSRC:           0x0B1D0003,
					Payload:        pcmaSilence,
				})
			case "pcmu":
				g711Seq++
				g711TS += uint32(g711ChunkLen)
				_ = s.stream.WritePacketRTP(s.audioMedia, &rtp.Packet{
					Version:        2,
					PayloadType:    0,
					SequenceNumber: g711Seq,
					Timestamp:      g711TS,
					SSRC:           0x0B1D0004,
					Payload:        pcmuSilence,
				})
			}
		}
	}
}

func (s *TestServer) checkAuth(conn *gortsplib.ServerConn, req *base.Request) error {
	if s.opts.Username == "" {
		return nil
	}
	if conn.VerifyCredentials(req, s.opts.Username, s.opts.Password) {
		return nil
	}
	return liberrors.ErrServerAuth{}
}

// OnDescribe implements gortsplib.ServerHandlerOnDescribe.
func (s *TestServer) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	if err := s.checkAuth(ctx.Conn, ctx.Request); err != nil {
		return &base.Response{StatusCode: base.StatusUnauthorized}, nil, err
	}
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

// OnResponse implements gortsplib.ServerHandlerOnResponse.
// Appends optional b=AS and a=framerate lines to the video media section for probe tests.
func (s *TestServer) OnResponse(_ *gortsplib.ServerConn, res *base.Response) {
	if res.StatusCode != base.StatusOK || len(res.Body) == 0 {
		return
	}
	ct, ok := res.Header["Content-Type"]
	if !ok || len(ct) == 0 || ct[0] != "application/sdp" {
		return
	}
	body := string(res.Body)
	var extra strings.Builder
	if s.opts.BandwidthKbps > 0 {
		fmt.Fprintf(&extra, "b=AS:%d\r\n", s.opts.BandwidthKbps)
	}
	if s.opts.FPS > 0 {
		fmt.Fprintf(&extra, "a=framerate:%d\r\n", s.opts.FPS)
	}
	if extra.Len() == 0 {
		return
	}
	// Inject immediately after the m=video line.
	const marker = "m=video "
	if idx := strings.Index(body, marker); idx >= 0 {
		if nl := strings.Index(body[idx:], "\r\n"); nl >= 0 {
			insertAt := idx + nl + 2
			res.Body = []byte(body[:insertAt] + extra.String() + body[insertAt:])
		}
	}
}

// OnSetup implements gortsplib.ServerHandlerOnSetup.
func (s *TestServer) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	if err := s.checkAuth(ctx.Conn, ctx.Request); err != nil {
		return &base.Response{StatusCode: base.StatusUnauthorized}, nil, err
	}
	return &base.Response{StatusCode: base.StatusOK}, s.stream, nil
}

// OnPlay implements gortsplib.ServerHandlerOnPlay.
func (s *TestServer) OnPlay(ctx *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	if err := s.checkAuth(ctx.Conn, ctx.Request); err != nil {
		return &base.Response{StatusCode: base.StatusUnauthorized}, err
	}
	if s.opts.RejectPlay {
		return &base.Response{StatusCode: base.StatusServiceUnavailable}, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, nil
}
