// Package appstate manages pure-Go macOS app lifecycle helpers shared between
// the local dashboard server and Stash.app: readiness summaries, Launch at Login
// LaunchAgent management, bundled CLI resolution/symlinking, and first-run setup.
package appstate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/drive"
	"github.com/harshpatel5940/stash/internal/keychain"
	"github.com/harshpatel5940/stash/internal/scheduler"
)

// LoginAgentLabel identifies the Launch-at-Login LaunchAgent for Stash.app.
const LoginAgentLabel = "com.stash.app"

// ReadinessSummary summarizes live backup/cloud/daemon health for the menu bar.
type ReadinessSummary struct {
	Level             string `json:"level"` // "healthy", "warning", "error"
	Score             int    `json:"score"`
	Headline          string `json:"headline"`
	Subtitle          string `json:"subtitle"`
	BackupCount       int    `json:"backup_count"`
	CloudEnabled      bool   `json:"cloud_enabled"`
	DriveDaemonActive bool   `json:"drive_daemon_active"`
	SchedDaemonActive bool   `json:"sched_daemon_active"`
}

// NeedsOnboarding reports whether ~/.stash.yaml or ~/.stash.key is missing.
func NeedsOnboarding(homeDir string) bool {
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	_, cfgErr := os.Stat(filepath.Join(homeDir, ".stash.yaml"))
	_, keyErr := os.Stat(filepath.Join(homeDir, ".stash.key"))
	return os.IsNotExist(cfgErr) || os.IsNotExist(keyErr)
}

// EnsureConfigAndKey creates ~/.stash.yaml and ~/.stash.key if missing.
func EnsureConfigAndKey(homeDir string) (cfgPath, keyPath string, createdKey bool, err error) {
	if homeDir == "" {
		homeDir, err = os.UserHomeDir()
		if err != nil {
			return "", "", false, err
		}
	}
	cfgPath = filepath.Join(homeDir, ".stash.yaml")
	keyPath = filepath.Join(homeDir, ".stash.key")

	if _, statErr := os.Stat(cfgPath); os.IsNotExist(statErr) {
		cfg := config.DefaultConfig()
		cfg.BackupDir = filepath.Join(homeDir, "stash-backups")
		cfg.EncryptionKey = keyPath
		if err := cfg.Save(cfgPath); err != nil {
			return "", "", false, fmt.Errorf("create config: %w", err)
		}
	}
	if _, statErr := os.Stat(keyPath); os.IsNotExist(statErr) {
		enc := crypto.NewEncryptor(keyPath)
		if err := enc.GenerateKey(); err != nil {
			return "", "", false, fmt.Errorf("generate encryption key: %w", err)
		}
		createdKey = true
	}
	return cfgPath, keyPath, createdKey, nil
}

// ComputeReadiness returns a fast readiness summary for the macOS menu bar.
func ComputeReadiness(store keychain.Store) *ReadinessSummary {
	cfg, _ := config.Load()
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	cfg.ExpandPaths()

	driveActive := false
	if p, err := drive.LaunchAgentPath(); err == nil {
		if _, err := os.Stat(p); err == nil {
			driveActive = true
		}
	}
	schedActive := scheduler.IsInstalled("")
	st, _ := scheduler.LoadState("")

	var latestMod time.Time
	backupCount := 0
	if entries, err := os.ReadDir(cfg.BackupDir); err == nil {
		var mods []time.Time
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			n := e.Name()
			if strings.HasSuffix(n, ".tar.gz.age") || strings.HasSuffix(n, ".tar.gz") {
				if info, err := e.Info(); err == nil {
					mods = append(mods, info.ModTime())
				}
			}
		}
		sort.Slice(mods, func(i, j int) bool { return mods[i].After(mods[j]) })
		backupCount = len(mods)
		if len(mods) > 0 {
			latestMod = mods[0]
		}
	}

	hasKey := false
	if _, err := os.Stat(cfg.EncryptionKey); err == nil {
		hasKey = true
	}
	hasEscrow := false
	if _, err := os.Stat(filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)); err == nil {
		hasEscrow = true
	}
	cloudEnabled := cfg.Cloud != nil && cfg.Cloud.Enabled && cfg.Cloud.Bucket != ""

	score := 0
	if !latestMod.IsZero() && time.Since(latestMod) < 24*time.Hour {
		score += 30
	} else if backupCount > 0 {
		score += 15
	}
	if hasKey && hasEscrow {
		score += 25
	} else if hasKey {
		score += 10
	}
	if cloudEnabled || len(cfg.Drives) > 0 {
		score += 25
	}
	if schedActive || driveActive {
		score += 20
	}

	sum := &ReadinessSummary{
		Score:             score,
		BackupCount:       backupCount,
		CloudEnabled:      cloudEnabled,
		DriveDaemonActive: driveActive,
		SchedDaemonActive: schedActive,
	}

	sub := "No backup yet"
	if !latestMod.IsZero() {
		sub = fmt.Sprintf("Last backup %s ago", humanDuration(time.Since(latestMod)))
	}
	if st != nil && st.LastError != "" {
		sum.Level = "error"
		sum.Headline = fmt.Sprintf("Backup attention needed (%d/100)", score)
		sum.Subtitle = st.LastError
	} else if score >= 80 {
		sum.Level = "healthy"
		sum.Headline = fmt.Sprintf("Safe to switch Macs (%d/100)", score)
		sum.Subtitle = sub
	} else {
		sum.Level = "warning"
		sum.Headline = fmt.Sprintf("Readiness %d/100", score)
		sum.Subtitle = sub
	}
	return sum
}

// ResolveStashCLI finds the best `stash` binary (bundled inside Stash.app first).
func ResolveStashCLI() string {
	if exe, err := os.Executable(); err == nil {
		bundled := filepath.Join(filepath.Dir(exe), "..", "Resources", "bin", "stash")
		if info, err := os.Stat(bundled); err == nil && !info.IsDir() {
			if abs, err := filepath.Abs(bundled); err == nil {
				return abs
			}
			return bundled
		}
	}
	for _, candidate := range []string{"/opt/homebrew/bin/stash", "/usr/local/bin/stash"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if p, err := exec.LookPath("stash"); err == nil {
		return p
	}
	return "stash"
}

// InstallCLISymlink links sourceCLI into a user-writable PATH bin directory.
func InstallCLISymlink(sourceCLI string) (string, error) {
	if sourceCLI == "" || sourceCLI == "stash" {
		return "", fmt.Errorf("stash CLI binary not found")
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		"/opt/homebrew/bin/stash",
		"/usr/local/bin/stash",
		filepath.Join(home, ".local", "bin", "stash"),
	}
	var lastErr error
	for _, dst := range candidates {
		if dst == sourceCLI {
			return dst, nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			lastErr = err
			continue
		}
		_ = os.Remove(dst)
		if err := os.Symlink(sourceCLI, dst); err == nil {
			return dst, nil
		} else {
			lastErr = err
		}
	}
	return "", fmt.Errorf("could not link stash CLI into PATH: %w", lastErr)
}

// LoginAgentPath returns ~/Library/LaunchAgents/com.stash.app.plist.
func LoginAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", LoginAgentLabel+".plist"), nil
}

// IsLaunchAtLoginEnabled checks whether com.stash.app.plist exists.
func IsLaunchAtLoginEnabled(plistPath string) bool {
	if plistPath == "" {
		var err error
		plistPath, err = LoginAgentPath()
		if err != nil {
			return false
		}
	}
	_, err := os.Stat(plistPath)
	return err == nil
}

// SetLaunchAtLogin installs or removes the Launch-at-Login LaunchAgent for Stash.app.
func SetLaunchAtLogin(appExecPath, plistPath string, enabled, loadWithLaunchctl bool) error {
	if plistPath == "" {
		var err error
		plistPath, err = LoginAgentPath()
		if err != nil {
			return err
		}
	}
	if !enabled {
		if loadWithLaunchctl && runtime.GOOS == "darwin" {
			_ = exec.Command("launchctl", "unload", plistPath).Run()
		}
		if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if appExecPath == "" {
		if _, err := os.Stat("/Applications/Stash.app/Contents/MacOS/Stash"); err == nil {
			appExecPath = "/Applications/Stash.app/Contents/MacOS/Stash"
		} else if exe, err := os.Executable(); err == nil {
			appExecPath = exe
		}
	}
	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>--background</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<false/>
</dict>
</plist>
`, LoginAgentLabel, appExecPath)
	if err := os.WriteFile(plistPath, []byte(plist), 0644); err != nil {
		return err
	}
	if loadWithLaunchctl && runtime.GOOS == "darwin" {
		_ = exec.Command("launchctl", "unload", plistPath).Run()
		_ = exec.Command("launchctl", "load", plistPath).Run()
	}
	return nil
}

func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
