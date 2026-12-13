// Package detector implements Owl's pure-Go Frigate-style motion-gated YOLO
// object detection coordinator, local luminance-grid motion gate, bounding-box
// JPEG annotator, and managed/remote inference worker client.
package detector

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"
)

// Detection represents a single normalized object detection returned by the
// YOLO inference worker. Box coordinates are normalized [x1, y1, x2, y2] in
// the range [0.0, 1.0].
type Detection struct {
	Label      string     `json:"label"`
	Confidence float64    `json:"confidence"`
	Box        [4]float64 `json:"box"`
}

// Status reports the current health and active hardware acceleration backend
// of the object detection service.
type Status struct {
	Enabled      bool   `json:"enabled"`
	Ready        bool   `json:"ready"`
	Backend      string `json:"backend"`
	Engine       string `json:"engine"`
	ActiveDevice string `json:"active_device"`
	DeviceName   string `json:"device_name"`
	ModelPath    string `json:"model_path"`
	LastError    string `json:"last_error"`
}

// EventCallback is invoked whenever object detection passes filtering and
// per-(camera, label) cooldown deduplication.
type EventCallback func(cameraID string, primaryLabel string, summary string, annotatedJPEG []byte, detections []Detection)

// CameraConfig overrides global object detection filtering for a single camera.
type CameraConfig struct {
	Enabled       bool
	MinConfidence float64  // 0 = use global Options.MinConfidence
	Labels        []string // empty = use global Options.Labels
}

// Options configures a detector Service without coupling to internal/config.
type Options struct {
	Enabled       bool
	Backend       string // "managed" | "remote"
	PythonBinary  string
	ScriptPath    string
	Endpoint      string
	ModelPath     string
	CacheDir      string
	Device        string // "AUTO" | "GPU" | "CPU"
	SampleFPS     int
	MinConfidence float64
	MotionGated   bool
	Labels        []string
	EventCooldown time.Duration
	FetchFrame    func(ctx context.Context, cameraID string) ([]byte, error)
	OnDetection   EventCallback
	Logger        *slog.Logger
	HTTPClient    *http.Client
}

// FormatSummary builds a concise human-readable summary of detections
// (e.g., "person (92%), dog (84%)").
func FormatSummary(detections []Detection) string {
	if len(detections) == 0 {
		return ""
	}
	parts := make([]string, 0, len(detections))
	for _, d := range detections {
		pct := int(math.Round(d.Confidence * 100))
		parts = append(parts, fmt.Sprintf("%s (%d%%)", strings.TrimSpace(d.Label), pct))
	}
	return strings.Join(parts, ", ")
}
