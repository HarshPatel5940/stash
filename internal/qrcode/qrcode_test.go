package qrcode

import (
	"strings"
	"testing"
)

func TestEncodeAgeKeyAndRender(t *testing.T) {
	sampleKey := "AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"
	qr, err := Encode([]byte(sampleKey))
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if qr.Version < 4 || qr.Version > 10 {
		t.Fatalf("unexpected QR version %d for 74-byte payload", qr.Version)
	}
	if qr.Size != qr.Version*4+17 {
		t.Fatalf("unexpected size %d for version %d", qr.Size, qr.Version)
	}
	// Verify finder pattern top-left corner is dark
	if !qr.Modules[0][0] || !qr.Modules[3][3] || qr.Modules[1][1] {
		t.Fatalf("finder pattern sanity check failed")
	}

	rendered := qr.RenderTerminal()
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	if len(lines) < 10 {
		t.Fatalf("expected multi-line terminal QR, got %d lines", len(lines))
	}
}

func TestEncodeErrors(t *testing.T) {
	if _, err := Encode(nil); err == nil {
		t.Fatal("expected error on empty payload")
	}
	tooBig := make([]byte, 300)
	if _, err := Encode(tooBig); err == nil {
		t.Fatal("expected error on oversized payload")
	}
}
