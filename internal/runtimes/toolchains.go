package runtimes

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/execx"
)

// Paths of command manifests and system glue inside a backup (relative to
// the extracted archive root), as written by internal/devconfigs.
const (
	RustupManifest  = "dev-configs/manifests/rustup-toolchains.txt"
	UVManifest      = "dev-configs/manifests/uv-tools.txt"
	OllamaManifest  = "dev-configs/manifests/ollama-models.txt"
	CrontabManifest = "dev-configs/system-glue/crontab.txt"
	HostsManifest   = "dev-configs/system-glue/hosts"
)

// ParseRustupToolchains parses `rustup toolchain list`, e.g.
//
//	stable-aarch64-apple-darwin (default)
//	nightly-2024-05-01-aarch64-apple-darwin (active)
//
// and returns toolchain names plus the default one.
func ParseRustupToolchains(out string) (toolchains []string, def string) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !validVersion(fields[0]) {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "no installed toolchains") {
			continue
		}
		toolchains = append(toolchains, fields[0])
		if strings.Contains(line, "default") {
			def = fields[0]
		}
	}
	return toolchains, def
}

// ParseUVTools parses `uv tool list`, e.g.
//
//	ruff v0.4.1
//	- ruff
//	httpie v3.2.2
//	- http
//
// returning tool names only (executables lines start with "-").
func ParseUVTools(out string) []string {
	var tools []string
	for _, line := range strings.Split(out, "\n") {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "-") || strings.HasPrefix(strings.ToLower(t), "no tools") {
			continue
		}
		fields := strings.Fields(t)
		if len(fields) >= 1 && validVersion(fields[0]) {
			tools = append(tools, fields[0])
		}
	}
	return tools
}

// ParseOllamaModels parses `ollama list` (header NAME ID SIZE MODIFIED).
func ParseOllamaModels(out string) []string {
	var models []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || fields[0] == "NAME" || !validVersion(fields[0]) {
			continue
		}
		models = append(models, fields[0])
	}
	return models
}

// ToolchainResult summarises RestoreToolchains.
type ToolchainResult struct {
	Installed   []string
	Failed      []string
	Notes       []string // suggestions / skipped items the user should see
	Planned     []string // dry-run commands
	CrontabDone bool
}

// ToolchainOptions configures RestoreToolchains.
type ToolchainOptions struct {
	ExtractDir string
	Home       string // where the hosts copy is kept for the suggested sudo cp
	HostsPath  string // defaults to /etc/hosts
	DryRun     bool
	Timeout    time.Duration
	Progress   func(string)
}

// RestoreToolchains reinstalls rustup toolchains and uv tools, suggests
// Ollama pulls (models are large, so never automatic), reloads the crontab
// only when the current one is empty, and prints (never applies) /etc/hosts
// differences with the exact sudo command.
func RestoreToolchains(r execx.Runner, opt ToolchainOptions) ToolchainResult {
	var res ToolchainResult
	if opt.Timeout <= 0 {
		opt.Timeout = 15 * time.Minute
	}
	if opt.HostsPath == "" {
		opt.HostsPath = "/etc/hosts"
	}
	progress := opt.Progress
	if progress == nil {
		progress = func(string) {}
	}
	read := func(rel string) (string, bool) {
		b, err := os.ReadFile(filepath.Join(opt.ExtractDir, rel))
		return string(b), err == nil
	}
	run := func(label string, cmd ...string) {
		if opt.DryRun {
			res.Planned = append(res.Planned, strings.Join(cmd, " "))
			return
		}
		progress(label)
		if out, err := r.Output(opt.Timeout, cmd[0], cmd[1:]...); err != nil {
			res.Failed = append(res.Failed, fmt.Sprintf("%s: %v %s", strings.Join(cmd, " "), err, lastLine(out)))
		} else {
			res.Installed = append(res.Installed, strings.Join(cmd[1:], " "))
		}
	}

	if out, ok := read(RustupManifest); ok {
		toolchains, def := ParseRustupToolchains(out)
		if len(toolchains) > 0 {
			if !r.Has("rustup") {
				res.Notes = append(res.Notes, fmt.Sprintf("rustup not installed: skipped %d toolchain(s) (%s)", len(toolchains), strings.Join(toolchains, ", ")))
			} else {
				for _, tc := range toolchains {
					run("rustup: installing "+tc+"...", "rustup", "toolchain", "install", tc)
				}
				if def != "" {
					run("rustup: default "+def, "rustup", "default", def)
				}
			}
		}
	}

	if out, ok := read(UVManifest); ok {
		tools := ParseUVTools(out)
		if len(tools) > 0 {
			if !r.Has("uv") {
				res.Notes = append(res.Notes, fmt.Sprintf("uv not installed: skipped %d tool(s) (%s)", len(tools), strings.Join(tools, ", ")))
			} else {
				for _, t := range tools {
					run("uv: installing "+t+"...", "uv", "tool", "install", t)
				}
			}
		}
	}

	if out, ok := read(OllamaManifest); ok {
		if models := ParseOllamaModels(out); len(models) > 0 {
			prefix := "Ollama models (large downloads, not pulled automatically):"
			if !r.Has("ollama") {
				prefix = "Ollama not installed; after installing it, pull your models:"
			}
			note := prefix
			for _, mdl := range models {
				note += "\n    ollama pull " + mdl
			}
			res.Notes = append(res.Notes, note)
		}
	}

	if body, ok := read(CrontabManifest); ok && strings.TrimSpace(body) != "" {
		current, err := r.Output(30*time.Second, "crontab", "-l")
		emptyNow := strings.TrimSpace(current) == "" || (err != nil && strings.Contains(strings.ToLower(current), "no crontab"))
		switch {
		case err != nil && !emptyNow:
			res.Notes = append(res.Notes, fmt.Sprintf("crontab: could not read current crontab (%v); left unchanged", err))
		case !emptyNow:
			res.Notes = append(res.Notes, "crontab: a crontab already exists; left unchanged (backup copy restored to ~/.stash/restore/crontab.txt)")
			saveCopy(opt.Home, "crontab.txt", body, opt.DryRun)
		case opt.DryRun:
			res.Planned = append(res.Planned, "crontab <backup crontab.txt>")
		default:
			file := filepath.Join(opt.ExtractDir, CrontabManifest)
			if out, err := r.Output(30*time.Second, "crontab", file); err != nil {
				res.Failed = append(res.Failed, fmt.Sprintf("crontab: %v %s", err, lastLine(out)))
			} else {
				res.CrontabDone = true
				res.Installed = append(res.Installed, "crontab")
			}
		}
	}

	if backup, ok := read(HostsManifest); ok {
		current, _ := os.ReadFile(opt.HostsPath)
		onlyBackup, onlyCurrent := lineDiff(backup, string(current))
		if len(onlyBackup) > 0 || len(onlyCurrent) > 0 {
			note := "/etc/hosts differs from the backup (not modified):"
			for _, l := range onlyBackup {
				note += "\n    + " + l
			}
			for _, l := range onlyCurrent {
				note += "\n    - " + l
			}
			if p := saveCopy(opt.Home, "hosts", backup, opt.DryRun); p != "" {
				note += fmt.Sprintf("\n    To apply: sudo cp %q /etc/hosts", p)
			}
			res.Notes = append(res.Notes, note)
		}
	}
	return res
}

// saveCopy keeps a restored copy under ~/.stash/restore so suggested commands
// still work after the temporary extract dir is deleted.
func saveCopy(home, name, body string, dryRun bool) string {
	if home == "" {
		return ""
	}
	p := filepath.Join(home, ".stash", "restore", name)
	if dryRun {
		return p
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return ""
	}
	if err := os.WriteFile(p, []byte(body), 0644); err != nil {
		return ""
	}
	return p
}

// lineDiff returns non-comment, non-blank lines present only in a and only in b.
func lineDiff(a, b string) (onlyA, onlyB []string) {
	set := func(s string) (map[string]bool, []string) {
		m := map[string]bool{}
		var order []string
		for _, l := range strings.Split(s, "\n") {
			l = strings.Join(strings.Fields(l), " ")
			if l == "" || strings.HasPrefix(l, "#") || m[l] {
				continue
			}
			m[l] = true
			order = append(order, l)
		}
		return m, order
	}
	ma, oa := set(a)
	mb, ob := set(b)
	for _, l := range oa {
		if !mb[l] {
			onlyA = append(onlyA, l)
		}
	}
	for _, l := range ob {
		if !ma[l] {
			onlyB = append(onlyB, l)
		}
	}
	return onlyA, onlyB
}
