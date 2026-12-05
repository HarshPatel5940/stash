// Package devconfigs captures modern developer, AI tooling, terminal/WM,
// runtime-manager manifests, and macOS system glue configs without pulling
// multi-gigabyte caches or model weights.
package devconfigs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/execx"
	"github.com/harshpatel5940/stash/internal/runtimes"
)

const maxSingleFileBytes = 10 * 1024 * 1024 // 10 MB cap to avoid accidentally grabbing caches/weights

// CapturedItem describes a config file, directory, or command manifest captured.
type CapturedItem struct {
	Category      string `json:"category"`
	Name          string `json:"name"`
	OriginalPath  string `json:"original_path"`
	BackupRelPath string `json:"backup_rel_path"` // relative to backup tempDir root (e.g. "dev-configs/...")
	Size          int64  `json:"size"`
	IsDir         bool   `json:"is_dir"`
	AutoRestore   bool   `json:"auto_restore"` // false for manifests or /etc/hosts
}

// Collector scans and copies modern dev/AI configs into outputDir.
type Collector struct {
	homeDir     string
	outputDir   string // e.g. <tempDir>/dev-configs
	projectDirs []string
	maxDepth    int
	runCmds     bool
}

// NewCollector creates a Collector rooted at the user's home directory.
func NewCollector(homeDir, outputDir string) *Collector {
	return &Collector{
		homeDir:   homeDir,
		outputDir: outputDir,
		maxDepth:  5,
		runCmds:   true,
	}
}

// NewCollectorNoExec creates a Collector that only copies files (useful for deterministic unit tests).
func NewCollectorNoExec(homeDir, outputDir string) *Collector {
	return &Collector{
		homeDir:   homeDir,
		outputDir: outputDir,
		maxDepth:  5,
		runCmds:   false,
	}
}

// SetProjectDirs configures workspace directories scanned for per-project AI memory & context files.
func (c *Collector) SetProjectDirs(dirs []string, maxDepth int) {
	c.projectDirs = dirs
	if maxDepth > 0 {
		c.maxDepth = maxDepth
	}
}

type targetSpec struct {
	category    string
	name        string
	relHome     string // path relative to homeDir (empty if absPath set)
	absPath     string // absolute path (e.g. /etc/hosts)
	destSubpath string // relative to outputDir
	isDir       bool
	autoRestore bool
}

func defaultTargets() []targetSpec {
	return []targetSpec{
		// AI & modern editors (global configs, MCP, skills, hooks, agents)
		{"ai", "Claude global state & MCP", ".claude.json", "", "ai/claude/dot-claude.json", false, true},
		{"ai", "Claude inner config", ".claude/.claude.json", "", "ai/claude/inner-claude.json", false, true},
		{"ai", "Claude settings", ".claude/settings.json", "", "ai/claude/settings.json", false, true},
		{"ai", "Claude local settings", ".claude/settings.local.json", "", "ai/claude/settings.local.json", false, true},
		{"ai", "Claude keybindings", ".claude/keybindings.json", "", "ai/claude/keybindings.json", false, true},
		{"ai", "Claude instructions", ".claude/CLAUDE.md", "", "ai/claude/CLAUDE.md", false, true},
		{"ai", "Claude commands", ".claude/commands", "", "ai/claude/commands", true, true},
		{"ai", "Claude skills", ".claude/skills", "", "ai/claude/skills", true, true},
		{"ai", "Claude agents", ".claude/agents", "", "ai/claude/agents", true, true},
		{"ai", "Claude hooks", ".claude/hooks", "", "ai/claude/hooks", true, true},
		{"ai", "Claude plugins", ".claude/plugins", "", "ai/claude/plugins", true, true},
		{"ai", "Agent skills (~/.agents)", ".agents/skills", "", "ai/agents/skills", true, true},
		{"ai", "Agent skill lock", ".agents/.skill-lock.json", "", "ai/agents/skill-lock.json", false, true},
		{"ai", "Cursor settings", "Library/Application Support/Cursor/User/settings.json", "", "ai/cursor/settings.json", false, true},
		{"ai", "Cursor keybindings", "Library/Application Support/Cursor/User/keybindings.json", "", "ai/cursor/keybindings.json", false, true},
		{"ai", "Cursor MCP config", ".cursor/mcp.json", "", "ai/cursor/mcp.json", false, true},
		{"ai", "Cursor snippets", "Library/Application Support/Cursor/User/snippets", "", "ai/cursor/snippets", true, true},
		{"ai", "Cursor global rules", ".cursor/rules", "", "ai/cursor/rules", true, true},
		{"ai", "Cursor memories", ".cursor/memories", "", "ai/cursor/memories", true, true},
		{"ai", "Windsurf MCP config", ".codeium/windsurf/mcp_config.json", "", "ai/windsurf/mcp_config.json", false, true},
		{"ai", "Windsurf settings", "Library/Application Support/Windsurf/User/settings.json", "", "ai/windsurf/settings.json", false, true},
		{"ai", "Zed settings", ".config/zed/settings.json", "", "ai/zed/settings.json", false, true},
		{"ai", "Zed keymap", ".config/zed/keymap.json", "", "ai/zed/keymap.json", false, true},
		{"ai", "Gemini settings", ".gemini/settings.json", "", "ai/gemini/settings.json", false, true},
		{"ai", "Gemini instructions", ".gemini/GEMINI.md", "", "ai/gemini/GEMINI.md", false, true},
		{"ai", "Gemini skills", ".gemini/skills", "", "ai/gemini/skills", true, true},
		{"ai", "Gemini config", ".gemini/config", "", "ai/gemini/config", true, true},
		{"ai", "Gemini projects map", ".gemini/projects.json", "", "ai/gemini/projects.json", false, true},
		{"ai", "Gemini trusted folders", ".gemini/trustedFolders.json", "", "ai/gemini/trustedFolders.json", false, true},
		{"ai", "Codex config", ".codex/config.toml", "", "ai/codex/config.toml", false, true},
		{"ai", "Codex instructions", ".codex/instructions.md", "", "ai/codex/instructions.md", false, true},
		{"ai", "Codex skills", ".codex/skills", "", "ai/codex/skills", true, true},
		{"ai", "Codex memories", ".codex/memories", "", "ai/codex/memories", true, true},

		// VS Code family (Code, Insiders, VSCodium): settings, keybindings, snippets
		{"editors", "VS Code settings", "Library/Application Support/Code/User/settings.json", "", "editors/vscode/settings.json", false, true},
		{"editors", "VS Code keybindings", "Library/Application Support/Code/User/keybindings.json", "", "editors/vscode/keybindings.json", false, true},
		{"editors", "VS Code snippets", "Library/Application Support/Code/User/snippets", "", "editors/vscode/snippets", true, true},
		{"editors", "VS Code Insiders settings", "Library/Application Support/Code - Insiders/User/settings.json", "", "editors/vscode-insiders/settings.json", false, true},
		{"editors", "VS Code Insiders keybindings", "Library/Application Support/Code - Insiders/User/keybindings.json", "", "editors/vscode-insiders/keybindings.json", false, true},
		{"editors", "VS Code Insiders snippets", "Library/Application Support/Code - Insiders/User/snippets", "", "editors/vscode-insiders/snippets", true, true},
		{"editors", "VSCodium settings", "Library/Application Support/VSCodium/User/settings.json", "", "editors/vscodium/settings.json", false, true},
		{"editors", "VSCodium keybindings", "Library/Application Support/VSCodium/User/keybindings.json", "", "editors/vscodium/keybindings.json", false, true},
		{"editors", "VSCodium snippets", "Library/Application Support/VSCodium/User/snippets", "", "editors/vscodium/snippets", true, true},

		// Power-user Mac terminals & window managers
		{"tools", "Ghostty config", ".config/ghostty/config", "", "tools/ghostty/config", false, true},
		{"tools", "Ghostty macOS config", "Library/Application Support/com.mitchellh.ghostty/config", "", "tools/ghostty/macos-config", false, true},
		{"tools", "iTerm2 prefs", "Library/Preferences/com.googlecode.iterm2.plist", "", "tools/iterm2/com.googlecode.iterm2.plist", false, true},
		{"tools", "Karabiner config", ".config/karabiner/karabiner.json", "", "tools/karabiner/karabiner.json", false, true},
		{"tools", "AeroSpace config", ".aerospace.toml", "", "tools/aerospace/aerospace.toml", false, true},
		{"tools", "AeroSpace XDG config", ".config/aerospace/aerospace.toml", "", "tools/aerospace/xdg-aerospace.toml", false, true},
		{"tools", "yabai config", ".yabairc", "", "tools/yabai/yabairc", false, true},
		{"tools", "skhd config", ".skhdrc", "", "tools/skhd/skhdrc", false, true},
		{"tools", "Rectangle prefs", "Library/Preferences/com.knollsoft.Rectangle.plist", "", "tools/rectangle/com.knollsoft.Rectangle.plist", false, true},
		{"tools", "Ice menu bar prefs", "Library/Preferences/com.jordanbaird.Ice.plist", "", "tools/ice/com.jordanbaird.Ice.plist", false, true},

		// Runtime manager configs
		{"runtimes", "asdf/mise tool-versions", ".tool-versions", "", "runtimes/tool-versions", false, true},
		{"runtimes", "mise config", ".config/mise/config.toml", "", "runtimes/mise-config.toml", false, true},

		// System glue & package auth
		{"system-glue", "netrc", ".netrc", "", "system-glue/netrc", false, true},
		{"system-glue", "npmrc", ".npmrc", "", "system-glue/npmrc", false, true},
		{"system-glue", "pypirc", ".pypirc", "", "system-glue/pypirc", false, true},
		{"system-glue", "/etc/hosts", "", "/etc/hosts", "system-glue/hosts", false, false},
	}
}

// CollectAll copies detected configs and command manifests into outputDir.
func (c *Collector) CollectAll() ([]CapturedItem, error) {
	if err := os.MkdirAll(c.outputDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create dev-configs dir: %w", err)
	}

	var captured []CapturedItem

	for _, t := range defaultTargets() {
		src := t.absPath
		origDisplay := t.absPath
		if src == "" {
			src = filepath.Join(c.homeDir, t.relHome)
			origDisplay = "~/" + t.relHome
		}

		info, err := os.Stat(src)
		if err != nil {
			continue
		}

		dest := filepath.Join(c.outputDir, t.destSubpath)
		if t.isDir && info.IsDir() {
			size, err := copyDirSafe(src, dest)
			if err != nil || size == 0 {
				continue
			}
			captured = append(captured, CapturedItem{
				Category:      t.category,
				Name:          t.name,
				OriginalPath:  origDisplay,
				BackupRelPath: filepath.Join("dev-configs", t.destSubpath),
				Size:          size,
				IsDir:         true,
				AutoRestore:   t.autoRestore,
			})
		} else if !t.isDir && !info.IsDir() {
			if info.Size() > maxSingleFileBytes {
				continue
			}
			if err := copyFileSafe(src, dest); err != nil {
				continue
			}
			captured = append(captured, CapturedItem{
				Category:      t.category,
				Name:          t.name,
				OriginalPath:  origDisplay,
				BackupRelPath: filepath.Join("dev-configs", t.destSubpath),
				Size:          info.Size(),
				IsDir:         false,
				AutoRestore:   t.autoRestore,
			})
		}
	}

	// Capture Claude Code per-project memory notes (~/.claude/projects/*/memory)
	captured = append(captured, c.collectClaudeProjectMemories()...)

	// Capture workspace per-project AI instructions, memory notes, rules & MCP configs
	captured = append(captured, c.collectWorkspaceProjectAI()...)

	// Custom user LaunchAgents (excluding Apple & Stash's own auto-generated agent)
	laDir := filepath.Join(c.homeDir, "Library", "LaunchAgents")
	if entries, err := os.ReadDir(laDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".plist") {
				continue
			}
			if strings.HasPrefix(e.Name(), "com.apple.") {
				continue
			}
			src := filepath.Join(laDir, e.Name())
			info, err := e.Info()
			if err != nil || info.Size() > maxSingleFileBytes {
				continue
			}
			sub := filepath.Join("system-glue", "launch-agents", e.Name())
			if err := copyFileSafe(src, filepath.Join(c.outputDir, sub)); err == nil {
				captured = append(captured, CapturedItem{
					Category:      "system-glue",
					Name:          "LaunchAgent " + e.Name(),
					OriginalPath:  "~/Library/LaunchAgents/" + e.Name(),
					BackupRelPath: filepath.Join("dev-configs", sub),
					Size:          info.Size(),
					IsDir:         false,
					AutoRestore:   false, // reference copy; avoid auto-starting stale daemons blindly
				})
			}
		}
	}

	if c.runCmds {
		cmdManifests := []struct {
			category string
			name     string
			bin      string
			args     []string
			subpath  string
		}{
			{"ai", "Ollama models manifest", "ollama", []string{"list"}, "manifests/ollama-models.txt"},
			{"runtimes", "uv global tools", "uv", []string{"tool", "list"}, "manifests/uv-tools.txt"},
			{"runtimes", "rustup toolchains", "rustup", []string{"toolchain", "list"}, "manifests/rustup-toolchains.txt"},
			{"system-glue", "User crontab", "crontab", []string{"-l"}, "system-glue/crontab.txt"},
		}
		for _, m := range cmdManifests {
			out, err := runWithTimeout(4*time.Second, m.bin, m.args...)
			if err != nil || strings.TrimSpace(out) == "" {
				continue
			}
			dest := filepath.Join(c.outputDir, m.subpath)
			if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
				continue
			}
			if err := os.WriteFile(dest, []byte(out), 0644); err != nil {
				continue
			}
			captured = append(captured, CapturedItem{
				Category:      m.category,
				Name:          m.name,
				OriginalPath:  m.name,
				BackupRelPath: filepath.Join("dev-configs", m.subpath),
				Size:          int64(len(out)),
				IsDir:         false,
				AutoRestore:   false,
			})
		}
	}

	// Language runtime versions (nvm, fnm, pyenv, rbenv, volta, mise, asdf)
	if c.runCmds {
		if m := runtimes.Collect(c.homeDir, execx.OS{}); len(m.Managers) > 0 {
			sub := filepath.Join("runtimes", "runtimes.json")
			if err := runtimes.Save(filepath.Join(c.outputDir, sub), m); err == nil {
				names := make([]string, 0, len(m.Managers))
				for _, mg := range m.Managers {
					names = append(names, mg.Name)
				}
				captured = append(captured, CapturedItem{
					Category:      "runtimes",
					Name:          "Language runtime versions (" + strings.Join(names, ", ") + ")",
					OriginalPath:  "runtime versions",
					BackupRelPath: filepath.Join("dev-configs", sub),
					AutoRestore:   false, // reinstalled by the runtimes restore step
				})
			}
		}
	}

	// Write index manifest for inspection
	if len(captured) > 0 {
		manifestBytes, err := json.MarshalIndent(captured, "", "  ")
		if err == nil {
			_ = os.WriteFile(filepath.Join(c.outputDir, "manifest.json"), manifestBytes, 0644)
		}
	}

	return captured, nil
}

func runWithTimeout(timeout time.Duration, bin string, args ...string) (string, error) {
	if _, err := exec.LookPath(bin); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func copyFileSafe(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}

func copyDirSafe(src, dst string) (int64, error) {
	var total int64
	err := filepath.Walk(src, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if info.IsDir() {
			name := info.Name()
			if name == "node_modules" || name == ".git" || name == "cache" || name == "Cache" {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Size() > maxSingleFileBytes {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return nil
		}
		if err := copyFileSafe(path, filepath.Join(dst, rel)); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total, err
}
