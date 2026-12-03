package gittracker

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const maxUntrackedFileSize = 5 * 1024 * 1024 // 5 MB cap per untracked file in WIP vault

// WIPBundle describes vaulted uncommitted/stashed/unpushed work for a single repo.
type WIPBundle struct {
	RepoPath       string   `json:"repo_path"`
	RemoteURL      string   `json:"remote_url,omitempty"`
	Branch         string   `json:"branch"`
	BundleID       string   `json:"bundle_id"`
	HasUnstaged    bool     `json:"has_unstaged"`
	HasStaged      bool     `json:"has_staged"`
	StashPatches   []string `json:"stash_patches,omitempty"`
	UnpushedPatch  []string `json:"unpushed_patches,omitempty"`
	UntrackedFiles []string `json:"untracked_files,omitempty"`
}

// VaultWIP saves uncommitted diffs, staged changes, git stashes, unpushed commit
// patches, and small untracked files into destRoot/<bundle-id> so messy WIP work
// survives a Mac wipe without forcing a push to GitHub.
func VaultWIP(repo GitRepo, destRoot string) (*WIPBundle, error) {
	if !repo.NeedsAttention() {
		return nil, nil
	}

	h := sha256.Sum256([]byte(repo.Path))
	bundleID := fmt.Sprintf("%s-%s", filepath.Base(repo.Path), hex.EncodeToString(h[:4]))
	bundleDir := filepath.Join(destRoot, bundleID)
	if err := os.MkdirAll(bundleDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create wip dir: %w", err)
	}

	bundle := &WIPBundle{
		RepoPath:  repo.Path,
		RemoteURL: repo.RemoteURL,
		Branch:    repo.Branch,
		BundleID:  bundleID,
	}

	// 1. Unstaged diff
	if out, err := exec.Command("git", "-C", repo.Path, "diff").Output(); err == nil && len(out) > 0 {
		if err := os.WriteFile(filepath.Join(bundleDir, "unstaged.patch"), out, 0644); err == nil {
			bundle.HasUnstaged = true
		}
	}

	// 2. Staged diff
	if out, err := exec.Command("git", "-C", repo.Path, "diff", "--cached").Output(); err == nil && len(out) > 0 {
		if err := os.WriteFile(filepath.Join(bundleDir, "staged.patch"), out, 0644); err == nil {
			bundle.HasStaged = true
		}
	}

	// 3. Stashes
	for i := 0; i < repo.StashCount; i++ {
		ref := fmt.Sprintf("stash@{%d}", i)
		out, err := exec.Command("git", "-C", repo.Path, "stash", "show", "-p", ref).Output()
		if err != nil || len(out) == 0 {
			continue
		}
		name := fmt.Sprintf("stash-%d.patch", i)
		if err := os.WriteFile(filepath.Join(bundleDir, name), out, 0644); err == nil {
			bundle.StashPatches = append(bundle.StashPatches, name)
		}
	}

	// 4. Unpushed commits (format-patch)
	if repo.HasUpstream && repo.UnpushedCount > 0 {
		unpushedDir := filepath.Join(bundleDir, "unpushed")
		_ = os.MkdirAll(unpushedDir, 0755)
		cmd := exec.Command("git", "-C", repo.Path, "format-patch", "-o", unpushedDir, "@{upstream}..HEAD")
		if err := cmd.Run(); err == nil {
			if entries, err := os.ReadDir(unpushedDir); err == nil {
				for _, e := range entries {
					if !e.IsDir() && strings.HasSuffix(e.Name(), ".patch") {
						bundle.UnpushedPatch = append(bundle.UnpushedPatch, filepath.Join("unpushed", e.Name()))
					}
				}
			}
		}
	}

	// 5. Untracked non-ignored files (up to 5MB each)
	if out, err := exec.Command("git", "-C", repo.Path, "ls-files", "--others", "--exclude-standard").Output(); err == nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for _, rel := range lines {
			rel = strings.TrimSpace(rel)
			if rel == "" {
				continue
			}
			src := filepath.Join(repo.Path, rel)
			info, err := os.Stat(src)
			if err != nil || info.IsDir() || info.Size() > maxUntrackedFileSize {
				continue
			}
			dst := filepath.Join(bundleDir, "untracked", rel)
			if err := copyWIPFile(src, dst); err == nil {
				bundle.UntrackedFiles = append(bundle.UntrackedFiles, rel)
			}
		}
	}

	if !bundle.HasUnstaged && !bundle.HasStaged && len(bundle.StashPatches) == 0 &&
		len(bundle.UnpushedPatch) == 0 && len(bundle.UntrackedFiles) == 0 {
		_ = os.RemoveAll(bundleDir)
		return nil, nil
	}

	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "wip-manifest.json"), data, 0644); err != nil {
		return nil, err
	}
	return bundle, nil
}

// RestoreWIP applies a vaulted WIP bundle back into repoPath.
func RestoreWIP(bundleDir, repoPath string) error {
	raw, err := os.ReadFile(filepath.Join(bundleDir, "wip-manifest.json"))
	if err != nil {
		return fmt.Errorf("failed to read wip-manifest.json: %w", err)
	}
	var bundle WIPBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return fmt.Errorf("failed to parse wip-manifest.json: %w", err)
	}

	// Apply staged patch first (into index + working tree)
	if bundle.HasStaged {
		patchPath := filepath.Join(bundleDir, "staged.patch")
		if err := exec.Command("git", "-C", repoPath, "apply", "--index", patchPath).Run(); err != nil {
			// Fallback: apply to working tree only
			_ = exec.Command("git", "-C", repoPath, "apply", patchPath).Run()
		}
	}

	// Apply unstaged patch
	if bundle.HasUnstaged {
		patchPath := filepath.Join(bundleDir, "unstaged.patch")
		_ = exec.Command("git", "-C", repoPath, "apply", patchPath).Run()
	}

	// Restore untracked files
	for _, rel := range bundle.UntrackedFiles {
		src := filepath.Join(bundleDir, "untracked", rel)
		dst := filepath.Join(repoPath, rel)
		_ = copyWIPFile(src, dst)
	}

	return nil
}

func copyWIPFile(src, dst string) error {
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
