package security

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RestoreGuard decides where a restore may write. Backups record each file's
// original location in metadata; a tampered or foreign archive could point
// those anywhere, so restore only writes below the user's home directory and
// a few explicitly configured roots (e.g. .env search paths outside home).
type RestoreGuard struct {
	home  string
	roots []string
}

// NewRestoreGuard allows writes below home and below each extra root.
// Empty, relative and filesystem-root entries are ignored.
func NewRestoreGuard(home string, extraRoots ...string) *RestoreGuard {
	g := &RestoreGuard{home: filepath.Clean(home)}
	for _, r := range append([]string{home}, extraRoots...) {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		r = g.expand(r)
		if !filepath.IsAbs(r) || r == string(filepath.Separator) {
			continue
		}
		g.roots = append(g.roots, filepath.Clean(r))
	}
	return g
}

// DefaultRestoreGuard allows writes below the current user's home only.
func DefaultRestoreGuard() *RestoreGuard {
	home, _ := os.UserHomeDir()
	return NewRestoreGuard(home)
}

func (g *RestoreGuard) expand(p string) string {
	if p == "~" {
		return g.home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(g.home, p[2:])
	}
	return p
}

// Resolve expands ~ in an original path and returns the absolute
// destination, or an error when the path is relative, contains a ".."
// element, or lies outside every allowed root. A root itself is not a valid
// destination (restoring over the whole home directory is never intended).
func (g *RestoreGuard) Resolve(originalPath string) (string, error) {
	p := strings.TrimSpace(originalPath)
	if p == "" {
		return "", fmt.Errorf("empty destination path")
	}
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == ".." {
			return "", fmt.Errorf("destination %q contains '..'", originalPath)
		}
	}
	p = g.expand(p)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("destination %q is not an absolute or ~/ path", originalPath)
	}
	p = filepath.Clean(p)
	for _, root := range g.roots {
		if strings.HasPrefix(p, root+string(filepath.Separator)) {
			return p, nil
		}
	}
	return "", fmt.Errorf("destination %q is outside your home directory and allowed restore locations", originalPath)
}
