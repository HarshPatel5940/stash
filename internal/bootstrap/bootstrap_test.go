package bootstrap

import (
	"strings"
	"testing"
)

func TestCoreDependenciesAreMinimal(t *testing.T) {
	deps := CoreDependencies()
	if len(deps) != 3 {
		t.Fatalf("expected 3 minimal core deps, got %d: %+v", len(deps), deps)
	}
	forbidden := map[string]bool{
		"visual-studio-code": true,
		"code":               true,
		"node":               true,
		"npm":                true,
	}
	for _, d := range deps {
		if forbidden[strings.ToLower(d.BrewFormula)] || forbidden[strings.ToLower(d.Binary)] {
			t.Fatalf("forbidden heavyweight dependency found in CoreDependencies: %+v", d)
		}
	}
}

func TestEnsureMinimalDependenciesSkipDeps(t *testing.T) {
	called := false
	err := EnsureMinimalDependencies(Options{
		SkipDeps: true,
		FindBrewFn: func() (string, error) {
			called = true
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("SkipDeps returned error: %v", err)
	}
	if called {
		t.Fatal("FindBrewFn must not be called when SkipDeps=true")
	}
}

func TestEnsureMinimalDependenciesInstallsOnlyMissing(t *testing.T) {
	installed := []string{}
	brewInstalled := false
	err := EnsureMinimalDependencies(Options{
		FindBrewFn: func() (string, error) {
			if !brewInstalled {
				return "", nil
			}
			return "/opt/homebrew/bin/brew", nil
		},
		InstallBrew: func() error {
			brewInstalled = true
			return nil
		},
		CommandCheck: func(name string) bool {
			return name == "mas" // already present
		},
		RunBrewFn: func(brewPath string, args ...string) error {
			installed = append(installed, strings.Join(args, " "))
			return nil
		},
	})
	if err != nil {
		t.Fatalf("EnsureMinimalDependencies failed: %v", err)
	}
	if !brewInstalled {
		t.Fatal("expected Homebrew to be installed")
	}
	if len(installed) != 2 || installed[0] != "install dockutil" || installed[1] != "install terminal-notifier" {
		t.Fatalf("unexpected brew installs: %v", installed)
	}
}
