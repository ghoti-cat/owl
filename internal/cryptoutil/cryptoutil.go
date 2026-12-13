// Package cryptoutil provides shared cryptographic randomness, hashing, and
// HMAC helpers used across Owl packages.
package cryptoutil

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"
)

// RandomBytes returns n cryptographically random bytes, or nil when n <= 0.
func RandomBytes(n int) []byte {
	if n <= 0 {
		return nil
	}
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return buf
}

// RandomHex returns a lowercase hex-encoded string of nBytes random bytes.
func RandomHex(nBytes int) string {
	return hex.EncodeToString(RandomBytes(nBytes))
}

// RandomBase64URL returns an unpadded URL-safe base64 string of nBytes random bytes.
func RandomBase64URL(nBytes int) string {
	return base64.RawURLEncoding.EncodeToString(RandomBytes(nBytes))
}

// SHA256Hex returns the lowercase hexadecimal SHA-256 digest of s.
func SHA256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// SHA256UpperHex returns the uppercase hexadecimal SHA-256 digest of s.
func SHA256UpperHex(s string) string {
	return strings.ToUpper(SHA256Hex(s))
}

// MD5UpperHex returns the uppercase hexadecimal MD5 digest of s.
// Used only for compatibility with legacy camera authentication protocols.
func MD5UpperHex(s string) string {
	sum := md5.Sum([]byte(s))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// HMACSHA256 computes the raw HMAC-SHA256 digest of data under key.
func HMACSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}
