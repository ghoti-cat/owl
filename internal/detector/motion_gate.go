package detector

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"sync"
)

const (
	motionGridWidth     = 64
	motionGridHeight    = 36
	motionGridCells     = motionGridWidth * motionGridHeight
	motionEMAAlpha      = 0.15
	motionLumaThreshold = 22.0
	motionChangedRatio  = 0.012
)

type cameraGridState struct {
	initialized bool
	background  [motionGridCells]float64
}

// MotionGate performs lightweight per-camera Stage-1 motion detection by
// comparing a 64x36 grayscale luminance grid against an exponential moving
// background model.
type MotionGate struct {
	mu      sync.Mutex
	cameras map[string]*cameraGridState
}

// NewMotionGate creates a new pure-Go luminance-grid motion gate.
func NewMotionGate() *MotionGate {
	return &MotionGate{
		cameras: make(map[string]*cameraGridState),
	}
}

// EvaluateJPEG decodes a JPEG frame and reports whether sufficient grid cells
// changed relative to the camera's moving background, along with the fraction
// of changed cells in [0.0, 1.0].
func (g *MotionGate) EvaluateJPEG(cameraID string, rawJPEG []byte) (bool, float64, error) {
	img, err := jpeg.Decode(bytes.NewReader(rawJPEG))
	if err != nil {
		return false, 0, fmt.Errorf("decode jpeg for motion gate: %w", err)
	}
	triggered, ratio := g.EvaluateImage(cameraID, img)
	return triggered, ratio, nil
}

// EvaluateImage samples img onto the 64x36 luminance grid, compares against
// the camera's EMA background, updates the background, and returns whether
// motion exceeded the threshold.
func (g *MotionGate) EvaluateImage(cameraID string, img image.Image) (bool, float64) {
	var sample [motionGridCells]float64
	if !sampleLuminanceGrid(img, &sample) {
		return false, 0
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	st, ok := g.cameras[cameraID]
	if !ok {
		st = &cameraGridState{}
		g.cameras[cameraID] = st
	}

	if !st.initialized {
		st.background = sample
		st.initialized = true
		return false, 0
	}

	changed := 0
	for i := range motionGridCells {
		diff := math.Abs(sample[i] - st.background[i])
		if diff >= motionLumaThreshold {
			changed++
		}
		st.background[i] = st.background[i]*(1.0-motionEMAAlpha) + sample[i]*motionEMAAlpha
	}

	ratio := float64(changed) / float64(motionGridCells)
	return ratio >= motionChangedRatio, ratio
}

// Reset discards the moving background state for cameraID.
func (g *MotionGate) Reset(cameraID string) {
	g.mu.Lock()
	delete(g.cameras, cameraID)
	g.mu.Unlock()
}

func sampleLuminanceGrid(img image.Image, out *[motionGridCells]float64) bool {
	if img == nil {
		return false
	}
	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return false
	}

	if ycbcr, ok := img.(*image.YCbCr); ok {
		for gy := range motionGridHeight {
			sy := bounds.Min.Y + (gy*h)/motionGridHeight
			for gx := range motionGridWidth {
				sx := bounds.Min.X + (gx*w)/motionGridWidth
				out[gy*motionGridWidth+gx] = float64(ycbcr.Y[ycbcr.YOffset(sx, sy)])
			}
		}
		return true
	}

	for gy := range motionGridHeight {
		sy := bounds.Min.Y + (gy*h)/motionGridHeight
		for gx := range motionGridWidth {
			sx := bounds.Min.X + (gx*w)/motionGridWidth
			r, g, b, _ := img.At(sx, sy).RGBA()
			// Convert 16-bit RGBA channels to 8-bit Rec.601 luminance.
			r8 := float64(r >> 8)
			g8 := float64(g >> 8)
			b8 := float64(b >> 8)
			out[gy*motionGridWidth+gx] = 0.299*r8 + 0.587*g8 + 0.114*b8
		}
	}
	return true
}
