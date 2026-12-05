// Package loginshell backs up and restores the user's login shell (e.g. fish
// from Homebrew), which is a directory-service setting and not a dotfile, so
// a restored Mac otherwise comes back with the default zsh.
package loginshell

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

type State struct {
	Path string `json:"path"`
}

// Current returns the login shell of the current user.
func Current() string {
	if u, err := user.Current(); err == nil {
		if out, err := exec.Command("dscl", ".", "-read", "/Users/"+u.Username, "UserShell").Output(); err == nil {
			if p := parseUserShell(string(out)); p != "" {
				return p
			}
		}
	}
	return os.Getenv("SHELL")
}

func parseUserShell(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "UserShell:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "UserShell:"))
		}
	}
	return ""
}

// Backup writes login-shell.json into outDir.
func Backup(outDir string) error {
	p := Current()
	if p == "" {
		return fmt.Errorf("could not determine login shell")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(State{Path: p}, "", "  ")
	return os.WriteFile(filepath.Join(outDir, "login-shell.json"), b, 0644)
}

// Restore switches the login shell to the backed-up one. It must run after
// Homebrew formulae are installed (fish lives in /opt/homebrew/bin). Returns a
// human-readable note ("" when nothing needed doing).
func Restore(file string) (string, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil || st.Path == "" {
		return "", fmt.Errorf("invalid login shell record")
	}
	if !filepath.IsAbs(st.Path) || strings.ContainsAny(st.Path, "\n\r ") {
		return "", fmt.Errorf("refusing suspicious shell path %q", st.Path)
	}
	if st.Path == Current() {
		return "", nil
	}
	if fi, err := os.Stat(st.Path); err != nil || fi.IsDir() || fi.Mode()&0111 == 0 {
		return "", fmt.Errorf("login shell %s is not installed yet (install it, then run: chsh -s %s)", st.Path, st.Path)
	}
	if !inEtcShells(st.Path) {
		cmd := exec.Command("sudo", "tee", "-a", "/etc/shells")
		cmd.Stdin = strings.NewReader(st.Path + "\n")
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("could not add %s to /etc/shells: %w", st.Path, err)
		}
	}
	cmd := exec.Command("chsh", "-s", st.Path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("chsh failed: %w (run: chsh -s %s)", err, st.Path)
	}
	return "Login shell set to " + st.Path + " (open a new terminal window)", nil
}

func inEtcShells(path string) bool {
	b, err := os.ReadFile("/etc/shells")
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == path {
			return true
		}
	}
	return false
}
