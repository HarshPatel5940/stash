// Package appicon renders Stash's rounded-square app icon and macOS menu bar
// status icons in pure Go without external image dependencies.
package appicon

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// RenderAppIconPNG generates a crisp rounded-square Stash vault icon as PNG bytes.
func RenderAppIconPNG(size int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bgTop := color.NRGBA{R: 18, G: 28, B: 45, A: 255}
	bgBot := color.NRGBA{R: 12, G: 19, B: 32, A: 255}
	accent := color.NRGBA{R: 52, G: 211, B: 153, A: 255}
	boxFg := color.NRGBA{R: 241, G: 245, B: 249, A: 255}

	radius := float64(size) * 0.22
	margin := float64(size) * 0.06
	for y := 0; y < size; y++ {
		t := float64(y) / float64(size)
		c := color.NRGBA{
			R: uint8(float64(bgTop.R)*(1-t) + float64(bgBot.R)*t),
			G: uint8(float64(bgTop.G)*(1-t) + float64(bgBot.G)*t),
			B: uint8(float64(bgTop.B)*(1-t) + float64(bgBot.B)*t),
			A: 255,
		}
		for x := 0; x < size; x++ {
			if insideRoundedRect(float64(x), float64(y), margin, margin, float64(size)-2*margin, float64(size)-2*margin, radius) {
				img.SetNRGBA(x, y, c)
			}
		}
	}

	bx := int(float64(size) * 0.22)
	by := int(float64(size) * 0.30)
	bw := int(float64(size) * 0.56)
	bh := int(float64(size) * 0.44)
	stroke := maxInt(size/24, 2)
	drawRoundedStroke(img, bx, by, bw, bh, float64(size)*0.07, stroke, boxFg)

	lidY := by + bh/3
	for y := lidY; y < lidY+stroke; y++ {
		for x := bx; x < bx+bw; x++ {
			img.SetNRGBA(x, y, boxFg)
		}
	}
	drawFilledCircle(img, size/2, lidY+bh/3, float64(size)*0.075, accent)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// RenderMenuBarTemplatePNG renders a crisp 36x36 monochrome template vault icon
// for macOS NSStatusItem (macOS automatically adapts template icons to light/dark menu bars).
func RenderMenuBarTemplatePNG() []byte {
	const size = 36
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	fg := color.NRGBA{R: 0, G: 0, B: 0, A: 255}
	drawRoundedStroke(img, 5, 8, 26, 20, 4, 3, fg)
	for x := 5; x < 31; x++ {
		img.SetNRGBA(x, 15, fg)
		img.SetNRGBA(x, 16, fg)
	}
	drawFilledCircle(img, 18, 22, 2.6, fg)

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func insideRoundedRect(px, py, x, y, w, h, r float64) bool {
	if px < x || px > x+w || py < y || py > y+h {
		return false
	}
	cx := math.Max(x+r, math.Min(px, x+w-r))
	cy := math.Max(y+r, math.Min(py, y+h-r))
	dx := px - cx
	dy := py - cy
	return dx*dx+dy*dy <= r*r
}

func drawRoundedStroke(img *image.NRGBA, x, y, w, h int, r float64, stroke int, c color.NRGBA) {
	for py := y; py < y+h; py++ {
		for px := x; px < x+w; px++ {
			outer := insideRoundedRect(float64(px), float64(py), float64(x), float64(y), float64(w), float64(h), r)
			inner := insideRoundedRect(float64(px), float64(py), float64(x+stroke), float64(y+stroke), float64(w-2*stroke), float64(h-2*stroke), math.Max(1, r-float64(stroke)))
			if outer && !inner {
				img.SetNRGBA(px, py, c)
			}
		}
	}
}

func drawFilledCircle(img *image.NRGBA, cx, cy int, r float64, c color.NRGBA) {
	for y := int(float64(cy) - r - 1); y <= int(float64(cy)+r+1); y++ {
		for x := int(float64(cx) - r - 1); x <= int(float64(cx)+r+1); x++ {
			dx := float64(x - cx)
			dy := float64(y - cy)
			if dx*dx+dy*dy <= r*r {
				img.SetNRGBA(x, y, c)
			}
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
