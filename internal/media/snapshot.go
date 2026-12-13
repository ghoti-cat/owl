package media

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"golang.org/x/sync/singleflight"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/procutil"
)

const (
	defaultSnapshotTTL        = 1 * time.Second
	snapshotHTTPTimeout       = 5 * time.Second
	snapshotFFmpegTimeout     = 3 * time.Second
	snapshotRTSPFFmpegTimeout = 5 * time.Second
	maxSnapshotBytes          = 10 << 20 // 10 MiB
	maxSnapshotCacheEntries   = 256
	maxSnapshotAuthClients    = 64
)

type snapshotAuthKey struct {
	username string
	password string
}

type snapshotManager struct {
	ffmpegBinary string
	httpClient   *http.Client
	cache        *expirable.LRU[string, []byte]
	authClients  *lru.Cache[snapshotAuthKey, *http.Client]
	flights      singleflight.Group
}

func newSnapshotManager(ttl time.Duration, ffmpegBinary string, httpClient *http.Client) *snapshotManager {
	if ttl <= 0 {
		ttl = defaultSnapshotTTL
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: snapshotHTTPTimeout}
	}
	authClients, _ := lru.New[snapshotAuthKey, *http.Client](maxSnapshotAuthClients)
	return &snapshotManager{
		ffmpegBinary: ffmpegBinary,
		httpClient:   httpClient,
		cache:        expirable.NewLRU[string, []byte](maxSnapshotCacheEntries, nil, ttl),
		authClients:  authClients,
	}
}

func (m *snapshotManager) invalidate(cameraID string) {
	m.cache.Remove(cameraID)
}

func (m *snapshotManager) getCached(cameraID string) ([]byte, bool) {
	if data, ok := m.cache.Get(cameraID); ok {
		return bytes.Clone(data), true
	}
	return nil, false
}

func (m *snapshotManager) capture(
	ctx context.Context,
	spec CameraSpec,
	forceFresh bool,
	keyframeMP4 func() []byte,
) ([]byte, error) {
	if !forceFresh {
		if cached, ok := m.getCached(spec.ID); ok {
			return cached, nil
		}
	}

	ch := m.flights.DoChan(spec.ID, func() (any, error) {
		flightCtx, flightCancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			snapshotHTTPTimeout+snapshotFFmpegTimeout+snapshotRTSPFFmpegTimeout,
		)
		defer flightCancel()

		data, err := m.fetchSnapshot(flightCtx, spec, keyframeMP4)
		if err == nil && len(data) > 0 {
			m.cache.Add(spec.ID, bytes.Clone(data))
		}
		return data, err
	})

	select {
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		data, _ := res.Val.([]byte)
		return bytes.Clone(data), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *snapshotManager) fetchSnapshot(ctx context.Context, spec CameraSpec, keyframeMP4 func() []byte) ([]byte, error) {
	// Priority 1: Direct HTTP/HTTPS camera SnapshotURL with cached Digest/Basic auth.
	if httputil.IsHTTPURL(spec.SnapshotURL) {
		if data, err := m.fetchHTTPSnapshot(ctx, spec.SnapshotURL, spec.Username, spec.Password); err == nil && len(data) > 0 {
			return data, nil
		}
	}

	// Priority 2: Mock camera diagnostic JPEG.
	if isMockURL(spec.MainStreamURL) || isMockURL(spec.SnapshotURL) {
		return renderDiagnosticJPEG(spec.Name, true)
	}

	// Priority 3: Decode latest buffered fMP4 init + keyframe via FFmpeg, falling back
	// to a direct single-frame RTSP grab when the buffer is empty or pipe decode fails.
	if m.ffmpegBinary != "" {
		if binPath, err := exec.LookPath(m.ffmpegBinary); err == nil {
			if keyframeMP4 != nil {
				if payload := keyframeMP4(); len(payload) > 0 {
					if data, err := extractJPEGWithFFmpeg(ctx, binPath, payload); err == nil && len(data) > 0 {
						return data, nil
					}
				}
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(spec.MainStreamURL)), "rtsp") {
				authURL := httputil.InjectURLCredentials(spec.MainStreamURL, spec.Username, spec.Password)
				if data, err := extractRTSPJPEGWithFFmpeg(ctx, binPath, authURL, spec.RTSPTransport); err == nil && len(data) > 0 {
					return data, nil
				}
			}
		}
	}

	// Priority 4: Clean fallback diagnostic JPEG.
	return renderDiagnosticJPEG(spec.Name, false)
}

func (m *snapshotManager) clientForCredentials(username, password string) *http.Client {
	if username == "" && password == "" {
		return m.httpClient
	}
	key := snapshotAuthKey{username: username, password: password}
	if client, ok := m.authClients.Get(key); ok {
		return client
	}
	client := &http.Client{
		Timeout:       m.httpClient.Timeout,
		CheckRedirect: m.httpClient.CheckRedirect,
		Jar:           m.httpClient.Jar,
		Transport:     httputil.NewDigestOrBasicTransport(m.httpClient.Transport, username, password),
	}
	m.authClients.Add(key, client)
	return client
}

func (m *snapshotManager) fetchHTTPSnapshot(ctx context.Context, rawURL, username, password string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := m.clientForCredentials(username, password).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		httputil.DrainAndClose(resp.Body, 0)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("snapshot http status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSnapshotBytes))
	if err != nil {
		return nil, err
	}
	if len(body) == 0 {
		return nil, fmt.Errorf("empty snapshot body")
	}
	return body, nil
}

func extractJPEGWithFFmpeg(ctx context.Context, binPath string, fmp4Bytes []byte) ([]byte, error) {
	ffCtx, cancel := context.WithTimeout(ctx, snapshotFFmpegTimeout)
	defer cancel()

	cmd := exec.CommandContext(ffCtx, binPath,
		"-hide_banner", "-loglevel", "error",
		"-f", "mp4", "-i", "pipe:0",
		"-frames:v", "1",
		"-f", "image2pipe", "-vcodec", "mjpeg",
		"pipe:1",
	)
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(fmp4Bytes)
	var out bytes.Buffer
	stderrBuf := procutil.NewTailBuffer(procutil.DefaultTailLimit)
	cmd.Stdout = &out
	cmd.Stderr = stderrBuf
	if err := cmd.Run(); err != nil {
		if msg := stderrBuf.String(); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg produced empty jpeg")
	}
	return out.Bytes(), nil
}

func extractRTSPJPEGWithFFmpeg(ctx context.Context, binPath, authenticatedURL, rtspTransport string) ([]byte, error) {
	ffCtx, cancel := context.WithTimeout(ctx, snapshotRTSPFFmpegTimeout)
	defer cancel()

	transport := "tcp"
	if strings.EqualFold(strings.TrimSpace(rtspTransport), "udp") {
		transport = "udp"
	}

	cmd := exec.CommandContext(ffCtx, binPath,
		"-hide_banner", "-loglevel", "error",
		"-timeout", "4000000",
		"-rtsp_transport", transport,
		"-i", authenticatedURL,
		"-frames:v", "1",
		"-f", "image2pipe", "-vcodec", "mjpeg",
		"pipe:1",
	)
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	stderrBuf := procutil.NewTailBuffer(procutil.DefaultTailLimit)
	cmd.Stdout = &out
	cmd.Stderr = stderrBuf
	if err := cmd.Run(); err != nil {
		if msg := stderrBuf.String(); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	if out.Len() == 0 {
		return nil, fmt.Errorf("ffmpeg produced empty jpeg")
	}
	return out.Bytes(), nil
}

func renderDiagnosticJPEG(label string, mockPattern bool) ([]byte, error) {
	const w, h = 320, 180
	img := image.NewRGBA(image.Rect(0, 0, w, h))

	seed := 0
	for i := range len(label) {
		seed += int(label[i])
	}
	tick := int(time.Now().UnixMilli() / 200)

	for y := range h {
		for x := range w {
			r := uint8(12 + (y*16)/h)
			g := uint8(28 + (x*32)/w)
			b := uint8(26 + (y*24)/h)
			if mockPattern {
				if (x/20+y/20)%2 == 0 {
					g += 10
				}
				// Moving Owl teal (#00b894) activity bar at bottom.
				barX := ((tick*12 + seed*7) % (w - 40)) + 20
				if y >= h-24 && y <= h-14 && x >= barX-18 && x <= barX+18 {
					r, g, b = 0x00, 0xB8, 0x94
				}
			}
			// Thin top accent line in Owl teal.
			if y < 4 {
				r, g, b = 0x00, 0xB8, 0x94
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isMockURL(raw string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "mock://")
}
