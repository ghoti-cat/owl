package detector

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/procutil"
	"github.com/ghoti-cat/owl/internal/retry"
	"github.com/ghoti-cat/owl/internal/strutil"
)

const (
	defaultSampleFPS       = 2
	maxSampleFPS           = 15
	defaultMinConfidence   = 0.50
	defaultEventCooldown   = 20 * time.Second
	defaultHTTPTimeout     = 10 * time.Second
	maxResponseBytes       = 2 << 20
	maxCooldownEntries     = 1024
	motionBoostDuration    = 10 * time.Second
	startupHealthInterval  = 250 * time.Millisecond
	steadyHealthInterval   = 5 * time.Second
	subprocessGraceTimeout = 3 * time.Second
)

type healthResponse struct {
	Ready        bool   `json:"ready"`
	Engine       string `json:"engine"`
	ActiveDevice string `json:"active_device"`
	DeviceName   string `json:"device_name"`
	ModelPath    string `json:"model_path"`
	Error        string `json:"error"`
}

type detectResponse struct {
	Engine       string      `json:"engine"`
	ActiveDevice string      `json:"active_device"`
	InferenceMS  float64     `json:"inference_ms"`
	Detections   []Detection `json:"detections"`
}

type cooldownKey struct {
	cameraID string
	label    string
}

type cameraWorker struct {
	cancel  context.CancelFunc
	trigger chan struct{}
}

type resolvedCameraConfig struct {
	minConfidence float64
	allowedLabels map[string]struct{}
}

// Service manages Owl's two-stage Frigate-style motion-gated YOLO detection
// pipeline across all enabled cameras.
type Service struct {
	opts          Options
	logger        *slog.Logger
	allowedLabels map[string]struct{}
	motionGate    *MotionGate

	mu         sync.Mutex
	started    bool
	closed     bool
	ctx        context.Context
	cancel     context.CancelFunc
	baseURL    string
	httpClient *http.Client
	status     Status
	cmd        *exec.Cmd
	cmdDone    chan struct{}

	cameraConfigs map[string]resolvedCameraConfig
	workers       map[string]*cameraWorker
	boostUntil    map[string]time.Time
	cooldowns     *lru.Cache[cooldownKey, time.Time]
	nowFn         func() time.Time

	wg sync.WaitGroup
}

// NewService constructs a detector Service with normalized defaults.
func NewService(opts Options) *Service {
	normalized := normalizeOptions(opts)
	logger := normalized.Logger
	if logger == nil {
		logger = slog.Default()
	}

	allowed := strutil.NormalizeSet(normalized.Labels, true)
	cooldownCache, _ := lru.New[cooldownKey, time.Time](maxCooldownEntries)

	return &Service{
		opts:          normalized,
		logger:        logger,
		allowedLabels: allowed,
		motionGate:    NewMotionGate(),
		status: Status{
			Enabled:   normalized.Enabled,
			Backend:   normalized.Backend,
			ModelPath: normalized.ModelPath,
		},
		cameraConfigs: make(map[string]resolvedCameraConfig),
		workers:       make(map[string]*cameraWorker),
		boostUntil:    make(map[string]time.Time),
		cooldowns:     cooldownCache,
		nowFn:         time.Now,
	}
}

func normalizeOptions(opts Options) Options {
	backend := strings.ToLower(strings.TrimSpace(opts.Backend))
	if backend != "remote" {
		backend = "managed"
	}
	opts.Backend = backend

	if strings.TrimSpace(opts.PythonBinary) == "" {
		opts.PythonBinary = "python3"
	}
	if strings.TrimSpace(opts.Device) == "" {
		opts.Device = "AUTO"
	}
	if opts.SampleFPS <= 0 {
		opts.SampleFPS = defaultSampleFPS
	}
	if opts.SampleFPS > maxSampleFPS {
		opts.SampleFPS = maxSampleFPS
	}
	if opts.MinConfidence <= 0 || opts.MinConfidence >= 1 {
		opts.MinConfidence = defaultMinConfidence
	}
	if opts.EventCooldown <= 0 {
		opts.EventCooldown = defaultEventCooldown
	}
	return opts
}

// Start launches the managed inference worker (when Backend=="managed") or
// connects to the remote worker, starts health monitoring, and activates any
// cameras already registered via SyncCamera.
func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.started || s.closed {
		s.mu.Unlock()
		return nil
	}
	s.started = true
	if !s.opts.Enabled {
		s.status = Status{
			Enabled:   false,
			Ready:     false,
			Backend:   s.opts.Backend,
			ModelPath: s.opts.ModelPath,
		}
		s.mu.Unlock()
		return nil
	}
	s.ctx, s.cancel = context.WithCancel(ctx)
	svcCtx := s.ctx
	s.mu.Unlock()

	if err := s.initBackend(svcCtx); err != nil {
		s.mu.Lock()
		s.status.Ready = false
		s.status.LastError = err.Error()
		s.mu.Unlock()
		return err
	}

	// Probe health once immediately so fast/remote backends report ready right away.
	s.probeHealthOnce(svcCtx)

	s.wg.Go(func() {
		s.healthMonitorLoop(svcCtx)
	})

	// Launch workers for any cameras registered prior to Start.
	s.mu.Lock()
	for camID := range s.cameraConfigs {
		s.startCameraWorkerLocked(camID)
	}
	s.mu.Unlock()

	return nil
}

func (s *Service) initBackend(ctx context.Context) error {
	if s.opts.Backend == "remote" {
		endpoint := strings.TrimSpace(s.opts.Endpoint)
		if endpoint == "" {
			return errors.New("detector: remote backend requires Endpoint")
		}
		baseURL, client, err := buildHTTPClientForEndpoint(endpoint, s.opts.HTTPClient)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.baseURL = baseURL
		s.httpClient = client
		s.mu.Unlock()
		return nil
	}

	scriptPath := strings.TrimSpace(s.opts.ScriptPath)
	if scriptPath == "" {
		return errors.New("detector: managed backend requires ScriptPath")
	}

	listenAddr, endpoint, err := resolveManagedListenTarget(s.opts.Endpoint)
	if err != nil {
		return err
	}
	baseURL, client, err := buildHTTPClientForEndpoint(endpoint, s.opts.HTTPClient)
	if err != nil {
		return err
	}

	args := []string{scriptPath, "--listen", listenAddr, "--device", s.opts.Device}
	if s.opts.ModelPath != "" {
		args = append(args, "--model", s.opts.ModelPath)
	}
	if s.opts.CacheDir != "" {
		args = append(args, "--cache-dir", s.opts.CacheDir)
	}

	stderrBuf := procutil.NewTailBuffer(procutil.DefaultTailLimit)
	cmd := exec.CommandContext(ctx, s.opts.PythonBinary, args...)
	cmd.Stderr = stderrBuf
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = subprocessGraceTimeout
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("detector: start managed worker: %w", err)
	}

	done := make(chan struct{})
	s.mu.Lock()
	s.baseURL = baseURL
	s.httpClient = client
	s.cmd = cmd
	s.cmdDone = done
	s.mu.Unlock()

	s.wg.Go(func() {
		waitErr := cmd.Wait()
		close(done)
		stderrTail := stderrBuf.String()
		s.mu.Lock()
		closed := s.closed
		if !closed && waitErr != nil {
			s.status.Ready = false
			if stderrTail != "" {
				s.status.LastError = fmt.Sprintf("worker exited: %v (%s)", waitErr, stderrTail)
			} else {
				s.status.LastError = fmt.Sprintf("worker exited: %v", waitErr)
			}
		}
		s.mu.Unlock()
		if !closed && waitErr != nil {
			s.logger.Debug("managed detector worker exited unexpectedly", "err", waitErr, "stderr", stderrTail)
		}
	})

	return nil
}

func resolveManagedListenTarget(configuredEndpoint string) (listenAddr string, clientEndpoint string, err error) {
	trimmed := strings.TrimSpace(configuredEndpoint)
	if strings.HasPrefix(trimmed, "unix://") {
		return trimmed, trimmed, nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", fmt.Errorf("detector: allocate ephemeral port: %w", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr, "http://" + addr, nil
}

func buildHTTPClientForEndpoint(endpoint string, override *http.Client) (string, *http.Client, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if after, ok := strings.CutPrefix(trimmed, "unix://"); ok {
		sockPath := after
		if sockPath == "" {
			return "", nil, errors.New("detector: unix:// endpoint requires socket path")
		}
		if override != nil {
			return "http://unix", override, nil
		}
		dialer := &net.Dialer{Timeout: defaultHTTPTimeout}
		transport := &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", sockPath)
			},
		}
		return "http://unix", &http.Client{
			Timeout:   defaultHTTPTimeout,
			Transport: transport,
		}, nil
	}

	if !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
		trimmed = "http://" + trimmed
	}
	if override != nil {
		return trimmed, override, nil
	}
	return trimmed, &http.Client{Timeout: defaultHTTPTimeout}, nil
}

// Close shuts down all camera sampling workers and cleanly terminates any
// managed Python inference subprocess.
func (s *Service) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cancel := s.cancel
	cmd := s.cmd
	cmdDone := s.cmdDone
	workers := s.workers
	s.workers = make(map[string]*cameraWorker)
	s.status.Ready = false
	s.mu.Unlock()

	for _, w := range workers {
		w.cancel()
	}

	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		if cmdDone != nil {
			select {
			case <-cmdDone:
			case <-time.After(subprocessGraceTimeout):
				_ = cmd.Process.Kill()
			}
		}
	}

	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
	return nil
}

// Status returns a snapshot of the detector service readiness and active device.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// SyncCamera starts or stops frame sampling for cameraID using global options.
func (s *Service) SyncCamera(cameraID string, enabled bool) {
	s.SyncCameraConfig(cameraID, CameraConfig{Enabled: enabled})
}

// SyncCameraConfig starts, updates, or stops frame sampling for cameraID with optional
// per-camera confidence threshold and label allowlist overrides.
func (s *Service) SyncCameraConfig(cameraID string, cfg CameraConfig) {
	id := strings.TrimSpace(cameraID)
	if id == "" {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closed || !s.opts.Enabled {
		return
	}

	if cfg.Enabled {
		s.cameraConfigs[id] = s.resolveCameraConfig(cfg)
		if s.started {
			s.startCameraWorkerLocked(id)
		}
		return
	}

	delete(s.cameraConfigs, id)
	delete(s.boostUntil, id)
	s.motionGate.Reset(id)
	if w, ok := s.workers[id]; ok {
		w.cancel()
		delete(s.workers, id)
	}
}

func (s *Service) resolveCameraConfig(cfg CameraConfig) resolvedCameraConfig {
	minConf := s.opts.MinConfidence
	if cfg.MinConfidence > 0 && cfg.MinConfidence < 1 {
		minConf = cfg.MinConfidence
	}
	allowed := strutil.NormalizeSet(cfg.Labels, true)
	if len(allowed) == 0 {
		allowed = s.allowedLabels
	}
	return resolvedCameraConfig{
		minConfidence: minConf,
		allowedLabels: allowed,
	}
}

func (s *Service) effectiveCameraConfig(cameraID string) resolvedCameraConfig {
	s.mu.Lock()
	cfg, ok := s.cameraConfigs[cameraID]
	s.mu.Unlock()
	if ok {
		return cfg
	}
	return resolvedCameraConfig{
		minConfidence: s.opts.MinConfidence,
		allowedLabels: s.allowedLabels,
	}
}

// NotifyCameraMotion opens the motion gate for cameraID temporarily and wakes
// its sampling worker immediately (e.g. when ONVIF or Tapo hardware motion fires).
func (s *Service) NotifyCameraMotion(cameraID string) {
	id := strings.TrimSpace(cameraID)
	if id == "" {
		return
	}

	s.mu.Lock()
	if s.closed || !s.opts.Enabled {
		s.mu.Unlock()
		return
	}
	s.boostUntil[id] = s.now().Add(motionBoostDuration)
	w := s.workers[id]
	s.mu.Unlock()

	if w != nil {
		select {
		case w.trigger <- struct{}{}:
		default:
		}
	}
}

// Detect sends rawJPEG directly to the configured YOLO inference endpoint and
// returns the raw detections reported by the worker.
func (s *Service) Detect(ctx context.Context, rawJPEG []byte) ([]Detection, error) {
	return s.detectWithMinConf(ctx, rawJPEG, s.opts.MinConfidence)
}

func (s *Service) detectWithMinConf(ctx context.Context, rawJPEG []byte, minConf float64) ([]Detection, error) {
	if len(rawJPEG) == 0 {
		return nil, errors.New("detector: empty jpeg frame")
	}

	s.mu.Lock()
	baseURL := s.baseURL
	client := s.httpClient
	s.mu.Unlock()
	if baseURL == "" || client == nil {
		return nil, errors.New("detector: service not started")
	}

	endpoint := fmt.Sprintf("%s/detect?min_conf=%s", baseURL, strconv.FormatFloat(minConf, 'f', -1, 64))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawJPEG))
	if err != nil {
		return nil, fmt.Errorf("detector: create detect request: %w", err)
	}
	req.Header.Set("Content-Type", "image/jpeg")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("detector: call /detect: %w", err)
	}
	defer func() {
		httputil.DrainAndClose(resp.Body, 0)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if snippet := httputil.ReadErrorSnippet(resp.Body, 0); snippet != "" {
			return nil, fmt.Errorf("detector: /detect http status %d: %s", resp.StatusCode, snippet)
		}
		return nil, fmt.Errorf("detector: /detect http status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("detector: read /detect response: %w", err)
	}

	var parsed detectResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("detector: decode /detect response: %w", err)
	}
	return parsed.Detections, nil
}

func (s *Service) startCameraWorkerLocked(cameraID string) {
	if _, exists := s.workers[cameraID]; exists {
		return
	}
	camCtx, camCancel := context.WithCancel(s.ctx)
	w := &cameraWorker{
		cancel:  camCancel,
		trigger: make(chan struct{}, 1),
	}
	s.workers[cameraID] = w

	s.wg.Go(func() {
		s.cameraLoop(camCtx, cameraID, w.trigger)
	})
}

func (s *Service) cameraLoop(ctx context.Context, cameraID string, trigger <-chan struct{}) {
	interval := time.Second / time.Duration(s.opts.SampleFPS)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-trigger:
			s.processCameraFrame(ctx, cameraID)
		case <-ticker.C:
			s.processCameraFrame(ctx, cameraID)
		}
	}
}

func (s *Service) processCameraFrame(ctx context.Context, cameraID string) {
	if !s.isReady() || s.opts.FetchFrame == nil {
		return
	}

	rawJPEG, err := s.opts.FetchFrame(ctx, cameraID)
	if err != nil || len(rawJPEG) == 0 {
		return
	}

	if s.opts.MotionGated {
		boosted := s.isMotionBoosted(cameraID)
		moved, _, gateErr := s.motionGate.EvaluateJPEG(cameraID, rawJPEG)
		if gateErr != nil {
			return
		}
		if !moved && !boosted {
			return
		}
	}

	camCfg := s.effectiveCameraConfig(cameraID)
	detections, err := s.detectWithMinConf(ctx, rawJPEG, camCfg.minConfidence)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Debug("detector inference failed", "camera_id", cameraID, "err", err)
		}
		return
	}

	matched := filterDetections(detections, camCfg.minConfidence, camCfg.allowedLabels)
	if len(matched) == 0 {
		return
	}

	primaryLabel := matched[0].Label
	if !s.allowCooldownEmit(cameraID, primaryLabel) {
		return
	}

	annotated, annErr := AnnotateJPEG(rawJPEG, matched)
	if annErr != nil {
		annotated = rawJPEG
	}

	if s.opts.OnDetection != nil {
		s.opts.OnDetection(cameraID, primaryLabel, FormatSummary(matched), annotated, matched)
	}
}

func filterDetections(detections []Detection, minConfidence float64, allowedLabels map[string]struct{}) []Detection {
	matched := make([]Detection, 0, len(detections))
	for _, d := range detections {
		label := strings.ToLower(strings.TrimSpace(d.Label))
		if label == "" || d.Confidence < minConfidence {
			continue
		}
		if len(allowedLabels) > 0 {
			if _, ok := allowedLabels[label]; !ok {
				continue
			}
		}
		d.Label = label
		matched = append(matched, d)
	}
	slices.SortStableFunc(matched, func(a, b Detection) int {
		return cmp.Compare(b.Confidence, a.Confidence)
	})
	return matched
}

func (s *Service) allowCooldownEmit(cameraID, label string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	key := cooldownKey{cameraID: cameraID, label: label}
	if last, ok := s.cooldowns.Get(key); ok && now.Sub(last) < s.opts.EventCooldown {
		return false
	}
	s.cooldowns.Add(key, now)
	return true
}

func (s *Service) isMotionBoosted(cameraID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.boostUntil[cameraID]
	return ok && s.now().Before(until)
}

func (s *Service) isReady() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Ready
}

func (s *Service) healthMonitorLoop(ctx context.Context) {
	startupBackoff := retry.Backoff{
		Initial: startupHealthInterval,
		Max:     steadyHealthInterval,
	}
	steadyWait := retry.Backoff{
		Initial: steadyHealthInterval,
		Max:     steadyHealthInterval,
	}
	wasReady := s.isReady()

	for {
		waiter := &startupBackoff
		if s.isReady() {
			if !wasReady {
				startupBackoff.Reset()
				wasReady = true
			}
			waiter = &steadyWait
		} else if wasReady {
			startupBackoff.Reset()
			wasReady = false
		}
		if err := waiter.Wait(ctx); err != nil {
			return
		}
		s.probeHealthOnce(ctx)
	}
}

func (s *Service) probeHealthOnce(ctx context.Context) {
	s.mu.Lock()
	baseURL := s.baseURL
	client := s.httpClient
	s.mu.Unlock()
	if baseURL == "" || client == nil {
		return
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/healthz", http.NoBody)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		s.mu.Lock()
		if !s.closed {
			s.status.Ready = false
			if !s.workerExitedLocked() || s.status.LastError == "" {
				s.status.LastError = err.Error()
			}
		}
		s.mu.Unlock()
		return
	}
	defer func() {
		httputil.DrainAndClose(resp.Body, 0)
		_ = resp.Body.Close()
	}()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return
	}

	var parsed healthResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		s.mu.Lock()
		if !s.closed {
			s.status.Ready = false
			s.status.LastError = fmt.Sprintf("decode /healthz: %v", err)
		}
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	if !s.closed {
		s.status.Ready = parsed.Ready
		s.status.Engine = parsed.Engine
		s.status.ActiveDevice = parsed.ActiveDevice
		s.status.DeviceName = parsed.DeviceName
		if parsed.ModelPath != "" {
			s.status.ModelPath = parsed.ModelPath
		}
		s.status.LastError = parsed.Error
	}
	s.mu.Unlock()
}

func (s *Service) workerExitedLocked() bool {
	if s.cmdDone == nil {
		return false
	}
	select {
	case <-s.cmdDone:
		return true
	default:
		return false
	}
}

func (s *Service) now() time.Time {
	if s.nowFn != nil {
		return s.nowFn()
	}
	return time.Now()
}
