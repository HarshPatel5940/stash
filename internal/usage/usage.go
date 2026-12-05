// Package usage inspects macOS Spotlight metadata (kMDItemLastUsedDate) for
// installed applications so Stash can flag stale/unused apps during restore
// ("Spring Cleaning" / no-bloat restore).
package usage

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// Tier classifies how actively an app is used.
const (
	TierActive     = "active"     // <= 30 days
	TierOccasional = "occasional" // 31..180 days
	TierStale      = "stale"      // > 180 days
	TierUnused     = "unused"     // never opened / no Spotlight record
)

// AppUsage stores Spotlight usage telemetry for one macOS .app bundle.
type AppUsage struct {
	Name           string    `json:"name"`
	NormalizedName string    `json:"normalized_name"`
	Path           string    `json:"path"`
	LastUsed       time.Time `json:"last_used,omitempty"`
	Tier           string    `json:"tier"`
	DaysSinceUsed  int       `json:"days_since_used"`
}

// DefaultAppDirs returns standard macOS Applications directories.
func DefaultAppDirs() []string {
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	return dirs
}

// ScanApplications scans appDirs for *.app bundles and collects last-used dates.
func ScanApplications(appDirs []string) ([]AppUsage, error) {
	if len(appDirs) == 0 {
		appDirs = DefaultAppDirs()
	}

	now := time.Now()
	seen := map[string]bool{}
	var apps []AppUsage

	for _, dir := range appDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			appName := strings.TrimSuffix(e.Name(), ".app")
			norm := NormalizeName(appName)
			if seen[norm] {
				continue
			}
			seen[norm] = true

			fullPath := filepath.Join(dir, e.Name())
			lastUsed := queryLastUsedDate(fullPath)
			tier, days := ClassifyUsage(lastUsed, now)

			apps = append(apps, AppUsage{
				Name:           appName,
				NormalizedName: norm,
				Path:           fullPath,
				LastUsed:       lastUsed,
				Tier:           tier,
				DaysSinceUsed:  days,
			})
		}
	}

	return apps, nil
}

// ClassifyUsage maps a last-used timestamp to a usage tier and day age.
func ClassifyUsage(lastUsed, now time.Time) (string, int) {
	if lastUsed.IsZero() {
		return TierUnused, -1
	}
	days := int(now.Sub(lastUsed).Hours() / 24)
	if days < 0 {
		days = 0
	}
	switch {
	case days <= 30:
		return TierActive, days
	case days <= 180:
		return TierOccasional, days
	default:
		return TierStale, days
	}
}

func queryLastUsedDate(appPath string) time.Time {
	if runtime.GOOS != "darwin" {
		return time.Time{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, "mdls", "-raw", "-name", "kMDItemLastUsedDate", appPath)
	cmd.WaitDelay = 1 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return time.Time{}
	}
	raw := strings.TrimSpace(string(out))
	if raw == "" || raw == "(null)" {
		return time.Time{}
	}
	// macOS mdls date format: "2026-12-01 14:22:10 +0000"
	layouts := []string{
		"2006-01-02 15:04:05 -0700",
		time.RFC3339,
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t
		}
	}
	return time.Time{}
}

// NormalizeName strips punctuation, spaces, and lowercases an app or cask name
// for reliable cross-matching (e.g. "Visual Studio Code" <-> "visual-studio-code").
func NormalizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// MatchCask finds the AppUsage entry corresponding to a Homebrew cask token.
func MatchCask(caskName string, apps []AppUsage) (*AppUsage, bool) {
	// Strip tap prefix if present (e.g. "homebrew/cask/raycast" -> "raycast")
	if idx := strings.LastIndex(caskName, "/"); idx != -1 {
		caskName = caskName[idx+1:]
	}
	target := NormalizeName(caskName)
	if target == "" {
		return nil, false
	}

	// Exact normalized match first
	for i := range apps {
		if apps[i].NormalizedName == target {
			return &apps[i], true
		}
	}
	// Prefix fallback (e.g. "iterm2" <-> "iTerm", "docker-desktop" <-> "Docker"),
	// only when exactly one app qualifies: with several candidates (e.g.
	// "microsoft-word" vs "Microsoft Word" and "Microsoft Word Viewer") we
	// cannot tell which app the cask installs, so report no match rather than
	// borrow another app's usage.
	match := -1
	for i := range apps {
		an := apps[i].NormalizedName
		shorter := len(an)
		if len(target) < shorter {
			shorter = len(target)
		}
		if shorter < 4 || !(strings.HasPrefix(target, an) || strings.HasPrefix(an, target)) {
			continue
		}
		if match != -1 {
			return nil, false
		}
		match = i
	}
	if match == -1 {
		return nil, false
	}
	return &apps[match], true
}

// ShouldPruneByDefault reports whether an app should start unchecked in no-bloat restore.
func (u *AppUsage) ShouldPruneByDefault() bool {
	return u != nil && (u.Tier == TierStale || u.Tier == TierUnused)
}

// FormatBadge returns a compact colored/emoji usage indicator for TUI labels.
func FormatBadge(u *AppUsage) string {
	if u == nil {
		return ""
	}
	switch u.Tier {
	case TierActive:
		if u.DaysSinceUsed <= 1 {
			return "[active today]"
		}
		return fmt.Sprintf("[active %dd ago]", u.DaysSinceUsed)
	case TierOccasional:
		months := u.DaysSinceUsed / 30
		if months < 1 {
			months = 1
		}
		return fmt.Sprintf("[used %dmo ago]", months)
	case TierStale:
		months := u.DaysSinceUsed / 30
		return fmt.Sprintf("[stale %dmo ago]", months)
	default:
		return "[unused]"
	}
}

// Save writes AppUsage entries to JSON.
func Save(path string, apps []AppUsage) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(apps, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}

// Load reads AppUsage entries from JSON. When no entry carries a last-used
// date (Spotlight disabled, not indexed, or mdls timing out), the data has no
// signal and every app would look "unused"; Load then returns nil so callers
// fall back to selecting everything instead of silently pruning all casks.
func Load(path string) ([]AppUsage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var apps []AppUsage
	if err := json.Unmarshal(data, &apps); err != nil {
		return nil, err
	}
	if !HasSignal(apps) {
		return nil, nil
	}
	return apps, nil
}

// HasSignal reports whether at least one app has a recorded last-used date.
func HasSignal(apps []AppUsage) bool {
	for _, a := range apps {
		if !a.LastUsed.IsZero() {
			return true
		}
	}
	return false
}
