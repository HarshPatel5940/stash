package dashboard

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/archiver"
	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/incremental"
	"github.com/harshpatel5940/stash/internal/metadata"
	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/harshpatel5940/stash/internal/phoenix"
	"github.com/harshpatel5940/stash/internal/usage"
)

type inspectFileDTO struct {
	OriginalPath string `json:"original_path"`
	BackupPath   string `json:"backup_path"`
	Category     string `json:"category"`
	Size         int64  `json:"size"`
	IsDir        bool   `json:"is_dir"`
}

type inspectBrewDTO struct {
	Type            string `json:"type"` // tap, brew, cask, mas
	Name            string `json:"name"`
	Label           string `json:"label"`
	RawLine         string `json:"raw_line"`
	UsageBadge      string `json:"usage_badge,omitempty"`
	Tier            string `json:"tier,omitempty"`
	DefaultSelected bool   `json:"default_selected"`
}

type inspectRepoDTO struct {
	Path            string `json:"path"`
	ShortPath       string `json:"short_path"`
	Branch          string `json:"branch"`
	RemoteURL       string `json:"remote_url"`
	Badge           string `json:"badge"`
	DefaultSelected bool   `json:"default_selected"`
}

func categorizeBackupFile(f metadata.FileInfo) string {
	bp := f.BackupPath
	switch {
	case strings.HasPrefix(bp, "ssh/") || strings.HasPrefix(bp, "gpg/") || strings.HasPrefix(bp, "aws/"):
		return "SSH & Secrets"
	case strings.HasPrefix(bp, "env-files/") || strings.HasPrefix(bp, "pem-files/"):
		return ".env & .pem"
	case strings.HasPrefix(bp, "dev-configs/ai/claude/projects/") ||
		strings.HasPrefix(bp, "dev-configs/project-ai/") ||
		strings.Contains(bp, "/memories"):
		return "AI Memory & Notes"
	case strings.HasPrefix(bp, "dev-configs/"):
		return "AI & Dev Configs"
	case strings.HasPrefix(bp, "dotfiles/"):
		return "Dotfiles"
	case strings.HasPrefix(bp, "config/") || strings.HasPrefix(bp, "docker/") || strings.HasPrefix(bp, "kubernetes/"):
		return "App Configs"
	case strings.HasPrefix(bp, "shell-history/") || strings.HasPrefix(bp, "fonts/"):
		return "Shell & Fonts"
	case strings.HasPrefix(bp, "browser-data/"):
		return "Browsers"
	default:
		return "Other"
	}
}

func isSyntheticSystemEntry(bp string) bool {
	return strings.HasPrefix(bp, "macos-defaults/") ||
		strings.HasPrefix(bp, "dock/") ||
		strings.HasPrefix(bp, "wallpaper/") ||
		strings.HasPrefix(bp, "firewall/") ||
		strings.HasPrefix(bp, "git-repos/") ||
		bp == "shell/login-shell.json" ||
		bp == "system/computer-name.json"
}

func resolveBackupSafe(backupRef, backupDir string) (string, os.FileInfo, error) {
	ref := strings.TrimSpace(backupRef)
	if ref == "" || ref == "1" {
		list := listBackupEntries(backupDir)
		if len(list) == 0 {
			return "", nil, fmt.Errorf("no backups found in %s", backupDir)
		}
		info, err := os.Stat(list[0].Path)
		return list[0].Path, info, err
	}
	base := filepath.Base(ref)
	candidate := filepath.Join(backupDir, base)
	info, err := os.Stat(candidate)
	if err != nil {
		return "", nil, fmt.Errorf("backup not found: %s", base)
	}
	return candidate, info, nil
}

func (s *Server) handleBackupInspect(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.ExpandPaths()

	// The passphrase never travels in the URL: it comes from a POST body or
	// the X-Stash-Passphrase header.
	backupRef := r.URL.Query().Get("backup")
	passphrase := r.Header.Get("X-Stash-Passphrase")
	if r.Method == http.MethodPost {
		var body struct {
			Backup     string `json:"backup"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		if body.Backup != "" {
			backupRef = body.Backup
		}
		if body.Passphrase != "" {
			passphrase = body.Passphrase
		}
	} else if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}

	backupPath, info, err := resolveBackupSafe(backupRef, cfg.BackupDir)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}

	cacheKey := fmt.Sprintf("inspect:%s:%d:%s", backupPath, info.ModTime().UnixNano(), passphraseCacheTag(passphrase))
	val, ts, ref, err := s.cache.GetOrCompute(cacheKey, 30*time.Minute, isForceRefresh(r), func() (any, error) {
		return inspectArchiveContents(backupPath, cfg, passphrase)
	})
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func inspectArchiveContents(backupFile string, cfg *config.Config, passphrase string) (any, error) {
	tempDir, err := os.MkdirTemp("", "stash-inspect-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tempDir)

	escrowPath := crypto.FindEscrowNearby(backupFile, cfg.BackupDir)
	decryptOne := func(src, dst string) error {
		if !strings.HasSuffix(src, ".age") {
			return copyInspectFile(src, dst)
		}
		enc := crypto.NewEncryptor(cfg.EncryptionKey)
		if enc.KeyExists() {
			if err := enc.Decrypt(src, dst); err == nil {
				return nil
			} else if passphrase == "" {
				return fmt.Errorf("failed to decrypt with %s: %w", cfg.EncryptionKey, err)
			}
		}
		if passphrase != "" {
			return enc.DecryptWithPassphrase(src, dst, passphrase, escrowPath)
		}
		if escrowPath != "" {
			return fmt.Errorf("key missing at %s — enter your recovery passphrase to unlock %s", cfg.EncryptionKey, filepath.Base(escrowPath))
		}
		return fmt.Errorf("decryption key not found at %s", cfg.EncryptionKey)
	}

	archivePath := filepath.Join(tempDir, "backup.tar.gz")
	if err := decryptOne(backupFile, archivePath); err != nil {
		return nil, err
	}

	extractDir := filepath.Join(tempDir, "extracted")
	arch := archiver.NewArchiver()
	if err := arch.Extract(archivePath, extractDir); err != nil {
		return nil, fmt.Errorf("failed extracting archive: %w", err)
	}

	metaPath := filepath.Join(extractDir, "metadata.json")
	meta, err := metadata.Load(metaPath)
	if err != nil {
		return nil, fmt.Errorf("failed loading metadata.json: %w", err)
	}

	// Merge incremental chain if needed so inspection shows the complete file set
	if meta.IsIncremental() {
		if chain, err := incremental.GetRestoreChain(backupFile); err == nil && chain.Validate() == nil {
			for i, bp := range chain.GetBackupsInOrder() {
				chainTar := filepath.Join(tempDir, fmt.Sprintf("chain-%d.tar.gz", i))
				if err := decryptOne(bp, chainTar); err != nil {
					return nil, err
				}
				if err := arch.Extract(chainTar, extractDir); err != nil {
					return nil, err
				}
			}
			if reloaded, err := metadata.Load(metaPath); err == nil {
				meta = reloaded
			}
		}
	}

	// 1. Files
	files := make([]inspectFileDTO, 0, len(meta.Files))
	for _, f := range meta.Files {
		if isSyntheticSystemEntry(f.BackupPath) {
			continue
		}
		files = append(files, inspectFileDTO{
			OriginalPath: f.OriginalPath,
			BackupPath:   f.BackupPath,
			Category:     categorizeBackupFile(f),
			Size:         f.Size,
			IsDir:        f.IsDir,
		})
	}

	// 2. Homebrew + Spotlight usage
	packagesDir := filepath.Join(extractDir, "packages")
	appUsage, _ := usage.Load(filepath.Join(packagesDir, "app-usage.json"))
	var brewItems []inspectBrewDTO
	if parsed, err := packager.ParseBrewfile(filepath.Join(packagesDir, "Brewfile")); err == nil {
		for _, it := range parsed {
			badge := ""
			tier := ""
			defSel := true
			if it.Type == "cask" && len(appUsage) > 0 {
				if u, ok := usage.MatchCask(it.Name, appUsage); ok {
					badge = usage.FormatBadge(u)
					tier = u.Tier
					defSel = !u.ShouldPruneByDefault()
				}
			}
			brewItems = append(brewItems, inspectBrewDTO{
				Type:            it.Type,
				Name:            it.Name,
				Label:           packager.FormatBrewfileItem(it),
				RawLine:         it.RawLine,
				UsageBadge:      badge,
				Tier:            tier,
				DefaultSelected: defSel,
			})
		}
	}

	// 3. Git repositories
	homeDir, _ := os.UserHomeDir()
	cutoff := time.Now().Add(-365 * 24 * time.Hour)
	var repoItems []inspectRepoDTO
	if repos, err := phoenix.LoadGitRepos(extractDir); err == nil {
		for _, repo := range repos {
			if repo.RemoteURL == "" {
				continue
			}
			short := repo.Path
			if strings.HasPrefix(short, homeDir) {
				short = "~" + short[len(homeDir):]
			}
			stale := !repo.LastCommitTime.IsZero() && repo.LastCommitTime.Before(cutoff)
			badge := "active"
			if stale {
				badge = "inactive >1yr"
			}
			repoItems = append(repoItems, inspectRepoDTO{
				Path:            repo.Path,
				ShortPath:       short,
				Branch:          repo.Branch,
				RemoteURL:       repo.RemoteURL,
				Badge:           badge,
				DefaultSelected: !stale,
			})
		}
	}

	// 4. Capabilities / extras
	hasDefaults := fileExistsSimple(filepath.Join(extractDir, "macos-defaults", "macos-defaults.json")) ||
		fileExistsSimple(filepath.Join(extractDir, "dock", "dock.json")) ||
		fileExistsSimple(filepath.Join(extractDir, "wallpaper", "wallpaper.json"))
	vscodeCount := countNonEmptyLines(filepath.Join(packagesDir, "vscode-extensions.txt"))
	masCount := countNonEmptyLines(filepath.Join(packagesDir, "mas-apps.txt"))
	npmCount := countNonEmptyLines(filepath.Join(packagesDir, "npm-global.txt"))

	return map[string]any{
		"backup_name": filepath.Base(backupFile),
		"hostname":    meta.Hostname,
		"timestamp":   meta.Timestamp,
		"backup_type": meta.BackupType,
		"note":        meta.Note,
		"files":       files,
		"brew_items":  brewItems,
		"git_repos":   repoItems,
		"capabilities": map[string]any{
			"has_macos_defaults": hasDefaults,
			"has_vscode":         vscodeCount > 0,
			"vscode_count":       vscodeCount,
			"has_mas":            masCount > 0,
			"mas_count":          masCount,
			"has_npm":            npmCount > 0,
			"npm_count":          npmCount,
		},
	}, nil
}

func (s *Server) handleInteractiveRestore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Backup     string                         `json:"backup"`
		Passphrase string                         `json:"passphrase"`
		DryRun     bool                           `json:"dry_run"`
		Debug      bool                           `json:"debug"`
		Plan       phoenix.InteractiveRestorePlan `json:"plan"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	target := strings.TrimSpace(req.Backup)
	if target == "" {
		target = "1"
	}
	if isFlagLike(target) {
		writeJSONError(w, http.StatusBadRequest, "invalid backup value")
		return
	}

	rnd := make([]byte, 8)
	_, _ = rand.Read(rnd)
	planFile := filepath.Join(os.TempDir(), fmt.Sprintf("stash-interactive-plan-%s.json", hex.EncodeToString(rnd)))
	if err := phoenix.SavePlan(planFile, &req.Plan); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("failed writing restore plan: %v", err))
		return
	}

	title := fmt.Sprintf("Interactive Restore (%s)", target)
	args := []string{"restore", target, "--plan-file", planFile, "-v"}
	if req.DryRun {
		title = fmt.Sprintf("Interactive Restore Preview (%s)", target)
		args = append(args, "--dry-run")
	}
	var env []string
	if req.Passphrase != "" {
		// Passed via the environment, not argv, so it never shows up in ps
		// output or in the debug log's command-line header.
		env = append(env, passphraseEnv+"="+req.Passphrase)
	}
	if req.Debug || s.opts.DebugMode {
		args = append(args, "--debug")
	}

	job, err := s.startJob(title, args, env...)
	if err != nil {
		_ = os.Remove(planFile)
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// Remove the temp plan file once the job finishes.
	go func() {
		<-job.Done()
		_ = os.Remove(planFile)
	}()

	debuglog.Infof("dashboard", "started interactive restore job=%s target=%s dry_run=%v", job.ID, target, req.DryRun)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID,
		"title":  job.Title,
	})
}

// passphraseCacheTag separates cached inspections by passphrase so a request
// with a wrong or empty passphrase is never served a result that was unlocked
// with someone else's. Only a salted hash prefix is kept in memory.
func passphraseCacheTag(passphrase string) string {
	if passphrase == "" {
		return "nopass"
	}
	sum := sha256.Sum256([]byte("stash-inspect:" + passphrase))
	return hex.EncodeToString(sum[:8])
}

func copyInspectFile(src, dst string) error {
	raw, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, raw, 0600)
}

func fileExistsSimple(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func countNonEmptyLines(p string) int {
	raw, err := os.ReadFile(p)
	if err != nil {
		return 0
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}
