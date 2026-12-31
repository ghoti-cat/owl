// Package api serves the Owl /api/v1 REST API, live fMP4/snapshot streaming,
// camera controls, and the embedded web UI.
package api

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/hashicorp/golang-lru/v2/expirable"
	"golang.org/x/time/rate"

	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/backup"
	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/detector"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/protocol/onvif"
	"github.com/ghoti-cat/owl/internal/protocol/tapo"
	"github.com/ghoti-cat/owl/internal/store"
	"github.com/ghoti-cat/owl/internal/telemetry"
)

const (
	sessionCookieName         = "owl_session"
	defaultStreamTokTTL       = 15 * time.Minute
	eventSnapshotTimeout      = 5 * time.Second
	maxEventSnapshotCacheSize = 1024
	recordingInitCacheSize    = 256
	loginRateLimitCacheSize   = 2048
	loginRateLimitTTL         = 15 * time.Minute
	defaultLoginRateLimit     = rate.Limit(5)
	defaultLoginRateBurst     = 20
)

// Options configures an API Server.
type Options struct {
	// TokenSecret signs short-lived HMAC media tokens; a random secret is generated when empty.
	TokenSecret []byte
	// TokenTTL sets the media token lifetime (defaults to 15 minutes).
	TokenTTL time.Duration
	// OAuth2Manager overrides the OAuth2 manager constructed from cfg.Auth.OAuth2.
	OAuth2Manager *auth.OAuth2Manager
	// ONVIFHTTPClient overrides the HTTP client used by ONVIF clients (useful in tests).
	ONVIFHTTPClient *http.Client
	// TapoHTTPClient overrides the HTTP client used by Tapo clients (useful in tests).
	TapoHTTPClient *http.Client
	// DiscoverFunc overrides onvif.Discover (useful in tests).
	DiscoverFunc func(ctx context.Context, timeout time.Duration) ([]onvif.DiscoveredDevice, error)
	// BackupManager coordinates upload-only remote S3/Octopus recording backups.
	BackupManager *backup.Manager
	// DetectorService runs optional Frigate-style motion-gated YOLO object detection.
	DetectorService *detector.Service
	// TelemetrySampler provides host CPU, GPU/iGPU, memory, and disk utilization snapshots.
	TelemetrySampler *telemetry.Sampler
	// TapoEventPollInterval overrides the default 8s Tapo HTTPS smart-event poll interval.
	TapoEventPollInterval time.Duration
	// Logger overrides slog.Default().
	Logger *slog.Logger
}

// AuthPrincipal describes the authenticated user or API key.
type AuthPrincipal struct {
	Kind         string `json:"kind"`
	ID           string `json:"id"`
	Username     string `json:"username"`
	DisplayName  string `json:"display_name"`
	Role         string `json:"role"`
	AuthProvider string `json:"auth_provider"`
}

type authIdentity struct {
	principal    AuthPrincipal
	sessionToken string
}

// Server implements the Owl HTTP API, media streaming endpoints, and SPA serving.
type Server struct {
	store     *store.Store
	hub       *media.Hub
	backup    *backup.Manager
	detector  *detector.Service
	telemetry *telemetry.Sampler
	cfg       config.Config
	tokens    *auth.TokenSigner
	oauth2    *auth.OAuth2Manager
	logger    *slog.Logger
	mux       *http.ServeMux

	onvifHTTPClient       *http.Client
	tapoHTTPClient        *http.Client
	discoverFn            func(ctx context.Context, timeout time.Duration) ([]onvif.DiscoveredDevice, error)
	tapoEventPollInterval time.Duration

	streamCtx    context.Context
	streamCancel context.CancelFunc
	bgWG         sync.WaitGroup
	closeOnce    sync.Once

	pruneMu      sync.Mutex
	pruneRunning bool
	prunePending bool
	pruneClosed  bool

	eventSnapMu         sync.Mutex
	lastEventSnapshotAt *lru.Cache[string, time.Time]

	recordingInitMu    sync.Mutex
	recordingInitCache *lru.Cache[string, cachedRecordingInit]

	loginRateMu    sync.Mutex
	loginLimiters  *expirable.LRU[string, *rate.Limiter]
	loginRateLimit rate.Limit
	loginRateBurst int

	controlMu    sync.Mutex
	tapoClients  map[string]*tapo.Client
	privacyState map[string]bool

	updates *updateBroker
	motion  *motionManager
}

func defaultTapoHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{
		InsecureSkipVerify: true, // Tapo cameras serve self-signed local device certificates.
		MinVersion:         tls.VersionTLS12,
	}
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.IdleConnTimeout = 60 * time.Second
	tr.MaxIdleConns = 32
	tr.MaxIdleConnsPerHost = 4
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
	}
}

// New constructs the Owl API Server and registers all routes.
func New(st *store.Store, hub *media.Hub, cfg config.Config, opts Options) *Server {
	ttl := opts.TokenTTL
	if ttl <= 0 {
		ttl = defaultStreamTokTTL
	}
	oauthMgr := opts.OAuth2Manager
	if oauthMgr == nil {
		oauthMgr = auth.NewOAuth2Manager(cfg.Auth.OAuth2, nil)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	discoverFn := opts.DiscoverFunc
	if discoverFn == nil {
		discoverFn = onvif.Discover
	}
	tapoClient := opts.TapoHTTPClient
	if tapoClient == nil {
		tapoClient = defaultTapoHTTPClient()
	}
	pollInterval := opts.TapoEventPollInterval
	if pollInterval <= 0 {
		pollInterval = defaultTapoEventPollInterval
	}
	streamCtx, streamCancel := context.WithCancel(context.Background())
	eventSnapCache, _ := lru.New[string, time.Time](maxEventSnapshotCacheSize)
	recordingInitCache, _ := lru.New[string, cachedRecordingInit](recordingInitCacheSize)

	s := &Server{
		store:                 st,
		hub:                   hub,
		backup:                opts.BackupManager,
		detector:              opts.DetectorService,
		telemetry:             opts.TelemetrySampler,
		cfg:                   cfg,
		tokens:                auth.NewTokenSigner(opts.TokenSecret, ttl),
		oauth2:                oauthMgr,
		logger:                logger,
		mux:                   http.NewServeMux(),
		onvifHTTPClient:       opts.ONVIFHTTPClient,
		tapoHTTPClient:        tapoClient,
		discoverFn:            discoverFn,
		tapoEventPollInterval: pollInterval,
		streamCtx:             streamCtx,
		streamCancel:          streamCancel,
		lastEventSnapshotAt:   eventSnapCache,
		recordingInitCache:    recordingInitCache,
		loginLimiters:         expirable.NewLRU[string, *rate.Limiter](loginRateLimitCacheSize, nil, loginRateLimitTTL),
		loginRateLimit:        defaultLoginRateLimit,
		loginRateBurst:        defaultLoginRateBurst,
		tapoClients:           make(map[string]*tapo.Client),
		privacyState:          make(map[string]bool),
		updates:               newUpdateBroker(),
	}
	s.motion = newMotionManager(s)
	s.routes()
	return s
}

// Handler returns the root HTTP handler serving /api/v1 and the embedded SPA.
func (s *Server) Handler() http.Handler {
	return s.mux
}

// Close cancels all active live stream contexts, stops ONVIF PullPoint motion
// subscribers, waits for background startup probes, and closes idle Tapo HTTP
// connections so http.Server.Shutdown finishes cleanly without leaks.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.pruneMu.Lock()
		s.pruneClosed = true
		s.pruneMu.Unlock()
		s.streamCancel()
		if s.updates != nil {
			s.updates.close()
		}
		s.motion.Close()
		s.bgWG.Wait()
		if s.tapoHTTPClient != nil {
			s.tapoHTTPClient.CloseIdleConnections()
		}
	})
}

// TriggerAutoPrune schedules a non-blocking, coalesced background storage
// retention and free-space enforcement pass. Safe to call concurrently and
// ignored once the server is closing.
func (s *Server) TriggerAutoPrune() {
	s.pruneMu.Lock()
	if s.pruneClosed || s.streamCtx.Err() != nil {
		s.pruneMu.Unlock()
		return
	}
	if s.pruneRunning {
		s.prunePending = true
		s.pruneMu.Unlock()
		return
	}
	s.pruneRunning = true
	s.bgWG.Add(1)
	s.pruneMu.Unlock()

	go func() {
		defer s.bgWG.Done()
		for {
			pruneCtx, cancel := context.WithTimeout(s.streamCtx, 30*time.Second)
			deleted, reclaimed, err := s.PruneStorage(pruneCtx)
			cancel()
			if err != nil {
				if s.streamCtx.Err() == nil {
					s.logger.Warn("auto storage prune failed", "error", err)
				}
			} else if deleted > 0 {
				s.logger.Info("auto storage prune completed", "deleted_segments", deleted, "reclaimed_bytes", reclaimed)
			}

			s.pruneMu.Lock()
			if !s.prunePending || s.pruneClosed || s.streamCtx.Err() != nil {
				s.pruneRunning = false
				s.prunePending = false
				s.pruneMu.Unlock()
				return
			}
			s.prunePending = false
			s.pruneMu.Unlock()
		}
	}()
}

// SyncAllCameras loads all cameras from the store into the media hub, starts
// ONVIF motion event subscribers for eligible cameras, and asynchronously syncs
// initial Tapo privacy mode status for Tapo cameras with local credentials.
func (s *Server) SyncAllCameras(ctx context.Context) error {
	cams, err := s.store.ListCameras(ctx)
	if err != nil {
		return err
	}
	for _, cam := range cams {
		s.syncCameraRuntime(cam)
		if cam.Protocol == store.ProtocolTapo && cam.TapoPassword != "" && cam.Host != "" && cam.Mode != store.ModeDisabled {
			s.syncInitialTapoPrivacyAsync(cam)
		}
	}
	return nil
}

func (s *Server) syncInitialTapoPrivacyAsync(cam store.Camera) {
	if s.streamCtx.Err() != nil {
		return
	}
	s.bgWG.Go(func() {
		probeCtx, cancel := context.WithTimeout(s.streamCtx, 5*time.Second)
		defer cancel()

		tc, err := s.getTapoClient(cam)
		if err != nil {
			return
		}
		status, err := tc.GetStatus(probeCtx)
		if err != nil {
			if s.streamCtx.Err() == nil {
				s.logger.Debug("initial tapo privacy sync skipped", "camera_id", cam.ID, "error", err)
			}
			return
		}
		if status.PrivacyEnabled == s.isPrivacyActive(cam.ID) {
			return
		}
		s.setPrivacyState(cam.ID, status.PrivacyEnabled)
		latest, getErr := s.store.GetCamera(probeCtx, cam.ID)
		if getErr != nil {
			return
		}
		s.syncCameraRuntime(latest)
		s.NotifyUpdate(TopicCameras, TopicOverview)
	})
}

type access int

const (
	accessAny          access = iota // admin, viewer, or relay
	accessViewer                     // admin or viewer
	accessAdmin                      // admin only
	accessAdminOrRelay               // admin or relay (webhook events)
)

type handlerFunc func(w http.ResponseWriter, r *http.Request, id authIdentity) error

func (s *Server) routes() {
	m := s.mux

	// Public endpoints.
	m.HandleFunc("GET /api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	m.HandleFunc("GET /api/v1/auth/providers", s.handleAuthProviders)
	m.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	m.HandleFunc("GET /api/v1/auth/oauth2/start", s.handleOAuth2Start)
	m.HandleFunc("GET /api/v1/auth/oauth2/login", s.handleOAuth2Start)
	m.HandleFunc("GET /api/v1/auth/oauth2/callback", s.handleOAuth2Callback)

	// Authenticated auth endpoints.
	s.handle("POST /api/v1/auth/logout", accessAny, s.handleLogout)
	s.handle("GET /api/v1/auth/me", accessAny, s.handleAuthMe)
	s.handle("POST /api/v1/auth/stream-token", accessAny, s.handleStreamToken)

	// Overview, real-time SSE invalidation stream, system settings, and storage.
	s.handle("GET /api/v1/overview", accessViewer, s.handleOverview)
	s.handleMedia("GET /api/v1/updates", accessViewer, s.handleUpdatesSSE)
	s.handle("GET /api/v1/system/settings", accessAdmin, s.handleGetSystemSettings)
	s.handle("PATCH /api/v1/system/settings", accessAdmin, s.handleUpdateSystemSettings)
	s.handle("POST /api/v1/system/storage/prune", accessAdmin, s.handlePruneStorage)

	// Cameras & discovery/probing.
	s.handle("GET /api/v1/cameras", accessAny, s.handleListCameras)
	s.handle("POST /api/v1/cameras", accessAdmin, s.handleCreateCamera)
	s.handle("POST /api/v1/cameras/discover", accessAdmin, s.handleDiscoverCameras)
	s.handle("POST /api/v1/cameras/probe", accessAdmin, s.handleProbeCamera)
	s.handle("GET /api/v1/cameras/{id}", accessAny, s.handleGetCamera)
	s.handle("PATCH /api/v1/cameras/{id}", accessAdmin, s.handleUpdateCamera)
	s.handle("DELETE /api/v1/cameras/{id}", accessAdmin, s.handleDeleteCamera)

	// Streams & snapshots.
	s.handle("GET /api/v1/cameras/{id}/streams/{variant}/codecs", accessAny, s.handleStreamCodecs)
	s.handleMedia("GET /api/v1/cameras/{id}/streams/{variant}/live.mp4", accessAny, s.handleLiveStream)
	s.handleMedia("GET /api/v1/cameras/{id}/snapshot.jpg", accessAny, s.handleSnapshot)

	// Camera controls.
	s.handle("POST /api/v1/cameras/{id}/control/ptz", accessAdmin, s.handleCameraPTZ)
	s.handle("GET /api/v1/cameras/{id}/control/presets", accessViewer, s.handleListPresets)
	s.handle("POST /api/v1/cameras/{id}/control/presets", accessAdmin, s.handlePresetAction)
	s.handle("POST /api/v1/cameras/{id}/control/privacy", accessAdmin, s.handleSetPrivacy)
	s.handle("POST /api/v1/cameras/{id}/control/led", accessAdmin, s.handleSetLED)
	s.handle("POST /api/v1/cameras/{id}/control/night-vision", accessAdmin, s.handleSetNightVision)
	s.handle("POST /api/v1/cameras/{id}/control/reboot", accessAdmin, s.handleReboot)

	// Recordings.
	s.handle("GET /api/v1/recordings", accessViewer, s.handleListRecordings)
	s.handle("GET /api/v1/recordings/{id}", accessViewer, s.handleGetRecording)
	s.handleMedia("GET /api/v1/recordings/{id}/stream", accessViewer, s.handleStreamRecording)
	s.handle("DELETE /api/v1/recordings/{id}", accessAdmin, s.handleDeleteRecording)

	// Events.
	s.handle("GET /api/v1/events", accessViewer, s.handleListEvents)
	s.handleMedia("GET /api/v1/events/{id}/snapshot.jpg", accessViewer, s.handleEventSnapshot)
	s.handle("POST /api/v1/cameras/{id}/events", accessAdminOrRelay, s.handleCreateCameraEvent)
	s.handle("DELETE /api/v1/events/{id}", accessAdmin, s.handleDeleteEvent)

	// Users, API keys, and audit logs.
	s.handle("GET /api/v1/users", accessAdmin, s.handleListUsers)
	s.handle("POST /api/v1/users", accessAdmin, s.handleCreateUser)
	s.handle("PATCH /api/v1/users/{id}", accessAdmin, s.handleUpdateUser)
	s.handle("DELETE /api/v1/users/{id}", accessAdmin, s.handleDeleteUser)

	s.handle("GET /api/v1/keys", accessAdmin, s.handleListAPIKeys)
	s.handle("POST /api/v1/keys", accessAdmin, s.handleCreateAPIKey)
	s.handle("DELETE /api/v1/keys/{id}", accessAdmin, s.handleDeleteAPIKey)

	s.handle("GET /api/v1/logs", accessAdmin, s.handleListLogs)

	// Remote backup targets & queue control (admin only).
	s.handle("GET /api/v1/backup/targets", accessAdmin, s.handleListBackupTargets)
	s.handle("POST /api/v1/backup/targets", accessAdmin, s.handleCreateBackupTarget)
	s.handle("PATCH /api/v1/backup/targets/{id}", accessAdmin, s.handleUpdateBackupTarget)
	s.handle("DELETE /api/v1/backup/targets/{id}", accessAdmin, s.handleDeleteBackupTarget)
	s.handle("POST /api/v1/backup/targets/{id}/test", accessAdmin, s.handleTestBackupTarget)
	s.handle("POST /api/v1/backup/retry", accessAdmin, s.handleRetryBackupJobs)

	// Unknown /api/ routes return 404 JSON envelope; everything else serves the SPA.
	m.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such API route")
	})
	m.Handle("/", spaHandler())
}

func (s *Server) handle(pattern string, level access, h handlerFunc) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		id, err := s.authenticate(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		if !roleAllowed(level, id.principal.Role) {
			writeErr(w, forbidden("insufficient permissions for this operation"))
			return
		}
		if err := h(w, r, id); err != nil {
			writeErr(w, err)
		}
	})
}

func (s *Server) handleMedia(pattern string, level access, h func(w http.ResponseWriter, r *http.Request) error) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := s.authenticateMedia(r, level); err != nil {
			if shouldChallengeBasicAuth(r, err) {
				w.Header().Set("WWW-Authenticate", `Basic realm="Owl"`)
			}
			writeErr(w, err)
			return
		}
		if err := h(w, r); err != nil {
			writeErr(w, err)
		}
	})
}

func shouldChallengeBasicAuth(r *http.Request, err error) bool {
	apiErr, ok := errors.AsType[*apiError](err)
	if !ok || apiErr.status != http.StatusUnauthorized {
		return false
	}
	if r.URL.Path == "/api/v1/updates" || r.Header.Get("X-Requested-With") != "" {
		return false
	}
	if sessionCookieToken(r) != "" {
		return false
	}
	q := r.URL.Query()
	return strings.TrimSpace(q.Get("token")) == "" && strings.TrimSpace(q.Get("api_key")) == ""
}

func roleAllowed(level access, role string) bool {
	switch level {
	case accessAny:
		return role == store.RoleAdmin || role == store.RoleViewer || role == store.RoleRelay
	case accessViewer:
		return role == store.RoleAdmin || role == store.RoleViewer
	case accessAdmin:
		return role == store.RoleAdmin
	case accessAdminOrRelay:
		return role == store.RoleAdmin || role == store.RoleRelay
	default:
		return false
	}
}

func (s *Server) authenticate(r *http.Request) (authIdentity, error) {
	ctx := r.Context()
	var firstErr error

	// 1. Authorization: Bearer <tok>
	if tok := bearerToken(r); tok != "" {
		id, err := s.authByBearer(ctx, tok)
		if err == nil {
			return id, nil
		}
		firstErr = err
	}

	// 2. Authorization: Basic <base64> (API key in password/username, or local user credentials)
	if user, pass, ok := r.BasicAuth(); ok {
		id, err := s.authByBasic(r, user, pass)
		if err == nil {
			return id, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}

	// 3. X-API-Key: <key>
	if apiKey := strings.TrimSpace(r.Header.Get("X-API-Key")); apiKey != "" {
		id, err := s.authByAPIKey(ctx, apiKey)
		if err == nil {
			return id, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}

	// 4. Cookie: owl_session (also acts as fallback when a stale browser Authorization header fails)
	if tok := sessionCookieToken(r); tok != "" {
		id, err := s.authBySession(ctx, tok)
		if err == nil {
			return id, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}

	if firstErr != nil {
		return authIdentity{}, firstErr
	}
	return authIdentity{}, unauthorized("missing authentication credentials")
}

func (s *Server) authByBasic(r *http.Request, user, pass string) (authIdentity, error) {
	ctx := r.Context()
	trimmedUser := strings.TrimSpace(user)
	trimmedPass := strings.TrimSpace(pass)

	if store.IsAPIKeyToken(trimmedPass) {
		return s.authByAPIKey(ctx, trimmedPass)
	}
	if pass == "" && store.IsAPIKeyToken(trimmedUser) {
		return s.authByAPIKey(ctx, trimmedUser)
	}
	if trimmedUser == "" || pass == "" {
		return authIdentity{}, unauthorized("invalid basic authentication credentials")
	}

	lim := s.loginLimiterFor(r)
	if lim != nil && lim.Tokens() < 1 {
		return authIdentity{}, tooManyRequests("too many login attempts; please try again later")
	}
	acct, err := s.store.GetUserByUsername(ctx, trimmedUser)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			if lim != nil {
				lim.Allow()
			}
			return authIdentity{}, unauthorized("invalid username or password")
		}
		return authIdentity{}, err
	}
	if acct.AuthProvider != store.ProviderLocal || !auth.VerifyPassword(pass, acct.PasswordHash) {
		if lim != nil {
			lim.Allow()
		}
		return authIdentity{}, unauthorized("invalid username or password")
	}
	if acct.Disabled {
		return authIdentity{}, unauthorized("account is disabled")
	}
	return authIdentity{principal: principalFromUser(acct)}, nil
}

func bearerToken(r *http.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if scheme, tok, ok := strings.Cut(authHeader, " "); ok && strings.EqualFold(scheme, "Bearer") {
		return strings.TrimSpace(tok)
	}
	return ""
}

func sessionCookieToken(r *http.Request) string {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func (s *Server) authByBearer(ctx context.Context, tok string) (authIdentity, error) {
	if store.IsAPIKeyToken(tok) {
		return s.authByAPIKey(ctx, tok)
	}
	return s.authBySession(ctx, tok)
}

func (s *Server) authenticateMedia(r *http.Request, level access) error {
	var tokenErr error
	var scopeForbidden bool
	q := r.URL.Query()
	qTok := strings.TrimSpace(q.Get("token"))
	if qTok == "" {
		qTok = strings.TrimSpace(q.Get("api_key"))
	}
	if qTok != "" {
		if store.IsAPIKeyToken(qTok) {
			id, err := s.authByAPIKey(r.Context(), qTok)
			if err == nil {
				if !roleAllowed(level, id.principal.Role) {
					return forbidden("insufficient permissions for media access")
				}
				return nil
			}
			tokenErr = err
		} else {
			_, err := s.tokens.Verify(qTok, "media")
			if err == nil {
				return nil
			}
			_, liveErr := s.tokens.Verify(qTok, "media:live")
			if liveErr == nil {
				if level == accessAny {
					return nil
				}
				scopeForbidden = true
			} else {
				tokenErr = err
			}
		}
	}
	id, err := s.authenticate(r)
	if err == nil {
		if !roleAllowed(level, id.principal.Role) {
			return forbidden("insufficient permissions for media access")
		}
		return nil
	}
	if scopeForbidden {
		return forbidden("stream token lacks permission for this media resource")
	}
	if tokenErr != nil {
		return tokenErr
	}
	return err
}

func (s *Server) authByAPIKey(ctx context.Context, raw string) (authIdentity, error) {
	key, err := s.store.AuthenticateAPIKey(ctx, raw)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrInvalid) {
			return authIdentity{}, unauthorized("invalid API key")
		}
		return authIdentity{}, err
	}
	return authIdentity{
		principal: AuthPrincipal{
			Kind:         "api_key",
			ID:           key.ID,
			Username:     key.Name,
			DisplayName:  key.Name,
			Role:         key.Role,
			AuthProvider: "api_key",
		},
	}, nil
}

func (s *Server) authBySession(ctx context.Context, raw string) (authIdentity, error) {
	user, _, err := s.store.AuthenticateSession(ctx, raw)
	if err != nil {
		if errors.Is(err, store.ErrUnauthorized) || errors.Is(err, store.ErrNotFound) {
			return authIdentity{}, unauthorized("invalid or expired session")
		}
		return authIdentity{}, err
	}
	return authIdentity{
		principal:    principalFromUser(user),
		sessionToken: raw,
	}, nil
}

func principalFromUser(u store.User) AuthPrincipal {
	return AuthPrincipal{
		Kind:         "user",
		ID:           u.ID,
		Username:     u.Username,
		DisplayName:  u.DisplayName,
		Role:         u.Role,
		AuthProvider: u.AuthProvider,
	}
}

func (s *Server) auditLog(ctx context.Context, actor AuthPrincipal, action, targetType, targetID, status, detail string) {
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.store.AppendLog(logCtx, store.OperationLog{
		ActorID:    actor.ID,
		ActorName:  actor.Username,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Status:     status,
		Detail:     detail,
	}); err != nil {
		s.logger.Debug("append audit log failed", "action", action, "error", err)
		return
	}
	s.NotifyUpdate(TopicLogs)
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}
