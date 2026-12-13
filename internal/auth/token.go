package auth

import (
	"bytes"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
)

const defaultStreamTokenTTL = 15 * time.Minute

type tokenPayload struct {
	Scope   string `json:"s"`
	Subject string `json:"u"`
	ExpNano int64  `json:"e"`
}

// TokenSigner issues and verifies short-lived HMAC-SHA256 query tokens used by
// browser <video>, <img>, MSE live streams, and recording downloads.
type TokenSigner struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

// NewTokenSigner constructs a TokenSigner with a defensive copy of secret.
// If secret is empty, a 32-byte random ephemeral key is generated.
func NewTokenSigner(secret []byte, ttl time.Duration) *TokenSigner {
	key := bytes.Clone(secret)
	if len(key) == 0 {
		key = cryptoutil.RandomBytes(32)
	}
	if ttl <= 0 {
		ttl = defaultStreamTokenTTL
	}
	return &TokenSigner{
		secret: key,
		ttl:    ttl,
		now:    func() time.Time { return time.Now().UTC() },
	}
}

// Sign creates a URL-safe signed token bound to scope and subject.
func (s *TokenSigner) Sign(scope, subject string) (string, time.Time) {
	expiresAt := s.now().Add(s.ttl).UTC()
	rawPayload, _ := json.Marshal(tokenPayload{
		Scope:   scope,
		Subject: subject,
		ExpNano: expiresAt.UnixNano(),
	})
	payloadB64 := base64.RawURLEncoding.EncodeToString(rawPayload)
	sig := cryptoutil.HMACSHA256(s.secret, []byte(payloadB64))
	sigB64 := base64.RawURLEncoding.EncodeToString(sig)
	return payloadB64 + "." + sigB64, expiresAt
}

// Verify validates token's HMAC signature, scope, and expiration, returning the
// embedded subject on success.
func (s *TokenSigner) Verify(token, expectedScope string) (string, error) {
	payloadB64, sigB64, ok := strings.Cut(token, ".")
	if !ok || payloadB64 == "" || sigB64 == "" || strings.Contains(sigB64, ".") {
		return "", ErrInvalidToken
	}
	providedSig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil {
		return "", ErrInvalidToken
	}
	expectedSig := cryptoutil.HMACSHA256(s.secret, []byte(payloadB64))
	if !hmac.Equal(providedSig, expectedSig) {
		return "", ErrInvalidToken
	}
	rawPayload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return "", ErrInvalidToken
	}
	var payload tokenPayload
	if err := json.Unmarshal(rawPayload, &payload); err != nil {
		return "", fmt.Errorf("%w: %w", ErrInvalidToken, err)
	}
	if expectedScope != "" && payload.Scope != expectedScope {
		return "", ErrInvalidToken
	}
	if s.now().UnixNano() > payload.ExpNano {
		return "", ErrTokenExpired
	}
	return payload.Subject, nil
}
