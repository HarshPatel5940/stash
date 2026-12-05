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

func TestParseWallpaperOutputKeepsCommas(t *testing.T) {
	out := "/Users/dev/Pictures/Beach, Sunset.jpg\nmissing value\n/System/Library/Desktop Pictures/Sonoma.heic\n\n"
	got := parseWallpaperOutput(out)
	want := []string{"/Users/dev/Pictures/Beach, Sunset.jpg", "/System/Library/Desktop Pictures/Sonoma.heic"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("parseWallpaperOutput = %q, want %q", got, want)
	}
}
