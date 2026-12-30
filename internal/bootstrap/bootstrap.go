package bootstrap

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Dependency describes a minimal CLI helper installed during Stash initialization.
type Dependency struct {
	Name        string
	Binary      string
	BrewFormula string
}

// StepEvent reports structured progress for CLI or GUI onboarding flows.
type StepEvent struct {
	Step   string
	Status string // "checking", "installing", "ready", "skipped", "error"
	Detail string
}

// Options configures minimal dependency bootstrapping.
type Options struct {
	SkipDeps     bool
	OnEvent      func(StepEvent)
	CommandCheck func(name string) bool
	FindBrewFn   func() (string, error)
	InstallBrew  func() error
	RunBrewFn    func(brewPath string, args ...string) error
}

// CoreDependencies returns the minimal macOS helper CLIs required by Stash.
// Heavyweight user applications (such as VS Code or Node.js) are intentionally excluded.
func CoreDependencies() []Dependency {
	return []Dependency{
		{Name: "mas", Binary: "mas", BrewFormula: "mas"},
		{Name: "dockutil", Binary: "dockutil", BrewFormula: "dockutil"},
		{Name: "terminal-notifier", Binary: "terminal-notifier", BrewFormula: "terminal-notifier"},
	}
}

// FindBrew locates Homebrew in PATH or standard Apple Silicon / Intel prefixes.
func FindBrew() (string, error) {
	if path, err := exec.LookPath("brew"); err == nil {
		return path, nil
	}
	for _, candidate := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", nil
}

// EnsureMinimalDependencies verifies Homebrew and Stash's minimal helper CLIs,
// installing missing ones without ever installing heavyweight user apps like VS Code.
func EnsureMinimalDependencies(opts Options) error {
	emit := func(step, status, detail string) {
		if opts.OnEvent != nil {
			opts.OnEvent(StepEvent{Step: step, Status: status, Detail: detail})
		}
	}

	if opts.SkipDeps {
		emit("dependencies", "skipped", "dependency bootstrap skipped")
		return nil
	}

	findBrew := opts.FindBrewFn
	if findBrew == nil {
		findBrew = FindBrew
	}
	installBrew := opts.InstallBrew
	if installBrew == nil {
		installBrew = defaultInstallHomebrew
	}
	runBrew := opts.RunBrewFn
	if runBrew == nil {
		runBrew = defaultRunBrew
	}
	cmdExists := opts.CommandCheck
	if cmdExists == nil {
		cmdExists = defaultCommandExists
	}

	emit("Homebrew", "checking", "Checking for Homebrew...")
	brewPath, err := findBrew()
	if err != nil {
		emit("Homebrew", "error", err.Error())
		return err
	}
	if brewPath == "" {
		emit("Homebrew", "installing", "Installing Homebrew...")
		if err := installBrew(); err != nil {
			emit("Homebrew", "error", err.Error())
			return fmt.Errorf("failed to install Homebrew: %w", err)
		}
		brewPath, err = findBrew()
		if err != nil {
			return err
		}
		if brewPath == "" {
			return fmt.Errorf("Homebrew install completed but brew is still not available in PATH")
		}
	}
	emit("Homebrew", "ready", brewPath)

	var failures []string
	for _, dep := range CoreDependencies() {
		if cmdExists(dep.Binary) {
			emit(dep.Name, "ready", "already installed")
			continue
		}
		emit(dep.Name, "installing", fmt.Sprintf("Installing %s...", dep.Name))
		if err := runBrew(brewPath, "install", dep.BrewFormula); err != nil {
			msg := fmt.Sprintf("%s: %v", dep.Name, err)
			failures = append(failures, msg)
			emit(dep.Name, "error", msg)
		} else {
			emit(dep.Name, "ready", "installed")
		}
	}

	if len(failures) > 0 {
		return fmt.Errorf("one or more dependencies failed to install: %s", strings.Join(failures, "; "))
	}
	return nil
}

func defaultCommandExists(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func defaultInstallHomebrew() error {
	cmd := exec.Command("/bin/bash", "-c", "NONINTERACTIVE=1 curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh | /bin/bash")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}

func defaultRunBrew(brewPath string, args ...string) error {
	cmd := exec.Command(brewPath, args...)
	cmd.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ENV_HINTS=1")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Stdin = os.Stdin
	return cmd.Run()
}
