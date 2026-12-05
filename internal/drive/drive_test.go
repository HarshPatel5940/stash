package drive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/incremental"
)

func TestIdentifySyncAndRescueKit(t *testing.T) {
	volumesRoot := t.TempDir()
	driveMount := filepath.Join(volumesRoot, "SamsungT7")
	backupDir := t.TempDir()
	if err := os.MkdirAll(driveMount, 0755); err != nil {
		t.Fatal(err)
	}

	// Create sample backup + escrow file + raw key (raw key must NOT be copied!)
	_ = os.WriteFile(filepath.Join(backupDir, "backup-2026-12-03-120000.tar.gz.age"), []byte("encrypted-archive-data"), 0644)
	_ = os.WriteFile(filepath.Join(backupDir, crypto.DefaultEscrowFilename), []byte("escrowed-key"), 0600)
	_ = os.WriteFile(filepath.Join(backupDir, ".stash.key"), []byte("RAW-SECRET-NEVER-COPY"), 0600)

	info, err := IdentifyDrive(driveMount)
	if err != nil {
		t.Fatalf("IdentifyDrive failed: %v", err)
	}
	if info.UUID == "" {
		t.Fatal("expected non-empty drive UUID")
	}

	reg := []config.DriveConfig{{
		Name:      info.Name,
		UUID:      info.UUID,
		MountPath: driveMount,
		Subdir:    "stash-backups",
		AutoSync:  true,
		RescueKit: true,
	}}

	mounted := FindMountedDrives(reg, volumesRoot)
	if len(mounted) != 1 {
		t.Fatalf("expected 1 mounted drive, got %d", len(mounted))
	}

	// Fake stash binary
	fakeBin := filepath.Join(t.TempDir(), "stash")
	_ = os.WriteFile(fakeBin, []byte("#!/bin/sh\necho stash\n"), 0755)

	rep, err := SyncToDrive(backupDir, mounted[0], fakeBin, true, 0)
	if err != nil {
		t.Fatalf("SyncToDrive failed: %v", err)
	}
	if len(rep.CopiedFiles) != 2 || !rep.EscrowCopied || !rep.RescueKitUpdated {
		t.Fatalf("unexpected sync report: %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(driveMount, "stash-backups", ".stash.key")); err == nil {
		t.Fatal("raw .stash.key must never be copied to external drive!")
	}
	if _, err := os.Stat(filepath.Join(driveMount, "RESTORE_MY_MAC.command")); err != nil {
		t.Fatalf("expected RESTORE_MY_MAC.command on drive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(driveMount, "stash-rescue", "stash")); err != nil {
		t.Fatalf("expected portable stash binary on drive: %v", err)
	}

	// Second sync should skip unchanged files
	rep2, err := SyncToDrive(backupDir, mounted[0], fakeBin, true, 0)
	if err != nil {
		t.Fatalf("second SyncToDrive failed: %v", err)
	}
	if len(rep2.CopiedFiles) != 0 || rep2.SkippedFiles != 2 {
		t.Fatalf("expected 0 copied and 2 skipped on repeat sync, got %+v", rep2)
	}
}

func TestGenerateLaunchAgentPlist(t *testing.T) {
	plist := GenerateLaunchAgentPlist("/opt/homebrew/bin/stash", "/Users/dev/.stash/logs/drive-sync.log")
	for _, want := range []string{"<key>StartOnMount</key>", "<true/>", "com.stash.drive-sync", "--on-mount"} {
		if !strings.Contains(plist, want) {
			t.Fatalf("expected plist to contain %q:\n%s", want, plist)
		}
	}
}

func TestMain(m *testing.M) {
	// Keep prune tests hermetic: never read the real ~/.stash-registry.json.
	incremental.LoadBaseIndex = func() map[string]string { return nil }
	os.Exit(m.Run())
}

func TestPruneDriveBackupsKeepsNewest(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"backup-2026-12-01-100000.tar.gz.age",
		"backup-2026-12-02-100000.tar.gz.age",
		"backup-2026-12-03-100000.tar.gz.age",
		"stash-key.age",
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deleted := PruneBackups(dir, 2)
	if len(deleted) != 1 || deleted[0] != "backup-2026-12-01-100000.tar.gz.age" {
		t.Fatalf("unexpected deleted: %v", deleted)
	}
	if _, err := os.Stat(filepath.Join(dir, "stash-key.age")); err != nil {
		t.Fatal("escrow must survive prune")
	}
}

func TestPruneBackupsCollapsesSameDay(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{
		"backup-2026-12-04-090000.tar.gz.age",
		"backup-2026-12-05-090000.tar.gz.age",
		"backup-2026-12-05-120000.tar.gz.age",
		"backup-2026-12-05-150000.tar.gz.age",
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deleted := PruneBackups(dir, 5)
	if len(deleted) != 2 {
		t.Fatalf("want 2 same-day deletions, got %v", deleted)
	}
	for _, n := range []string{"backup-2026-12-04-090000.tar.gz.age", "backup-2026-12-05-150000.tar.gz.age"} {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Fatalf("%s should survive", n)
		}
	}
}

func TestPruneBackupsKeepsIncrementalBase(t *testing.T) {
	orig := incremental.LoadBaseIndex
	defer func() { incremental.LoadBaseIndex = orig }()
	incremental.LoadBaseIndex = func() map[string]string {
		return map[string]string{
			"backup-2026-12-05-150000": "backup-2026-12-05-120000",
			"backup-2026-12-05-120000": "backup-2026-12-05-090000",
		}
	}

	dir := t.TempDir()
	for _, n := range []string{
		"backup-2026-12-05-090000.tar.gz.age", // full
		"backup-2026-12-05-120000.tar.gz.age", // incremental on 09:00
		"backup-2026-12-05-150000.tar.gz.age", // incremental on 12:00
		"backup-2026-12-04-090000.tar.gz.age",
	} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	deleted := PruneBackups(dir, 5)
	if len(deleted) != 0 {
		t.Fatalf("bases of the kept incremental must survive, deleted %v", deleted)
	}
}

func TestSyncToDriveSkipsBackupsThatWouldBePruned(t *testing.T) {
	src := t.TempDir()
	mount := t.TempDir()
	for _, n := range []string{
		"backup-2026-12-01-100000.tar.gz.age",
		"backup-2026-12-02-100000.tar.gz.age",
		"backup-2026-12-03-090000.tar.gz.age",
		"backup-2026-12-03-100000.tar.gz.age",
	} {
		if err := os.WriteFile(filepath.Join(src, n), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target := MountedDrive{Config: config.DriveConfig{Name: "T"}, MountPath: mount}
	rep, err := SyncToDrive(src, target, "", false, 2)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"backup-2026-12-02-100000.tar.gz.age": true,
		"backup-2026-12-03-100000.tar.gz.age": true,
	}
	if len(rep.CopiedFiles) != len(want) {
		t.Fatalf("copied %v, want only %v", rep.CopiedFiles, want)
	}
	for _, n := range rep.CopiedFiles {
		if !want[n] {
			t.Fatalf("copied %s which retention would prune", n)
		}
	}
	if len(rep.PrunedFiles) != 0 {
		t.Fatalf("nothing should need pruning after a retention-aware copy, got %v", rep.PrunedFiles)
	}
}
