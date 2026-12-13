package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSPAHandlerPWAHeaders(t *testing.T) {
	t.Parallel()

	dist := fstest.MapFS{
		"index.html":           &fstest.MapFile{Data: []byte("<!doctype html><html><body>owl</body></html>")},
		"manifest.webmanifest": &fstest.MapFile{Data: []byte(`{"name":"Owl NVR"}`)},
		"sw.js":                &fstest.MapFile{Data: []byte("self.addEventListener('fetch', () => {});")},
		"assets/app-abc123.js": &fstest.MapFile{Data: []byte("console.log('owl');")},
	}
	h := newSPAHandler(dist)

	cases := []struct {
		name            string
		path            string
		wantStatus      int
		wantContentType string
		wantCache       string
		wantSWAllowed   string
		wantBodySubstr  string
	}{
		{
			name:            "manifest serves application/manifest+json with no-cache",
			path:            "/manifest.webmanifest",
			wantStatus:      http.StatusOK,
			wantContentType: "application/manifest+json; charset=utf-8",
			wantCache:       "no-cache",
			wantBodySubstr:  `"Owl NVR"`,
		},
		{
			name:            "service worker serves no-store and root scope header",
			path:            "/sw.js",
			wantStatus:      http.StatusOK,
			wantContentType: "application/javascript; charset=utf-8",
			wantCache:       "no-cache, no-store, must-revalidate",
			wantSWAllowed:   "/",
			wantBodySubstr:  "addEventListener",
		},
		{
			name:           "hashed assets serve immutable cache control",
			path:           "/assets/app-abc123.js",
			wantStatus:     http.StatusOK,
			wantCache:      "public, max-age=31536000, immutable",
			wantBodySubstr: "console.log",
		},
		{
			name:           "root serves index.html with no-cache",
			path:           "/",
			wantStatus:     http.StatusOK,
			wantCache:      "no-cache",
			wantBodySubstr: "owl",
		},
		{
			name:           "client-side route falls back to index.html with no-cache",
			path:           "/live",
			wantStatus:     http.StatusOK,
			wantCache:      "no-cache",
			wantBodySubstr: "owl",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantContentType != "" && rec.Header().Get("Content-Type") != tc.wantContentType {
				t.Fatalf("Content-Type = %q, want %q", rec.Header().Get("Content-Type"), tc.wantContentType)
			}
			if rec.Header().Get("Cache-Control") != tc.wantCache {
				t.Fatalf("Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), tc.wantCache)
			}
			if tc.wantSWAllowed != "" && rec.Header().Get("Service-Worker-Allowed") != tc.wantSWAllowed {
				t.Fatalf("Service-Worker-Allowed = %q, want %q", rec.Header().Get("Service-Worker-Allowed"), tc.wantSWAllowed)
			}
			if tc.wantBodySubstr != "" && !strings.Contains(rec.Body.String(), tc.wantBodySubstr) {
				t.Fatalf("body %q does not contain %q", rec.Body.String(), tc.wantBodySubstr)
			}
		})
	}
}

func TestFallbackSPAHandlerSetsNoCache(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	fallbackSPAHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want %q", got, "no-cache")
	}
	if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("Content-Type = %q, want %q", got, "text/html; charset=utf-8")
	}
}
