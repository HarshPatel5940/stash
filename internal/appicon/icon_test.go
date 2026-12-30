package appicon

import (
	"bytes"
	"image/png"
	"testing"
)

func TestRenderIconsValidPNG(t *testing.T) {
	if _, err := png.Decode(bytes.NewReader(RenderAppIconPNG(256))); err != nil {
		t.Fatalf("RenderAppIconPNG invalid: %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(RenderMenuBarTemplatePNG())); err != nil {
		t.Fatalf("RenderMenuBarTemplatePNG invalid: %v", err)
	}
}
