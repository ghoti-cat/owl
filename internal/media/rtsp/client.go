package rtsp

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/sdpunmarshaler"
	"github.com/pion/rtp"
	"github.com/pion/sdp/v3"
)

const (
	defaultDialTimeout = 5 * time.Second
	defaultReadTimeout = 10 * time.Second
)

// ErrUnsupportedVideoCodec indicates the RTSP stream has no supported H.264 or H.265 video track.
var ErrUnsupportedVideoCodec = errors.New("rtsp: unsupported video codec (only H.264/H.265 supported)")

// ClientOptions configures an RTSP/RTSPS client connection.
type ClientOptions struct {
	Transport             string // "tcp" (default) or "udp" (with automatic 461 TCP fallback)
	Username              string
	Password              string
	DialTimeout           time.Duration
	ReadTimeout           time.Duration
	TLSInsecureSkipVerify bool
}

// Client is an active RTSP/RTSPS client session backed by gortsplib/v5.
type Client struct {
	raw        *gortsplib.Client
	sdp        *SDP
	videoMedia *description.Media
	audioMedia *description.Media
	g711Format *format.G711

	// OnG711Audio is an optional callback invoked for each G.711 (PCMA/PCMU) RTP audio
	// packet when set prior to Run. pts is unwrapped monotonically in the G.711 RTP
	// clock rate (ignoring RTCP Sender Reports).
	OnG711Audio func(pts uint64, mulaw bool, sampleRate uint32, channels uint16, payload []byte)

	cbMu         sync.RWMutex
	onPacket     func(channel uint8, pkt RTPPacket)
	onG711       func(pts uint64, mulaw bool, sampleRate uint32, channels uint16, payload []byte)
	g711TSUnwrap rtpTimestampUnwrapper
	g711TSShift  int64

	closeOnce sync.Once
}

func newGortsplibClient(ctx context.Context, rawURL string, opts ClientOptions) (*gortsplib.Client, *base.URL, error) {
	u, err := base.ParseURL(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, nil, fmt.Errorf("rtsp: parse url: %w", err)
	}
	if opts.Username != "" && u.User == nil {
		u.User = url.UserPassword(opts.Username, opts.Password)
	}

	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultDialTimeout
	}
	readTimeout := opts.ReadTimeout
	if readTimeout <= 0 {
		readTimeout = defaultReadTimeout
	}

	var tlsCfg *tls.Config
	if u.Scheme == "rtsps" {
		tlsCfg = &tls.Config{InsecureSkipVerify: opts.TLSInsecureSkipVerify} //nolint:gosec // user-controlled LAN camera TLS option
	}

	// Default to TCP interleaved. When "udp" is explicitly requested, leave Protocol nil so
	// gortsplib tries UDP first and automatically falls back to TCP on 461 or UDP timeout.
	var proto *gortsplib.Protocol
	if !strings.EqualFold(strings.TrimSpace(opts.Transport), "udp") {
		p := gortsplib.ProtocolTCP
		proto = &p
	}

	dialer := &net.Dialer{Timeout: dialTimeout}
	c := &gortsplib.Client{
		Scheme:       u.Scheme,
		Host:         u.Host,
		Protocol:     proto,
		ReadTimeout:  readTimeout,
		WriteTimeout: readTimeout,
		TLSConfig:    tlsCfg,
		UserAgent:    "Owl-NVR/1.0",
		DialContext: func(dialCtx context.Context, network, address string) (net.Conn, error) {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return dialer.DialContext(dialCtx, network, address)
		},
	}
	return c, u, nil
}

func runWithCancel[T any](ctx context.Context, c *gortsplib.Client, fn func() (T, error)) (T, error) {
	done := make(chan struct{})
	if ctx != nil {
		go func() {
			select {
			case <-ctx.Done():
				c.Close()
			case <-done:
			}
		}()
	}
	res, err := fn()
	close(done)
	if ctx != nil && ctx.Err() != nil && err != nil {
		return res, ctx.Err()
	}
	return res, err
}

func describeWithClient(ctx context.Context, c *gortsplib.Client, u *base.URL) (*SDP, *description.Session, error) {
	type descPair struct {
		desc *description.Session
		res  *base.Response
	}
	pair, err := runWithCancel(ctx, c, func() (descPair, error) {
		if err := c.Start(); err != nil {
			return descPair{}, err
		}
		desc, res, err := c.Describe(u)
		return descPair{desc: desc, res: res}, err
	})
	if err != nil {
		return nil, nil, err
	}

	rawSDP := ""
	var ssd *sdp.SessionDescription
	if pair.res != nil && len(pair.res.Body) > 0 {
		rawSDP = string(pair.res.Body)
		ssd, _ = sdpunmarshaler.Unmarshal(pair.res.Body)
	}
	baseStr := u.CloneWithoutCredentials().String()
	if pair.desc != nil && pair.desc.BaseURL != nil {
		baseStr = pair.desc.BaseURL.CloneWithoutCredentials().String()
	}
	return buildSDPModel(rawSDP, ssd, pair.desc, baseStr), pair.desc, nil
}

// Describe performs an RTSP DESCRIBE handshake and returns the parsed SDP without calling SETUP or PLAY.
func Describe(ctx context.Context, rawURL string, opts ClientOptions) (*SDP, error) {
	c, u, err := newGortsplibClient(ctx, rawURL, opts)
	if err != nil {
		return nil, err
	}
	defer c.Close()

	parsed, _, err := describeWithClient(ctx, c, u)
	if err != nil {
		return nil, err
	}
	return parsed, nil
}

// Dial connects to an RTSP/RTSPS camera, negotiates DESCRIBE/SETUP/PLAY for the video
// track (H.264/H.265) and optional AAC audio track, and returns an active Client.
func Dial(ctx context.Context, rawURL string, opts ClientOptions) (*Client, error) {
	c, u, err := newGortsplibClient(ctx, rawURL, opts)
	if err != nil {
		return nil, err
	}

	parsedSDP, desc, err := describeWithClient(ctx, c, u)
	if err != nil {
		c.Close()
		return nil, err
	}

	videoMedia, audioMedia, g711Format := selectSessionMedias(desc)
	if videoMedia == nil {
		c.Close()
		return nil, ErrUnsupportedVideoCodec
	}

	cli := &Client{
		raw:        c,
		sdp:        parsedSDP,
		videoMedia: videoMedia,
		audioMedia: audioMedia,
		g711Format: g711Format,
	}

	_, err = runWithCancel(ctx, c, func() (struct{}, error) {
		if _, err := c.Setup(desc.BaseURL, videoMedia, 0, 0); err != nil {
			return struct{}{}, fmt.Errorf("rtsp: setup video: %w", err)
		}
		if audioMedia != nil {
			if _, err := c.Setup(desc.BaseURL, audioMedia, 0, 0); err != nil {
				// Non-fatal: continue video-only if camera rejects audio track SETUP.
				cli.audioMedia = nil
				cli.g711Format = nil
			}
		}
		c.OnPacketRTPAny(cli.handleRTPPacket)
		if _, err := c.Play(nil); err != nil {
			return struct{}{}, fmt.Errorf("rtsp: play: %w", err)
		}
		return struct{}{}, nil
	})
	if err != nil {
		c.Close()
		return nil, err
	}

	return cli, nil
}

func selectSessionMedias(desc *description.Session) (videoMedia, audioMedia *description.Media, g711Format *format.G711) {
	var aacMedia, g711Media *description.Media
	for _, m := range desc.Medias {
		for _, f := range m.Formats {
			switch ft := f.(type) {
			case *format.H264, *format.H265:
				if videoMedia == nil {
					videoMedia = m
				}
			case *format.MPEG4Audio:
				if aacMedia == nil {
					aacMedia = m
				}
			case *format.G711:
				if g711Media == nil {
					g711Media = m
					g711Format = ft
				}
			}
		}
	}
	if aacMedia != nil {
		return videoMedia, aacMedia, nil
	}
	return videoMedia, g711Media, g711Format
}

func (c *Client) handleRTPPacket(medi *description.Media, forma format.Format, pkt *rtp.Packet) {
	c.cbMu.RLock()
	cb := c.onPacket
	g711CB := c.onG711
	c.cbMu.RUnlock()

	if medi == c.audioMedia && c.g711Format != nil && g711CB != nil && len(pkt.Payload) > 0 {
		f := c.g711Format
		if gf, ok := forma.(*format.G711); ok {
			f = gf
		}
		ptsSigned := c.g711TSUnwrap.unwrap(pkt.Timestamp)
		pts, _ := shiftSignedTimestamps(ptsSigned, ptsSigned, &c.g711TSShift)
		sr := uint32(f.SampleRate)
		if sr == 0 {
			sr = 8000
		}
		ch := uint16(max(1, f.ChannelCount))
		g711CB(pts, f.MULaw, sr, ch, bytes.Clone(pkt.Payload))
	}

	if cb == nil {
		return
	}
	var ch uint8
	switch medi {
	case c.videoMedia:
		ch = 0
	case c.audioMedia:
		ch = 2
	default:
		return
	}
	cb(ch, fromPionRTP(pkt))
}

// SDP returns the negotiated SDP session description.
func (c *Client) SDP() *SDP {
	return c.sdp
}

// VideoChannel returns the logical RTP channel index for video packets (always 0).
func (c *Client) VideoChannel() uint8 {
	return 0
}

// AudioChannel returns the logical RTP channel index for audio packets (2) and whether audio was set up.
func (c *Client) AudioChannel() (uint8, bool) {
	if c.audioMedia == nil {
		return 0, false
	}
	return 2, true
}

// G711Audio reports whether the active audio track is G.711 (PCMA/PCMU) and returns its parameters.
func (c *Client) G711Audio() (mulaw bool, sampleRate uint32, channels uint16, ok bool) {
	if c.audioMedia == nil || c.g711Format == nil {
		return false, 0, 0, false
	}
	sr := uint32(c.g711Format.SampleRate)
	if sr == 0 {
		sr = 8000
	}
	return c.g711Format.MULaw, sr, uint16(max(1, c.g711Format.ChannelCount)), true
}

// IsUDP reports whether the active RTSP session is transporting media over UDP.
func (c *Client) IsUDP() bool {
	if tr := c.raw.Transport(); tr != nil && tr.Session != nil {
		return tr.Session.Protocol == gortsplib.ProtocolUDP || tr.Session.Protocol == gortsplib.ProtocolUDPMulticast
	}
	return false
}

// Run dispatches incoming RTP packets to onPacket until ctx is canceled or the session closes.
func (c *Client) Run(ctx context.Context, onPacket func(channel uint8, pkt RTPPacket)) error {
	c.cbMu.Lock()
	c.onPacket = onPacket
	c.onG711 = c.OnG711Audio
	c.cbMu.Unlock()

	defer func() {
		c.cbMu.Lock()
		c.onPacket = nil
		c.onG711 = nil
		c.cbMu.Unlock()
	}()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = c.Close()
		case <-done:
		}
	}()

	err := c.raw.Wait()
	close(done)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Close tears down the RTSP session and closes the underlying connection.
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		if c.raw != nil {
			c.raw.Close()
		}
	})
	return nil
}
