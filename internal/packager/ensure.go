package packager

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// EnsureBrewFormula installs a Homebrew formula when its binary is missing.
// Best-effort and quiet: returns true if the binary is available afterwards.
func EnsureBrewFormula(formula, binary string) bool {
	if commandExists(binary) {
		return true
	}
	for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
		if _, err := os.Stat(filepath.Join(dir, "brew")); err == nil &&
			!strings.Contains(os.Getenv("PATH"), dir) {
			_ = os.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+dir)
		}
	}
	if !commandExists("brew") {
		return false
	}
	cmd := exec.Command("brew", "install", formula)
	cmd.Env = append(os.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1", "HOMEBREW_NO_ENV_HINTS=1")
	_ = cmd.Run()
	return commandExists(binary)
}
