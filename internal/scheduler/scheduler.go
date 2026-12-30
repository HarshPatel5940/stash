// Package scheduler manages battery-aware scheduled local & cloud backups via
// a lightweight macOS LaunchAgent with sleep/wake catch-up and overlap locking.
package scheduler

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
)

const (
	// LaunchAgentLabel identifies the scheduled auto-backup LaunchAgent.
	LaunchAgentLabel = "com.stash.auto-backup"
	// TickIntervalSeconds is the lightweight LaunchAgent wake check interval (30m).
	// The handler exits in <10ms unless the configured backup interval has elapsed.
	TickIntervalSeconds = 1800
)

// State tracks scheduler execution history and deferrals in ~/.stash/scheduler-state.json.
type State struct {
	LastAttempt    time.Time `json:"last_attempt,omitempty"`
	LastSuccess    time.Time `json:"last_success,omitempty"`
	LastCloudSync  time.Time `json:"last_cloud_sync,omitempty"`
	DeferredReason string    `json:"deferred_reason,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
}

// StatePath returns ~/.stash/scheduler-state.json.
func StatePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".stash", "scheduler-state.json"), nil
}

// LockPath returns ~/.stash/backup.lock.
func LockPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".stash", "backup.lock"), nil
}

// LoadState reads scheduler state from disk (returning zero State if absent).
func LoadState(path string) (*State, error) {
	if path == "" {
		var err error
		path, err = StatePath()
		if err != nil {
			return &State{}, err
		}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &State{}, nil
		}
		return &State{}, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return &State{}, err
	}
	return &st, nil
}

// SaveState writes scheduler state atomically.
func SaveState(path string, st *State) error {
	if path == "" {
		var err error
		path, err = StatePath()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ParseInterval parses user-friendly intervals like "30m", "1h", "6h", "24h", or "1d".
func ParseInterval(raw string) (time.Duration, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return 6 * time.Hour, nil
	}
	if strings.HasSuffix(s, "d") {
		daysStr := strings.TrimSuffix(s, "d")
		days, err := strconv.Atoi(daysStr)
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("invalid interval %q", raw)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid interval %q", raw)
	}
	if d < 15*time.Minute {
		d = 15 * time.Minute
	}
	return d, nil
}

// ShouldRun decides whether a scheduled backup should execute right now given
// interval eligibility and battery/Low Power Mode status.
func ShouldRun(cfg *config.ScheduleConfig, st *State, now time.Time, power PowerStatus) (bool, string) {
	if cfg == nil {
		cfg = config.DefaultScheduleConfig()
	}
	interval, err := ParseInterval(cfg.Interval)
	if err != nil {
		interval = 6 * time.Hour
	}
	if st != nil && !st.LastSuccess.IsZero() {
		elapsed := now.Sub(st.LastSuccess)
		if elapsed < interval {
			remaining := (interval - elapsed).Round(time.Minute)
			return false, fmt.Sprintf("not due yet (next run in %s)", remaining)
		}
	}
	if deferRun, reason := ShouldDefer(power, cfg.MinBatteryPercent, cfg.SkipOnLowPower); deferRun {
		return false, reason
	}
	return true, "due"
}

// AcquireLock takes a non-blocking exclusive flock on lockPath so overlapping
// background runs (scheduled backup vs StartOnMount) never collide.
func AcquireLock(lockPath string) (release func(), acquired bool, err error) {
	if lockPath == "" {
		lockPath, err = LockPath()
		if err != nil {
			return nil, false, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false, nil
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true, nil
}

// LaunchAgentPath returns ~/Library/LaunchAgents/com.stash.auto-backup.plist.
func LaunchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchAgentLabel+".plist"), nil
}

// IsInstalled reports whether the scheduled backup LaunchAgent plist exists.
func IsInstalled(plistPath string) bool {
	if plistPath == "" {
		var err error
		plistPath, err = LaunchAgentPath()
		if err != nil {
			return false
		}
	}
	_, err := os.Stat(plistPath)
	return err == nil
}

// GenerateLaunchAgentPlist renders the macOS LaunchAgent plist for scheduled backups.
func GenerateLaunchAgentPlist(stashBin, logFile string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>schedule</string>
		<string>run</string>
		<string>--background</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>StartInterval</key>
	<integer>%d</integer>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, LaunchAgentLabel, stashBin, TickIntervalSeconds, logFile, logFile)
}

// InstallLaunchAgent writes and loads the scheduled backup LaunchAgent.
func InstallLaunchAgent(stashBin, plistPath string, loadWithLaunchctl bool) error {
	if plistPath == "" {
		var err error
		plistPath, err = LaunchAgentPath()
		if err != nil {
			return err
		}
	}
	home, _ := os.UserHomeDir()
	logDir := filepath.Join(home, ".stash", "logs")
	_ = os.MkdirAll(logDir, 0700)
	logFile := filepath.Join(logDir, "auto-backup.log")

	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return err
	}
	content := GenerateLaunchAgentPlist(stashBin, logFile)
	if err := os.WriteFile(plistPath, []byte(content), 0644); err != nil {
		return err
	}
	if loadWithLaunchctl && runtime.GOOS == "darwin" {
		_ = exec.Command("launchctl", "unload", plistPath).Run()
		if err := exec.Command("launchctl", "load", plistPath).Run(); err != nil {
			return fmt.Errorf("plist written to %s, but launchctl load failed: %w", plistPath, err)
		}
	}
	return nil
}

// UninstallLaunchAgent unloads and removes the scheduled backup LaunchAgent.
func UninstallLaunchAgent(plistPath string) error {
	if plistPath == "" {
		var err error
		plistPath, err = LaunchAgentPath()
		if err != nil {
			return err
		}
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("launchctl", "unload", plistPath).Run()
	}
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
