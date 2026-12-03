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
		".claude/settings.json":                         `{"theme":"dark"}`,
		".claude/CLAUDE.md":                             "# instructions",
		".cursor/mcp.json":                              `{"mcpServers":{}}`,
		".config/ghostty/config":                        "font-size = 14\n",
		".aerospace.toml":                               "start-at-login = true\n",
		".tool-versions":                                "nodejs 22.0.0\n",
		"Library/LaunchAgents/com.user.myjob.plist":     "<plist></plist>",
		"Library/LaunchAgents/com.apple.ignored.plist":  "<plist></plist>",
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
