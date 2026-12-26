package api_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/api"
	"github.com/ghoti-cat/owl/internal/auth"
	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/media"
	"github.com/ghoti-cat/owl/internal/protocol/onvif"
	"github.com/ghoti-cat/owl/internal/store"
)

type testEnv struct {
	t          *testing.T
	dir        string
	cfg        config.Config
	store      *store.Store
	hub        *media.Hub
	server     *api.Server
	httpServer *httptest.Server
	adminUser  store.User
	adminToken string
}

func newTestEnv(t *testing.T, mutateCfg func(*config.Config), opts api.Options) *testEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Server.ListenAddr = "127.0.0.1:0"
	cfg.Server.RTSPRelayEnabled = true
	cfg.Server.RTSPListenAddr = "127.0.0.1:0"
	cfg.Storage.DatabasePath = filepath.Join(dir, "owl.db")
	cfg.Storage.RecordingsDir = filepath.Join(dir, "recordings")
	cfg.Storage.SnapshotsDir = filepath.Join(dir, "snapshots")
	cfg.Auth.BootstrapAdminUsername = "admin"
	cfg.Auth.BootstrapAdminPassword = "AdminPassword123!"
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}
	if err := os.MkdirAll(cfg.Storage.RecordingsDir, 0o750); err != nil {
		t.Fatalf("mkdir recordings: %v", err)
	}
	if err := os.MkdirAll(cfg.Storage.SnapshotsDir, 0o750); err != nil {
		t.Fatalf("mkdir snapshots: %v", err)
	}

	ctx := context.Background()
	st, err := store.Open(ctx, cfg.Storage.DatabasePath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	adminUser, _, err := st.EnsureBootstrapAdmin(ctx, cfg.Auth.BootstrapAdminUsername, cfg.Auth.BootstrapAdminPassword, auth.HashPassword)
	if err != nil {
		t.Fatalf("bootstrap admin: %v", err)
	}
	_, adminTok, err := st.CreateSession(ctx, adminUser.ID, cfg.Auth.SessionTTL())
	if err != nil {
		t.Fatalf("create admin session: %v", err)
	}

	var srvPtr atomic.Pointer[api.Server]
	catalog := api.NewStoreCatalog(st, opts.BackupManager, func() {
		if s := srvPtr.Load(); s != nil {
			s.NotifyUpdate(api.TopicRecordings, api.TopicStorage, api.TopicOverview)
		}
	})
	catalog.SetOnStarted(func() {
		if s := srvPtr.Load(); s != nil {
			s.NotifyUpdate(api.TopicRecordings, api.TopicStorage, api.TopicOverview)
		}
	})
	hub, err := media.NewHub(catalog, media.HubOptions{
		RecordingsDir:     cfg.Storage.RecordingsDir,
		SegmentDuration:   cfg.Storage.SegmentDuration(),
		RTSPRelayEnabled:  cfg.Server.RTSPRelayEnabled,
		RTSPListenAddr:    cfg.Server.RTSPListenAddr,
		SnapshotCacheTTL:  50 * time.Millisecond,
		ReconnectMaxDelay: time.Second,
		WatchIdleTimeout:  2 * time.Second,
		OnStateChange: func(cameraID string) {
			if s := srvPtr.Load(); s != nil {
				s.NotifyCameraStateChange(cameraID)
			}
		},
	})
	if err != nil {
		t.Fatalf("new hub: %v", err)
	}
	hubCtx, cancelHub := context.WithCancel(context.Background())
	if err := hub.Start(hubCtx); err != nil {
		t.Fatalf("start hub: %v", err)
	}

	srv := api.New(st, hub, cfg, opts)
	srvPtr.Store(srv)
	ts := httptest.NewServer(srv.Handler())

	t.Cleanup(func() {
		srv.Close()
		ts.Close()
		cancelHub()
		_ = hub.Close()
		_ = st.Close()
	})

	return &testEnv{
		t:          t,
		dir:        dir,
		cfg:        cfg,
		store:      st,
		hub:        hub,
		server:     srv,
		httpServer: ts,
		adminUser:  adminUser,
		adminToken: adminTok,
	}
}

type testResp struct {
	StatusCode int
	Header     http.Header
	cookies    []*http.Cookie
	Body       io.ReadCloser
}

func (r *testResp) Cookies() []*http.Cookie { return r.cookies }

func (e *testEnv) doJSON(method, path string, body any, headers map[string]string) *testResp {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, e.httpServer.URL+path, reader)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatalf("http %s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read %s %s body: %v", method, path, err)
	}
	return &testResp{
		StatusCode: resp.StatusCode,
		Header:     resp.Header,
		cookies:    resp.Cookies(),
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func (e *testEnv) adminHeaders() map[string]string {
	return map[string]string{"Authorization": "Bearer " + e.adminToken}
}

func decodeBody[T any](t *testing.T, resp *testResp) T {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var out T
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode json (%s): %v", string(data), err)
	}
	return out
}

func assertErrorCode(t *testing.T, resp *testResp, wantStatus int, wantCode string) {
	t.Helper()
	if resp.StatusCode != wantStatus {
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		t.Fatalf("status = %d, want %d (body: %s)", resp.StatusCode, wantStatus, string(body))
	}
	env := decodeBody[struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}](t, resp)
	if env.Error.Code != wantCode {
		t.Fatalf("error.code = %q, want %q (message: %s)", env.Error.Code, wantCode, env.Error.Message)
	}
}

func TestHealthzUnknownAPIAndSPA(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	resp := env.doJSON(http.MethodGet, "/api/v1/healthz", nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d", resp.StatusCode)
	}
	body := decodeBody[map[string]string](t, resp)
	if body["status"] != "ok" {
		t.Fatalf("healthz status = %q", body["status"])
	}

	resp = env.doJSON(http.MethodGet, "/api/v1/nonexistent", nil, nil)
	assertErrorCode(t, resp, http.StatusNotFound, "not_found")

	resp = env.doJSON(http.MethodGet, "/", nil, nil)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("spa root status = %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("spa content-type = %q, want text/html", ct)
	}
}

func TestAuthLoginCookieAPIKeyLogout(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	// Providers.
	provResp := env.doJSON(http.MethodGet, "/api/v1/auth/providers", nil, nil)
	defer func() { _ = provResp.Body.Close() }()
	if provResp.StatusCode != http.StatusOK {
		t.Fatalf("providers status = %d", provResp.StatusCode)
	}
	prov := decodeBody[struct {
		LocalEnabled bool `json:"local_enabled"`
		OAuth2       struct {
			Enabled  bool   `json:"enabled"`
			LoginURL string `json:"login_url"`
		} `json:"oauth2"`
	}](t, provResp)
	if !prov.LocalEnabled || prov.OAuth2.Enabled || prov.OAuth2.LoginURL != "/api/v1/auth/oauth2/start" {
		t.Fatalf("unexpected providers: %+v", prov)
	}

	// Bad password -> 401.
	badResp := env.doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "WrongPassword!",
	}, nil)
	defer func() { _ = badResp.Body.Close() }()
	assertErrorCode(t, badResp, http.StatusUnauthorized, "unauthorized")

	// Valid login sets HttpOnly SameSite=Lax Secure cookie when X-Forwarded-Proto=https.
	loginHTTPResp := env.doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "admin",
		"password": "AdminPassword123!",
	}, map[string]string{"X-Forwarded-Proto": "https"})
	defer func() { _ = loginHTTPResp.Body.Close() }()
	if loginHTTPResp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", loginHTTPResp.StatusCode)
	}
	var sessCookie *http.Cookie
	for _, c := range loginHTTPResp.Cookies() {
		if c.Name == "owl_session" {
			sessCookie = c
		}
	}
	if sessCookie == nil || !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected owl_session cookie: %+v", sessCookie)
	}
	loginRes := decodeBody[struct {
		Token     string            `json:"token"`
		ExpiresAt time.Time         `json:"expires_at"`
		Principal api.AuthPrincipal `json:"principal"`
	}](t, loginHTTPResp)
	if !strings.HasPrefix(loginRes.Token, "owl_sess_") || loginRes.Principal.Role != store.RoleAdmin {
		t.Fatalf("unexpected login response: %+v", loginRes)
	}

	// Auth via Cookie.
	meResp := env.doJSON(http.MethodGet, "/api/v1/auth/me", nil, map[string]string{
		"Cookie": "owl_session=" + sessCookie.Value,
	})
	defer func() { _ = meResp.Body.Close() }()
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("me via cookie status = %d", meResp.StatusCode)
	}
	me := decodeBody[api.AuthPrincipal](t, meResp)
	if me.ID != env.adminUser.ID || me.Kind != "user" {
		t.Fatalf("unexpected /auth/me: %+v", me)
	}

	// Auth via API key (both Bearer owl_ and X-API-Key).
	_, rawKey, err := env.store.CreateAPIKey(context.Background(), "ci-key", store.RoleAdmin)
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}
	for _, hdr := range []map[string]string{
		{"Authorization": "Bearer " + rawKey},
		{"X-API-Key": rawKey},
	} {
		keyResp := env.doJSON(http.MethodGet, "/api/v1/auth/me", nil, hdr)
		if keyResp.StatusCode != http.StatusOK {
			_ = keyResp.Body.Close()
			t.Fatalf("me via api key status = %d", keyResp.StatusCode)
		}
		keyMe := decodeBody[api.AuthPrincipal](t, keyResp)
		if keyMe.Kind != "api_key" || keyMe.AuthProvider != "api_key" {
			t.Fatalf("unexpected api key principal: %+v", keyMe)
		}
	}

	// Logout revokes session and clears cookie.
	logoutResp := env.doJSON(http.MethodPost, "/api/v1/auth/logout", nil, map[string]string{
		"Authorization": "Bearer " + loginRes.Token,
	})
	_ = logoutResp.Body.Close()
	if logoutResp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout status = %d", logoutResp.StatusCode)
	}

	// Reusing revoked session fails with 401.
	revokedResp := env.doJSON(http.MethodGet, "/api/v1/auth/me", nil, map[string]string{
		"Authorization": "Bearer " + loginRes.Token,
	})
	defer func() { _ = revokedResp.Body.Close() }()
	assertErrorCode(t, revokedResp, http.StatusUnauthorized, "unauthorized")
}

func TestOAuth2PKCEFlow(t *testing.T) {
	var lastChallenge string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			verifier := r.FormValue("code_verifier")
			sum := sha256.Sum256([]byte(verifier))
			gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
			if lastChallenge != "" && gotChallenge != lastChallenge {
				http.Error(w, "pkce mismatch", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"mock-access-tok","token_type":"Bearer"}`))
		case "/userinfo":
			if r.Header.Get("Authorization") != "Bearer mock-access-tok" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sub":"oidc-sub-42","email":"ops@example.com","preferred_username":"opsuser","name":"Ops Admin"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()

	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Auth.OAuth2 = config.OAuth2Config{
			Enabled:      true,
			ProviderName: "MockIDP",
			ClientID:     "owl-client",
			ClientSecret: "owl-secret",
			AuthURL:      provider.URL + "/authorize",
			TokenURL:     provider.URL + "/token",
			UserInfoURL:  provider.URL + "/userinfo",
			RedirectURL:  "http://127.0.0.1/api/v1/auth/oauth2/callback",
			DefaultRole:  store.RoleViewer,
			AdminEmails:  []string{"ops@example.com"},
		}
	}, api.Options{})

	// 1. Start OAuth2 flow -> 302 to provider with state & S256 challenge.
	resp := env.doJSON(http.MethodGet, "/api/v1/auth/oauth2/start", nil, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("oauth2 start status = %d", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse location: %v", err)
	}
	state := loc.Query().Get("state")
	lastChallenge = loc.Query().Get("code_challenge")
	if state == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("missing state/pkce in redirect: %s", loc.String())
	}

	// 2. Callback exchanges code, upserts admin OAuth2 user, sets session cookie, redirects to /.
	resp = env.doJSON(http.MethodGet, "/api/v1/auth/oauth2/callback?state="+url.QueryEscape(state)+"&code=auth-code-1", nil, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/" {
		t.Fatalf("oauth2 callback status=%d location=%q", resp.StatusCode, resp.Header.Get("Location"))
	}
	var cookieVal string
	for _, c := range resp.Cookies() {
		if c.Name == "owl_session" {
			cookieVal = c.Value
		}
	}
	if cookieVal == "" {
		t.Fatal("expected owl_session cookie from oauth2 callback")
	}

	// 3. Session cookie authenticates as the OAuth2 admin user.
	resp = env.doJSON(http.MethodGet, "/api/v1/auth/me", nil, map[string]string{
		"Cookie": "owl_session=" + cookieVal,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("oauth2 /auth/me status = %d", resp.StatusCode)
	}
	me := decodeBody[api.AuthPrincipal](t, resp)
	if me.AuthProvider != store.ProviderOAuth2 || me.Role != store.RoleAdmin || me.Username != "opsuser" {
		t.Fatalf("unexpected oauth2 principal: %+v", me)
	}

	// 4. Reusing state fails with 400.
	resp = env.doJSON(http.MethodGet, "/api/v1/auth/oauth2/callback?state="+url.QueryEscape(state)+"&code=auth-code-2", nil, nil)
	assertErrorCode(t, resp, http.StatusBadRequest, "invalid_oauth2_state")
}

func TestRBACViewerAndRelay(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	ctx := context.Background()

	// Create viewer user + session.
	pwHash, err := auth.HashPassword("ViewerPass123!")
	if err != nil {
		t.Fatalf("hash pw: %v", err)
	}
	viewer, err := env.store.CreateUser(ctx, store.CreateUserInput{
		Username:     "viewer1",
		Role:         store.RoleViewer,
		AuthProvider: store.ProviderLocal,
		PasswordHash: pwHash,
	})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	_, viewerTok, err := env.store.CreateSession(ctx, viewer.ID, time.Hour)
	if err != nil {
		t.Fatalf("viewer session: %v", err)
	}
	viewerHdr := map[string]string{"Authorization": "Bearer " + viewerTok}

	// Create relay API key.
	_, relayKey, err := env.store.CreateAPIKey(ctx, "relay-detector", store.RoleRelay)
	if err != nil {
		t.Fatalf("create relay key: %v", err)
	}
	relayHdr := map[string]string{"X-API-Key": relayKey}

	// Create one mock camera as admin.
	cam, err := env.store.CreateCamera(ctx, store.CameraInput{
		Name:          "Lobby",
		Protocol:      store.ProtocolRTSP,
		Mode:          store.ModeEvent,
		MainStreamURL: "mock://lobby",
	})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}
	_ = env.server.SyncAllCameras(ctx)

	// Viewer allowed routes.
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/overview", "/api/v1/cameras", "/api/v1/cameras/" + cam.ID, "/api/v1/recordings", "/api/v1/events"} {
		resp := env.doJSON(http.MethodGet, path, nil, viewerHdr)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("viewer GET %s = %d, want 200", path, resp.StatusCode)
		}
	}
	// Viewer forbidden routes.
	viewerForbidden := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/cameras", map[string]any{"name": "X", "protocol": "rtsp", "mode": "watch_only", "main_stream_url": "mock://x"}},
		{http.MethodPatch, "/api/v1/cameras/" + cam.ID, map[string]any{"name": "X"}},
		{http.MethodDelete, "/api/v1/cameras/" + cam.ID, nil},
		{http.MethodPost, "/api/v1/cameras/discover", map[string]any{}},
		{http.MethodPost, "/api/v1/cameras/probe", map[string]any{"protocol": "rtsp", "main_stream_url": "mock://x"}},
		{http.MethodPost, "/api/v1/cameras/" + cam.ID + "/control/ptz", map[string]any{"action": "stop"}},
		{http.MethodPost, "/api/v1/cameras/" + cam.ID + "/control/presets", map[string]any{"action": "goto", "preset_id": "1"}},
		{http.MethodPost, "/api/v1/cameras/" + cam.ID + "/events", map[string]any{"type": "motion"}},
		{http.MethodPost, "/api/v1/system/storage/prune", nil},
		{http.MethodGet, "/api/v1/users", nil},
		{http.MethodGet, "/api/v1/keys", nil},
		{http.MethodGet, "/api/v1/logs", nil},
	}
	for _, tc := range viewerForbidden {
		resp := env.doJSON(tc.method, tc.path, tc.body, viewerHdr)
		assertErrorCode(t, resp, http.StatusForbidden, "forbidden")
	}

	// Relay allowed routes (including external detector webhook POST /cameras/{id}/events!).
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/cameras", "/api/v1/cameras/" + cam.ID} {
		resp := env.doJSON(http.MethodGet, path, nil, relayHdr)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("relay GET %s = %d, want 200", path, resp.StatusCode)
		}
	}
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":    "person",
		"summary": "Person detected at lobby",
	}, relayHdr)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("relay POST event = %d, want 201", resp.StatusCode)
	}
	ev := decodeBody[map[string]any](t, resp)
	if ev["source"] != store.EventSourceWebhook || ev["type"] != "person" {
		t.Fatalf("unexpected webhook event: %+v", ev)
	}

	// Relay forbidden on admin/viewer-only routes.
	for _, path := range []string{"/api/v1/overview", "/api/v1/recordings", "/api/v1/events", "/api/v1/users"} {
		resp := env.doJSON(http.MethodGet, path, nil, relayHdr)
		assertErrorCode(t, resp, http.StatusForbidden, "forbidden")
	}

	// Relay stream token is scoped to live media only ("media:live"): allowed on live/snapshot, 403 on historical recordings & event snapshots.
	recPath := filepath.Join(env.cfg.Storage.RecordingsDir, "rbac-hist.mp4")
	if err := os.WriteFile(recPath, []byte("ftypdata"), 0o640); err != nil {
		t.Fatalf("write rec: %v", err)
	}
	histRec, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID: cam.ID, Path: recPath, Status: store.RecordingCompleted, SizeBytes: 8,
	})
	if err != nil {
		t.Fatalf("create hist recording: %v", err)
	}
	snapPath := filepath.Join(env.cfg.Storage.SnapshotsDir, "rbac-ev.jpg")
	if err := os.WriteFile(snapPath, []byte{0xFF, 0xD8, 0xFF, 0xD9}, 0o640); err != nil {
		t.Fatalf("write ev snap: %v", err)
	}
	histEv, err := env.store.CreateEvent(ctx, store.Event{
		CameraID: cam.ID, Type: "motion", Source: store.EventSourceSystem, SnapshotPath: snapPath,
	})
	if err != nil {
		t.Fatalf("create hist event: %v", err)
	}

	// Relay API key directly rejected with 403 on historical recording stream and event snapshot.
	resp = env.doJSON(http.MethodGet, "/api/v1/recordings/"+histRec.ID+"/stream", nil, relayHdr)
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")
	resp = env.doJSON(http.MethodGet, "/api/v1/events/"+histEv.ID+"/snapshot.jpg", nil, relayHdr)
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")

	// Relay stream token works on live snapshot, rejected with 403 on historical recording stream and event snapshot.
	tokResp := env.doJSON(http.MethodPost, "/api/v1/auth/stream-token", nil, relayHdr)
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("relay stream-token status = %d", tokResp.StatusCode)
	}
	relayTok := decodeBody[struct {
		Token string `json:"token"`
	}](t, tokResp).Token

	resp = env.doJSON(http.MethodGet, "/api/v1/cameras/"+cam.ID+"/snapshot.jpg?token="+url.QueryEscape(relayTok), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("relay stream token on live snapshot status = %d, want 200", resp.StatusCode)
	}
	resp = env.doJSON(http.MethodGet, "/api/v1/recordings/"+histRec.ID+"/stream?token="+url.QueryEscape(relayTok), nil, nil)
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")
	resp = env.doJSON(http.MethodGet, "/api/v1/events/"+histEv.ID+"/snapshot.jpg?token="+url.QueryEscape(relayTok), nil, nil)
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")

	// Viewer stream token is allowed on both historical recording stream and event snapshot.
	vTokResp := env.doJSON(http.MethodPost, "/api/v1/auth/stream-token", nil, viewerHdr)
	viewerStreamTok := decodeBody[struct {
		Token string `json:"token"`
	}](t, vTokResp).Token
	resp = env.doJSON(http.MethodGet, "/api/v1/recordings/"+histRec.ID+"/stream?token="+url.QueryEscape(viewerStreamTok), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer recording stream status = %d, want 200", resp.StatusCode)
	}
	resp = env.doJSON(http.MethodGet, "/api/v1/events/"+histEv.ID+"/snapshot.jpg?token="+url.QueryEscape(viewerStreamTok), nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer event snapshot status = %d, want 200", resp.StatusCode)
	}
}

func TestCamerasDefaultsRedactionAndMaskedURLPreservation(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	// 1. Tapo smart defaults.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":          "Driveway Tapo",
		"protocol":      "tapo",
		"mode":          "watch_only",
		"host":          "192.0.2.10",
		"username":      "camuser",
		"password":      "rtspSecret1!",
		"tapo_password": "cloudSecret2!",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tapo camera status = %d", resp.StatusCode)
	}
	tapoCam := decodeBody[map[string]any](t, resp)
	if tapoCam["onvif_port"] != float64(2020) || tapoCam["tapo_port"] != float64(443) {
		t.Fatalf("unexpected tapo default ports: onvif=%v tapo=%v", tapoCam["onvif_port"], tapoCam["tapo_port"])
	}
	if tapoCam["main_stream_url"] != "rtsp://192.0.2.10:554/stream1" || tapoCam["sub_stream_url"] != "rtsp://192.0.2.10:554/stream2" {
		t.Fatalf("unexpected tapo default urls: main=%v sub=%v", tapoCam["main_stream_url"], tapoCam["sub_stream_url"])
	}
	if tapoCam["has_password"] != true || tapoCam["has_tapo_password"] != true {
		t.Fatalf("expected has_password & has_tapo_password true")
	}
	relayURLs, _ := tapoCam["relay_urls"].(map[string]any)
	if !strings.Contains(fmt.Sprint(relayURLs["rtsp_main"]), "rtsp://api:<API_KEY>@") ||
		!strings.Contains(fmt.Sprint(relayURLs["rtsp_main"]), "/driveway-tapo/main") ||
		!strings.Contains(fmt.Sprint(relayURLs["snapshot"]), "/api/v1/cameras/driveway-tapo/snapshot.jpg") {
		t.Fatalf("unexpected relay_urls: %+v", relayURLs)
	}

	// 2. Embedded RTSP password redaction & preservation on PATCH.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Gate RTSP",
		"protocol":        "rtsp",
		"mode":            "watch_only",
		"main_stream_url": "rtsp://camuser:supersecret@192.0.2.20:554/stream1",
		"sub_stream_url":  "rtsp://camuser:subsecret@192.0.2.20:554/stream2",
		"password":        "camPass99",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rtsp camera status = %d", resp.StatusCode)
	}
	rawBody, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if strings.Contains(string(rawBody), "supersecret") || strings.Contains(string(rawBody), "subsecret") || strings.Contains(string(rawBody), "camPass99") {
		t.Fatalf("camera response leaked secret: %s", string(rawBody))
	}
	var rtspCam map[string]any
	if err := json.Unmarshal(rawBody, &rtspCam); err != nil {
		t.Fatalf("unmarshal camera: %v", err)
	}
	camID := rtspCam["id"].(string)
	maskedMain := rtspCam["main_stream_url"].(string)
	if !strings.Contains(maskedMain, ":xxxxx@") {
		t.Fatalf("expected redacted main_stream_url, got %q", maskedMain)
	}

	// UI round-trips redacted URL and empty password while renaming camera.
	resp = env.doJSON(http.MethodPatch, "/api/v1/cameras/"+camID, map[string]any{
		"name":            "Gate RTSP Renamed",
		"main_stream_url": maskedMain,
		"sub_stream_url":  "rtsp://camuser:xxxxx@192.0.2.20:554/stream3",
		"password":        "",
	}, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch camera status = %d", resp.StatusCode)
	}

	stored, err := env.store.GetCamera(context.Background(), camID)
	if err != nil {
		t.Fatalf("get camera from store: %v", err)
	}
	if stored.MainStreamURL != "rtsp://camuser:supersecret@192.0.2.20:554/stream1" {
		t.Fatalf("main_stream_url lost secret on PATCH: %q", stored.MainStreamURL)
	}
	if stored.SubStreamURL != "rtsp://camuser:subsecret@192.0.2.20:554/stream3" {
		t.Fatalf("sub_stream_url failed to preserve secret on path change: %q", stored.SubStreamURL)
	}
	if stored.Password != "camPass99" {
		t.Fatalf("password lost on empty PATCH: %q", stored.Password)
	}

	// Changing host/scheme/username with ":xxxxx@" MUST NOT inherit the stored password!
	resp = env.doJSON(http.MethodPatch, "/api/v1/cameras/"+camID, map[string]any{
		"main_stream_url": "rtsp://camuser:xxxxx@192.0.2.99:554/leak",
		"sub_stream_url":  "rtsp://otheruser:xxxxx@192.0.2.20:554/stream3",
	}, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("patch host change status = %d", resp.StatusCode)
	}
	storedAfterHostChange, err := env.store.GetCamera(context.Background(), camID)
	if err != nil {
		t.Fatalf("get camera after host change: %v", err)
	}
	if strings.Contains(storedAfterHostChange.MainStreamURL, "supersecret") {
		t.Fatalf("main_stream_url leaked old password across host change: %q", storedAfterHostChange.MainStreamURL)
	}
	if strings.Contains(storedAfterHostChange.SubStreamURL, "subsecret") {
		t.Fatalf("sub_stream_url leaked old password across username change: %q", storedAfterHostChange.SubStreamURL)
	}

	// 3. Delete with delete_recordings=true removes files from disk.
	segFile := filepath.Join(env.cfg.Storage.RecordingsDir, "seg-del.mp4")
	if err := os.WriteFile(segFile, []byte("ftyp-test"), 0o640); err != nil {
		t.Fatalf("write seg: %v", err)
	}
	if _, err := env.store.CreateRecordingSegment(context.Background(), store.Recording{
		CameraID: camID,
		Path:     segFile,
		Status:   store.RecordingCompleted,
	}); err != nil {
		t.Fatalf("create recording: %v", err)
	}
	resp = env.doJSON(http.MethodDelete, "/api/v1/cameras/"+camID+"?delete_recordings=true", nil, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete camera status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(segFile); !os.IsNotExist(err) {
		t.Fatalf("expected recording file to be deleted on disk, stat err = %v", err)
	}
}

func TestDiscoverProbeAndTapoONVIFControls(t *testing.T) {
	// Mock ONVIF SOAP server.
	var onvifMu sync.Mutex
	var onvifActions []string
	var onvifServer *httptest.Server
	onvifServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")

		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><tds:GetCapabilitiesResponse xmlns:tds="http://www.onvif.org/ver10/device/wsdl"><tds:Capabilities><tt:Media xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/media</tt:XAddr></tt:Media><tt:PTZ xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/ptz</tt:XAddr></tt:PTZ><tt:Events xmlns:tt="http://www.onvif.org/ver10/schema"><tt:XAddr>%s/events</tt:XAddr></tt:Events></tds:Capabilities></tds:GetCapabilitiesResponse></s:Body></s:Envelope>`, onvifServer.URL, onvifServer.URL, onvifServer.URL)
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Manufacturer>TP-Link</Manufacturer><Model>C210</Model><FirmwareVersion>1.3.0</FirmwareVersion><SerialNumber>SN1234</SerialNumber></GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse><Profiles token="profile_1"><Name>Main</Name><VideoEncoderConfiguration><Encoding>H264</Encoding><Resolution><Width>1920</Width><Height>1080</Height></Resolution></VideoEncoderConfiguration></Profiles></GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetStreamUri"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStreamUriResponse><MediaUri><Uri>rtsp://192.0.2.50:554/stream1</Uri></MediaUri></GetStreamUriResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetSnapshotUri"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSnapshotUriResponse><MediaUri><Uri>http://192.0.2.50/snap.jpg</Uri></MediaUri></GetSnapshotUriResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "ContinuousMove"):
			onvifMu.Lock()
			onvifActions = append(onvifActions, "ContinuousMove")
			onvifMu.Unlock()
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><ContinuousMoveResponse/></s:Body></s:Envelope>`))
		case strings.Contains(body, "Stop"):
			onvifMu.Lock()
			onvifActions = append(onvifActions, "Stop")
			onvifMu.Unlock()
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><StopResponse/></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetPresets"):
			onvifMu.Lock()
			onvifActions = append(onvifActions, "GetPresets")
			onvifMu.Unlock()
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetPresetsResponse><Preset token="onvif_p1"><Name>Door</Name></Preset></GetPresetsResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GotoPreset"):
			onvifMu.Lock()
			onvifActions = append(onvifActions, "GotoPreset")
			onvifMu.Unlock()
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GotoPresetResponse/></s:Body></s:Envelope>`))
		case strings.Contains(body, "SetPreset"):
			onvifMu.Lock()
			onvifActions = append(onvifActions, "SetPreset")
			onvifMu.Unlock()
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><SetPresetResponse><PresetToken>onvif_p2</PresetToken></SetPresetResponse></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer onvifServer.Close()

	// Mock Tapo HTTPS server (supports toggling -40211 third-party disabled).
	var thirdPartyDisabled atomic.Bool
	var tapoLoginCalls atomic.Int32
	var tapoMethodsMu sync.Mutex
	var tapoMethods []string
	tapoServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")

		if r.URL.Path == "/" {
			tapoLoginCalls.Add(1)
			if thirdPartyDisabled.Load() {
				_, _ = w.Write([]byte(`{"error_code":-40211}`))
				return
			}
			// Return empty nonce on encrypt_type=3 challenge so client falls back to legacy stok login cleanly.
			params, _ := payload["params"].(map[string]any)
			if params["encrypt_type"] == "3" {
				_, _ = w.Write([]byte(`{"error_code":0,"result":{"data":{}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"error_code":0,"result":{"stok":"test-stok-token"}}`))
			return
		}

		params, _ := payload["params"].(map[string]any)
		reqs, _ := params["requests"].([]any)
		responses := make([]map[string]any, 0, len(reqs))
		for _, item := range reqs {
			reqMap, _ := item.(map[string]any)
			method, _ := reqMap["method"].(string)
			tapoMethodsMu.Lock()
			tapoMethods = append(tapoMethods, method)
			tapoMethodsMu.Unlock()

			switch method {
			case "getDeviceInfo":
				responses = append(responses, map[string]any{
					"method":     method,
					"error_code": 0,
					"result": map[string]any{
						"device_info": map[string]any{
							"basic_info": map[string]any{
								"device_model": "Tapo C210",
								"sw_version":   "1.3.10",
								"dev_id":       "DEV123",
							},
						},
					},
				})
			case "getLensMaskConfig":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"lens_mask": map[string]any{"lens_mask_info": map[string]any{"enabled": "off"}}},
				})
			case "getLedStatus":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"led": map[string]any{"config": map[string]any{"enabled": "on"}}},
				})
			case "getDayNightModeConfig":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"image": map[string]any{"common": map[string]any{"inf_type": "auto"}}},
				})
			case "getPresetConfig":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"preset": map[string]any{"preset": map[string]any{"id": []string{"1"}, "name": []string{"Entry"}}}},
				})
			default:
				responses = append(responses, map[string]any{"method": method, "error_code": 0, "result": map[string]any{}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": 0,
			"result":     map[string]any{"responses": responses},
		})
	}))
	defer tapoServer.Close()

	onvifURL, _ := url.Parse(onvifServer.URL)
	onvifPort, _ := strconv.Atoi(onvifURL.Port())
	tapoURL, _ := url.Parse(tapoServer.URL)
	tapoPort, _ := strconv.Atoi(tapoURL.Port())

	env := newTestEnv(t, nil, api.Options{
		ONVIFHTTPClient: onvifServer.Client(),
		TapoHTTPClient:  tapoServer.Client(),
		DiscoverFunc: func(_ context.Context, _ time.Duration) ([]onvif.DiscoveredDevice, error) {
			return []onvif.DiscoveredDevice{{
				Endpoint: onvifServer.URL + "/onvif/device_service",
				Host:     "127.0.0.1",
				Port:     onvifPort,
				Name:     "Tapo C210",
			}}, nil
		},
	})

	// 1. Discover.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras/discover", map[string]any{"timeout_ms": 1000}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discover status = %d", resp.StatusCode)
	}
	disc := decodeBody[struct {
		Devices []map[string]any `json:"devices"`
	}](t, resp)
	if len(disc.Devices) != 1 || disc.Devices[0]["name"] != "Tapo C210" {
		t.Fatalf("unexpected discover result: %+v", disc)
	}

	// 2. Probe Tapo (healthy).
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":      "tapo",
		"host":          "127.0.0.1",
		"onvif_port":    onvifPort,
		"tapo_port":     tapoPort,
		"username":      "camuser",
		"password":      "campass",
		"tapo_password": "cloudpass",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("probe tapo status = %d", resp.StatusCode)
	}
	probeRes := decodeBody[map[string]any](t, resp)
	caps := probeRes["capabilities"].(map[string]any)
	if caps["ptz"] != true || caps["privacy_mode"] != true || caps["led_control"] != true || caps["night_vision"] != true || caps["reboot"] != true {
		t.Fatalf("unexpected tapo probe capabilities: %+v", caps)
	}

	// 3. Probe Tapo with -40211 -> succeeds with warning instead of failing!
	thirdPartyDisabled.Store(true)
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":      "tapo",
		"host":          "127.0.0.1",
		"onvif_port":    onvifPort,
		"tapo_port":     tapoPort,
		"tapo_password": "cloudpass",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("probe tapo -40211 status = %d", resp.StatusCode)
	}
	probeWarn := decodeBody[struct {
		Warnings []string `json:"warnings"`
	}](t, resp)
	if len(probeWarn.Warnings) == 0 || !strings.Contains(probeWarn.Warnings[0], "Third-Party") {
		t.Fatalf("expected third-party warning, got %+v", probeWarn.Warnings)
	}
	thirdPartyDisabled.Store(false)

	// 4. Create Tapo camera & exercise native controls (and verify cached session reuse).
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":               "Living Room",
		"protocol":           "tapo",
		"mode":               "watch_only",
		"host":               "127.0.0.1",
		"onvif_port":         onvifPort,
		"tapo_port":          tapoPort,
		"main_stream_url":    "mock://living",
		"username":           "camuser",
		"password":           "campass",
		"tapo_password":      "cloudpass",
		"onvif_profile_main": "profile_1",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", resp.StatusCode)
	}
	camID := decodeBody[map[string]any](t, resp)["id"].(string)

	loginsBefore := tapoLoginCalls.Load()
	for _, call := range []struct {
		path string
		body any
	}{
		{"/control/ptz", map[string]any{"action": "move", "pan": 0.5, "tilt": -0.5}},
		{"/control/ptz", map[string]any{"action": "calibrate"}},
		{"/control/presets", map[string]any{"action": "goto", "preset_id": "1"}},
		{"/control/presets", map[string]any{"action": "set", "name": "Window"}},
		{"/control/led", map[string]any{"enabled": false}},
		{"/control/night-vision", map[string]any{"mode": "on"}},
		{"/control/privacy", map[string]any{"enabled": true}},
	} {
		resp = env.doJSON(http.MethodPost, "/api/v1/cameras/"+camID+call.path, call.body, env.adminHeaders())
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("POST %s status = %d", call.path, resp.StatusCode)
		}
	}
	// Cached Tapo client should have authenticated once (2 requests: challenge + legacy login), NOT 7 times!
	if delta := tapoLoginCalls.Load() - loginsBefore; delta > 2 {
		t.Fatalf("expected cached tapo client reuse (<=2 login roundtrips), got %d", delta)
	}
	// Privacy mode must sync to media.Hub immediately!
	if st := env.hub.Stats(camID); !st.PrivacyActive || st.State != "privacy" {
		t.Fatalf("expected hub privacy active, got %+v", st)
	}

	// List Tapo presets.
	resp = env.doJSON(http.MethodGet, "/api/v1/cameras/"+camID+"/control/presets", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list tapo presets status = %d", resp.StatusCode)
	}
	tapoPresets := decodeBody[struct {
		Presets []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"presets"`
	}](t, resp)
	if len(tapoPresets.Presets) != 1 || tapoPresets.Presets[0].Name != "Entry" {
		t.Fatalf("unexpected tapo presets: %+v", tapoPresets)
	}

	// Reboot succeeds and invalidates cached client.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/"+camID+"/control/reboot", map[string]any{}, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("reboot status = %d", resp.StatusCode)
	}

	// 5. When Tapo returns -40211, PTZ & Presets seamlessly fall back to ONVIF!
	thirdPartyDisabled.Store(true)
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/"+camID+"/control/ptz", map[string]any{
		"action": "move", "pan": 0.4, "tilt": 0.2,
	}, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("fallback ONVIF PTZ status = %d", resp.StatusCode)
	}
	resp = env.doJSON(http.MethodGet, "/api/v1/cameras/"+camID+"/control/presets", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("fallback ONVIF presets status = %d", resp.StatusCode)
	}
	onvifPresets := decodeBody[struct {
		Presets []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"presets"`
	}](t, resp)
	if len(onvifPresets.Presets) != 1 || onvifPresets.Presets[0].ID != "onvif_p1" {
		t.Fatalf("expected ONVIF fallback presets, got %+v", onvifPresets)
	}
	onvifMu.Lock()
	gotActions := append([]string(nil), onvifActions...)
	onvifMu.Unlock()
	if len(gotActions) < 2 {
		t.Fatalf("expected ONVIF fallback calls, got %+v", gotActions)
	}
}

func TestLiveStreamSnapshotRangeRecordingAndTokens(t *testing.T) {
	// Mock HTTP JPEG snapshot source.
	jpegBytes := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0xFF, 0xD9}
	snapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegBytes)
	}))
	defer snapSrv.Close()

	env := newTestEnv(t, nil, api.Options{})

	// Create mock camera with snapshot URL.
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Mock Live Cam",
		"protocol":        "rtsp",
		"mode":            "watch_only",
		"main_stream_url": "mock://live-cam",
		"snapshot_url":    snapSrv.URL + "/snap.jpg",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create mock camera status = %d", resp.StatusCode)
	}
	camID := decodeBody[map[string]any](t, resp)["id"].(string)

	// Issue short-lived HMAC stream token.
	resp = env.doJSON(http.MethodPost, "/api/v1/auth/stream-token", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream-token status = %d", resp.StatusCode)
	}
	tokRes := decodeBody[struct {
		Token string `json:"token"`
	}](t, resp)

	// 1. Codecs endpoint.
	resp = env.doJSON(http.MethodGet, "/api/v1/cameras/"+camID+"/streams/main/codecs", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("codecs status = %d", resp.StatusCode)
	}
	codecs := decodeBody[struct {
		MimeCodec  string `json:"mime_codec"`
		VideoCodec string `json:"video_codec"`
	}](t, resp)
	if !strings.HasPrefix(codecs.MimeCodec, "avc1.") || codecs.VideoCodec != "h264" {
		t.Fatalf("unexpected codecs: %+v", codecs)
	}

	// 2. Live fMP4 stream via ?token= (no header/cookie).
	streamCtx, cancelStream := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelStream()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet,
		env.httpServer.URL+"/api/v1/cameras/"+camID+"/streams/main/live.mp4?token="+url.QueryEscape(tokRes.Token), nil)
	if err != nil {
		t.Fatalf("new live req: %v", err)
	}
	liveResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("live.mp4 request: %v", err)
	}
	if liveResp.StatusCode != http.StatusOK || liveResp.Header.Get("Content-Type") != "video/mp4" || liveResp.Header.Get("X-Accel-Buffering") != "no" {
		_ = liveResp.Body.Close()
		t.Fatalf("unexpected live headers: status=%d ct=%q accel=%q", liveResp.StatusCode, liveResp.Header.Get("Content-Type"), liveResp.Header.Get("X-Accel-Buffering"))
	}
	buf := make([]byte, 512)
	n, err := io.ReadAtLeast(liveResp.Body, buf, 64)
	cancelStream()
	_ = liveResp.Body.Close()
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("read live.mp4: %v", err)
	}
	if !bytes.Contains(buf[:n], []byte("ftyp")) || !bytes.Contains(buf[:n], []byte("moov")) {
		t.Fatalf("live.mp4 missing ftyp/moov init boxes (read %d bytes)", n)
	}

	// Invalid ?token= rejected with 401.
	resp = env.doJSON(http.MethodGet, "/api/v1/cameras/"+camID+"/snapshot.jpg?token=invalid.sig", nil, nil)
	assertErrorCode(t, resp, http.StatusUnauthorized, "invalid_token")

	// 3. Snapshot via ?token=.
	resp = env.doJSON(http.MethodGet, "/api/v1/cameras/"+camID+"/snapshot.jpg?token="+url.QueryEscape(tokRes.Token), nil, nil)
	snapData, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(snapData, jpegBytes) {
		t.Fatalf("unexpected snapshot: status=%d len=%d", resp.StatusCode, len(snapData))
	}

	// 4. Event creation captures snapshot, links active recording, omits raw snapshot_path, and serves snapshot via ?token=.
	activeSegPath := filepath.Join(env.cfg.Storage.RecordingsDir, "active-seg.mp4")
	activeSeg, err := env.store.CreateRecordingSegment(context.Background(), store.Recording{
		CameraID: camID,
		Path:     activeSegPath,
		Status:   store.RecordingActive,
	})
	if err != nil {
		t.Fatalf("create active segment: %v", err)
	}
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/"+camID+"/events", map[string]any{
		"type":    "motion",
		"summary": "Movement detected",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create event status = %d", resp.StatusCode)
	}
	evRaw := decodeBody[map[string]any](t, resp)
	if _, exposed := evRaw["snapshot_path"]; exposed {
		t.Fatalf("eventDTO must omit raw host snapshot_path, got %+v", evRaw)
	}
	if evRaw["has_snapshot"] != true {
		t.Fatalf("expected has_snapshot=true: %+v", evRaw)
	}
	if evRaw["recording_id"] != activeSeg.ID {
		t.Fatalf("expected event recording_id=%q, got %v", activeSeg.ID, evRaw["recording_id"])
	}
	evID := evRaw["id"].(string)
	storedEv, err := env.store.GetEvent(context.Background(), evID)
	if err != nil || storedEv.SnapshotPath == "" {
		t.Fatalf("expected stored event snapshot path: err=%v ev=%+v", err, storedEv)
	}
	resp = env.doJSON(http.MethodGet, "/api/v1/events/"+evID+"/snapshot.jpg?token="+url.QueryEscape(tokRes.Token), nil, nil)
	evSnap, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytes.Equal(evSnap, jpegBytes) {
		t.Fatalf("unexpected event snapshot: status=%d len=%d", resp.StatusCode, len(evSnap))
	}

	// Delete event cleans up snapshot file.
	resp = env.doJSON(http.MethodDelete, "/api/v1/events/"+evID, nil, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete event status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(storedEv.SnapshotPath); !os.IsNotExist(err) {
		t.Fatalf("expected event snapshot file deleted, err=%v", err)
	}

	// 5. Recording Range playback & attachment download via ?token=.
	recPath := filepath.Join(env.cfg.Storage.RecordingsDir, "sample.mp4")
	recPayload := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	if err := os.WriteFile(recPath, recPayload, 0o640); err != nil {
		t.Fatalf("write sample recording: %v", err)
	}
	rec, err := env.store.CreateRecordingSegment(context.Background(), store.Recording{
		CameraID:  camID,
		Path:      recPath,
		Status:    store.RecordingCompleted,
		SizeBytes: int64(len(recPayload)),
	})
	if err != nil {
		t.Fatalf("insert recording: %v", err)
	}

	resp = env.doJSON(http.MethodGet, "/api/v1/recordings/"+rec.ID+"/stream?token="+url.QueryEscape(tokRes.Token), nil, map[string]string{
		"Range": "bytes=0-9",
	})
	partial, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent || string(partial) != "0123456789" {
		t.Fatalf("range playback failed: status=%d body=%q", resp.StatusCode, string(partial))
	}

	resp = env.doJSON(http.MethodGet, "/api/v1/recordings/"+rec.ID+"/stream?download=true&token="+url.QueryEscape(tokRes.Token), nil, nil)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download headers missing attachment: status=%d cd=%q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}
}

func TestUsersLastAdminKeysLogsAndStoragePrune(t *testing.T) {
	env := newTestEnv(t, func(cfg *config.Config) {
		cfg.Storage.DefaultRetentionDays = 7
		cfg.Storage.MaxStorageBytes = 100
		cfg.Storage.MinFreeBytes = 0
	}, api.Options{})

	// 1. Last active local admin cannot be deleted, disabled, or demoted -> 409 last_admin.
	resp := env.doJSON(http.MethodDelete, "/api/v1/users/"+env.adminUser.ID, nil, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusConflict, "last_admin")

	resp = env.doJSON(http.MethodPatch, "/api/v1/users/"+env.adminUser.ID, map[string]any{"disabled": true}, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusConflict, "last_admin")

	resp = env.doJSON(http.MethodPatch, "/api/v1/users/"+env.adminUser.ID, map[string]any{"role": "viewer"}, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusConflict, "last_admin")

	// 2. Create a second user, update password, disable (revoking sessions), and delete.
	resp = env.doJSON(http.MethodPost, "/api/v1/users", map[string]any{
		"username":     "alice",
		"display_name": "Alice",
		"email":        "alice@example.com",
		"password":     "AlicePassword1!",
		"role":         "viewer",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create user status = %d", resp.StatusCode)
	}
	alice := decodeBody[store.User](t, resp)

	// Login as alice, then disable her and confirm her session is immediately rejected.
	resp = env.doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "alice", "password": "AlicePassword1!",
	}, nil)
	aliceTok := decodeBody[struct {
		Token string `json:"token"`
	}](t, resp).Token

	resp = env.doJSON(http.MethodPatch, "/api/v1/users/"+alice.ID, map[string]any{"disabled": true}, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("disable user status = %d", resp.StatusCode)
	}
	resp = env.doJSON(http.MethodGet, "/api/v1/auth/me", nil, map[string]string{"Authorization": "Bearer " + aliceTok})
	assertErrorCode(t, resp, http.StatusUnauthorized, "unauthorized")

	resp = env.doJSON(http.MethodDelete, "/api/v1/users/"+alice.ID, nil, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete user status = %d", resp.StatusCode)
	}

	// 3. API keys CRUD.
	resp = env.doJSON(http.MethodPost, "/api/v1/keys", map[string]any{"name": "automation", "role": "relay"}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create key status = %d", resp.StatusCode)
	}
	keyRes := decodeBody[struct {
		Key    store.APIKey `json:"key"`
		RawKey string       `json:"raw_key"`
	}](t, resp)
	if !strings.HasPrefix(keyRes.RawKey, "owl_") {
		t.Fatalf("unexpected raw key: %q", keyRes.RawKey)
	}
	resp = env.doJSON(http.MethodDelete, "/api/v1/keys/"+keyRes.Key.ID, nil, env.adminHeaders())
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete key status = %d", resp.StatusCode)
	}

	// 4. Storage pruning deletes expired & over-quota segments on disk + DB.
	ctx := context.Background()
	cam, err := env.store.CreateCamera(ctx, store.CameraInput{
		Name: "Storage Cam", Protocol: store.ProtocolRTSP, Mode: store.ModeWatchOnly, MainStreamURL: "mock://storage",
	})
	if err != nil {
		t.Fatalf("create camera: %v", err)
	}
	oldPath := filepath.Join(env.cfg.Storage.RecordingsDir, "old.mp4")
	midPath := filepath.Join(env.cfg.Storage.RecordingsDir, "mid.mp4")
	newPath := filepath.Join(env.cfg.Storage.RecordingsDir, "new.mp4")
	for _, p := range []string{oldPath, midPath, newPath} {
		if err := os.WriteFile(p, bytes.Repeat([]byte("a"), 80), 0o640); err != nil {
			t.Fatalf("write seg %s: %v", p, err)
		}
	}
	now := time.Now().UTC()
	oldEnd := now.Add(-10 * 24 * time.Hour)
	midEnd := now.Add(-2 * time.Hour)
	newEnd := now.Add(-1 * time.Hour)
	for _, rec := range []store.Recording{
		{CameraID: cam.ID, Path: oldPath, Status: store.RecordingCompleted, StartedAt: oldEnd.Add(-time.Minute), EndedAt: &oldEnd, SizeBytes: 80},
		{CameraID: cam.ID, Path: midPath, Status: store.RecordingCompleted, StartedAt: midEnd.Add(-time.Minute), EndedAt: &midEnd, SizeBytes: 80},
		{CameraID: cam.ID, Path: newPath, Status: store.RecordingCompleted, StartedAt: newEnd.Add(-time.Minute), EndedAt: &newEnd, SizeBytes: 80},
	} {
		if _, err := env.store.CreateRecordingSegment(ctx, rec); err != nil {
			t.Fatalf("insert recording: %v", err)
		}
	}

	resp = env.doJSON(http.MethodPost, "/api/v1/system/storage/prune", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("prune status = %d", resp.StatusCode)
	}
	pruneRes := decodeBody[struct {
		DeletedSegments int   `json:"deleted_segments"`
		ReclaimedBytes  int64 `json:"reclaimed_bytes"`
	}](t, resp)
	// old.mp4 expired (10d > 7d); mid.mp4 pruned to fit max_storage_bytes=100; new.mp4 (80B) kept!
	if pruneRes.DeletedSegments != 2 || pruneRes.ReclaimedBytes != 160 {
		t.Fatalf("unexpected prune result: %+v", pruneRes)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old.mp4 should be deleted")
	}
	if _, err := os.Stat(midPath); !os.IsNotExist(err) {
		t.Fatalf("mid.mp4 should be deleted")
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new.mp4 should remain: %v", err)
	}

	// 5. Overview & audit logs.
	resp = env.doJSON(http.MethodGet, "/api/v1/overview", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d", resp.StatusCode)
	}
	ov := decodeBody[map[string]any](t, resp)
	recsOv := ov["recordings"].(map[string]any)
	if recsOv["segment_count"] != float64(1) {
		t.Fatalf("expected 1 remaining recording in overview, got %+v", recsOv)
	}

	resp = env.doJSON(http.MethodGet, "/api/v1/logs?action=storage.prune", nil, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logs status = %d", resp.StatusCode)
	}
	logsRes := decodeBody[struct {
		Logs []store.OperationLog `json:"logs"`
	}](t, resp)
	if len(logsRes.Logs) == 0 {
		t.Fatal("expected storage.prune audit log entry")
	}
}

func TestProbeRTSPBadTarget(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	// Grab an unused closed local port to guarantee fast connection refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	resp := env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":        "rtsp",
		"main_stream_url": "rtsp://" + closedAddr + "/stream1",
	}, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusBadGateway, "probe_failed")

	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":        "rtsp",
		"main_stream_url": "mock://probe-ok",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("mock rtsp probe status = %d", resp.StatusCode)
	}
	mockProbe := decodeBody[struct {
		Profiles []struct {
			Width  int `json:"width"`
			Height int `json:"height"`
		} `json:"profiles"`
	}](t, resp)
	if len(mockProbe.Profiles) != 1 || mockProbe.Profiles[0].Width != 320 || mockProbe.Profiles[0].Height != 180 {
		t.Fatalf("unexpected mock probe profile dimensions: %+v", mockProbe.Profiles)
	}
}

func TestStaleAuthHeaderFallsBackToCookie(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	resp := env.doJSON(http.MethodGet, "/api/v1/auth/me", nil, map[string]string{
		"Authorization": "Bearer owl_sess_stale_invalid_token",
		"Cookie":        "owl_session=" + env.adminToken,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stale bearer + valid cookie status = %d, want 200", resp.StatusCode)
	}
	me := decodeBody[api.AuthPrincipal](t, resp)
	if me.ID != env.adminUser.ID {
		t.Fatalf("unexpected principal: %+v", me)
	}
}

func TestStoragePathContainment(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})
	ctx := context.Background()

	cam, err := env.store.CreateCamera(ctx, store.CameraInput{
		Name: "Path Guard Cam", Protocol: store.ProtocolRTSP, Mode: store.ModeWatchOnly, MainStreamURL: "mock://guard",
	})
	if err != nil {
		t.Fatalf("create cam: %v", err)
	}

	// Create sensitive files strictly outside RecordingsDir / SnapshotsDir.
	outsideDir := t.TempDir()
	outsideRec := filepath.Join(outsideDir, "secret.mp4")
	outsideSnap := filepath.Join(outsideDir, "secret.jpg")
	if err := os.WriteFile(outsideRec, []byte("secret-video"), 0o600); err != nil {
		t.Fatalf("write outside rec: %v", err)
	}
	if err := os.WriteFile(outsideSnap, []byte("secret-jpeg"), 0o600); err != nil {
		t.Fatalf("write outside snap: %v", err)
	}

	rec, err := env.store.CreateRecordingSegment(ctx, store.Recording{
		CameraID: cam.ID, Path: outsideRec, Status: store.RecordingCompleted, SizeBytes: 12,
	})
	if err != nil {
		t.Fatalf("insert escaped recording: %v", err)
	}
	ev, err := env.store.CreateEvent(ctx, store.Event{
		CameraID: cam.ID, Type: "motion", Source: store.EventSourceSystem, SnapshotPath: outsideSnap,
	})
	if err != nil {
		t.Fatalf("insert escaped event: %v", err)
	}

	// Streaming/reading outside storage roots must be rejected with 403.
	resp := env.doJSON(http.MethodGet, "/api/v1/recordings/"+rec.ID+"/stream", nil, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")
	resp = env.doJSON(http.MethodGet, "/api/v1/events/"+ev.ID+"/snapshot.jpg", nil, env.adminHeaders())
	assertErrorCode(t, resp, http.StatusForbidden, "forbidden")

	// Deleting DB rows must NOT unlink files outside storage roots.
	resp = env.doJSON(http.MethodDelete, "/api/v1/recordings/"+rec.ID, nil, env.adminHeaders())
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete escaped recording status = %d", resp.StatusCode)
	}
	resp = env.doJSON(http.MethodDelete, "/api/v1/events/"+ev.ID, nil, env.adminHeaders())
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("delete escaped event status = %d", resp.StatusCode)
	}
	if _, err := os.Stat(outsideRec); err != nil {
		t.Fatalf("outside recording file was unexpectedly deleted: %v", err)
	}
	if _, err := os.Stat(outsideSnap); err != nil {
		t.Fatalf("outside snapshot file was unexpectedly deleted: %v", err)
	}
}

func TestViewerPresetsAndInitialTapoPrivacySync(t *testing.T) {
	tapoServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/" {
			params, _ := payload["params"].(map[string]any)
			if params["encrypt_type"] == "3" {
				_, _ = w.Write([]byte(`{"error_code":0,"result":{"data":{}}}`))
				return
			}
			_, _ = w.Write([]byte(`{"error_code":0,"result":{"stok":"init-stok"}}`))
			return
		}
		params, _ := payload["params"].(map[string]any)
		reqs, _ := params["requests"].([]any)
		responses := make([]map[string]any, 0, len(reqs))
		for _, item := range reqs {
			reqMap, _ := item.(map[string]any)
			method, _ := reqMap["method"].(string)
			switch method {
			case "getLensMaskConfig":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"lens_mask": map[string]any{"lens_mask_info": map[string]any{"enabled": "on"}}},
				})
			case "getPresetConfig":
				responses = append(responses, map[string]any{
					"method": method, "error_code": 0,
					"result": map[string]any{"preset": map[string]any{"preset": map[string]any{"id": []string{"1"}, "name": []string{"Porch"}}}},
				})
			default:
				responses = append(responses, map[string]any{"method": method, "error_code": 0, "result": map[string]any{}})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_code": 0,
			"result":     map[string]any{"responses": responses},
		})
	}))
	defer tapoServer.Close()

	tapoURL, _ := url.Parse(tapoServer.URL)
	tapoPort, _ := strconv.Atoi(tapoURL.Port())

	env := newTestEnv(t, nil, api.Options{TapoHTTPClient: tapoServer.Client()})
	ctx := context.Background()

	cam, err := env.store.CreateCamera(ctx, store.CameraInput{
		Name:          "Tapo Startup Privacy",
		Protocol:      store.ProtocolTapo,
		Mode:          store.ModeWatchOnly,
		Host:          "127.0.0.1",
		TapoPort:      tapoPort,
		MainStreamURL: "mock://tapo-priv",
		TapoPassword:  "cloudpass",
	})
	if err != nil {
		t.Fatalf("create tapo camera: %v", err)
	}

	// SyncAllCameras asynchronously queries Tapo GetStatus and activates privacy mode.
	if err := env.server.SyncAllCameras(ctx); err != nil {
		t.Fatalf("sync cameras: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st := env.hub.Stats(cam.ID); st.PrivacyActive && st.State == "privacy" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if st := env.hub.Stats(cam.ID); !st.PrivacyActive || st.State != "privacy" {
		t.Fatalf("expected startup Tapo privacy sync to set privacy active, got %+v", st)
	}

	// Viewer is allowed to GET /control/presets.
	pwHash, _ := auth.HashPassword("ViewerPass123!")
	viewer, err := env.store.CreateUser(ctx, store.CreateUserInput{
		Username: "presetviewer", Role: store.RoleViewer, AuthProvider: store.ProviderLocal, PasswordHash: pwHash,
	})
	if err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	_, viewerTok, err := env.store.CreateSession(ctx, viewer.ID, time.Hour)
	if err != nil {
		t.Fatalf("create viewer session: %v", err)
	}
	resp := env.doJSON(http.MethodGet, "/api/v1/cameras/"+cam.ID+"/control/presets", nil, map[string]string{
		"Authorization": "Bearer " + viewerTok,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer GET presets status = %d, want 200", resp.StatusCode)
	}
	presets := decodeBody[struct {
		Presets []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"presets"`
	}](t, resp)
	if len(presets.Presets) != 1 || presets.Presets[0].Name != "Porch" {
		t.Fatalf("unexpected viewer presets: %+v", presets)
	}
}

func TestLoginRateLimiting(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	// 1. Exhaust the per-IP burst (20) from RFC 5737 client IP 192.0.2.10 across
	// different ephemeral ports and verify the next attempt gets 429 Too Many Requests.
	postFrom := func(remoteAddr, username, password string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{
			"username": username,
			"password": password,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = remoteAddr
		rec := httptest.NewRecorder()
		env.server.Handler().ServeHTTP(rec, req)
		return rec
	}

	got429 := false
	for i := range 25 {
		rec := postFrom(fmt.Sprintf("192.0.2.10:%d", 40000+i), "nobody", "wrongpass")
		if rec.Code == http.StatusTooManyRequests {
			got429 = true
			if rec.Header().Get("Retry-After") == "" {
				t.Fatal("expected Retry-After header on 429 response")
			}
			var errResp struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.NewDecoder(rec.Body).Decode(&errResp); err != nil {
				t.Fatalf("decode 429 body: %v", err)
			}
			if errResp.Error.Code != "rate_limited" {
				t.Fatalf("429 error code = %q, want rate_limited", errResp.Error.Code)
			}
			break
		}
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d, want 401 or 429", i, rec.Code)
		}
	}
	if !got429 {
		t.Fatal("expected login attempts exceeding burst from same IP to return 429")
	}

	// 2. A distinct client IP is unaffected and can log in normally.
	otherRec := postFrom("192.0.2.11:51000", "admin", "AdminPassword123!")
	if otherRec.Code != http.StatusOK {
		t.Fatalf("login from distinct client IP status = %d, want 200 (body=%s)", otherRec.Code, otherRec.Body.String())
	}

	// 3. Verify over real HTTP loopback transport as well.
	gotHTTP429 := false
	for range 30 {
		resp := env.doJSON(http.MethodPost, "/api/v1/auth/login", map[string]string{
			"username": "nobody",
			"password": "wrong",
		}, nil)
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests {
			gotHTTP429 = true
			break
		}
	}
	if !gotHTTP429 {
		t.Fatal("expected HTTP login flood to trigger 429 Too Many Requests")
	}
}

func TestProbeRTSPSubStreamAndONVIFCredentialStripping(t *testing.T) {
	// Mock ONVIF server that embeds credentials directly in GetStreamUri/GetSnapshotUri.
	var onvifServer *httptest.Server
	onvifServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodyBytes, _ := io.ReadAll(r.Body)
		body := string(bodyBytes)
		w.Header().Set("Content-Type", "application/soap+xml")
		switch {
		case strings.Contains(body, "GetCapabilities"):
			_, _ = fmt.Fprintf(w, `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetCapabilitiesResponse><Capabilities><Media><XAddr>%s/onvif/media</XAddr></Media></Capabilities></GetCapabilitiesResponse></s:Body></s:Envelope>`, onvifServer.URL)
		case strings.Contains(body, "GetDeviceInformation"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetDeviceInformationResponse><Manufacturer>TestCam</Manufacturer><Model>ModelX</Model><FirmwareVersion>1.0</FirmwareVersion><SerialNumber>SN1</SerialNumber></GetDeviceInformationResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetProfiles"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetProfilesResponse><Profiles token="p_main"><Name>Main</Name><VideoEncoderConfiguration><Encoding>H264</Encoding><Resolution><Width>1920</Width><Height>1080</Height></Resolution></VideoEncoderConfiguration></Profiles><Profiles token="p_sub"><Name>Sub</Name><VideoEncoderConfiguration><Encoding>H264</Encoding><Resolution><Width>640</Width><Height>360</Height></Resolution></VideoEncoderConfiguration></Profiles></GetProfilesResponse></s:Body></s:Envelope>`))
		case strings.Contains(body, "GetStreamUri"):
			if strings.Contains(body, "p_sub") {
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStreamUriResponse><MediaUri><Uri>mock://camuser:OnvifSecret99@192.0.2.50:554/stream2</Uri></MediaUri></GetStreamUriResponse></s:Body></s:Envelope>`))
			} else {
				_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetStreamUriResponse><MediaUri><Uri>mock://camuser:OnvifSecret99@192.0.2.50:554/stream1</Uri></MediaUri></GetStreamUriResponse></s:Body></s:Envelope>`))
			}
		case strings.Contains(body, "GetSnapshotUri"):
			_, _ = w.Write([]byte(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope"><s:Body><GetSnapshotUriResponse><MediaUri><Uri>http://camuser:OnvifSecret99@192.0.2.50/snap.jpg</Uri></MediaUri></GetSnapshotUriResponse></s:Body></s:Envelope>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer onvifServer.Close()

	onvifURL, err := url.Parse(onvifServer.URL)
	if err != nil {
		t.Fatalf("parse onvif url: %v", err)
	}
	onvifPort, err := strconv.Atoi(onvifURL.Port())
	if err != nil {
		t.Fatalf("parse onvif port: %v", err)
	}

	env := newTestEnv(t, nil, api.Options{ONVIFHTTPClient: onvifServer.Client()})

	// 1. ONVIF probe strips embedded userinfo instead of emitting ":xxxxx@".
	resp := env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":   "onvif",
		"host":       "127.0.0.1",
		"onvif_port": onvifPort,
		"username":   "camuser",
		"password":   "OnvifSecret99",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("onvif probe status = %d, want 200", resp.StatusCode)
	}
	onvifRes := decodeBody[struct {
		MainStreamURL string `json:"main_stream_url"`
		SubStreamURL  string `json:"sub_stream_url"`
		SnapshotURL   string `json:"snapshot_url"`
		Profiles      []struct {
			StreamURI   string `json:"stream_uri"`
			SnapshotURI string `json:"snapshot_uri"`
		} `json:"profiles"`
	}](t, resp)
	if onvifRes.MainStreamURL != "mock://192.0.2.50:554/stream1" {
		t.Fatalf("onvif main_stream_url = %q, want stripped userinfo", onvifRes.MainStreamURL)
	}
	if onvifRes.SubStreamURL != "mock://192.0.2.50:554/stream2" {
		t.Fatalf("onvif sub_stream_url = %q, want stripped userinfo", onvifRes.SubStreamURL)
	}
	if onvifRes.SnapshotURL != "http://192.0.2.50/snap.jpg" {
		t.Fatalf("onvif snapshot_url = %q, want stripped userinfo", onvifRes.SnapshotURL)
	}
	for _, p := range onvifRes.Profiles {
		if strings.Contains(p.StreamURI, "OnvifSecret99") || strings.Contains(p.StreamURI, "xxxxx") ||
			strings.Contains(p.SnapshotURI, "OnvifSecret99") || strings.Contains(p.SnapshotURI, "xxxxx") {
			t.Fatalf("profile URI leaked secret or xxxxx placeholder: %+v", p)
		}
	}

	// 2. RTSP probe with sub_stream_url probes both main and sub streams and masks credentials.
	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":        "rtsp",
		"main_stream_url": "mock://camuser:RealSecret123@192.0.2.50:554/stream1",
		"sub_stream_url":  "mock://camuser:RealSecret123@192.0.2.50:554/stream2",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rtsp probe with sub_stream_url status = %d, want 200", resp.StatusCode)
	}
	rtspRes := decodeBody[struct {
		MainStreamURL  string                 `json:"main_stream_url"`
		SubStreamURL   string                 `json:"sub_stream_url"`
		MainStreamInfo *media.StreamProbeInfo `json:"main_stream_info"`
		SubStreamInfo  *media.StreamProbeInfo `json:"sub_stream_info"`
		Warnings       []string               `json:"warnings"`
	}](t, resp)
	if rtspRes.MainStreamURL != "mock://camuser:xxxxx@192.0.2.50:554/stream1" {
		t.Fatalf("rtsp main_stream_url = %q", rtspRes.MainStreamURL)
	}
	if rtspRes.SubStreamURL != "mock://camuser:xxxxx@192.0.2.50:554/stream2" {
		t.Fatalf("rtsp sub_stream_url = %q", rtspRes.SubStreamURL)
	}
	if rtspRes.MainStreamInfo == nil || rtspRes.SubStreamInfo == nil {
		t.Fatalf("expected both main and sub stream info, got main=%v sub=%v", rtspRes.MainStreamInfo, rtspRes.SubStreamInfo)
	}

	// 3. RTSP probe with unreachable sub_stream_url returns 200 with a non-fatal warning.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen closed port: %v", err)
	}
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()

	resp = env.doJSON(http.MethodPost, "/api/v1/cameras/probe", map[string]any{
		"protocol":        "rtsp",
		"main_stream_url": "mock://camuser:RealSecret123@192.0.2.50:554/stream1",
		"sub_stream_url":  "rtsp://" + closedAddr + "/stream2",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rtsp probe with unreachable sub status = %d, want 200", resp.StatusCode)
	}
	subFailRes := decodeBody[struct {
		MainStreamInfo *media.StreamProbeInfo `json:"main_stream_info"`
		SubStreamInfo  *media.StreamProbeInfo `json:"sub_stream_info"`
		Warnings       []string               `json:"warnings"`
	}](t, resp)
	if subFailRes.MainStreamInfo == nil || subFailRes.SubStreamInfo != nil || len(subFailRes.Warnings) == 0 {
		t.Fatalf("expected main info + non-fatal sub warning, got %+v", subFailRes)
	}
}

func TestTapoSubStreamDerivationOnCreate(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	resp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Tapo 2K Manual",
		"protocol":        "tapo",
		"mode":            "disabled",
		"host":            "192.0.2.25",
		"main_stream_url": "rtsp://camuser:SuperSecret@192.0.2.25:554/stream1",
	}, env.adminHeaders())
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create tapo camera status = %d, want 201", resp.StatusCode)
	}
	created := decodeBody[struct {
		ID            string `json:"id"`
		MainStreamURL string `json:"main_stream_url"`
		SubStreamURL  string `json:"sub_stream_url"`
	}](t, resp)
	if created.SubStreamURL != "rtsp://camuser:xxxxx@192.0.2.25:554/stream2" {
		t.Fatalf("derived masked sub_stream_url = %q, want rtsp://camuser:xxxxx@192.0.2.25:554/stream2", created.SubStreamURL)
	}
	stored, err := env.store.GetCamera(t.Context(), created.ID)
	if err != nil {
		t.Fatalf("GetCamera: %v", err)
	}
	if stored.SubStreamURL != "rtsp://camuser:SuperSecret@192.0.2.25:554/stream2" {
		t.Fatalf("stored sub_stream_url = %q, want full credentials preserved", stored.SubStreamURL)
	}
}

func TestUpdatesSSERealTimePush(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	// 1. Unauthenticated request is rejected with 401.
	unauthResp, err := http.Get(env.httpServer.URL + "/api/v1/updates")
	if err != nil {
		t.Fatalf("unauth GET /updates: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthResp.StatusCode)
	}

	// 2. Relay API key is forbidden (requires accessViewer).
	_, relayKey, err := env.store.CreateAPIKey(t.Context(), "sse-relay-test", store.RoleRelay)
	if err != nil {
		t.Fatalf("CreateAPIKey relay: %v", err)
	}
	relayReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, env.httpServer.URL+"/api/v1/updates", nil)
	relayReq.Header.Set("X-API-Key", relayKey)
	relayResp, err := http.DefaultClient.Do(relayReq)
	if err != nil {
		t.Fatalf("relay GET /updates: %v", err)
	}
	_ = relayResp.Body.Close()
	if relayResp.StatusCode != http.StatusForbidden {
		t.Fatalf("relay status = %d, want 403", relayResp.StatusCode)
	}

	// 3. Obtain a short-lived stream token (browser EventSource path) and connect to SSE.
	tokResp := env.doJSON(http.MethodPost, "/api/v1/auth/stream-token", nil, env.adminHeaders())
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("stream-token status = %d, want 200", tokResp.StatusCode)
	}
	tokBody := decodeBody[struct {
		Token string `json:"token"`
	}](t, tokResp)

	sseCtx, sseCancel := context.WithCancel(t.Context())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, env.httpServer.URL+"/api/v1/updates?token="+url.QueryEscape(tokBody.Token), nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /updates?token=...: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}
	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("SSE Content-Type = %q, want text/event-stream", ct)
	}

	topicCh := make(chan string, 64)
	go func() {
		scanner := bufio.NewScanner(sseResp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var msg struct {
				Topic string `json:"topic"`
				TS    string `json:"ts"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &msg); err == nil && msg.Topic != "" && msg.TS != "" {
				topicCh <- msg.Topic
			}
		}
	}()

	waitForTopic := func(want string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case got := <-topicCh:
				if got == want {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for SSE topic %q", want)
			}
		}
	}

	// Initial ready message must arrive immediately.
	waitForTopic("ready")

	// 4. Create a live mock camera -> triggers both API notification and media.Hub OnStateChange!
	createResp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "SSE Mock Cam",
		"protocol":        "rtsp",
		"mode":            "continuous",
		"main_stream_url": "mock://synthetic?fps=20&gop=5",
	}, env.adminHeaders())
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d, want 201", createResp.StatusCode)
	}
	cam := decodeBody[struct {
		ID string `json:"id"`
	}](t, createResp)

	waitForTopic(api.TopicCameras)

	// 5. Trigger a camera event -> must push "events" topic over SSE immediately.
	evResp := env.doJSON(http.MethodPost, "/api/v1/cameras/"+cam.ID+"/events", map[string]any{
		"type":    "motion",
		"summary": "SSE push test",
	}, env.adminHeaders())
	if evResp.StatusCode != http.StatusCreated {
		t.Fatalf("create event status = %d, want 201", evResp.StatusCode)
	}
	_ = evResp.Body.Close()

	waitForTopic(api.TopicEvents)

	// 6. Also verify Authorization: Bearer works directly on GET /api/v1/updates.
	bearerCtx, bearerCancel := context.WithCancel(t.Context())
	defer bearerCancel()
	bearerReq, _ := http.NewRequestWithContext(bearerCtx, http.MethodGet, env.httpServer.URL+"/api/v1/updates", nil)
	bearerReq.Header.Set("Authorization", "Bearer "+env.adminToken)
	bearerResp, err := http.DefaultClient.Do(bearerReq)
	if err != nil {
		t.Fatalf("Bearer GET /updates: %v", err)
	}
	defer func() { _ = bearerResp.Body.Close() }()
	if bearerResp.StatusCode != http.StatusOK {
		t.Fatalf("Bearer SSE status = %d, want 200", bearerResp.StatusCode)
	}
	line, err := bufio.NewReader(bearerResp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, `"topic":"ready"`) {
		t.Fatalf("Bearer SSE first line = %q (err=%v), want ready event", line, err)
	}
}

func TestHTTPBasicAndQueryAPIKeyMediaAuth(t *testing.T) {
	env := newTestEnv(t, nil, api.Options{})

	// Create a synthetic mock camera.
	createResp := env.doJSON(http.MethodPost, "/api/v1/cameras", map[string]any{
		"name":            "Cat Room",
		"protocol":        "rtsp",
		"mode":            "continuous",
		"main_stream_url": "mock://synthetic?fps=15&gop=5",
	}, env.adminHeaders())
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("create camera status = %d", createResp.StatusCode)
	}
	cam := decodeBody[struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}](t, createResp)

	// Create a relay API key, a viewer API key, and a local viewer user.
	relayKeyResp := env.doJSON(http.MethodPost, "/api/v1/keys", map[string]any{
		"name": "ha-relay",
		"role": "relay",
	}, env.adminHeaders())
	if relayKeyResp.StatusCode != http.StatusCreated {
		t.Fatalf("create relay key status = %d", relayKeyResp.StatusCode)
	}
	relayKey := decodeBody[struct {
		RawKey string `json:"raw_key"`
	}](t, relayKeyResp).RawKey

	viewerKeyResp := env.doJSON(http.MethodPost, "/api/v1/keys", map[string]any{
		"name": "ha-viewer",
		"role": "viewer",
	}, env.adminHeaders())
	if viewerKeyResp.StatusCode != http.StatusCreated {
		t.Fatalf("create viewer key status = %d", viewerKeyResp.StatusCode)
	}
	viewerKey := decodeBody[struct {
		RawKey string `json:"raw_key"`
	}](t, viewerKeyResp).RawKey

	userResp := env.doJSON(http.MethodPost, "/api/v1/users", map[string]any{
		"username": "homebridge",
		"password": "HomebridgePassword1!",
		"role":     "viewer",
	}, env.adminHeaders())
	if userResp.StatusCode != http.StatusCreated {
		t.Fatalf("create local user status = %d", userResp.StatusCode)
	}
	_ = userResp.Body.Close()

	// Seed a dummy recording row to verify RBAC across media endpoints.
	recPath := filepath.Join(env.cfg.Storage.RecordingsDir, "dummy.mp4")
	if err := os.WriteFile(recPath, []byte("ftypisom"), 0o640); err != nil {
		t.Fatalf("write dummy recording: %v", err)
	}
	rec, err := env.store.CreateRecordingSegment(t.Context(), store.Recording{
		CameraID:  cam.ID,
		Path:      recPath,
		Status:    store.RecordingCompleted,
		StartedAt: time.Now().UTC().Add(-time.Minute),
		SizeBytes: 8,
	})
	if err != nil {
		t.Fatalf("seed recording: %v", err)
	}

	snapPath := "/api/v1/cameras/" + cam.Slug + "/snapshot.jpg"
	recStreamPath := "/api/v1/recordings/" + rec.ID + "/stream"

	// 1. Unauthenticated external probe on media endpoint emits WWW-Authenticate: Basic challenge,
	// whereas JSON /api/v1/auth/me does NOT emit WWW-Authenticate (avoiding browser modal popups).
	unauthSnap, err := http.Get(env.httpServer.URL + snapPath)
	if err != nil {
		t.Fatalf("GET unauth snapshot: %v", err)
	}
	_ = unauthSnap.Body.Close()
	if unauthSnap.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth snapshot status = %d, want 401", unauthSnap.StatusCode)
	}
	if got := unauthSnap.Header.Get("WWW-Authenticate"); !strings.Contains(got, "Basic") {
		t.Fatalf("expected WWW-Authenticate Basic challenge on media endpoint, got %q", got)
	}

	unauthMe, err := http.Get(env.httpServer.URL + "/api/v1/auth/me")
	if err != nil {
		t.Fatalf("GET unauth /auth/me: %v", err)
	}
	_ = unauthMe.Body.Close()
	if got := unauthMe.Header.Get("WWW-Authenticate"); got != "" {
		t.Fatalf("unexpected WWW-Authenticate on /api/v1/auth/me: %q", got)
	}

	// 2. HTTP Basic Auth with api:<API_KEY> works on both snapshot.jpg and JSON API endpoints.
	doBasic := func(path, user, pass string) *http.Response {
		t.Helper()
		req, reqErr := http.NewRequestWithContext(t.Context(), http.MethodGet, env.httpServer.URL+path, nil)
		if reqErr != nil {
			t.Fatalf("new request: %v", reqErr)
		}
		req.SetBasicAuth(user, pass)
		res, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			t.Fatalf("do request %s: %v", path, doErr)
		}
		return res
	}

	res := doBasic(snapPath, "api", relayKey)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Basic api:<relayKey> snapshot status = %d, want 200", res.StatusCode)
	}

	res = doBasic(recStreamPath, "api", relayKey)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("Basic api:<relayKey> recording stream status = %d, want 403", res.StatusCode)
	}

	res = doBasic("/api/v1/events?camera_id="+cam.Slug, "api", viewerKey)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Basic api:<viewerKey> /events status = %d, want 200", res.StatusCode)
	}

	// 3. HTTP Basic Auth with local username:password works and rejects wrong passwords.
	res = doBasic(snapPath, "homebridge", "HomebridgePassword1!")
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("Basic local user snapshot status = %d, want 200", res.StatusCode)
	}

	res = doBasic(snapPath, "homebridge", "WrongPass!")
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Basic wrong password status = %d, want 401", res.StatusCode)
	}

	// 4. Long-lived API key in ?token=<API_KEY> and ?api_key=<API_KEY> works with RBAC enforcement.
	for _, queryParam := range []string{"?token=" + url.QueryEscape(relayKey), "?api_key=" + url.QueryEscape(relayKey)} {
		qRes, qErr := http.Get(env.httpServer.URL + snapPath + queryParam)
		if qErr != nil {
			t.Fatalf("GET snapshot%s: %v", queryParam, qErr)
		}
		_ = qRes.Body.Close()
		if qRes.StatusCode != http.StatusOK {
			t.Fatalf("snapshot%s status = %d, want 200", queryParam, qRes.StatusCode)
		}
	}

	forbidRes, err := http.Get(env.httpServer.URL + recStreamPath + "?token=" + url.QueryEscape(relayKey))
	if err != nil {
		t.Fatalf("GET recording with relay ?token: %v", err)
	}
	_ = forbidRes.Body.Close()
	if forbidRes.StatusCode != http.StatusForbidden {
		t.Fatalf("recording stream with relay ?token status = %d, want 403", forbidRes.StatusCode)
	}

	allowRecRes, err := http.Get(env.httpServer.URL + recStreamPath + "?token=" + url.QueryEscape(viewerKey))
	if err != nil {
		t.Fatalf("GET recording with viewer ?token: %v", err)
	}
	_ = allowRecRes.Body.Close()
	if allowRecRes.StatusCode != http.StatusOK {
		t.Fatalf("recording stream with viewer ?token status = %d, want 200", allowRecRes.StatusCode)
	}
}
