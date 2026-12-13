package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"golang.org/x/oauth2"

	"github.com/ghoti-cat/owl/internal/config"
	"github.com/ghoti-cat/owl/internal/cryptoutil"
	"github.com/ghoti-cat/owl/internal/httputil"
	"github.com/ghoti-cat/owl/internal/strutil"
)

const (
	oauthStateTTL         = 10 * time.Minute
	maxPendingOAuthStates = 1024
	oauthHTTPTimeout      = 15 * time.Second
	maxOAuthResponseBytes = 1 << 20 // 1 MiB
)

// OAuth2Identity is the normalized user identity returned by ExchangeCallback.
type OAuth2Identity struct {
	Subject     string `json:"subject"`
	Email       string `json:"email"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
}

type pendingAuth struct {
	codeVerifier string
	expiresAt    time.Time
}

// OAuth2Manager implements the OAuth2 Authorization Code + PKCE (S256) flow
// with bounded, expirable in-memory pending state storage.
type OAuth2Manager struct {
	cfg         config.OAuth2Config
	oauthCfg    oauth2.Config
	adminEmails map[string]struct{}
	client      *http.Client
	now         func() time.Time

	consumeMu sync.Mutex
	pending   *expirable.LRU[string, pendingAuth]
}

// NewOAuth2Manager creates an OAuth2Manager from cfg. When httpClient is nil,
// a default client with a 15-second timeout is used.
func NewOAuth2Manager(cfg config.OAuth2Config, httpClient *http.Client) *OAuth2Manager {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: oauthHTTPTimeout}
	}
	scopes := strutil.NormalizeSlice(cfg.Scopes, false)
	if len(scopes) == 0 {
		scopes = []string{"openid", "profile", "email"}
	}
	return &OAuth2Manager{
		cfg: cfg,
		oauthCfg: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			RedirectURL:  cfg.RedirectURL,
			Scopes:       scopes,
			Endpoint: oauth2.Endpoint{
				AuthURL:  cfg.AuthURL,
				TokenURL: cfg.TokenURL,
			},
		},
		adminEmails: strutil.NormalizeSet(cfg.AdminEmails, true),
		client:      httpClient,
		now:         func() time.Time { return time.Now().UTC() },
		pending:     expirable.NewLRU[string, pendingAuth](maxPendingOAuthStates, nil, oauthStateTTL),
	}
}

// Enabled reports whether OAuth2 sign-in is enabled.
func (m *OAuth2Manager) Enabled() bool {
	return m.cfg.Enabled
}

// ProviderName returns the display name of the configured OAuth2 provider.
func (m *OAuth2Manager) ProviderName() string {
	return strutil.FirstNonEmptyTrimmed(m.cfg.ProviderName, "OAuth2")
}

// BeginAuth generates a random state and PKCE S256 verifier, records the
// pending state in memory, and returns the provider authorization URL and state.
func (m *OAuth2Manager) BeginAuth() (string, string, error) {
	if !m.cfg.Enabled {
		return "", "", ErrOAuth2Disabled
	}
	if _, err := url.Parse(m.cfg.AuthURL); err != nil {
		return "", "", fmt.Errorf("parse oauth2 auth_url: %w", err)
	}

	state := cryptoutil.RandomBase64URL(32)
	verifier := oauth2.GenerateVerifier()

	m.pending.Add(state, pendingAuth{
		codeVerifier: verifier,
		expiresAt:    m.now().Add(oauthStateTTL),
	})

	authURL := m.oauthCfg.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier))
	return authURL, state, nil
}

// ExchangeCallback validates and consumes state, exchanges code at TokenURL
// using the stored PKCE verifier, and resolves user identity claims from
// UserInfoURL (falling back to the JWT id_token payload when UserInfoURL is empty).
func (m *OAuth2Manager) ExchangeCallback(ctx context.Context, state, code string) (OAuth2Identity, error) {
	if !m.cfg.Enabled {
		return OAuth2Identity{}, ErrOAuth2Disabled
	}
	verifier, ok := m.consumeState(state)
	if !ok {
		return OAuth2Identity{}, ErrInvalidOAuth2State
	}
	code = strings.TrimSpace(code)
	if code == "" {
		return OAuth2Identity{}, fmt.Errorf("oauth2 callback: missing authorization code")
	}

	exchangeCtx := context.WithValue(ctx, oauth2.HTTPClient, m.client)
	tok, err := m.oauthCfg.Exchange(exchangeCtx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return OAuth2Identity{}, fmt.Errorf("token exchange: %w", err)
	}

	var claims map[string]any
	idToken, _ := tok.Extra("id_token").(string)
	switch {
	case strings.TrimSpace(m.cfg.UserInfoURL) != "":
		if tok.AccessToken == "" {
			return OAuth2Identity{}, fmt.Errorf("oauth2 token response missing access_token")
		}
		claims, err = m.fetchUserInfo(ctx, tok.AccessToken)
		if err != nil {
			return OAuth2Identity{}, err
		}
	case strings.TrimSpace(idToken) != "":
		claims, err = decodeJWTPayload(idToken)
		if err != nil {
			return OAuth2Identity{}, fmt.Errorf("decode id_token: %w", err)
		}
	default:
		return OAuth2Identity{}, fmt.Errorf("oauth2: neither user_info_url nor id_token is available")
	}

	return m.buildIdentity(claims)
}

func (m *OAuth2Manager) fetchUserInfo(ctx context.Context, accessToken string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.cfg.UserInfoURL, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build userinfo request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")

	resp, err := m.client.Do(req) //nolint:bodyclose // closed by httputil.DrainAndClose
	if err != nil {
		return nil, fmt.Errorf("fetch userinfo: %w", err)
	}
	defer httputil.DrainAndClose(resp.Body, 0)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet := httputil.ReadErrorSnippet(resp.Body, 512)
		if snippet != "" {
			return nil, fmt.Errorf("userinfo request failed with HTTP %d: %s", resp.StatusCode, snippet)
		}
		return nil, fmt.Errorf("userinfo request failed with HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("read userinfo response: %w", err)
	}

	var claims map[string]any
	if err := json.Unmarshal(body, &claims); err != nil {
		return nil, fmt.Errorf("decode userinfo response: %w", err)
	}
	return claims, nil
}

func (m *OAuth2Manager) buildIdentity(claims map[string]any) (OAuth2Identity, error) {
	subject := strutil.FirstNonEmptyTrimmed(claimString(claims, "sub"), claimString(claims, "id"))
	if subject == "" {
		return OAuth2Identity{}, fmt.Errorf("oauth2 identity missing subject claim")
	}
	email := strings.TrimSpace(claimString(claims, "email"))
	username := strutil.FirstNonEmptyTrimmed(
		claimString(claims, "preferred_username"),
		claimString(claims, "username"),
		claimString(claims, "login"),
		emailLocalPart(email),
		subject,
	)
	displayName := strutil.FirstNonEmptyTrimmed(
		claimString(claims, "name"),
		username,
		email,
		subject,
	)
	role := m.resolveRole(email)
	return OAuth2Identity{
		Subject:     subject,
		Email:       email,
		Username:    username,
		DisplayName: displayName,
		Role:        role,
	}, nil
}

func (m *OAuth2Manager) resolveRole(email string) string {
	if lower := strings.ToLower(strings.TrimSpace(email)); lower != "" {
		if _, ok := m.adminEmails[lower]; ok {
			return "admin"
		}
	}
	return strutil.FirstNonEmptyTrimmed(m.cfg.DefaultRole, "viewer")
}

func (m *OAuth2Manager) consumeState(state string) (string, bool) {
	m.consumeMu.Lock()
	defer m.consumeMu.Unlock()

	entry, ok := m.pending.Get(state)
	if !ok {
		return "", false
	}
	m.pending.Remove(state)
	if m.now().After(entry.expiresAt) {
		return "", false
	}
	return entry.codeVerifier, true
}

func decodeJWTPayload(jwt string) (map[string]any, error) {
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 || parts[1] == "" {
		return nil, fmt.Errorf("malformed JWT")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, err
	}
	return claims, nil
}

func claimString(claims map[string]any, key string) string {
	v, ok := claims[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return strings.TrimSpace(t)
	case float64:
		return fmt.Sprintf("%.0f", t)
	default:
		return strings.TrimSpace(fmt.Sprint(t))
	}
}

func emailLocalPart(email string) string {
	if local, _, ok := strings.Cut(email, "@"); ok {
		return strings.TrimSpace(local)
	}
	return ""
}
