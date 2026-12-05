package wallpaper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsImagePath(t *testing.T) {
	if isImagePath("missing value") || isImagePath("") {
		t.Fatal("non-path values must not be treated as images")
	}
	if !isImagePath("/System/Library/Desktop Pictures/Sonoma.heic") {
		t.Fatal("absolute path should be an image path")
	}
}

func TestRestoreSkipsMissingValueEntries(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	backup := filepath.Join(t.TempDir(), "wallpaper.json")
	if err := os.WriteFile(backup, []byte(`[{"desktop":1,"source":"missing value"}]`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := NewManager("").Restore(backup); err != nil {
		t.Fatalf("Restore: %v", err)
	}
}
