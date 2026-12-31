package rtsp

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/description"
	"github.com/bluenviron/gortsplib/v5/pkg/sdpunmarshaler"
)

const relayAuthRealm = `Basic realm="Owl RTSP Relay"`

// Authenticator validates RTSP credentials (username, password) for a requested stream path.
type Authenticator func(username, password, streamPath string) bool

// RelayOptions configures the downstream RTSP RelayServer.
type RelayOptions struct {
	ListenAddr         string
	Authenticator      Authenticator
	OnPrepare          func(ctx context.Context, streamPath string) error
	OnSubscriberChange func(streamPath string, delta int)
	Logger             *slog.Logger
}

type relayStreamEntry struct {
	sdpRaw     string
	desc       *description.Session
	stream     *gortsplib.ServerStream
	videoMedia *description.Media
	audioMedia *description.Media

	mu    sync.Mutex // serializes live writes with the initial PLAY burst
	gop   relayGOP
	video relayTimeline
	audio relayTimeline
}

type relayConnState struct {
	authedPath  string
	pendingPlay *relayStreamEntry
}

type relaySessionState struct {
	path    string
	playing bool
}

// RelayServer is a TCP-interleaved RTSP server backed by gortsplib/v5 that fans out
// camera RTP streams to authenticated downstream RTSP clients.
type RelayServer struct {
	opts   RelayOptions
	logger *slog.Logger

	mu        sync.RWMutex
	ctx       context.Context
	server    *gortsplib.Server
	addr      string
	started   bool
	closed    bool
	closeOnce sync.Once
	streams   map[string]*relayStreamEntry
}

// NewRelayServer constructs an unstarted RTSP RelayServer.
func NewRelayServer(opts RelayOptions) *RelayServer {
	if opts.ListenAddr == "" {
		opts.ListenAddr = ":8554"
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &RelayServer{
		opts:    opts,
		logger:  logger,
		streams: make(map[string]*relayStreamEntry),
	}
}

// Start binds the TCP listener and begins serving RTSP relay clients until ctx is canceled or Close is called.
func (r *RelayServer) Start(ctx context.Context) error {
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return nil
	}
	r.ctx = ctx

	var boundAddr string
	srv := &gortsplib.Server{
		RTSPAddress:    r.opts.ListenAddr,
		WriteQueueSize: relayWriteQueueSize,
		Handler:        r,
		ReadTimeout:    15 * time.Second,
		WriteTimeout:   15 * time.Second,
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
		r.mu.Unlock()
		return fmt.Errorf("rtsp relay: start on %s: %w", r.opts.ListenAddr, err)
	}

	r.server = srv
	r.addr = boundAddr
	r.started = true

	// Initialize any streams published prior to Start.
	for _, entry := range r.streams {
		if entry.stream == nil && entry.desc != nil {
			st := &gortsplib.ServerStream{Server: srv, Desc: entry.desc}
			if err := st.Initialize(); err == nil {
				entry.stream = st
			}
		}
	}
	r.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = r.Close()
	}()
	return nil
}

// Addr returns the bound TCP address (host:port), or "" if not started.
func (r *RelayServer) Addr() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.addr
}

// Close shuts down the RTSP relay server and disconnects all active viewers cleanly.
func (r *RelayServer) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		srv := r.server
		entries := make([]*relayStreamEntry, 0, len(r.streams))
		for _, e := range r.streams {
			entries = append(entries, e)
		}
		clear(r.streams)
		r.mu.Unlock()

		for _, e := range entries {
			if e.stream != nil {
				e.stream.Close()
			}
		}
		if srv != nil {
			srv.Close()
		}
	})
	return nil
}

// PublishStream registers or updates an RTSP stream at streamPath using raw SDP text.
func (r *RelayServer) PublishStream(streamPath, sdpRaw string) {
	key := normalizeRelayPath(streamPath)
	if key == "" || strings.TrimSpace(sdpRaw) == "" {
		return
	}

	ssd, err := sdpunmarshaler.Unmarshal([]byte(sdpRaw))
	if err != nil {
		r.logger.Debug("rtsp relay: invalid sdp", "path", key, "err", err)
		return
	}
	var desc description.Session
	if err := desc.Unmarshal2(ssd); err != nil {
		r.logger.Debug("rtsp relay: unmarshal sdp", "path", key, "err", err)
		return
	}

	entry := &relayStreamEntry{
		sdpRaw: sdpRaw,
		desc:   &desc,
	}
	for _, m := range desc.Medias {
		switch m.Type {
		case description.MediaTypeVideo:
			if entry.videoMedia == nil {
				entry.videoMedia = m
			}
		case description.MediaTypeAudio:
			if entry.audioMedia == nil {
				entry.audioMedia = m
			}
		}
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	if prev, ok := r.streams[key]; ok && prev.sdpRaw == sdpRaw {
		r.mu.Unlock()
		return
	}
	var prevStream *gortsplib.ServerStream
	if prev, ok := r.streams[key]; ok {
		prevStream = prev.stream
	}
	if r.server != nil {
		st := &gortsplib.ServerStream{Server: r.server, Desc: &desc}
		if err := st.Initialize(); err != nil {
			r.mu.Unlock()
			r.logger.Debug("rtsp relay: initialize stream failed", "path", key, "err", err)
			return
		}
		entry.stream = st
	}
	r.streams[key] = entry
	r.mu.Unlock()

	if prevStream != nil {
		prevStream.Close()
	}
}

// UnpublishStream removes a stream from the relay and closes active subscriber sessions on it.
func (r *RelayServer) UnpublishStream(streamPath string) {
	key := normalizeRelayPath(streamPath)
	r.mu.Lock()
	prev, ok := r.streams[key]
	if ok {
		delete(r.streams, key)
	}
	r.mu.Unlock()
	if ok && prev.stream != nil {
		prev.stream.Close()
	}
}

func (r *RelayServer) streamEntry(streamPath string) *relayStreamEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.streams[normalizeRelayPath(streamPath)]
}

// PushVideo forwards all packets of an access unit using the ingest decoder's
// keyframe decision. The packets' wire bytes must remain immutable.
func (r *RelayServer) PushVideo(streamPath string, packets []RTPPacket, keyframe bool) {
	e := r.streamEntry(streamPath)
	if e == nil || e.stream == nil || e.videoMedia == nil || len(packets) == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	now := time.Now()
	for i := range packets {
		e.writeRTP(e.videoMedia, packets[i].Raw, now, keyframe && i == 0)
	}
}

// PushRTP forwards one immutable RTP packet (channel 0 video, 2 audio).
// Use PushVideo for assembled video so new readers can start at a keyframe.
func (r *RelayServer) PushRTP(streamPath string, channel uint8, rawRTP []byte) {
	e := r.streamEntry(streamPath)
	if e == nil || e.stream == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	switch channel {
	case 0:
		e.writeRTP(e.videoMedia, rawRTP, time.Now(), false)
	case 2:
		e.writeRTP(e.audioMedia, rawRTP, time.Now(), false)
	}
}

// SourceDisconnected keeps active readers when the next source has the same SDP.
func (r *RelayServer) SourceDisconnected(streamPath string) {
	if e := r.streamEntry(streamPath); e != nil {
		e.mu.Lock()
		e.gop.reset()
		e.video.restart = true
		e.audio.restart = true
		e.mu.Unlock()
	}
}

// OnDescribe implements gortsplib.ServerHandlerOnDescribe.
func (r *RelayServer) OnDescribe(ctx *gortsplib.ServerHandlerOnDescribeCtx) (*base.Response, *gortsplib.ServerStream, error) {
	cleanPath := normalizeRelayPath(ctx.Path)
	if !r.authorize(ctx.Conn, ctx.Request, cleanPath, ctx.Query) {
		return unauthorizedResponse(), nil, nil
	}
	stream := r.lookupOrPrepareStream(cleanPath)
	if stream == nil {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

// OnResponse implements gortsplib.ServerHandlerOnResponse.
// Strips query parameters from Content-Base so API keys are never echoed in DESCRIBE responses.
func (r *RelayServer) OnResponse(conn *gortsplib.ServerConn, res *base.Response) {
	if st, ok := conn.UserData().(*relayConnState); ok && st.pendingPlay != nil {
		entry := st.pendingPlay
		st.pendingPlay = nil
		entry.finishPlay(conn.Session(), res)
		return
	}
	cb, ok := res.Header["Content-Base"]
	if !ok || len(cb) != 1 || !strings.Contains(cb[0], "?") {
		return
	}
	u, err := url.Parse(strings.TrimSuffix(cb[0], "/"))
	if err != nil {
		return
	}
	u.RawQuery = ""
	baseStr := u.String()
	if !strings.HasSuffix(baseStr, "/") {
		baseStr += "/"
	}
	res.Header["Content-Base"] = base.HeaderValue{baseStr}
}

// OnSetup implements gortsplib.ServerHandlerOnSetup.
func (r *RelayServer) OnSetup(ctx *gortsplib.ServerHandlerOnSetupCtx) (*base.Response, *gortsplib.ServerStream, error) {
	cleanPath := normalizeRelayPath(ctx.Path)
	if !r.authorize(ctx.Conn, ctx.Request, cleanPath, ctx.Query) {
		return unauthorizedResponse(), nil, nil
	}
	if ctx.Transport != nil && ctx.Transport.Protocol != gortsplib.ProtocolTCP {
		return &base.Response{StatusCode: base.StatusUnsupportedTransport}, nil, nil
	}
	stream := r.lookupOrPrepareStream(cleanPath)
	if stream == nil {
		return &base.Response{StatusCode: base.StatusNotFound}, nil, nil
	}
	return &base.Response{StatusCode: base.StatusOK}, stream, nil
}

// OnPlay implements gortsplib.ServerHandlerOnPlay.
func (r *RelayServer) OnPlay(ctx *gortsplib.ServerHandlerOnPlayCtx) (*base.Response, error) {
	cleanPath := normalizeRelayPath(ctx.Path)
	if !r.authorize(ctx.Conn, ctx.Request, cleanPath, ctx.Query) {
		return unauthorizedResponse(), nil
	}
	st, _ := ctx.Session.UserData().(*relaySessionState)
	if st == nil {
		st = &relaySessionState{path: cleanPath}
		ctx.Session.SetUserData(st)
	}
	if !st.playing {
		entry := r.streamEntry(cleanPath)
		if entry == nil || entry.stream != ctx.Session.Stream() {
			return &base.Response{StatusCode: base.StatusNotFound}, nil
		}
		st.playing = true
		if r.opts.OnSubscriberChange != nil {
			r.opts.OnSubscriberChange(cleanPath, +1)
		}

		// gortsplib activates the reader between OnPlay and OnResponse.
		// Serialize that transition with writes so no live packet can jump
		// ahead of replay. OnResponse runs before any socket write.
		entry.mu.Lock()
		ctx.Conn.SetUserData(&relayConnState{authedPath: cleanPath, pendingPlay: entry})
	}
	return &base.Response{StatusCode: base.StatusOK}, nil
}

// OnStreamWriteError drops a stalled reader when its bounded queue fills.
// Waiting or retrying here would block the camera and all other viewers.
func (r *RelayServer) OnStreamWriteError(ctx *gortsplib.ServerHandlerOnStreamWriteErrorCtx) {
	ctx.Session.Close()
}

// OnSessionClose implements gortsplib.ServerHandlerOnSessionClose.
func (r *RelayServer) OnSessionClose(ctx *gortsplib.ServerHandlerOnSessionCloseCtx) {
	st, ok := ctx.Session.UserData().(*relaySessionState)
	if !ok || !st.playing {
		return
	}
	st.playing = false
	if r.opts.OnSubscriberChange != nil {
		r.opts.OnSubscriberChange(st.path, -1)
	}
}

func (r *RelayServer) lookupOrPrepareStream(cleanPath string) *gortsplib.ServerStream {
	r.mu.RLock()
	entry := r.streams[cleanPath]
	rootCtx := r.ctx
	r.mu.RUnlock()
	if entry != nil && entry.stream != nil {
		return entry.stream
	}
	if r.opts.OnPrepare != nil {
		if rootCtx == nil {
			rootCtx = context.Background()
		}
		if err := r.opts.OnPrepare(rootCtx, cleanPath); err != nil && !errors.Is(err, context.Canceled) {
			r.logger.Debug("rtsp relay: on-demand prepare failed", "path", cleanPath, "err", err)
		}
	}
	r.mu.RLock()
	entry = r.streams[cleanPath]
	r.mu.RUnlock()
	if entry != nil {
		return entry.stream
	}
	return nil
}

func (r *RelayServer) authorize(conn *gortsplib.ServerConn, req *base.Request, cleanPath, rawQuery string) bool {
	if r.opts.Authenticator == nil {
		return true
	}
	if handled, ok := r.authorizeBasic(conn, req, cleanPath); handled {
		return ok
	}
	if handled, ok := r.authorizeQuery(conn, req, cleanPath, rawQuery); handled {
		return ok
	}
	// Allow subsequent SETUP/PLAY on a connection already authenticated for this path during DESCRIBE.
	if conn != nil {
		if st, ok := conn.UserData().(*relayConnState); ok && st.authedPath == cleanPath {
			return true
		}
	}
	return false
}

func (r *RelayServer) authorizeBasic(conn *gortsplib.ServerConn, req *base.Request, cleanPath string) (handled, ok bool) {
	if req == nil {
		return false, false
	}
	vals := req.Header["Authorization"]
	if len(vals) == 0 {
		return false, false
	}
	user, pass, parsed := parseBasicAuthHeader(vals[0])
	if !parsed {
		return false, false
	}
	valid := r.opts.Authenticator(user, pass, cleanPath) ||
		(pass == "" && user != "" && r.opts.Authenticator("", user, cleanPath))
	if valid && conn != nil {
		conn.SetUserData(&relayConnState{authedPath: cleanPath})
	}
	return true, valid
}

func (r *RelayServer) authorizeQuery(conn *gortsplib.ServerConn, req *base.Request, cleanPath, rawQuery string) (handled, ok bool) {
	queryStr := rawQuery
	if queryStr == "" && req != nil && req.URL != nil {
		queryStr = req.URL.RawQuery
	}
	if queryStr == "" {
		return false, false
	}
	q, err := url.ParseQuery(queryStr)
	if err != nil {
		return false, false
	}
	key := strings.TrimSpace(q.Get("api_key"))
	if key == "" {
		key = strings.TrimSpace(q.Get("token"))
	}
	if key == "" {
		return false, false
	}
	valid := r.opts.Authenticator("", key, cleanPath)
	if valid && conn != nil {
		conn.SetUserData(&relayConnState{authedPath: cleanPath})
	}
	return true, valid
}

func parseBasicAuthHeader(header string) (user, pass string, ok bool) {
	fields := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Basic") {
		return "", "", false
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(fields[1]))
	if err != nil {
		return "", "", false
	}
	u, p, hasColon := strings.Cut(string(decoded), ":")
	if !hasColon {
		return "", "", false
	}
	return u, p, true
}

func unauthorizedResponse() *base.Response {
	return &base.Response{
		StatusCode: base.StatusUnauthorized,
		Header: base.Header{
			"WWW-Authenticate": base.HeaderValue{relayAuthRealm},
		},
	}
}

func normalizeRelayPath(p string) string {
	return strings.Trim(strings.TrimSpace(p), "/")
}
