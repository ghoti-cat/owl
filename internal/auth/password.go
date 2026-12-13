// Package auth provides password hashing, HMAC media/download tokens, and
// OAuth2 Authorization Code + PKCE authentication using only the Go standard library.
package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Password hashing parameters.
const (
	MinPasswordLength = 8

	pbkdf2Algorithm     = "pbkdf2-sha256"
	pbkdf2Iterations    = 210_000
	pbkdf2MaxIterations = 10_000_000
	pbkdf2SaltLen       = 16
	pbkdf2KeyLen        = 32
)

// Sentinel errors returned by authentication primitives.
var (
	ErrPasswordTooShort   = errors.New("password must be at least 8 characters")
	ErrInvalidToken       = errors.New("invalid token")
	ErrTokenExpired       = errors.New("token expired")
	ErrOAuth2Disabled     = errors.New("oauth2 authentication is disabled")
	ErrInvalidOAuth2State = errors.New("invalid or expired oauth2 state")
)

// HashPassword hashes raw with PBKDF2-HMAC-SHA256 (210,000 iterations, 16-byte
// random salt) and encodes it as:
// $pbkdf2-sha256$i=210000$<salt_b64>$<hash_b64>.
func HashPassword(raw string) (string, error) {
	if utf8.RuneCountInString(raw) < MinPasswordLength {
		return "", ErrPasswordTooShort
	}
	salt := make([]byte, pbkdf2SaltLen)
	_, _ = rand.Read(salt)
	dk, err := pbkdf2.Key(sha256.New, raw, salt, pbkdf2Iterations, pbkdf2KeyLen)
	if err != nil {
		return "", fmt.Errorf("derive password key: %w", err)
	}
	return fmt.Sprintf("$%s$i=%d$%s$%s",
		pbkdf2Algorithm,
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

// VerifyPassword reports whether raw matches an encoded PBKDF2-SHA256 password hash
// using a constant-time comparison.
func VerifyPassword(raw, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 5 || parts[0] != "" || parts[1] != pbkdf2Algorithm {
		return false
	}
	iterStr, ok := strings.CutPrefix(parts[2], "i=")
	if !ok {
		return false
	}
	iterations, err := strconv.Atoi(iterStr)
	if err != nil || iterations <= 0 || iterations > pbkdf2MaxIterations {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(salt) == 0 {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(expected) == 0 {
		return false
	}
	derived, err := pbkdf2.Key(sha256.New, raw, salt, iterations, len(expected))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(derived, expected) == 1
}
