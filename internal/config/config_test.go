package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	cfg := DefaultConfig()

	if cfg == nil {
		t.Fatal("DefaultConfig returned nil")
	}

	if len(cfg.SearchPaths) == 0 {
		t.Error("SearchPaths should not be empty")
	}

	if len(cfg.Exclude) == 0 {
		t.Error("Exclude patterns should not be empty")
	}

	if cfg.BackupDir == "" {
		t.Error("BackupDir should not be empty")
	}

	if cfg.EncryptionKey == "" {
		t.Error("EncryptionKey should not be empty")
	}
}

func TestConfigSave(t *testing.T) {

	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "test-config.yaml")

	cfg := DefaultConfig()
	cfg.BackupDir = "/tmp/test-backups"

	err := cfg.Save(configPath)
	if err != nil {
		t.Fatalf("Failed to save config: %v", err)
	}

	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		t.Error("Config file was not created")
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("Failed to read saved config: %v", err)
	}

	if len(data) == 0 {
		t.Error("Saved config file is empty")
	}
}

func TestExpandPaths(t *testing.T) {
	cfg := &Config{
		SearchPaths:   []string{"~/test/path"},
		BackupDir:     "~/backups",
		EncryptionKey: "~/.test.key",
	}

	cfg.ExpandPaths()

	homeDir, _ := os.UserHomeDir()

	if cfg.BackupDir == "~/backups" {
		t.Error("BackupDir tilde was not expanded")
	}

	expectedBackupDir := filepath.Join(homeDir, "backups")
	if cfg.BackupDir != expectedBackupDir {
		t.Errorf("BackupDir = %s, want %s", cfg.BackupDir, expectedBackupDir)
	}

	expectedKeyPath := filepath.Join(homeDir, ".test.key")
	if cfg.EncryptionKey != expectedKeyPath {
		t.Errorf("EncryptionKey = %s, want %s", cfg.EncryptionKey, expectedKeyPath)
	}

	if len(cfg.SearchPaths) > 0 && cfg.SearchPaths[0] == "~/test/path" {
		t.Error("SearchPaths tilde was not expanded")
	}
}

func TestConfigExcludePatterns(t *testing.T) {
	cfg := DefaultConfig()

	expectedPatterns := []string{
		"*/node_modules/*",
		"*/vendor/*",
		"*/.git/*",
	}

	for _, pattern := range expectedPatterns {
		found := false
		for _, exclude := range cfg.Exclude {
			if exclude == pattern {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Expected exclude pattern %s not found", pattern)
		}
	}
}

func TestDefaultBrowserBackupDisabled(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Browsers == nil {
		t.Fatal("Browsers config should not be nil")
	}
	if cfg.Browsers.Enabled {
		t.Error("Browser backup should be disabled by default")
	}
}

func TestScheduleAndCloudConfigRoundTrip(t *testing.T) {
	tempDir := t.TempDir()
	path := filepath.Join(tempDir, "stash.yaml")

	cfg := DefaultConfig()
	cfg.Cloud = &CloudConfig{
		Enabled:         true,
		Provider:        "s3",
		Preset:          "r2",
		Bucket:          "my-mac-backups",
		Region:          "auto",
		Endpoint:        "https://abc123.r2.cloudflarestorage.com",
		AutoSync:        true,
		KeepCount:       10,
		SyncEscrow:      true,
		MachinePrefix:   true,
		KeychainAccount: "r2-default",
	}
	cfg.Schedule = &ScheduleConfig{
		Enabled:           true,
		Interval:          "6h",
		MinBatteryPercent: 25,
		SkipOnLowPower:    true,
		VaultWIP:          true,
		AutoCloudSync:     true,
	}

	if err := cfg.Save(path); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if len(raw) == 0 {
		t.Fatal("empty yaml")
	}

	// Verify GetSchedule fills defaults when nil
	empty := &Config{}
	sched := empty.GetSchedule()
	if sched.Interval != "6h" || sched.MinBatteryPercent != 30 || !sched.SkipOnLowPower {
		t.Fatalf("unexpected default schedule: %+v", sched)
	}
}
