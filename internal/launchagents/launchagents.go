// Package launchagents restores the user's custom LaunchAgents captured by
// internal/devconfigs and loads them with launchctl.
package launchagents

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/execx"
)

// BackupRelDir is where devconfigs stores LaunchAgent plists in a backup.
const BackupRelDir = "dev-configs/system-glue/launch-agents"

// Result summarises Restore.
type Result struct {
	Loaded        []string
	AlreadyLoaded []string
	Skipped       []string // "name: reason"
	Failed        []string // "name: error"
	Planned       []string // dry-run
}

// Options configures Restore.
type Options struct {
	SourceDir string // extracted BackupRelDir
	Home      string
	UID       int
	DryRun    bool
}

type plistInfo struct {
	Label            string   `json:"Label"`
	Program          string   `json:"Program"`
	ProgramArguments []string `json:"ProgramArguments"`
}

// Restore copies each backed-up plist into ~/Library/LaunchAgents (never
// overwriting an existing file) and bootstraps it into the GUI domain.
// Stash's own com.stash.* agents are skipped (drive register manages them),
// as are agents whose program is not installed yet.
func Restore(r execx.Runner, opt Options) Result {
	var res Result
	entries, err := os.ReadDir(opt.SourceDir)
	if err != nil {
		return res
	}
	agentsDir := filepath.Join(opt.Home, "Library", "LaunchAgents")
	domain := fmt.Sprintf("gui/%d", opt.UID)

	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".plist") {
			continue
		}
		if strings.HasPrefix(name, "com.stash.") {
			res.Skipped = append(res.Skipped, name+": managed by 'stash drive register'")
			continue
		}
		dest, ok := safeDest(agentsDir, name)
		if !ok {
			res.Skipped = append(res.Skipped, name+": unsafe file name")
			continue
		}
		src := filepath.Join(opt.SourceDir, name)

		info, err := readPlist(r, src)
		if err != nil {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: unreadable plist (%v)", name, err))
			continue
		}
		if prog := info.program(); prog == "" {
			res.Skipped = append(res.Skipped, name+": no Program/ProgramArguments")
			continue
		} else if !programExists(r, prog) {
			res.Skipped = append(res.Skipped, fmt.Sprintf("%s: %s is not installed yet", name, prog))
			continue
		}
		label := info.Label
		if label == "" {
			label = strings.TrimSuffix(name, ".plist")
		}

		if opt.DryRun {
			res.Planned = append(res.Planned, "launchctl bootstrap "+domain+" "+dest)
			continue
		}
		if _, err := os.Stat(dest); os.IsNotExist(err) {
			if err := copyFile(src, dest); err != nil {
				res.Failed = append(res.Failed, fmt.Sprintf("%s: copy failed: %v", name, err))
				continue
			}
		}
		if _, err := r.Output(10*time.Second, "launchctl", "print", domain+"/"+label); err == nil {
			res.AlreadyLoaded = append(res.AlreadyLoaded, label)
			continue
		}
		if out, err := r.Output(30*time.Second, "launchctl", "bootstrap", domain, dest); err != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v %s", name, err, strings.TrimSpace(out)))
			continue
		}
		res.Loaded = append(res.Loaded, label)
	}
	return res
}

// safeDest keeps the destination inside ~/Library/LaunchAgents.
func safeDest(agentsDir, name string) (string, bool) {
	if name != filepath.Base(name) || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return "", false
	}
	dest := filepath.Join(agentsDir, name)
	if filepath.Dir(dest) != filepath.Clean(agentsDir) {
		return "", false
	}
	return dest, true
}

func readPlist(r execx.Runner, path string) (plistInfo, error) {
	var info plistInfo
	out, err := r.Output(10*time.Second, "plutil", "-convert", "json", "-o", "-", path)
	if err != nil {
		return info, err
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		return info, err
	}
	return info, nil
}

func (p plistInfo) program() string {
	if p.Program != "" {
		return p.Program
	}
	if len(p.ProgramArguments) > 0 {
		return p.ProgramArguments[0]
	}
	return ""
}

func programExists(r execx.Runner, prog string) bool {
	if filepath.IsAbs(prog) {
		fi, err := os.Stat(prog)
		return err == nil && !fi.IsDir()
	}
	return r.Has(prog)
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
