package gittracker

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestVaultAndRestoreWIP(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	tmpDir := t.TempDir()
	repoPath := filepath.Join(tmpDir, "demo-repo")
	if err := os.MkdirAll(repoPath, 0755); err != nil {
		t.Fatal(err)
	}
	runGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit(repoPath, "init")
	runGit(repoPath, "config", "user.email", "dev@example.com")
	runGit(repoPath, "config", "user.name", "Dev")
	runGit(repoPath, "config", "commit.gpgsign", "false")

	if err := os.WriteFile(filepath.Join(repoPath, "main.go"), []byte("package main\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(repoPath, "add", "main.go")
	runGit(repoPath, "commit", "-m", "initial")

	// Create a stash
	if err := os.WriteFile(filepath.Join(repoPath, "main.go"), []byte("package main\n// stashed\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runGit(repoPath, "stash", "push", "-m", "wip-stash")

	// Create unstaged change + untracked file
	if err := os.WriteFile(filepath.Join(repoPath, "main.go"), []byte("package main\n// dirty-wip\nfunc main() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoPath, "notes.txt"), []byte("important wip note\n"), 0644); err != nil {
		t.Fatal(err)
	}

	gt := NewGitTracker(tmpDir)
	if err := gt.ScanDirectories([]string{tmpDir}); err != nil {
		t.Fatal(err)
	}
	repos := gt.GetRepos()
	if len(repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(repos))
	}
	r := repos[0]
	if !r.Dirty || r.StashCount != 1 || !r.LocalOnly {
		t.Fatalf("unexpected repo flags: dirty=%v stashes=%d localOnly=%v", r.Dirty, r.StashCount, r.LocalOnly)
	}

	wipRoot := filepath.Join(tmpDir, "wip-vault")
	bundle, err := VaultWIP(r, wipRoot)
	if err != nil {
		t.Fatalf("VaultWIP failed: %v", err)
	}
	if bundle == nil || !bundle.HasUnstaged || len(bundle.StashPatches) != 1 || len(bundle.UntrackedFiles) != 1 {
		t.Fatalf("unexpected WIP bundle: %+v", bundle)
	}

	// Clean working tree and verify RestoreWIP restores both diff and untracked file
	runGit(repoPath, "checkout", "--", "main.go")
	_ = os.Remove(filepath.Join(repoPath, "notes.txt"))

	if err := RestoreWIP(filepath.Join(wipRoot, bundle.BundleID), repoPath); err != nil {
		t.Fatalf("RestoreWIP failed: %v", err)
	}

	restoredMain, _ := os.ReadFile(filepath.Join(repoPath, "main.go"))
	if string(restoredMain) != "package main\n// dirty-wip\nfunc main() {}\n" {
		t.Fatalf("main.go not restored cleanly: %q", string(restoredMain))
	}
	restoredNotes, err := os.ReadFile(filepath.Join(repoPath, "notes.txt"))
	if err != nil || string(restoredNotes) != "important wip note\n" {
		t.Fatalf("untracked file not restored: err=%v content=%q", err, string(restoredNotes))
	}
}
