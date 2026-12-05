// Package firewall snapshots and restores the macOS Application Firewall via
// /usr/libexec/ApplicationFirewall/socketfilterfw. Read-only queries do not
// need root; setters do, so restore prompts for sudo at apply time.
package firewall

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

const sfwBin = "/usr/libexec/ApplicationFirewall/socketfilterfw"

type State struct {
	GlobalEnabled  bool      `json:"global_enabled"`
	StealthMode    bool      `json:"stealth_mode"`
	BlockAll       bool      `json:"block_all"`
	AllowSigned    bool      `json:"allow_signed"`
	AllowSignedApp bool      `json:"allow_signed_app"`
	LoggingMode    bool      `json:"logging_mode"`
	Apps           []AppRule `json:"apps"`
}

type AppRule struct {
	Path    string `json:"path"`
	Allowed bool   `json:"allowed"`
}

type Manager struct {
	outputFile string
}

func NewManager(outputFile string) *Manager {
	return &Manager{outputFile: outputFile}
}

func Available() bool {
	_, err := os.Stat(sfwBin)
	return err == nil
}

func (m *Manager) BackupAll() error {
	if !Available() {
		return fmt.Errorf("socketfilterfw not present (non-macOS?)")
	}

	allowBuiltin, allowDownloaded := parseAllowSigned(queryOutput("--getallowsigned"))
	state := State{
		GlobalEnabled:  parseEnabled(queryOutput("--getglobalstate")),
		StealthMode:    parseEnabled(queryOutput("--getstealthmode")),
		BlockAll:       parseEnabled(queryOutput("--getblockall")),
		AllowSigned:    allowBuiltin,
		AllowSignedApp: allowDownloaded,
		Apps:           listApps(),
	}

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(parentDir(m.outputFile), 0755); err != nil {
		return err
	}
	return os.WriteFile(m.outputFile, data, 0644)
}

func (m *Manager) Restore(backupFile string) error {
	if !Available() {
		return fmt.Errorf("socketfilterfw not present (non-macOS?)")
	}

	data, err := os.ReadFile(backupFile)
	if err != nil {
		return err
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return err
	}

	fmt.Println("  Restoring firewall state (sudo may prompt)...")
	for _, args := range restoreCommands(state, pathExists) {
		runSudo(args)
	}
	return nil
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// restoreCommands builds the socketfilterfw argument lists (without the binary
// name) needed to apply state. Flags must match the usage of current macOS
// socketfilterfw: there is no logging-mode setter and blocking an app is
// --blockapp, not --block. Apps whose path does not exist are skipped.
func restoreCommands(state State, exists func(string) bool) [][]string {
	cmds := [][]string{
		onOff("--setglobalstate", state.GlobalEnabled),
		onOff("--setstealthmode", state.StealthMode),
		onOff("--setblockall", state.BlockAll),
		onOff("--setallowsigned", state.AllowSigned),
		onOff("--setallowsignedapp", state.AllowSignedApp),
	}
	for _, app := range state.Apps {
		if app.Path == "" || !exists(app.Path) {
			continue // App not installed yet; skip silently.
		}
		cmds = append(cmds, []string{"--add", app.Path})
		if app.Allowed {
			cmds = append(cmds, []string{"--unblockapp", app.Path})
		} else {
			cmds = append(cmds, []string{"--blockapp", app.Path})
		}
	}
	return cmds
}

func queryOutput(flag string) string {
	out, err := exec.Command(sfwBin, flag).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// parseEnabled interprets a socketfilterfw getter reply. Usage text (printed
// for unknown flags) is never treated as enabled.
func parseEnabled(out string) bool {
	lower := strings.ToLower(strings.TrimSpace(out))
	if lower == "" || strings.HasPrefix(lower, "usage:") {
		return false
	}
	if strings.Contains(lower, "disabled") || strings.HasSuffix(lower, " off") {
		return false
	}
	return strings.Contains(lower, "enabled") || strings.HasSuffix(lower, " on") ||
		strings.Contains(lower, "state = 1")
}

// parseAllowSigned splits the two-line --getallowsigned reply into the
// built-in and downloaded signed software settings.
func parseAllowSigned(out string) (builtin, downloaded bool) {
	for _, line := range strings.Split(strings.ToLower(out), "\n") {
		on := strings.Contains(line, "enabled")
		switch {
		case strings.Contains(line, "built-in"):
			builtin = on
		case strings.Contains(line, "downloaded"):
			downloaded = on
		}
	}
	return builtin, downloaded
}

func listApps() []AppRule {
	out, err := exec.Command(sfwBin, "--listapps").Output()
	if err != nil {
		return nil
	}
	var apps []AppRule
	var current AppRule
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		// Lines look like:
		//   1 :  /Applications/Foo.app
		//        ( Allow incoming connections )
		if strings.HasPrefix(trimmed, "(") {
			current.Allowed = strings.Contains(strings.ToLower(trimmed), "allow")
			if current.Path != "" {
				apps = append(apps, current)
				current = AppRule{}
			}
			continue
		}
		if idx := strings.Index(trimmed, ":"); idx != -1 {
			path := strings.TrimSpace(trimmed[idx+1:])
			if strings.HasPrefix(path, "/") {
				current.Path = path
			}
		}
	}
	return apps
}

func onOff(flag string, enabled bool) []string {
	if enabled {
		return []string{flag, "on"}
	}
	return []string{flag, "off"}
}

func runSudo(args []string) {
	cmd := exec.Command("sudo", append([]string{sfwBin}, args...)...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		fmt.Printf("  Warning: socketfilterfw %s failed: %v\n", strings.Join(args, " "), err)
	}
}

func parentDir(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[:i]
		}
	}
	return "."
}
