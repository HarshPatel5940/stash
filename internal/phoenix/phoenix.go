// Package phoenix implements the 3-phase fresh-Mac restore engine:
//   - Phase 1: Instant identity (dotfiles, secrets, SSH perms, configs, defaults, Touch ID sudo)
//   - Phase 2: Fast dev stack (CLI brews, editor extensions, parallel repo clone + .env & WIP re-hydration)
//   - Phase 3: Heavy GUI casks & MAS apps (with Spotlight smart pruning)
package phoenix

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/harshpatel5940/stash/internal/gittracker"
	"github.com/harshpatel5940/stash/internal/metadata"
	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/harshpatel5940/stash/internal/security"
)

// RehydrateReport summarizes parallel repository cloning, .env injection, and WIP restoration.
type RehydrateReport struct {
	ClonedRepos  []string
	SkippedRepos []string
	FailedRepos  []string
	InjectedEnvs int
	RestoredWIPs int
}

// RehydrateProgressFunc reports live progress as repositories finish cloning.
type RehydrateProgressFunc func(done, total int, repoName, status string)

// RehydrateOptions configures parallel repository re-hydration.
type RehydrateOptions struct {
	Concurrency int
	DryRun      bool
	Guard       *security.RestoreGuard
	AuthMode    GitAuthMode
	OnProgress  RehydrateProgressFunc
}

// SplitBrewfileByPhase separates a Brewfile into Phase 2 (taps + fast CLI formulae)
// and Phase 3 (heavy GUI casks + Mac App Store apps).
func SplitBrewfileByPhase(items []packager.BrewfileItem) (cliItems, guiItems []packager.BrewfileItem) {
	for _, it := range items {
		switch it.Type {
		case "tap", "brew":
			cliItems = append(cliItems, it)
		default:
			guiItems = append(guiItems, it)
		}
	}
	return cliItems, guiItems
}

// FixSSHPermissions enforces strict permissions on ~/.ssh and private keys so
// SSH-based git clones succeed immediately on a freshly restored Mac.
func FixSSHPermissions(homeDir string) error {
	sshDir := filepath.Join(homeDir, ".ssh")
	info, err := os.Stat(sshDir)
	if err != nil || !info.IsDir() {
		return nil
	}
	_ = os.Chmod(sshDir, 0700)

	entries, err := os.ReadDir(sshDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		full := filepath.Join(sshDir, name)
		if strings.HasSuffix(name, ".pub") {
			_ = os.Chmod(full, 0644)
		} else {
			_ = os.Chmod(full, 0600)
		}
	}
	return nil
}

// TouchIDSudoStatus checks if macOS Touch ID for sudo is already enabled in
// /etc/pam.d/sudo_local (Sonoma+ persistent config).
func TouchIDSudoStatus() (enabled bool, templateExists bool) {
	if raw, err := os.ReadFile("/etc/pam.d/sudo_local"); err == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, "#") && strings.Contains(trimmed, "pam_tid.so") {
				enabled = true
				break
			}
		}
	}
	if _, err := os.Stat("/etc/pam.d/sudo_local.template"); err == nil {
		templateExists = true
	}
	return enabled, templateExists
}

// LoadGitRepos reads git-repos/git-repos.json from an extracted backup directory.
func LoadGitRepos(extractDir string) ([]gittracker.GitRepo, error) {
	raw, err := os.ReadFile(filepath.Join(extractDir, "git-repos", "git-repos.json"))
	if err != nil {
		return nil, err
	}
	var repos []gittracker.GitRepo
	if err := json.Unmarshal(raw, &repos); err != nil {
		return nil, err
	}
	return repos, nil
}

// RehydrateRepos clones selected git repositories in parallel back to their
// original paths, checks out the recorded branch, re-injects matching .env/.pem
// files from the backup archive, and applies any vaulted WIP patches.
//
// guard limits where repos are cloned and secrets are written; nil allows
// only the user's home directory.
func RehydrateRepos(repos []gittracker.GitRepo, backupFiles []metadata.FileInfo, extractDir string, concurrency int, dryRun bool, guard *security.RestoreGuard) *RehydrateReport {
	return RehydrateReposWithOptions(repos, backupFiles, extractDir, RehydrateOptions{
		Concurrency: concurrency,
		DryRun:      dryRun,
		Guard:       guard,
		AuthMode:    GitAuthAuto,
	})
}

// RehydrateReposWithOptions clones repositories in parallel with non-interactive
// Git authentication and live progress callbacks.
func RehydrateReposWithOptions(repos []gittracker.GitRepo, backupFiles []metadata.FileInfo, extractDir string, opts RehydrateOptions) *RehydrateReport {
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = 4
	}
	guard := opts.Guard
	if guard == nil {
		guard = security.DefaultRestoreGuard()
	}
	dryRun := opts.DryRun

	rep := &RehydrateReport{}
	total := len(repos)
	if total == 0 {
		return rep
	}

	// Index vaulted WIP bundles by RepoPath
	wipIndex := indexWIPBundles(filepath.Join(extractDir, "git-wip"))

	// Collect env/pem and per-project AI memory/context entries for targeted injection
	var secretFiles []metadata.FileInfo
	for _, f := range backupFiles {
		if strings.HasPrefix(f.BackupPath, "env-files/") ||
			strings.HasPrefix(f.BackupPath, "pem-files/") ||
			strings.HasPrefix(f.BackupPath, "dev-configs/project-ai/") {
			secretFiles = append(secretFiles, f)
		}
	}

	gitEnv := NonInteractiveGitEnv(os.Environ())
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	completed := 0
	reportProgress := func(repoName, status string) {
		mu.Lock()
		completed++
		done := completed
		cb := opts.OnProgress
		mu.Unlock()
		if cb != nil {
			cb(done, total, repoName, status)
		}
	}

	for _, r := range repos {
		repoLabel := filepath.Base(r.Path)
		if repoLabel == "" || repoLabel == "." {
			repoLabel = r.Path
		}
		if r.RemoteURL == "" {
			mu.Lock()
			rep.SkippedRepos = append(rep.SkippedRepos, r.Path+" (local-only, no remote)")
			mu.Unlock()
			reportProgress(repoLabel, "skipped")
			continue
		}

		wg.Add(1)
		go func(repo gittracker.GitRepo, label string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			dest, err := guard.Resolve(repo.Path)
			if err != nil {
				mu.Lock()
				rep.SkippedRepos = append(rep.SkippedRepos, fmt.Sprintf("%s (skipped: %v)", repo.Path, err))
				mu.Unlock()
				reportProgress(label, "skipped")
				return
			}
			isGitRepo := dirExists(filepath.Join(dest, ".git"))
			status := "skipped"

			if !isGitRepo {
				if dryRun {
					mu.Lock()
					rep.ClonedRepos = append(rep.ClonedRepos, dest)
					mu.Unlock()
					reportProgress(label, "dry-run")
					return
				}
				if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
					mu.Lock()
					rep.FailedRepos = append(rep.FailedRepos, fmt.Sprintf("%s: %v", dest, err))
					mu.Unlock()
					reportProgress(label, "failed")
					return
				}

				// If Phase 1 already placed .env or project AI memory files into dest,
				// stash them temporarily so `git clone` has a clean empty target directory.
				var overlayTmp string
				if dirExists(dest) {
					overlayTmp = dest + ".stash-overlay"
					_ = os.RemoveAll(overlayTmp)
					if err := os.Rename(dest, overlayTmp); err != nil {
						overlayTmp = ""
					}
				}

				cloneURL := repo.RemoteURL
				switch opts.AuthMode {
				case GitAuthSSH:
					cloneURL = RewriteHTTPSToSSH(cloneURL)
				case GitAuthGH:
					cloneURL = StripHTTPSUserinfo(cloneURL)
				}

				cmd := exec.Command("git", "clone", "--", cloneURL, dest)
				cmd.Env = gitEnv
				if out, err := cmd.CombinedOutput(); err != nil {
					if overlayTmp != "" && !dirExists(dest) {
						_ = os.Rename(overlayTmp, dest)
					}
					msg := strings.TrimSpace(string(out))
					if isGitAuthFailure(msg) {
						msg = fmt.Sprintf("%s (auth required — retry with --git-auth=ssh or --git-auth=gh)", msg)
					}
					mu.Lock()
					rep.FailedRepos = append(rep.FailedRepos, fmt.Sprintf("%s: %s", dest, msg))
					mu.Unlock()
					reportProgress(label, "failed")
					return
				}
				if repo.Branch != "" && repo.Branch != "HEAD" {
					if safeBranchName(repo.Branch) {
						co := exec.Command("git", "-C", dest, "checkout", repo.Branch)
						co.Env = gitEnv
						_ = co.Run()
					} else {
						mu.Lock()
						rep.FailedRepos = append(rep.FailedRepos, fmt.Sprintf("%s: refusing to check out unsafe branch name %q", dest, repo.Branch))
						mu.Unlock()
					}
				}
				if overlayTmp != "" {
					overlayDir(overlayTmp, dest)
					_ = os.RemoveAll(overlayTmp)
				}
				mu.Lock()
				rep.ClonedRepos = append(rep.ClonedRepos, dest)
				mu.Unlock()
				status = "cloned"
			} else {
				mu.Lock()
				rep.SkippedRepos = append(rep.SkippedRepos, dest+" (already exists)")
				mu.Unlock()
			}

			if dryRun {
				reportProgress(label, status)
				return
			}

			// Re-inject .env / .pem files whose original path sits inside this repo
			injected := 0
			for _, sf := range secretFiles {
				orig, err := guard.Resolve(sf.OriginalPath)
				if err != nil {
					continue
				}
				rel, err := filepath.Rel(dest, orig)
				if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					continue
				}
				src := filepath.Join(extractDir, filepath.Clean(sf.BackupPath))
				if copyFile(src, orig, sf.Mode) == nil {
					injected++
				}
			}

			// Re-apply vaulted WIP bundle if one was captured for this repo
			wipRestored := 0
			if bundleDir, ok := wipIndex[repo.Path]; ok {
				if err := gittracker.RestoreWIP(bundleDir, dest); err == nil {
					wipRestored = 1
				}
			}

			if injected > 0 || wipRestored > 0 {
				mu.Lock()
				rep.InjectedEnvs += injected
				rep.RestoredWIPs += wipRestored
				mu.Unlock()
			}
			reportProgress(label, status)
		}(r, repoLabel)
	}

	wg.Wait()
	return rep
}

func indexWIPBundles(wipRoot string) map[string]string {
	idx := map[string]string{}
	entries, err := os.ReadDir(wipRoot)
	if err != nil {
		return idx
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		dir := filepath.Join(wipRoot, e.Name())
		raw, err := os.ReadFile(filepath.Join(dir, "wip-manifest.json"))
		if err != nil {
			continue
		}
		var b gittracker.WIPBundle
		if json.Unmarshal(raw, &b) == nil && b.RepoPath != "" {
			idx[b.RepoPath] = dir
		}
	}
	return idx
}

// safeBranchName rejects branch names git would parse as options.
func safeBranchName(b string) bool {
	return b != "" && !strings.HasPrefix(b, "-")
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func copyFile(src, dst string, mode os.FileMode) error {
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
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if mode != 0 {
		_ = os.Chmod(dst, mode)
	}
	return nil
}

func overlayDir(srcRoot, dstRoot string) {
	_ = filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return nil
		}
		info, err := d.Info()
		mode := os.FileMode(0644)
		if err == nil {
			mode = info.Mode()
		}
		_ = copyFile(path, filepath.Join(dstRoot, rel), mode)
		return nil
	})
}
