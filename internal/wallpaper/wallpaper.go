// Package wallpaper backs up the current macOS desktop wallpaper image(s) so
// they survive a clean reset. macOS does not store wallpaper paths in any
// `defaults` domain we already capture — the picture lives in
// ~/Library/Application Support/Dock/desktoppicture.db plus the source image.
package wallpaper

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Entry struct {
	Desktop int    `json:"desktop"`
	Source  string `json:"source"`
	Saved   string `json:"saved"` // path within backup
}

type Manager struct {
	outputDir string
}

func NewManager(outputDir string) *Manager {
	return &Manager{outputDir: outputDir}
}

func (m *Manager) BackupAll() error {
	if err := os.MkdirAll(m.outputDir, 0755); err != nil {
		return err
	}

	paths, err := currentWallpaperPaths()
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return nil
	}

	var entries []Entry
	for i, p := range paths {
		if p == "" {
			continue
		}
		base := filepath.Base(p)
		dst := filepath.Join(m.outputDir, fmt.Sprintf("desktop-%d-%s", i+1, base))
		if err := copyFile(p, dst); err != nil {
			// Built-in wallpapers live under /System/Library/Desktop Pictures
			// and may be unreadable on some macOS versions — record the path
			// anyway so restore can re-point if the file is still present.
			entries = append(entries, Entry{Desktop: i + 1, Source: p})
			continue
		}
		entries = append(entries, Entry{Desktop: i + 1, Source: p, Saved: filepath.Base(dst)})
	}

	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(m.outputDir, "wallpaper.json"), data, 0644)
}

func (m *Manager) Restore(backupFile string) error {
	data, err := os.ReadFile(backupFile)
	if err != nil {
		return err
	}
	var entries []Entry
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}

	backupDir := filepath.Dir(backupFile)
	home, _ := os.UserHomeDir()
	wallpaperDir := filepath.Join(home, "Pictures", "Wallpapers")
	_ = os.MkdirAll(wallpaperDir, 0755)

	for _, e := range entries {
		target := e.Source
		if !isImagePath(target) && e.Saved == "" {
			// "missing value": the Mac used the system default or a dynamic
			// wallpaper, which System Events cannot report or set by path.
			fmt.Printf("  Wallpaper %d: system default or dynamic wallpaper, nothing to restore\n", e.Desktop)
			continue
		}
		// If the original path is still present (e.g. a built-in), use it
		// directly. Otherwise rehydrate from the backup copy.
		if _, err := os.Stat(target); err != nil {
			if e.Saved == "" {
				fmt.Printf("  ⚠️  Wallpaper %d: %s is not on this Mac and the backup has no copy of it (it was unreadable at backup time)\n", e.Desktop, target)
				continue
			}
			src := filepath.Join(backupDir, filepath.Base(e.Saved))
			restored := filepath.Join(wallpaperDir, e.Saved)
			if err := copyFile(src, restored); err != nil {
				fmt.Printf("  ⚠️  Wallpaper %d: copy failed: %v\n", e.Desktop, err)
				continue
			}
			target = restored
		}

		script := fmt.Sprintf(`tell application "System Events" to tell every desktop to set picture to %q`, target)
		if err := exec.Command("osascript", "-e", script).Run(); err != nil {
			fmt.Printf("  ⚠️  Wallpaper %d: osascript failed: %v\n", e.Desktop, err)
		}
	}
	return nil
}

// wallpaperScript prints one desktop picture per line so paths that contain
// ", " (the separator of AppleScript's default list output) stay intact.
var wallpaperScript = []string{
	`tell application "System Events" to set pics to picture of every desktop`,
	`set out to ""`,
	`repeat with p in pics`,
	`try`,
	`set out to out & (p as text) & linefeed`,
	`on error`,
	`set out to out & "missing value" & linefeed`,
	`end try`,
	`end repeat`,
	`return out`,
}

func currentWallpaperPaths() ([]string, error) {
	var args []string
	for _, line := range wallpaperScript {
		args = append(args, "-e", line)
	}
	out, err := exec.Command("osascript", args...).Output()
	if err != nil {
		return nil, err
	}
	return parseWallpaperOutput(string(out)), nil
}

// parseWallpaperOutput turns newline-separated System Events picture values
// into file paths, dropping "missing value" (system default / dynamic
// wallpapers have no file to back up).
func parseWallpaperOutput(out string) []string {
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimRight(line, "\r")
		if strings.TrimSpace(p) == "" || !isImagePath(p) {
			continue
		}
		paths = append(paths, p)
	}
	return paths
}

// isImagePath reports whether a System Events picture value is a real file
// path (as opposed to "missing value" or an empty string).
func isImagePath(p string) bool {
	return strings.HasPrefix(p, "/")
}

func copyFile(src, dst string) error {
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
