package scheduler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
)

func TestParsePmsetOutputs(t *testing.T) {
	battOut := `Now drawing from 'Battery Power'
 -InternalBattery-0 (id=1234567)	24%; discharging; 1:45 remaining present: true`
	onAC, pct, known := ParsePmsetBatt(battOut)
	if onAC || pct != 24 || !known {
		t.Fatalf("got onAC=%v pct=%d known=%v, want false/24/true", onAC, pct, known)
	}

	acOut := `Now drawing from 'AC Power'
 -InternalBattery-0 (id=1234567)	98%; charged; 0:00 remaining present: true`
	onAC, pct, known = ParsePmsetBatt(acOut)
	if !onAC || pct != 98 || !known {
		t.Fatalf("got onAC=%v pct=%d known=%v, want true/98/true", onAC, pct, known)
	}

	desktopOut := `Now drawing from 'AC Power'`
	onAC, pct, known = ParsePmsetBatt(desktopOut)
	if !onAC || pct != 100 || !known {
		t.Fatalf("desktop AC got onAC=%v pct=%d known=%v", onAC, pct, known)
	}

	if !ParsePmsetLowPower("System-wide power settings:\n lowpowermode         1\n") {
		t.Fatal("expected lowpowermode=1 to return true")
	}
	if ParsePmsetLowPower("System-wide power settings:\n lowpowermode         0\n") {
		t.Fatal("expected lowpowermode=0 to return false")
	}
}

func TestShouldRunAndDeferral(t *testing.T) {
	now := time.Now()
	cfg := &config.ScheduleConfig{
		Enabled:           true,
		Interval:          "6h",
		MinBatteryPercent: 30,
		SkipOnLowPower:    true,
	}

	// Due when never run + on AC
	if ok, _ := ShouldRun(cfg, &State{}, now, PowerStatus{OnAC: true, BatteryPercent: 100, Known: true}); !ok {
		t.Fatal("expected run when never run on AC")
	}

	// Not due when last success was 1h ago
	if ok, reason := ShouldRun(cfg, &State{LastSuccess: now.Add(-1 * time.Hour)}, now, PowerStatus{OnAC: true, Known: true}); ok || !strings.Contains(reason, "not due") {
		t.Fatalf("expected not due, got ok=%v reason=%q", ok, reason)
	}

	// Catch-up due after 7h sleep, but deferred when battery is 20%
	if ok, reason := ShouldRun(cfg, &State{LastSuccess: now.Add(-7 * time.Hour)}, now, PowerStatus{OnAC: false, BatteryPercent: 20, Known: true}); ok || !strings.Contains(reason, "battery") {
		t.Fatalf("expected battery deferral, got ok=%v reason=%q", ok, reason)
	}

	// Deferred when Low Power Mode active on battery
	if ok, reason := ShouldRun(cfg, &State{LastSuccess: now.Add(-7 * time.Hour)}, now, PowerStatus{OnAC: false, BatteryPercent: 80, LowPowerMode: true, Known: true}); ok || !strings.Contains(reason, "Low Power") {
		t.Fatalf("expected Low Power Mode deferral, got ok=%v reason=%q", ok, reason)
	}

	// Allowed when Low Power Mode active but plugged into AC
	if ok, _ := ShouldRun(cfg, &State{LastSuccess: now.Add(-7 * time.Hour)}, now, PowerStatus{OnAC: true, BatteryPercent: 20, LowPowerMode: true, Known: true}); !ok {
		t.Fatal("expected run when plugged into AC even at low battery")
	}
}

func TestStateAndLockAndPlist(t *testing.T) {
	tmp := t.TempDir()
	stPath := filepath.Join(tmp, "state.json")
	now := time.Now().UTC().Truncate(time.Second)

	if err := SaveState(stPath, &State{LastSuccess: now, DeferredReason: ""}); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	loaded, err := LoadState(stPath)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if !loaded.LastSuccess.Equal(now) {
		t.Fatalf("LastSuccess = %v, want %v", loaded.LastSuccess, now)
	}

	// Lock mutual exclusion
	lockFile := filepath.Join(tmp, "backup.lock")
	release, ok, err := AcquireLock(lockFile)
	if err != nil || !ok {
		t.Fatalf("first AcquireLock failed: ok=%v err=%v", ok, err)
	}
	_, ok2, err := AcquireLock(lockFile)
	if err != nil || ok2 {
		t.Fatalf("second AcquireLock should fail while held: ok=%v err=%v", ok2, err)
	}
	release()

	// Plist install & uninstall without launchctl
	plistPath := filepath.Join(tmp, "com.stash.auto-backup.plist")
	if err := InstallLaunchAgent("/opt/homebrew/bin/stash", plistPath, false); err != nil {
		t.Fatalf("InstallLaunchAgent: %v", err)
	}
	if !IsInstalled(plistPath) {
		t.Fatal("expected IsInstalled=true")
	}
	raw, _ := os.ReadFile(plistPath)
	for _, want := range []string{LaunchAgentLabel, "schedule", "run", "--background", "StartInterval"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("plist missing %q", want)
		}
	}
	if err := UninstallLaunchAgent(plistPath); err != nil {
		t.Fatalf("UninstallLaunchAgent: %v", err)
	}
	if IsInstalled(plistPath) {
		t.Fatal("expected IsInstalled=false after uninstall")
	}
}
