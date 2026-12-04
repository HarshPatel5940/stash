package devconfigs

import (
	"os"
	"path/filepath"
	"strings"
)

var projectAISkipDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	"vendor":        true,
	"venv":          true,
	".venv":         true,
	"dist":          true,
	"build":         true,
	".next":         true,
	".nuxt":         true,
	"target":        true,
	"Pods":          true,
	"DerivedData":   true,
	"Library":       true,
	"Applications":  true,
	".Trash":        true,
	"stash-backups": true,
	".cache":        true,
	"__pycache__":   true,
}

var projectAIFileNames = map[string]bool{
	"CLAUDE.md":        true,
	"CLAUDE.local.md":  true,
	"MEMORY.md":        true,
	"AGENTS.md":        true,
	"AGENTS.local.md":  true,
	"GEMINI.md":        true,
	"GEMINI.local.md":  true,
	".cursorrules":     true,
	".windsurfrules":   true,
	".clinerules":      true,
	".mcp.json":        true,
}

// collectClaudeProjectMemories scans ~/.claude/projects/*/memory and backs up
// every project's MEMORY.md and topic memory files while skipping bulky session
// .jsonl transcripts and tool-results caches.
func (c *Collector) collectClaudeProjectMemories() []CapturedItem {
	projectsRoot := filepath.Join(c.homeDir, ".claude", "projects")
	entries, err := os.ReadDir(projectsRoot)
	if err != nil {
		return nil
	}

	var items []CapturedItem
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		slug := e.Name()
		memDir := filepath.Join(projectsRoot, slug, "memory")
		info, err := os.Stat(memDir)
		if err != nil || !info.IsDir() {
			continue
		}

		destSub := filepath.Join("ai", "claude", "projects", slug, "memory")
		destFull := filepath.Join(c.outputDir, destSub)
		size, err := copyMemoryDirFiltered(memDir, destFull)
		if err != nil || size == 0 {
			continue
		}

		items = append(items, CapturedItem{
			Category:      "ai-memory",
			Name:          "Claude project memory (" + slug + ")",
			OriginalPath:  filepath.Join("~/.claude/projects", slug, "memory"),
			BackupRelPath: filepath.Join("dev-configs", destSub),
			Size:          size,
			IsDir:         true,
			AutoRestore:   true,
		})
	}
	return items
}

// collectWorkspaceProjectAI walks user project directories to capture per-repo
// AI instructions, memory notes, local rules, skills, and MCP configs (including
// gitignored files like CLAUDE.local.md or .claude/settings.local.json).
func (c *Collector) collectWorkspaceProjectAI() []CapturedItem {
	if len(c.projectDirs) == 0 {
		return nil
	}
	maxDepth := c.maxDepth
	if maxDepth <= 0 {
		maxDepth = 5
	}

	seenFiles := map[string]bool{}
	seenDirs := map[string]bool{}
	var items []CapturedItem

	captureSingleFile := func(absFile string) {
		clean := filepath.Clean(absFile)
		if seenFiles[clean] {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxSingleFileBytes {
			return
		}
		seenFiles[clean] = true

		relSub, origDisplay := c.relToHomeOrHash(clean)
		destSub := filepath.Join("project-ai", relSub)
		if err := copyFileSafe(clean, filepath.Join(c.outputDir, destSub)); err != nil {
			return
		}
		items = append(items, CapturedItem{
			Category:      "ai-memory",
			Name:          "Project AI context (" + filepath.Base(filepath.Dir(clean)) + "/" + filepath.Base(clean) + ")",
			OriginalPath:  origDisplay,
			BackupRelPath: filepath.Join("dev-configs", destSub),
			Size:          info.Size(),
			IsDir:         false,
			AutoRestore:   true,
		})
	}

	var scanDir func(dir string, depth int)
	scanDir = func(dir string, depth int) {
		if depth > maxDepth {
			return
		}
		cleanDir := filepath.Clean(dir)
		// Never descend into ~/.claude, ~/.gemini, ~/.agents, ~/.cursor at home root (handled globally)
		if cleanDir == filepath.Join(c.homeDir, ".claude") ||
			cleanDir == filepath.Join(c.homeDir, ".gemini") ||
			cleanDir == filepath.Join(c.homeDir, ".agents") ||
			cleanDir == filepath.Join(c.homeDir, ".cursor") {
			return
		}
		if seenDirs[cleanDir] {
			return
		}
		seenDirs[cleanDir] = true

		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			return
		}

		for _, e := range entries {
			name := e.Name()
			full := filepath.Join(cleanDir, name)

			if !e.IsDir() {
				if projectAIFileNames[name] {
					captureSingleFile(full)
				}
				continue
			}

			// Special project-level AI config directories
			switch name {
			case ".claude":
				captureDotClaudeInProject(full, captureSingleFile)
				continue
			case ".cursor":
				captureSubtreeFiles(full, []string{"rules", "memories"}, []string{"mcp.json"}, captureSingleFile)
				continue
			case ".agents":
				captureSubtreeFiles(full, []string{"skills", "rules", "memories"}, nil, captureSingleFile)
				continue
			case ".gemini":
				captureSubtreeFiles(full, []string{"skills", "memories"}, []string{"GEMINI.md", "settings.json"}, captureSingleFile)
				continue
			case ".github":
				captureSingleFile(filepath.Join(full, "copilot-instructions.md"))
				continue
			}

			if strings.HasPrefix(name, ".") || projectAISkipDirs[name] {
				continue
			}
			scanDir(full, depth+1)
		}
	}

	for _, root := range c.projectDirs {
		if root == "" {
			continue
		}
		expanded := root
		if strings.HasPrefix(expanded, "~") {
			expanded = filepath.Join(c.homeDir, expanded[1:])
		}
		if info, err := os.Stat(expanded); err == nil && info.IsDir() {
			scanDir(expanded, 0)
		}
	}

	return items
}

func captureDotClaudeInProject(dotClaudeDir string, captureFile func(string)) {
	for _, f := range []string{"CLAUDE.md", "settings.json", "settings.local.json", "MEMORY.md"} {
		captureFile(filepath.Join(dotClaudeDir, f))
	}
	for _, sub := range []string{"memory", "commands", "skills", "agents", "hooks", "rules"} {
		subDir := filepath.Join(dotClaudeDir, sub)
		_ = filepath.WalkDir(subDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				n := d.Name()
				if n == "node_modules" || n == ".git" || n == "cache" || n == "worktrees" || n == "sessions" || n == "tool-results" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), ".jsonl") || d.Name() == ".DS_Store" {
				return nil
			}
			captureFile(p)
			return nil
		})
	}
}

func captureSubtreeFiles(baseDir string, subdirs []string, topFiles []string, captureFile func(string)) {
	for _, f := range topFiles {
		captureFile(filepath.Join(baseDir, f))
	}
	for _, sub := range subdirs {
		subDir := filepath.Join(baseDir, sub)
		_ = filepath.WalkDir(subDir, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				n := d.Name()
				if n == "node_modules" || n == ".git" || n == "cache" {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(d.Name(), ".jsonl") || d.Name() == ".DS_Store" {
				return nil
			}
			captureFile(p)
			return nil
		})
	}
}

func (c *Collector) relToHomeOrHash(absPath string) (relSub, origDisplay string) {
	rel, err := filepath.Rel(c.homeDir, absPath)
	if err == nil && !strings.HasPrefix(rel, "..") {
		return rel, "~/" + filepath.ToSlash(rel)
	}
	trimmed := strings.TrimPrefix(absPath, string(filepath.Separator))
	return filepath.Join("external", trimmed), absPath
}

func copyMemoryDirFiltered(src, dst string) (int64, error) {
	var total int64
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == "node_modules" || name == ".git" || name == "cache" || name == "tool-results" || name == "subagents" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".jsonl") || d.Name() == ".DS_Store" {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > maxSingleFileBytes {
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
