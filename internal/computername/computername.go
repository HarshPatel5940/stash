// Package computername backs up and restores the Mac's ComputerName,
// LocalHostName and HostName (scutil), so a reset Mac keeps its network name.
package computername

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/execx"
)

// BackupRelPath is where the record lives inside a backup.
const BackupRelPath = "system/computer-name.json"

// Keys restored, in order.
var Keys = []string{"ComputerName", "LocalHostName", "HostName"}

// State holds the scutil names ("" when unset).
type State map[string]string

// Capture reads the current names.
func Capture(r execx.Runner) State {
	st := State{}
	for _, k := range Keys {
		out, err := r.Output(5*time.Second, "scutil", "--get", k)
		if err != nil {
			continue // e.g. "HostName: not set"
		}
		if v := strings.TrimSpace(out); valid(v) {
			st[k] = v
		}
	}
	return st
}

// Save writes st as JSON.
func Save(path string, st State) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0644)
}

// Load reads a saved State.
func Load(path string) (State, error) {
	st := State{}
	b, err := os.ReadFile(path)
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(b, &st)
}

func valid(v string) bool {
	return v != "" && len(v) <= 255 && !strings.ContainsAny(v, "\n\r\x00") && !strings.HasPrefix(v, "-")
}

// Result describes what Restore did.
type Result struct {
	Changed []string // "ComputerName: old -> new"
	Same    bool     // everything already matched
	Planned []string // dry-run commands
	Failed  []string
}

// Restore sets each backed-up name that differs from the current one with
// `sudo scutil --set`. warmSudo (optional) is called once before the first
// change so there is a single password prompt; it returns a stop func.
func Restore(r execx.Runner, backup State, dryRun bool, warmSudo func() func()) Result {
	var res Result
	type change struct{ key, from, to string }
	var changes []change
	for _, k := range Keys {
		want := backup[k]
		if !valid(want) {
			continue
		}
		cur, _ := r.Output(5*time.Second, "scutil", "--get", k)
		cur = strings.TrimSpace(cur)
		if cur == want {
			continue
		}
		changes = append(changes, change{k, cur, want})
	}
	if len(changes) == 0 {
		res.Same = true
		return res
	}
	if dryRun {
		for _, c := range changes {
			res.Planned = append(res.Planned, fmt.Sprintf("sudo scutil --set %s %q", c.key, c.to))
		}
		return res
	}
	if warmSudo != nil {
		stop := warmSudo()
		defer stop()
	}
	for _, c := range changes {
		if err := r.Interactive(30*time.Second, "sudo", "scutil", "--set", c.key, c.to); err != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v", c.key, err))
			continue
		}
		res.Changed = append(res.Changed, fmt.Sprintf("%s: %q -> %q", c.key, c.from, c.to))
	}
	return res
}
