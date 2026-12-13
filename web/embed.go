// Package web embeds the compiled frontend static assets served by Owl.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// DistFS returns the embedded frontend asset filesystem rooted at web/dist.
func DistFS() (fs.FS, error) {
	return fs.Sub(distFS, "dist")
}

// HasBuiltUI reports whether a compiled frontend index.html is embedded.
func HasBuiltUI() bool {
	sub, err := DistFS()
	if err != nil {
		return false
	}
	info, err := fs.Stat(sub, "index.html")
	return err == nil && !info.IsDir()
}

// FallbackHTML is served when the Go server runs in API-only mode before
// frontend assets have been built and copied into web/dist.
const FallbackHTML = `<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0" />
  <title>Owl — Network Video Recorder</title>
  <style>
    body { font-family: system-ui, -apple-system, sans-serif; margin: 3rem auto; max-width: 680px; padding: 0 1.25rem; line-height: 1.6; color: #1f2937; }
    code { background: #ecf4f2; padding: 0.15rem 0.4rem; border-radius: 4px; font-size: 0.92em; color: #007a62; }
    .card { border: 1px solid #d1e7e2; border-radius: 10px; padding: 1.25rem 1.5rem; background: #f8fbfa; }
  </style>
</head>
<body>
  <div class="card">
    <h1>Owl NVR Server Running</h1>
    <p>The REST API is active at <code>/api/v1</code> (liveness probe: <a href="/api/v1/healthz"><code>/api/v1/healthz</code></a>), but the compiled frontend bundle is not embedded in <code>web/dist</code> yet.</p>
    <p>Run <code>make build</code> to build the frontend and embed it into the Owl binary, or run the Vite dev server with <code>npm --prefix frontend run dev</code>.</p>
  </div>
</body>
</html>
`
