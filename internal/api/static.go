package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/ghoti-cat/owl/web"
)

// spaHandler serves the embedded frontend bundle, falling back to index.html
// for client-side routes, or to web.FallbackHTML when no bundle is embedded.
func spaHandler() http.Handler {
	dist, err := web.DistFS()
	if err != nil || !web.HasBuiltUI() {
		return fallbackSPAHandler()
	}
	return newSPAHandler(dist)
}

func fallbackSPAHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte(web.FallbackHTML))
	})
}

func newSPAHandler(dist fs.FS) http.Handler {
	files := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" {
			if info, statErr := fs.Stat(dist, name); statErr == nil && !info.IsDir() {
				applyStaticAssetHeaders(w, name)
				files.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, dist, "index.html")
	})
}

func applyStaticAssetHeaders(w http.ResponseWriter, name string) {
	switch {
	case name == "manifest.webmanifest":
		w.Header().Set("Content-Type", "application/manifest+json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
	case name == "sw.js":
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Header().Set("Service-Worker-Allowed", "/")
	case strings.HasPrefix(name, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case name == "index.html":
		w.Header().Set("Cache-Control", "no-cache")
	}
}
