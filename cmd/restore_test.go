package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/config"
)

func TestWrapDecryptError_KeyMismatch(t *testing.T) {
	err := wrapDecryptError(
		errors.New("identity did not match any of the recipients: incorrect identity for recipient block"),
		"1",
		"/Users/test/.stash.key",
	)

	msg := err.Error()
	if !strings.Contains(msg, "different key") {
		t.Fatalf("expected key mismatch guidance, got: %s", msg)
	}
	if !strings.Contains(msg, "stash restore 1 -k") {
		t.Fatalf("expected command hint with -k, got: %s", msg)
	}
}

func TestUniqueFlatName(t *testing.T) {
	used := map[string]bool{}
	if got := uniqueFlatName(used, "a-b-c-.env"); got != "a-b-c-.env" {
		t.Fatalf("first name changed: %s", got)
	}
	if got := uniqueFlatName(used, "a-b-c-.env"); got != "a-b-c-.env~2" {
		t.Fatalf("collision not resolved: %s", got)
	}
	if got := uniqueFlatName(used, "a-b-c-.env"); got != "a-b-c-.env~3" {
		t.Fatalf("second collision not resolved: %s", got)
	}
}

func TestCountBrewApps(t *testing.T) {
	lines := []string{`tap "homebrew/bundle"`, `cask "raycast"`, `brew "git"`, "", `mas "Xcode", id: 497799835`}
	if got := countBrewApps(lines); got != 3 {
		t.Fatalf("countBrewApps = %d, want 3", got)
	}
	if got := countBrewApps([]string{`tap "homebrew/cask"`}); got != 0 {
		t.Fatalf("taps alone should count as 0 apps, got %d", got)
	}
}

func TestRestoreGuardFromConfig(t *testing.T) {
	t.Setenv("HOME", "/Users/dev")
	cfg := config.DefaultConfig()
	cfg.SearchPaths = []string{"/Volumes/Work/code"}
	g := newRestoreGuard(cfg)
	if _, err := g.Resolve("/Volumes/Work/code/api/.env"); err != nil {
		t.Fatalf("configured search path should be allowed: %v", err)
	}
	if _, err := g.Resolve("~/.zshrc"); err != nil {
		t.Fatalf("home should be allowed: %v", err)
	}
	if _, err := g.Resolve("/etc/hosts"); err == nil {
		t.Fatal("/etc/hosts must be rejected")
	}
	if !isSyntheticRestoreEntry("wallpaper/wallpaper.json") || isSyntheticRestoreEntry("dotfiles/.zshrc") {
		t.Fatal("isSyntheticRestoreEntry misclassified entries")
	}
}
