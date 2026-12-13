package httputil

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/icholy/digest"
)

func TestValidateAndIsHTTPURL(t *testing.T) {
	valid := []string{
		"http://192.0.2.10",
		"https://192.0.2.10:8443/path?x=1",
		"  https://nvr.example.invalid/api  ",
	}
	for _, raw := range valid {
		if err := ValidateHTTPURL(raw); err != nil {
			t.Errorf("ValidateHTTPURL(%q) = %v, want nil", raw, err)
		}
		if !IsHTTPURL(raw) {
			t.Errorf("IsHTTPURL(%q) = false, want true", raw)
		}
	}

	invalid := []string{
		"",
		"   ",
		"ftp://192.0.2.10/file",
		"rtsp://192.0.2.10:554/stream1",
		"http://",
		"/relative/path",
		"://bad",
	}
	for _, raw := range invalid {
		if err := ValidateHTTPURL(raw); err == nil {
			t.Errorf("ValidateHTTPURL(%q) = nil, want error", raw)
		}
		if IsHTTPURL(raw) {
			t.Errorf("IsHTTPURL(%q) = true, want false", raw)
		}
	}
}

func TestMaskPreserveAndInjectURLCredentials(t *testing.T) {
	if got := MaskURLCredentials("rtsp://admin:s3cr3t@192.0.2.10:554/stream1"); got != "rtsp://admin:xxxxx@192.0.2.10:554/stream1" {
		t.Fatalf("MaskURLCredentials valid = %q", got)
	}
	if got := MaskURLCredentials("rtsp://admin@192.0.2.10:554/stream1"); got != "rtsp://admin@192.0.2.10:554/stream1" {
		t.Fatalf("MaskURLCredentials user-only = %q", got)
	}
	if got := MaskURLCredentials("rtsp://admin:p@ss%ZZ@192.0.2.10:554/stream1"); got != "rtsp://admin:xxxxx@192.0.2.10:554/stream1" {
		t.Fatalf("MaskURLCredentials malformed = %q", got)
	}
	if got := MaskURLCredentials("   "); got != "" {
		t.Fatalf("MaskURLCredentials blank = %q, want empty", got)
	}

	stored := "rtsp://admin:realpass@192.0.2.10:554/stream1"
	redacted := MaskURLCredentials(stored)
	if got := PreserveMaskedURL(redacted, stored); got != stored {
		t.Fatalf("PreserveMaskedURL identical redacted = %q, want %q", got, stored)
	}
	if got := PreserveMaskedURL("rtsp://admin:xxxxx@192.0.2.10:554/stream2", stored); got != "rtsp://admin:realpass@192.0.2.10:554/stream2" {
		t.Fatalf("PreserveMaskedURL same host/user new path = %q", got)
	}
	// Host change must NOT restore the stored password.
	if got := PreserveMaskedURL("rtsp://admin:xxxxx@192.0.2.99:554/stream1", stored); got != "rtsp://admin:xxxxx@192.0.2.99:554/stream1" {
		t.Fatalf("PreserveMaskedURL host changed leaked password: %q", got)
	}
	// Explicit new password must be kept.
	if got := PreserveMaskedURL("rtsp://admin:newpass@192.0.2.10:554/stream1", stored); got != "rtsp://admin:newpass@192.0.2.10:554/stream1" {
		t.Fatalf("PreserveMaskedURL new password = %q", got)
	}

	if got := InjectURLCredentials("rtsp://192.0.2.10:554/stream1", "cam", "pw"); got != "rtsp://cam:pw@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials = %q", got)
	}
	if got := InjectURLCredentials("rtsp://existing:old@192.0.2.10:554/stream1", "cam", "pw"); got != "rtsp://existing:old@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials overwrote existing creds: %q", got)
	}
	if got := InjectURLCredentials("rtsp://192.0.2.10:554/stream1", "", "pw"); got != "rtsp://192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials empty username modified URL: %q", got)
	}
	if got := InjectURLCredentials("rtsp://cam:xxxxx@192.0.2.10:554/stream1", "cam", "realpw"); got != "rtsp://cam:realpw@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials masked password same user = %q", got)
	}
	if got := InjectURLCredentials("rtsp://cam@192.0.2.10:554/stream1", "cam", "realpw"); got != "rtsp://cam:realpw@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials user-only URL = %q", got)
	}
	if got := InjectURLCredentials("rtsp://cam:xxxxx@192.0.2.10:554/stream1", "", "realpw"); got != "rtsp://cam:realpw@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials masked password empty username = %q", got)
	}
	if got := InjectURLCredentials("rtsp://other:xxxxx@192.0.2.10:554/stream1", "cam", "realpw"); got != "rtsp://other:xxxxx@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials masked password mismatched user modified URL: %q", got)
	}
	if got := InjectURLCredentials("rtsp://cam:xxxxx@192.0.2.10:554/stream1", "cam", ""); got != "rtsp://cam:xxxxx@192.0.2.10:554/stream1" {
		t.Fatalf("InjectURLCredentials empty password modified masked URL: %q", got)
	}

	if got := StripURLCredentials("rtsp://admin:s3cr3t@192.0.2.10:554/stream1?x=1"); got != "rtsp://192.0.2.10:554/stream1?x=1" {
		t.Fatalf("StripURLCredentials valid = %q", got)
	}
	if got := StripURLCredentials("rtsp://admin@192.0.2.10:554/stream1"); got != "rtsp://192.0.2.10:554/stream1" {
		t.Fatalf("StripURLCredentials user-only = %q", got)
	}
	if got := StripURLCredentials("rtsp://192.0.2.10:554/stream1"); got != "rtsp://192.0.2.10:554/stream1" {
		t.Fatalf("StripURLCredentials no userinfo = %q", got)
	}
	if got := StripURLCredentials("rtsp://admin:p@ss%ZZ@192.0.2.10:554/stream1"); got != "rtsp://192.0.2.10:554/stream1" {
		t.Fatalf("StripURLCredentials malformed = %q", got)
	}
	if got := StripURLCredentials("   "); got != "" {
		t.Fatalf("StripURLCredentials blank = %q, want empty", got)
	}
}

type trackingReadCloser struct {
	io.Reader
	closed bool
}

func (t *trackingReadCloser) Close() error {
	t.closed = true
	return nil
}

func TestBodyHelpers(t *testing.T) {
	DrainAndClose(nil, 10)
	if got := ReadErrorSnippet(nil, 10); got != "" {
		t.Fatalf("ReadErrorSnippet(nil) = %q, want empty", got)
	}

	rc := &trackingReadCloser{Reader: strings.NewReader("0123456789abcdef")}
	DrainAndClose(rc, 6)
	if !rc.closed {
		t.Fatal("DrainAndClose did not close ReadCloser")
	}
	rem, _ := io.ReadAll(rc)
	if string(rem) != "6789abcdef" {
		t.Fatalf("DrainAndClose remaining = %q, want %q", string(rem), "6789abcdef")
	}

	if got := ReadErrorSnippet(strings.NewReader("  error message here  "), 10); got != "error me" {
		t.Fatalf("ReadErrorSnippet truncated = %q, want %q", got, "error me")
	}
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func verifyDigestHeader(r *http.Request, realm, nonce, username, password string) (int, bool) {
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Digest ") {
		return 0, false
	}
	cred, err := digest.ParseCredentials(auth)
	if err != nil {
		return 0, false
	}
	if cred.Username != username || cred.Realm != realm || cred.Nonce != nonce {
		return 0, false
	}
	ha1 := md5Hex(fmt.Sprintf("%s:%s:%s", username, realm, password))
	ha2 := md5Hex(fmt.Sprintf("%s:%s", r.Method, cred.URI))
	ncStr := fmt.Sprintf("%08x", cred.Nc)
	want := md5Hex(fmt.Sprintf("%s:%s:%s:%s:%s:%s", ha1, nonce, ncStr, cred.Cnonce, cred.QOP, ha2))
	return cred.Nc, strings.EqualFold(cred.Response, want)
}

func TestDigestTransportCachesChallengeFor1RTT(t *testing.T) {
	const (
		realm = "owl-cam"
		nonce = "fixed-test-nonce-1234"
		user  = "camadmin"
		pass  = "camsecret"
	)

	var totalHits atomic.Int32
	var challengeHits atomic.Int32
	var lastNC atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		nc, ok := verifyDigestHeader(r, realm, nonce, user, pass)
		if !ok {
			challengeHits.Add(1)
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth", algorithm=MD5`, realm, nonce))
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("unauthorized"))
			return
		}
		lastNC.Store(int32(nc))
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "ok:%s", string(body))
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: NewDigestOrBasicTransport(srv.Client().Transport, user, pass),
	}

	// First request: 1 unauth 401 challenge + 1 authenticated retry = 2 RTTs.
	req1, err := http.NewRequest(http.MethodPost, srv.URL+"/onvif/device_service", bytes.NewReader([]byte("<soap>1</soap>")))
	if err != nil {
		t.Fatal(err)
	}
	resp1, err := client.Do(req1)
	if err != nil {
		t.Fatalf("req1 failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || string(body1) != "ok:<soap>1</soap>" {
		t.Fatalf("req1 = %d %q, want 200 ok:<soap>1</soap>", resp1.StatusCode, string(body1))
	}
	if totalHits.Load() != 2 || challengeHits.Load() != 1 || lastNC.Load() != 1 {
		t.Fatalf("after req1: hits=%d challenges=%d nc=%d, want 2, 1, 1", totalHits.Load(), challengeHits.Load(), lastNC.Load())
	}

	// Second request: must reuse cached Digest challenge in 1 RTT with NO 401!
	req2, err := http.NewRequest(http.MethodPost, srv.URL+"/onvif/events", io.NopCloser(strings.NewReader("<soap>2</soap>")))
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("req2 failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || string(body2) != "ok:<soap>2</soap>" {
		t.Fatalf("req2 = %d %q, want 200 ok:<soap>2</soap>", resp2.StatusCode, string(body2))
	}
	if totalHits.Load() != 3 || challengeHits.Load() != 1 || lastNC.Load() != 2 {
		t.Fatalf("after req2: hits=%d challenges=%d nc=%d, want 3, 1, 2 (1-RTT cached Digest)", totalHits.Load(), challengeHits.Load(), lastNC.Load())
	}
}

func TestDigestOrBasicTransportBasicFallback(t *testing.T) {
	const (
		user = "basicuser"
		pass = "basicpass"
	)

	var totalHits atomic.Int32
	var challengeHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalHits.Add(1)
		body, _ := io.ReadAll(r.Body)
		u, p, ok := r.BasicAuth()
		if !ok || u != user || p != pass {
			challengeHits.Add(1)
			w.Header().Set("WWW-Authenticate", `Basic realm="legacy-cam"`)
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("basic required"))
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "basic-ok:%s", string(body))
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: NewDigestOrBasicTransport(srv.Client().Transport, user, pass),
	}

	// First request triggers Basic fallback on 401 and replays POST body.
	req1, err := http.NewRequest(http.MethodPost, srv.URL+"/snapshot.jpg", io.NopCloser(strings.NewReader("payload-1")))
	if err != nil {
		t.Fatal(err)
	}
	resp1, err := client.Do(req1)
	if err != nil {
		t.Fatalf("req1 failed: %v", err)
	}
	body1, _ := io.ReadAll(resp1.Body)
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || string(body1) != "basic-ok:payload-1" {
		t.Fatalf("req1 = %d %q, want 200 basic-ok:payload-1", resp1.StatusCode, string(body1))
	}
	if totalHits.Load() != 2 || challengeHits.Load() != 1 {
		t.Fatalf("after req1: hits=%d challenges=%d, want 2, 1", totalHits.Load(), challengeHits.Load())
	}

	// Second request succeeds in 1 RTT using cached Basic-only host state.
	req2, err := http.NewRequest(http.MethodPost, srv.URL+"/snapshot.jpg", bytes.NewReader([]byte("payload-2")))
	if err != nil {
		t.Fatal(err)
	}
	resp2, err := client.Do(req2)
	if err != nil {
		t.Fatalf("req2 failed: %v", err)
	}
	body2, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || string(body2) != "basic-ok:payload-2" {
		t.Fatalf("req2 = %d %q, want 200 basic-ok:payload-2", resp2.StatusCode, string(body2))
	}
	if totalHits.Load() != 3 || challengeHits.Load() != 1 {
		t.Fatalf("after req2: hits=%d challenges=%d, want 3, 1", totalHits.Load(), challengeHits.Load())
	}

	// Wrong password returns 401 without looping.
	badClient := &http.Client{
		Transport: NewDigestOrBasicTransport(srv.Client().Transport, user, "wrongpass"),
	}
	badResp, err := badClient.Get(srv.URL + "/snapshot.jpg")
	if err != nil {
		t.Fatalf("badClient.Get failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("badClient status = %d, want 401", badResp.StatusCode)
	}
}

func TestDigestOrBasicTransportPrefersDigestOverBasic(t *testing.T) {
	const (
		realm = "dual-cam"
		nonce = "dual-nonce-9876"
		user  = "dual"
		pass  = "secret"
	)

	var sawBasic atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			sawBasic.Store(true)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if _, ok := verifyDigestHeader(r, realm, nonce, user, pass); !ok {
			w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", nonce="%s", qop="auth"`, realm, nonce))
			w.Header().Add("WWW-Authenticate", fmt.Sprintf(`Basic realm="%s"`, realm))
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: NewDigestOrBasicTransport(srv.Client().Transport, user, pass),
	}
	resp, err := client.Get(srv.URL + "/snap")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if sawBasic.Load() {
		t.Fatal("transport sent Basic auth even though Digest was advertised")
	}
}
