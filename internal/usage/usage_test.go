package usage

import (
	"path/filepath"
	"testing"
	"time"
)

func TestClassifyAndMatchCask(t *testing.T) {
	now := time.Now()
	apps := []AppUsage{
		{Name: "Visual Studio Code", NormalizedName: NormalizeName("Visual Studio Code"), LastUsed: now.Add(-48 * time.Hour), Tier: TierActive, DaysSinceUsed: 2},
		{Name: "iTerm", NormalizedName: NormalizeName("iTerm"), LastUsed: now.Add(-90 * 24 * time.Hour), Tier: TierOccasional, DaysSinceUsed: 90},
		{Name: "OldApp", NormalizedName: NormalizeName("OldApp"), LastUsed: now.Add(-300 * 24 * time.Hour), Tier: TierStale, DaysSinceUsed: 300},
		{Name: "NeverOpened", NormalizedName: NormalizeName("NeverOpened"), Tier: TierUnused, DaysSinceUsed: -1},
	}

	if u, ok := MatchCask("visual-studio-code", apps); !ok || u.Tier != TierActive || u.ShouldPruneByDefault() {
		t.Fatalf("expected active match for visual-studio-code, got %+v ok=%v", u, ok)
	}
	if u, ok := MatchCask("iterm2", apps); !ok || u.Tier != TierOccasional {
		t.Fatalf("expected occasional match for iterm2, got %+v ok=%v", u, ok)
	}
	if u, ok := MatchCask("oldapp", apps); !ok || !u.ShouldPruneByDefault() {
		t.Fatalf("expected stale app to prune by default, got %+v", u)
	}
	if u, ok := MatchCask("neveropened", apps); !ok || !u.ShouldPruneByDefault() {
		t.Fatalf("expected unused app to prune by default, got %+v", u)
	}

	p := filepath.Join(t.TempDir(), "app-usage.json")
	if err := Save(p, apps); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil || len(loaded) != len(apps) {
		t.Fatalf("Save/Load mismatch: err=%v len=%d", err, len(loaded))
	}
}

func TestLoadWithoutSignalReturnsNil(t *testing.T) {
	apps := []AppUsage{
		{Name: "A", NormalizedName: "a", Tier: TierUnused, DaysSinceUsed: -1},
		{Name: "B", NormalizedName: "b", Tier: TierUnused, DaysSinceUsed: -1},
	}
	p := filepath.Join(t.TempDir(), "app-usage.json")
	if err := Save(p, apps); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if loaded != nil {
		t.Fatalf("expected nil usage when no app has a last-used date, got %d entries", len(loaded))
	}
}

func TestMatchCaskPrefixOnlyWhenUnambiguous(t *testing.T) {
	apps := []AppUsage{
		{Name: "iTerm", NormalizedName: NormalizeName("iTerm")},
		{Name: "Docker", NormalizedName: NormalizeName("Docker")},
		{Name: "Microsoft Word Viewer", NormalizedName: NormalizeName("Microsoft Word Viewer")},
		{Name: "Microsoft Word Helper", NormalizedName: NormalizeName("Microsoft Word Helper")},
		{Name: "Arc", NormalizedName: NormalizeName("Arc")},
	}
	if u, ok := MatchCask("iterm2", apps); !ok || u.Name != "iTerm" {
		t.Fatalf("iterm2 should match iTerm, got %+v %v", u, ok)
	}
	if u, ok := MatchCask("docker-desktop", apps); !ok || u.Name != "Docker" {
		t.Fatalf("docker-desktop should match Docker, got %+v %v", u, ok)
	}
	if u, ok := MatchCask("microsoft-word", apps); ok {
		t.Fatalf("ambiguous prefix should not match, got %+v", u)
	}
	if u, ok := MatchCask("arcade-tool", apps); ok {
		t.Fatalf("short app names must not prefix-match, got %+v", u)
	}
	if u, ok := MatchCask("arc", apps); !ok || u.Name != "Arc" {
		t.Fatalf("exact match must still work for short names, got %+v %v", u, ok)
	}
}
