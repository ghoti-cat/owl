package detector

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const annotateJPEGQuality = 88

var (
	colorTeal    = color.RGBA{R: 0x00, G: 0xb8, B: 0x94, A: 0xff}
	colorAmber   = color.RGBA{R: 0xf5, G: 0x9e, B: 0x0b, A: 0xff}
	colorSkyBlue = color.RGBA{R: 0x38, G: 0xbd, B: 0xf8, A: 0xff}
	colorWhite   = color.RGBA{R: 0xff, G: 0xff, B: 0xff, A: 0xff}
	colorDarkInk = color.RGBA{R: 0x0f, G: 0x17, B: 0x2a, A: 0xff}
)

// AnnotateJPEG draws crisp colored bounding boxes and filled label pills onto
// rawJPEG and re-encodes it as a quality-88 JPEG.
func AnnotateJPEG(rawJPEG []byte, detections []Detection) ([]byte, error) {
	if len(detections) == 0 {
		return bytes.Clone(rawJPEG), nil
	}

	src, err := jpeg.Decode(bytes.NewReader(rawJPEG))
	if err != nil {
		return nil, fmt.Errorf("decode jpeg for annotation: %w", err)
	}

	bounds := src.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid image dimensions %dx%d", w, h)
	}

	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(canvas, canvas.Bounds(), src, bounds.Min, draw.Src)

	thickness := 2
	if max(w, h) >= 900 {
		thickness = 3
	}

	for _, det := range detections {
		x1 := clampNonNeg(int(math.Round(det.Box[0]*float64(w))), w-1)
		y1 := clampNonNeg(int(math.Round(det.Box[1]*float64(h))), h-1)
		x2 := clampNonNeg(int(math.Round(det.Box[2]*float64(w))), w-1)
		y2 := clampNonNeg(int(math.Round(det.Box[3]*float64(h))), h-1)
		if x2 <= x1 || y2 <= y1 {
			continue
		}

		boxColor, inkColor := boxPaletteForLabel(det.Label)
		drawRectBorder(canvas, x1, y1, x2, y2, thickness, boxColor)

		pct := clampNonNeg(int(math.Round(det.Confidence*100)), 100)
		caption := fmt.Sprintf("%s %d%%", strings.ToUpper(strings.TrimSpace(det.Label)), pct)
		drawLabelPill(canvas, x1, y1, caption, boxColor, inkColor)
	}

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: annotateJPEGQuality}); err != nil {
		return nil, fmt.Errorf("encode annotated jpeg: %w", err)
	}
	return buf.Bytes(), nil
}

func boxPaletteForLabel(label string) (bg color.RGBA, ink color.RGBA) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "cat", "dog", "bird", "horse", "sheep", "cow", "bear", "pet":
		return colorAmber, colorDarkInk
	case "car", "truck", "bus", "bicycle", "motorcycle", "vehicle":
		return colorSkyBlue, colorDarkInk
	default:
		return colorTeal, colorWhite
	}
}

func drawRectBorder(img *image.RGBA, x1, y1, x2, y2, thickness int, c color.RGBA) {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	// Top & bottom edges.
	fillRect(img, image.Rect(x1, y1, x2+1, min(y1+thickness, h)), c)
	fillRect(img, image.Rect(x1, max(y2-thickness+1, 0), x2+1, y2+1), c)
	// Left & right edges.
	fillRect(img, image.Rect(x1, y1, min(x1+thickness, w), y2+1), c)
	fillRect(img, image.Rect(max(x2-thickness+1, 0), y1, x2+1, y2+1), c)
}

func drawLabelPill(img *image.RGBA, x, y int, text string, bg, ink color.RGBA) {
	if text == "" {
		return
	}
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()

	drawer := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(ink),
		Face: basicfont.Face7x13,
	}
	metrics := basicfont.Face7x13.Metrics()
	ascent := metrics.Ascent.Ceil()
	textW := drawer.MeasureString(text).Ceil()
	textH := metrics.Height.Ceil()

	const padX, padY = 5, 3
	pillW := textW + 2*padX
	pillH := textH + 2*padY

	pillX := x
	if pillX+pillW > w {
		pillX = max(0, w-pillW)
	}
	pillY := y - pillH
	if pillY < 0 {
		pillY = min(y, max(0, h-pillH))
	}

	fillRect(img, image.Rect(pillX, pillY, min(pillX+pillW, w), min(pillY+pillH, h)), bg)
	drawer.Dot = fixed.P(pillX+padX, pillY+padY+ascent)
	drawer.DrawString(text)
}

func fillRect(img *image.RGBA, rect image.Rectangle, c color.RGBA) {
	clipped := rect.Intersect(img.Bounds())
	if clipped.Empty() {
		return
	}
	draw.Draw(img, clipped, &image.Uniform{C: c}, image.Point{}, draw.Src)
}

func clampNonNeg(v, hi int) int {
	return min(max(v, 0), hi)
}
