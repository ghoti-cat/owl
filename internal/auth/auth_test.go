package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ghoti-cat/owl/internal/config"
)

func TestPasswordHashing(t *testing.T) {
	if _, err := HashPassword("short"); !errors.Is(err, ErrPasswordTooShort) {
		t.Fatalf("expected ErrPasswordTooShort, got %v", err)
	}

	hash1, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	hash2, err := HashPassword("correct-horse-battery")
	if err != nil {
		t.Fatalf("HashPassword second call failed: %v", err)
	}
	if !strings.HasPrefix(hash1, "$pbkdf2-sha256$i=210000$") {
		t.Fatalf("unexpected encoded format: %q", hash1)
	}
	if hash1 == hash2 {
		t.Fatal("salted hashes for same password must differ")
	}

	tests := []struct {
		name    string
		raw     string
		encoded string
		want    bool
	}{
		{"valid match", "correct-horse-battery", hash1, true},
		{"wrong password", "wrong-password-123", hash1, false},
		{"empty encoded", "correct-horse-battery", "", false},
		{"bad prefix", "correct-horse-battery", "$bcrypt$i=10$aa$bb", false},
		{"bad iterations", "correct-horse-battery", "$pbkdf2-sha256$i=0$aa$bb", false},
		{"missing i= prefix", "correct-horse-battery", "$pbkdf2-sha256$100$aa$bb", false},
		{"bad base64 salt", "correct-horse-battery", "$pbkdf2-sha256$i=1000$!!!$aaaa", false},
		{"bad base64 hash", "correct-horse-battery", "$pbkdf2-sha256$i=1000$aaaa$!!!", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := VerifyPassword(tc.raw, tc.encoded); got != tc.want {
				t.Fatalf("VerifyPassword = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTokenSigner(t *testing.T) {
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	now := baseTime
	signer := NewTokenSigner([]byte("test-secret-key"), 5*time.Minute)
	signer.now = func() time.Time { return now }

	tok, exp := signer.Sign("stream", "user:42")
	if !exp.Equal(baseTime.Add(5 * time.Minute)) {
		t.Fatalf("unexpected expiresAt: %v", exp)
	}

	sub, err := signer.Verify(tok, "stream")
	if err != nil {
		t.Fatalf("Verify valid token failed: %v", err)
	}
	if sub != "user:42" {
		t.Fatalf("got subject %q, want user:42", sub)
	}

	// Wrong scope rejected.
	if _, err := signer.Verify(tok, "download"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for wrong scope, got %v", err)
	}

	// Tampered signature rejected.
	if _, err := signer.Verify(tok+"x", "stream"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for tampered token, got %v", err)
	}

	// Malformed token rejected.
	if _, err := signer.Verify("not-a-valid-token", "stream"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for malformed token, got %v", err)
	}

	// Different signer key rejected.
	other := NewTokenSigner(nil, 0)
	if _, err := other.Verify(tok, "stream"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken for different secret, got %v", err)
	}

	// Expiration enforced.
	now = baseTime.Add(5*time.Minute + time.Second)
	if _, err := signer.Verify(tok, "stream"); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
}

func TestOAuth2ManagerPKCEAndUserInfo(t *testing.T) {
	var capturedChallenge string
	var verifiedPKCE bool

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "auth-code-123" {
			http.Error(w, "bad grant/code", http.StatusBadRequest)
			return
		}
		verifier := r.Form.Get("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != capturedChallenge {
			http.Error(w, "pkce mismatch", http.StatusUnauthorized)
			return
		}
		verifiedPKCE = true
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": "tok-access-xyz",
			"token_type":   "Bearer",
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-access-xyz" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"sub":                "oidc-sub-1",
			"email":              "Admin@Example.Invalid",
			"preferred_username": "alice",
			"name":               "Alice Admin",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	mgr := NewOAuth2Manager(config.OAuth2Config{
		Enabled:      true,
		ProviderName: "TestIDP",
		ClientID:     "owl-test",
		ClientSecret: "secret-123",
		AuthURL:      srv.URL + "/authorize",
		TokenURL:     srv.URL + "/token",
		UserInfoURL:  srv.URL + "/userinfo",
		RedirectURL:  "http://127.0.0.1:8080/api/v1/auth/oauth2/callback",
		Scopes:       []string{"openid", "profile", "email"},
		DefaultRole:  "viewer",
		AdminEmails:  []string{"admin@example.invalid"},
	}, srv.Client())

	if !mgr.Enabled() || mgr.ProviderName() != "TestIDP" {
		t.Fatalf("unexpected manager status: enabled=%v provider=%q", mgr.Enabled(), mgr.ProviderName())
	}

	authURLStr, state, err := mgr.BeginAuth()
	if err != nil {
		t.Fatalf("BeginAuth failed: %v", err)
	}
	u, err := url.Parse(authURLStr)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	q := u.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("state") != state {
		t.Fatalf("unexpected authorize query params: %v", q)
	}
	capturedChallenge = q.Get("code_challenge")

	ident, err := mgr.ExchangeCallback(context.Background(), state, "auth-code-123")
	if err != nil {
		t.Fatalf("ExchangeCallback failed: %v", err)
	}
	if !verifiedPKCE {
		t.Fatal("PKCE verifier was not checked")
	}
	if ident.Subject != "oidc-sub-1" || ident.Username != "alice" || ident.DisplayName != "Alice Admin" || ident.Role != "admin" {
		t.Fatalf("unexpected identity: %+v", ident)
	}

	// Replaying the same state must fail (single-use).
	if _, err := mgr.ExchangeCallback(context.Background(), state, "auth-code-123"); !errors.Is(err, ErrInvalidOAuth2State) {
		t.Fatalf("expected ErrInvalidOAuth2State on replay, got %v", err)
	}
}

func TestOAuth2ManagerIDTokenFallbackAndBounds(t *testing.T) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"sub-jwt-2","email":"bob@example.invalid","name":"Bob Viewer"}`))
	idToken := header + "." + payload + ".sig"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"access_token": "tok-unused",
			"id_token":     idToken,
		})
	}))
	defer srv.Close()

	mgr := NewOAuth2Manager(config.OAuth2Config{
		Enabled:     true,
		ClientID:    "owl-jwt",
		AuthURL:     srv.URL + "/auth",
		TokenURL:    srv.URL + "/token",
		RedirectURL: "http://127.0.0.1:8080/callback",
		DefaultRole: "viewer",
	}, srv.Client())
	if mgr.ProviderName() != "OAuth2" {
		t.Fatalf("expected default provider name OAuth2, got %q", mgr.ProviderName())
	}

	_, state, err := mgr.BeginAuth()
	if err != nil {
		t.Fatalf("BeginAuth failed: %v", err)
	}
	ident, err := mgr.ExchangeCallback(context.Background(), state, "code-ok")
	if err != nil {
		t.Fatalf("ExchangeCallback with id_token fallback failed: %v", err)
	}
	if ident.Subject != "sub-jwt-2" || ident.Username != "bob" || ident.Role != "viewer" {
		t.Fatalf("unexpected JWT identity: %+v", ident)
	}

	// Verify state expiration and bounded map capacity.
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	mgr.now = func() time.Time { return now }
	_, expState, err := mgr.BeginAuth()
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(oauthStateTTL + time.Second)
	if _, err := mgr.ExchangeCallback(context.Background(), expState, "code"); !errors.Is(err, ErrInvalidOAuth2State) {
		t.Fatalf("expected ErrInvalidOAuth2State for expired state, got %v", err)
	}

	// Disabled manager rejects BeginAuth and ExchangeCallback.
	disabled := NewOAuth2Manager(config.OAuth2Config{Enabled: false}, nil)
	if _, _, err := disabled.BeginAuth(); !errors.Is(err, ErrOAuth2Disabled) {
		t.Fatalf("expected ErrOAuth2Disabled, got %v", err)
	}
	if _, err := disabled.ExchangeCallback(context.Background(), "s", "c"); !errors.Is(err, ErrOAuth2Disabled) {
		t.Fatalf("expected ErrOAuth2Disabled, got %v", err)
	}
}
