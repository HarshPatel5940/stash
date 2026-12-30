package scheduler

import (
	"fmt"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// PowerStatus captures macOS AC/battery and Low Power Mode state.
type PowerStatus struct {
	OnAC           bool `json:"on_ac"`
	BatteryPercent int  `json:"battery_percent"`
	LowPowerMode   bool `json:"low_power_mode"`
	Known          bool `json:"known"`
}

var pctRe = regexp.MustCompile(`(\d{1,3})%`)

// ParsePmsetBatt parses `pmset -g batt` output.
func ParsePmsetBatt(output string) (onAC bool, pct int, known bool) {
	lower := strings.ToLower(output)
	if strings.Contains(lower, "ac power") {
		onAC = true
		known = true
	} else if strings.Contains(lower, "battery power") {
		onAC = false
		known = true
	}
	if m := pctRe.FindStringSubmatch(output); len(m) == 2 {
		if v, err := strconv.Atoi(m[1]); err == nil && v >= 0 && v <= 100 {
			pct = v
			known = true
		}
	}
	// Desktop Macs (Mac Studio / Mini / iMac) report AC Power with no battery line.
	if onAC && pct == 0 && !strings.Contains(lower, "internalbattery") {
		pct = 100
	}
	return onAC, pct, known
}

// ParsePmsetLowPower parses `pmset -g` output for macOS Low Power Mode.
func ParsePmsetLowPower(output string) bool {
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.ToLower(line))
		if len(fields) >= 2 && fields[0] == "lowpowermode" && fields[1] == "1" {
			return true
		}
	}
	return false
}

// CurrentPowerStatus queries macOS pmset for live power state.
func CurrentPowerStatus() PowerStatus {
	if runtime.GOOS != "darwin" {
		return PowerStatus{OnAC: true, BatteryPercent: 100, Known: false}
	}
	var st PowerStatus
	if out, err := exec.Command("pmset", "-g", "batt").Output(); err == nil {
		st.OnAC, st.BatteryPercent, st.Known = ParsePmsetBatt(string(out))
	}
	if out, err := exec.Command("pmset", "-g").Output(); err == nil {
		st.LowPowerMode = ParsePmsetLowPower(string(out))
	}
	return st
}

// ShouldDefer returns (true, reason) when battery or Low Power Mode constraints
// should postpone a background scheduled backup.
func ShouldDefer(power PowerStatus, minBatteryPercent int, skipOnLowPower bool) (bool, string) {
	if !power.Known {
		return false, ""
	}
	if skipOnLowPower && power.LowPowerMode && !power.OnAC {
		return true, "deferred: macOS Low Power Mode is active on battery"
	}
	if !power.OnAC && minBatteryPercent > 0 && power.BatteryPercent < minBatteryPercent {
		return true, fmt.Sprintf("deferred: battery at %d%% (minimum %d%%)", power.BatteryPercent, minBatteryPercent)
	}
	return false, ""
}
