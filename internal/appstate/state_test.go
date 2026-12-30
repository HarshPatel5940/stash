package appstate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/keychain"
)

func TestOnboardingAndReadiness(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	if !NeedsOnboarding(tmpHome) {
		t.Fatal("expected NeedsOnboarding=true")
	}
	_, keyPath, created, err := EnsureConfigAndKey(tmpHome)
	if err != nil || !created {
		t.Fatalf("EnsureConfigAndKey failed: created=%v err=%v", created, err)
	}
	if NeedsOnboarding(tmpHome) {
		t.Fatal("expected NeedsOnboarding=false after init")
	}

	cfg, _ := config.Load()
	cfg.Cloud = &config.CloudConfig{Enabled: true, Bucket: "my-bucket"}
	_ = cfg.Save(filepath.Join(tmpHome, ".stash.yaml"))
	_ = os.MkdirAll(filepath.Join(tmpHome, "stash-backups"), 0755)
	_ = os.WriteFile(filepath.Join(tmpHome, "stash-backups", "backup-2026-12-30.tar.gz.age"), []byte("x"), 0600)
	_ = crypto.NewEncryptor(keyPath).EscrowKey("testpass123", filepath.Join(tmpHome, "stash-backups", crypto.DefaultEscrowFilename))

	sum := ComputeReadiness(keychain.NewMemoryStore())
	if sum.Score != 80 || sum.Level != "healthy" {
		t.Fatalf("expected healthy 80, got %+v", sum)
	}
}

func TestLaunchAtLoginPlist(t *testing.T) {
	tmp := t.TempDir()
	plist := filepath.Join(tmp, "com.stash.app.plist")
	if err := SetLaunchAtLogin("/Applications/Stash.app/Contents/MacOS/Stash", plist, true, false); err != nil {
		t.Fatal(err)
	}
	if !IsLaunchAtLoginEnabled(plist) {
		t.Fatal("expected enabled")
	}
	raw, _ := os.ReadFile(plist)
	if !strings.Contains(string(raw), "--background") {
		t.Fatalf("missing --background: %s", string(raw))
	}
	if err := SetLaunchAtLogin("", plist, false, false); err != nil {
		t.Fatal(err)
	}
	if IsLaunchAtLoginEnabled(plist) {
		t.Fatal("expected disabled")
	}
}
