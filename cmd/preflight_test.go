package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/drive"
)

func TestLatestBackupOnDrives(t *testing.T) {
	local := filepath.Join(t.TempDir(), "backup-2026-12-05-120000.tar.gz.age")
	if err := os.WriteFile(local, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}

	good := t.TempDir()
	stale := t.TempDir()
	empty := t.TempDir()
	for root, body := range map[string]string{good: "0123456789", stale: "01234"} {
		dir := filepath.Join(root, drive.DefaultSubdir)
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(local)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	mounted := []drive.MountedDrive{
		{Config: config.DriveConfig{Name: "Good"}, MountPath: good},
		{Config: config.DriveConfig{Name: "Stale"}, MountPath: stale},
		{Config: config.DriveConfig{Name: "Empty"}, MountPath: empty},
	}
	matched, notMatched := latestBackupOnDrives(local, 10, mounted)
	if len(matched) != 1 || matched[0] != "Good" {
		t.Fatalf("matched = %v", matched)
	}
	if len(notMatched) != 2 {
		t.Fatalf("stale = %v", notMatched)
	}
	if m, s := latestBackupOnDrives("", 0, mounted); m != nil || s != nil {
		t.Fatal("no local backup should report nothing")
	}
}
