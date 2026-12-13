// Package httputil provides shared HTTP URL validation, credential redaction,
// response body helpers, and Digest+Basic HTTP authentication transport.
package httputil

import (
	"errors"
	"net/url"
	"strings"
)

// ValidateHTTPURL verifies that raw is a valid http:// or https:// URL with a
// non-empty host.
func ValidateHTTPURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("must be a valid http or https URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("must be a valid http or https URL")
	}
	return nil
}

// IsHTTPURL reports whether raw is a valid http:// or https:// URL with a
// non-empty host.
func IsHTTPURL(raw string) bool {
	return ValidateHTTPURL(raw) == nil
}

// splitMalformedAuthority extracts scheme+prefix, userinfo, hostPort, and
// path/query/fragment suffix from a URL containing unescaped characters in its
// userinfo that caused url.Parse to fail.
func splitMalformedAuthority(trimmed string) (prefix, userInfo, hostPort, suffix string, ok bool) {
	schemeSep := strings.Index(trimmed, "://")
	if schemeSep < 0 {
		return "", "", "", "", false
	}
	rest := trimmed[schemeSep+3:]
	pathIdx := strings.IndexAny(rest, "/?#")
	authority := rest
	if pathIdx >= 0 {
		authority = rest[:pathIdx]
		suffix = rest[pathIdx:]
	}
	atIdx := strings.LastIndexByte(authority, '@')
	if atIdx < 0 {
		return "", "", "", "", false
	}
	return trimmed[:schemeSep+3], authority[:atIdx], authority[atIdx+1:], suffix, true
}

// MaskURLCredentials masks any password embedded in raw so RTSP/HTTP
// credentials are never leaked in API responses or logs.
func MaskURLCredentials(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err == nil {
		if u.User == nil {
			return trimmed
		}
		if _, hasPassword := u.User.Password(); !hasPassword {
			return trimmed
		}
		return u.Redacted()
	}
	// Fallback for malformed URLs containing unescaped password characters.
	prefix, userInfo, hostPort, suffix, ok := splitMalformedAuthority(trimmed)
	if !ok {
		return trimmed
	}
	if user, _, hasColon := strings.Cut(userInfo, ":"); hasColon {
		return prefix + user + ":xxxxx@" + hostPort + suffix
	}
	return trimmed
}

// StripURLCredentials removes any embedded userinfo (username and password)
// from raw so protocol-discovered URIs do not leak secrets or emit ":xxxxx@"
// placeholders when credentials are stored separately.
func StripURLCredentials(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err == nil {
		if u.User == nil {
			return trimmed
		}
		u.User = nil
		return u.String()
	}
	prefix, _, hostPort, suffix, ok := splitMalformedAuthority(trimmed)
	if !ok {
		return trimmed
	}
	return prefix + hostPort + suffix
}

// PreserveMaskedURL prevents a UI round-trip of redacted URLs (containing
// ":xxxxx@") from overwriting a stored URL's real embedded password. To prevent
// credential exfiltration across host changes, the existing password is only
// restored when scheme, host, and username all match oldURL.
func PreserveMaskedURL(newURL, oldURL string) string {
	trimmed := strings.TrimSpace(newURL)
	if trimmed == "" || oldURL == "" {
		return trimmed
	}
	if trimmed == MaskURLCredentials(oldURL) {
		return oldURL
	}
	subU, subErr := url.Parse(trimmed)
	exU, exErr := url.Parse(oldURL)
	if subErr != nil || exErr != nil || subU.User == nil || exU.User == nil {
		return trimmed
	}
	if !strings.EqualFold(subU.Scheme, exU.Scheme) ||
		!strings.EqualFold(subU.Host, exU.Host) ||
		subU.User.Username() != exU.User.Username() {
		return trimmed
	}
	if subPass, hasSubPass := subU.User.Password(); hasSubPass && subPass == "xxxxx" {
		if exPass, hasExPass := exU.User.Password(); hasExPass && exPass != "" {
			subU.User = url.UserPassword(subU.User.Username(), exPass)
			return subU.String()
		}
	}
	return trimmed
}

// InjectURLCredentials embeds username and password into rawURL when rawURL
// carries no userinfo (and username is non-empty), or replaces a missing or
// redacted ":xxxxx@" password when the embedded username matches.
func InjectURLCredentials(rawURL, username, password string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	if u.User != nil {
		if pass, hasPass := u.User.Password(); (!hasPass || pass == "xxxxx") && password != "" && (username == "" || u.User.Username() == username) {
			u.User = url.UserPassword(u.User.Username(), password)
			return u.String()
		}
		return rawURL
	}
	if username == "" {
		return rawURL
	}
	u.User = url.UserPassword(username, password)
	return u.String()
}
