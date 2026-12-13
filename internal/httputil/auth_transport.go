package httputil

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/icholy/digest"
)

// NewDigestOrBasicTransport returns an http.RoundTripper that authenticates
// requests using HTTP Digest authentication (caching nonces/challenges per host
// for 1-RTT steady-state requests via github.com/icholy/digest) and falls back
// cleanly to HTTP Basic authentication when a 401 WWW-Authenticate response
// advertises Basic without Digest.
func NewDigestOrBasicTransport(base http.RoundTripper, username, password string) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	if username == "" && password == "" {
		return base
	}
	return &digestOrBasicTransport{
		base:     base,
		username: username,
		password: password,
		digestTr: &digest.Transport{
			Username:  username,
			Password:  password,
			Transport: base,
		},
		basicHosts: make(map[string]struct{}),
	}
}

type digestOrBasicTransport struct {
	base     http.RoundTripper
	username string
	password string
	digestTr *digest.Transport

	mu         sync.RWMutex
	basicHosts map[string]struct{}
}

func (t *digestOrBasicTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// If caller already set an explicit Authorization header, pass through.
	if req.Header.Get("Authorization") != "" {
		return t.base.RoundTrip(req)
	}

	cloneFn, err := requestCloner(req)
	if err != nil {
		return nil, err
	}
	host := req.URL.Hostname()

	// If this host previously required Basic-only auth, send Basic preemptively (1 RTT).
	if t.isBasicHost(host) {
		basicReq, err := cloneFn()
		if err != nil {
			return nil, err
		}
		basicReq.SetBasicAuth(t.username, t.password)
		res, err := t.base.RoundTrip(basicReq)
		if err != nil || res.StatusCode != http.StatusUnauthorized || !hasAuthScheme(res.Header.Values("WWW-Authenticate"), "digest") {
			return res, err
		}
		// Host switched to Digest; clear cached Basic entry and fall through to Digest.
		DrainAndClose(res.Body, defaultDrainLimit)
		t.setBasicHost(host, false)
	}

	first, err := cloneFn()
	if err != nil {
		return nil, err
	}
	res, err := t.digestTr.RoundTrip(first)
	if err != nil {
		return res, err
	}
	if res.StatusCode != http.StatusUnauthorized {
		return res, nil
	}

	challenges := res.Header.Values("WWW-Authenticate")
	if !hasAuthScheme(challenges, "basic") || hasAuthScheme(challenges, "digest") {
		return res, nil
	}

	DrainAndClose(res.Body, defaultDrainLimit)
	t.setBasicHost(host, true)

	retryReq, err := cloneFn()
	if err != nil {
		return nil, err
	}
	retryReq.SetBasicAuth(t.username, t.password)
	return t.base.RoundTrip(retryReq)
}

// CloseIdleConnections forwards idle connection cleanup to the underlying transport.
func (t *digestOrBasicTransport) CloseIdleConnections() {
	t.digestTr.CloseIdleConnections()
}

func (t *digestOrBasicTransport) isBasicHost(host string) bool {
	t.mu.RLock()
	_, ok := t.basicHosts[host]
	t.mu.RUnlock()
	return ok
}

func (t *digestOrBasicTransport) setBasicHost(host string, basic bool) {
	t.mu.Lock()
	if basic {
		t.basicHosts[host] = struct{}{}
	} else {
		delete(t.basicHosts, host)
	}
	t.mu.Unlock()
}

func requestCloner(req *http.Request) (func() (*http.Request, error), error) {
	getBody := req.GetBody
	if getBody == nil {
		var payload []byte
		if req.Body != nil && req.Body != http.NoBody {
			var err error
			payload, err = io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			if err := req.Body.Close(); err != nil {
				return nil, err
			}
		}
		getBody = func() (io.ReadCloser, error) { //nolint:unparam // signature required by http.Request.GetBody
			if len(payload) == 0 {
				return http.NoBody, nil
			}
			return io.NopCloser(bytes.NewReader(payload)), nil
		}
	}
	return func() (*http.Request, error) {
		clone := req.Clone(req.Context())
		body, err := getBody()
		if err != nil {
			return nil, err
		}
		clone.Body = body
		clone.GetBody = getBody
		return clone, nil
	}, nil
}

// hasAuthScheme reports whether any WWW-Authenticate header value advertises
// the given HTTP auth scheme (case-insensitive, e.g. "digest" or "basic").
func hasAuthScheme(headers []string, scheme string) bool {
	for _, h := range headers {
		// Split multiple comma-separated challenges conservatively while still
		// handling single-scheme headers like `Basic realm="cam"`.
		trimmed := strings.TrimSpace(h)
		if matchesSchemePrefix(trimmed, scheme) {
			return true
		}
		for part := range strings.SplitSeq(trimmed, ",") {
			p := strings.TrimSpace(part)
			if !strings.Contains(p, "=") && matchesSchemePrefix(p, scheme) {
				return true
			}
			// Handle `..., Basic realm="foo"` where the part has `scheme param=val`.
			if spaceIdx := strings.IndexAny(p, " \t"); spaceIdx > 0 {
				if strings.EqualFold(p[:spaceIdx], scheme) {
					return true
				}
			}
		}
	}
	return false
}

func matchesSchemePrefix(s, scheme string) bool {
	if len(s) < len(scheme) || !strings.EqualFold(s[:len(scheme)], scheme) {
		return false
	}
	if len(s) == len(scheme) {
		return true
	}
	next := s[len(scheme)]
	return next == ' ' || next == '\t' || next == ','
}
