package preflight

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// OrphanGroup summarizes non-git, non-cloud-synced personal files by category.
type OrphanGroup struct {
	Category    string   `json:"category"`
	Count       int      `json:"count"`
	TotalBytes  int64    `json:"total_bytes"`
	SamplePaths []string `json:"sample_paths,omitempty"`
	AllPaths    []string `json:"-"`
}

var cloudSyncDirNames = map[string]bool{
	"Dropbox":                true,
	"Google Drive":           true,
	"OneDrive":               true,
	"iCloud Drive":           true,
	"Mobile Documents":       true,
	"Box":                    true,
	"node_modules":           true,
	".Trash":                 true,
	"stash-backups":          true,
	".git":                   true,
	"venv":                   true,
	".venv":                  true,
	"__pycache__":            true,
}

// ScanOrphans scans roots (e.g. ~/Desktop, ~/Downloads, ~/Documents) for files
// that live outside any Git repository and outside known cloud-sync folders.
func ScanOrphans(roots []string, maxDepth int) ([]OrphanGroup, int64) {
	if maxDepth <= 0 {
		maxDepth = 4
	}
	groups := map[string]*OrphanGroup{}
	var totalBytes int64

	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		scanOrphanDir(root, root, 0, maxDepth, groups, &totalBytes)
	}

	result := make([]OrphanGroup, 0, len(groups))
	for _, g := range groups {
		result = append(result, *g)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].TotalBytes > result[j].TotalBytes
	})
	return result, totalBytes
}

func scanOrphanDir(root, dir string, depth, maxDepth int, groups map[string]*OrphanGroup, totalBytes *int64) {
	if depth > maxDepth {
		return
	}
	// If this directory is itself a Git repo, skip it (tracked by Git Safety Net).
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		if e.IsDir() {
			if cloudSyncDirNames[name] || strings.HasSuffix(name, ".app") || strings.HasSuffix(name, ".photoslibrary") {
				continue
			}
			scanOrphanDir(root, full, depth+1, maxDepth, groups, totalBytes)
			continue
		}

		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}

		cat := classifyOrphanFile(name)
		g, ok := groups[cat]
		if !ok {
			g = &OrphanGroup{Category: cat}
			groups[cat] = g
		}
		g.Count++
		g.TotalBytes += info.Size()
		g.AllPaths = append(g.AllPaths, full)
		if len(g.SamplePaths) < 3 {
			g.SamplePaths = append(g.SamplePaths, full)
		}
		*totalBytes += info.Size()
	}
}

func classifyOrphanFile(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".pdf", ".doc", ".docx", ".xls", ".xlsx", ".csv", ".ppt", ".pptx", ".pages", ".numbers", ".md", ".txt", ".rtf":
		return "Documents & PDFs"
	case ".sqlite", ".sqlite3", ".db", ".sql", ".dump", ".bak":
		return "Local Databases"
	case ".p12", ".pfx", ".cer", ".crt", ".pem", ".key", ".ovpn", ".conf", ".kdbx", ".1pux":
		return "Certs, Keys & Vaults"
	case ".zip", ".tar", ".gz", ".tgz", ".7z", ".rar", ".dmg", ".pkg":
		return "Archives & Installers"
	case ".png", ".jpg", ".jpeg", ".heic", ".webp", ".gif", ".svg", ".mp4", ".mov", ".mkv", ".mp3", ".wav", ".m4a", ".fig", ".sketch", ".psd":
		return "Media & Design"
	default:
		return "Other Files"
	}
}

// VaultOrphans copies orphan files matching the requested categories (or all if
// categories is empty) into destRoot preserving their path relative to homeDir.
func VaultOrphans(groups []OrphanGroup, categories []string, homeDir, destRoot string) (int, int64, error) {
	allowAll := len(categories) == 0
	allowed := map[string]bool{}
	for _, c := range categories {
		allowed[strings.ToLower(strings.TrimSpace(c))] = true
	}

	copied := 0
	var total int64
	for _, g := range groups {
		if !allowAll && !allowed[strings.ToLower(g.Category)] {
			continue
		}
		for _, src := range g.AllPaths {
			rel, err := filepath.Rel(homeDir, src)
			if err != nil || strings.HasPrefix(rel, "..") {
				rel = filepath.Base(src)
			}
			dst := filepath.Join(destRoot, rel)
			n, err := copyRegularFile(src, dst)
			if err != nil {
				continue
			}
			copied++
			total += n
		}
	}
	return copied, total, nil
}

func copyRegularFile(src, dst string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	return io.Copy(out, in)
}
