package cloud

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DefaultICloudDir returns the standard macOS iCloud Drive backup folder.
func DefaultICloudDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs", "StashBackups")
}

// IsICloudAvailable reports whether macOS iCloud Drive is signed in and mounted.
func IsICloudAvailable() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	root := filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs")
	info, err := os.Stat(root)
	return err == nil && info.IsDir()
}

// FolderProvider implements Provider for iCloud Drive, Dropbox, Google Drive,
// or any local synced folder with atomic writes and per-Mac subdirectories.
type FolderProvider struct {
	rootDir    string
	basePrefix string
	prefix     string
	label      string
}

// NewFolderProvider constructs a folder-backed cloud provider.
// cfg.Bucket (or cfg.Endpoint) specifies the folder path; when empty with preset "icloud",
// it defaults to DefaultICloudDir().
func NewFolderProvider(cfg Config) (*FolderProvider, error) {
	dir := strings.TrimSpace(cfg.Bucket)
	if dir == "" {
		dir = strings.TrimSpace(cfg.Endpoint)
	}
	if dir == "" || strings.EqualFold(dir, "icloud") {
		dir = DefaultICloudDir()
	}
	if strings.HasPrefix(dir, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[1:])
		}
	}
	if dir == "" {
		return nil, fmt.Errorf("folder cloud destination path is required")
	}
	label := "Synced Folder"
	if strings.EqualFold(cfg.Preset, "icloud") || strings.Contains(dir, "com~apple~CloudDocs") {
		label = "iCloud Drive"
	}
	return &FolderProvider{
		rootDir:    filepath.Clean(dir),
		basePrefix: strings.Trim(strings.TrimSpace(cfg.BasePrefix), "/"),
		prefix:     strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
		label:      label,
	}, nil
}

func (p *FolderProvider) targetDir(extra string) string {
	parts := []string{p.rootDir}
	if p.prefix != "" {
		parts = append(parts, filepath.FromSlash(p.prefix))
	}
	if clean := strings.Trim(strings.TrimSpace(extra), "/"); clean != "" {
		parts = append(parts, filepath.FromSlash(clean))
	}
	return filepath.Join(parts...)
}

func (p *FolderProvider) GetName() string {
	return p.label
}

// TestConnection ensures the target directory is creatable and writable.
func (p *FolderProvider) TestConnection(ctx context.Context) error {
	dir := p.targetDir("")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("cannot access %s (%s): %w", p.label, dir, err)
	}
	probe := filepath.Join(dir, ".stash-write-probe")
	if err := os.WriteFile(probe, []byte("ok"), 0600); err != nil {
		return fmt.Errorf("%s is not writable: %w", p.label, err)
	}
	_ = os.Remove(probe)
	return nil
}

// Upload copies localPath atomically into the synced folder so iCloud/Dropbox
// never uploads a half-written archive.
func (p *FolderProvider) Upload(localPath, remotePath string) error {
	dir := p.targetDir("")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create folder destination: %w", err)
	}
	dst := filepath.Join(dir, filepath.Base(remotePath))
	return atomicCopyFile(localPath, dst)
}

// Download copies remotePath from the synced folder to localPath.
func (p *FolderProvider) Download(remotePath, localPath string) error {
	src := filepath.Join(p.targetDir(""), filepath.Base(remotePath))
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return err
	}
	return atomicCopyFile(src, localPath)
}

// List returns backup archives stored under this provider's active prefix.
func (p *FolderProvider) List(prefix string) ([]BackupEntry, error) {
	dir := p.targetDir(prefix)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []BackupEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".tar.gz.age") && !strings.HasSuffix(name, ".tar.gz") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, BackupEntry{
			Name:         name,
			Key:          filepath.Join(p.prefix, name),
			Size:         info.Size(),
			LastModified: info.ModTime(),
		})
	}
	return out, nil
}

// ListMachines returns sibling machine subdirectories under the base folder.
func (p *FolderProvider) ListMachines(ctx context.Context) ([]string, error) {
	base := p.rootDir
	if p.basePrefix != "" {
		base = filepath.Join(base, filepath.FromSlash(p.basePrefix))
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var machines []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		machines = append(machines, e.Name())
	}
	sort.Strings(machines)
	return machines, nil
}

// Delete removes remotePath from the synced folder.
func (p *FolderProvider) Delete(remotePath string) error {
	target := filepath.Join(p.targetDir(""), filepath.Base(remotePath))
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Exists checks whether remotePath exists in the synced folder.
func (p *FolderProvider) Exists(remotePath string) (bool, error) {
	target := filepath.Join(p.targetDir(""), filepath.Base(remotePath))
	_, err := os.Stat(target)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

// Prune deletes oldest backups exceeding keepCount. Never deletes stash-key.age.
func (p *FolderProvider) Prune(keepCount int) ([]string, error) {
	if keepCount <= 0 {
		return nil, nil
	}
	entries, err := p.List("")
	if err != nil || len(entries) <= keepCount {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].LastModified.After(entries[j].LastModified)
	})
	var deleted []string
	for _, old := range entries[keepCount:] {
		if err := p.Delete(old.Name); err != nil {
			return deleted, err
		}
		deleted = append(deleted, old.Name)
	}
	return deleted, nil
}

func atomicCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmp := dst + ".stash-tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}
