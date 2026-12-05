package devconfigs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCollectAllCapturesModernDevConfigs(t *testing.T) {
	home := t.TempDir()
	out := filepath.Join(t.TempDir(), "dev-configs")

	files := map[string]string{
		".claude/settings.json":                        `{"theme":"dark"}`,
		".claude/CLAUDE.md":                            "# instructions",
		".cursor/mcp.json":                             `{"mcpServers":{}}`,
		".config/ghostty/config":                       "font-size = 14\n",
		".aerospace.toml":                              "start-at-login = true\n",
		".tool-versions":                               "nodejs 22.0.0\n",
		"Library/LaunchAgents/com.user.myjob.plist":    "<plist></plist>",
		"Library/LaunchAgents/com.apple.ignored.plist": "<plist></plist>",
	}
	for rel, content := range files {
		full := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	c := NewCollectorNoExec(home, out)
	items, err := c.CollectAll()
	if err != nil {
		t.Fatalf("CollectAll failed: %v", err)
	}

	found := map[string]bool{}
	for _, it := range items {
		found[it.Name] = true
		if it.Name == "LaunchAgent com.apple.ignored.plist" {
			t.Fatalf("com.apple LaunchAgent should be excluded")
		}
	}

	expected := []string{
		"Claude settings",
		"Claude instructions",
		"Cursor MCP config",
		"Ghostty config",
		"AeroSpace config",
		"asdf/mise tool-versions",
		"LaunchAgent com.user.myjob.plist",
	}
	for _, want := range expected {
		if !found[want] {
			t.Errorf("expected %q to be captured, got %+v", want, items)
		}
	}

	if _, err := os.Stat(filepath.Join(out, "manifest.json")); err != nil {
		t.Fatalf("expected manifest.json to be written: %v", err)
	}
}

func TestCollectClaudeProjectMemoriesAndWorkspaceAIContext(t *testing.T) {
	home := t.TempDir()
	out := filepath.Join(t.TempDir(), "dev-configs")

	files := map[string]string{
		// Global Claude state + skills
		".claude.json":                    `{"mcpServers":{"demo":{}}}`,
		".agents/skills/caveman/SKILL.md": "# caveman skill",
		".gemini/skills/custom/SKILL.md":  "# gemini skill",
		// Per-project Claude memory notes (MUST be captured)
		".claude/projects/-Users-dev-Documents-zuri/memory/MEMORY.md":              "# Zuri Memory\n- no co-author",
		".claude/projects/-Users-dev-Documents-zuri/memory/zuri-backend-rework.md": "# Backend Rework Notes",
		".claude/projects/-Users-dev-Documents-tlhc/memory/MEMORY.md":              "# TLHC Memory",
		// Bulky session transcript inside ~/.claude/projects (MUST be skipped!)
		".claude/projects/-Users-dev-Documents-zuri/session-123.jsonl": `{"huge":"transcript"}`,
		// Workspace per-project AI context & gitignored local memory files
		"Documents/zuri/CLAUDE.local.md":             "# Local personal Claude notes",
		"Documents/zuri/.claude/settings.local.json": `{"permissions":{}}`,
		"Documents/zuri/.claude/memory/topic.md":     "# Repo-local memory",
		"Documents/zuri/.claude/sessions/skip.jsonl": `{"skip":true}`,
		"Documents/zuri/.cursor/rules/arch.mdc":      "always use strict types",
		"Documents/zuri/node_modules/pkg/CLAUDE.md":  "MUST SKIP node_modules",
	}

	for rel, content := range files {
		full := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	c := NewCollectorNoExec(home, out)
	// Pass overlapping roots to verify deduplication too
	c.SetProjectDirs([]string{filepath.Join(home, "Documents"), filepath.Join(home, "Documents", "zuri")}, 5)

	items, err := c.CollectAll()
	if err != nil {
		t.Fatalf("CollectAll failed: %v", err)
	}

	origPaths := map[string]int{}
	for _, it := range items {
		origPaths[it.OriginalPath]++
	}

	mustHave := []string{
		"~/.claude.json",
		"~/.agents/skills",
		"~/.gemini/skills",
		"~/.claude/projects/-Users-dev-Documents-zuri/memory",
		"~/.claude/projects/-Users-dev-Documents-tlhc/memory",
		"~/Documents/zuri/CLAUDE.local.md",
		"~/Documents/zuri/.claude/settings.local.json",
		"~/Documents/zuri/.claude/memory/topic.md",
		"~/Documents/zuri/.cursor/rules/arch.mdc",
	}
	for _, want := range mustHave {
		if origPaths[want] != 1 {
			t.Errorf("expected %q captured exactly once, count=%d (all=%v)", want, origPaths[want], origPaths)
		}
	}

	// Verify memory files actually exist in backup output and .jsonl / node_modules were skipped
	if _, err := os.Stat(filepath.Join(out, "ai/claude/projects/-Users-dev-Documents-zuri/memory/zuri-backend-rework.md")); err != nil {
		t.Errorf("expected topic memory file copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "ai/claude/projects/-Users-dev-Documents-zuri/session-123.jsonl")); err == nil {
		t.Error("session .jsonl transcript must NOT be backed up")
	}
	if origPaths["~/Documents/zuri/node_modules/pkg/CLAUDE.md"] > 0 {
		t.Error("node_modules CLAUDE.md must NOT be backed up")
	}
}

func TestCollectAllCapturesVSCodeFamily(t *testing.T) {
	home := t.TempDir()
	out := filepath.Join(t.TempDir(), "dev-configs")
	for _, rel := range []string{
		"Library/Application Support/Code/User/settings.json",
		"Library/Application Support/Code/User/keybindings.json",
		"Library/Application Support/Code/User/snippets/go.json",
		"Library/Application Support/VSCodium/User/settings.json",
	} {
		full := filepath.Join(home, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("{}"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	items, err := NewCollectorNoExec(home, out).CollectAll()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]CapturedItem{}
	for _, it := range items {
		byName[it.Name] = it
	}
	for _, want := range []string{"VS Code settings", "VS Code keybindings", "VS Code snippets", "VSCodium settings"} {
		it, ok := byName[want]
		if !ok {
			t.Fatalf("%s not captured: %+v", want, items)
		}
		if !it.AutoRestore || it.OriginalPath[:2] != "~/" {
			t.Errorf("%s must be auto-restored to its ~/ path, got %+v", want, it)
		}
	}
	if _, ok := byName["VS Code Insiders settings"]; ok {
		t.Error("absent editors must not be captured")
	}
	if _, err := os.Stat(filepath.Join(out, "editors", "vscode", "snippets", "go.json")); err != nil {
		t.Errorf("snippets not copied: %v", err)
	}
}
