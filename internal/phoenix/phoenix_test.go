package phoenix

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/harshpatel5940/stash/internal/gittracker"
	"github.com/harshpatel5940/stash/internal/metadata"
	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/harshpatel5940/stash/internal/security"
)

func TestSplitBrewfileByPhase(t *testing.T) {
	items := []packager.BrewfileItem{
		{Type: "tap", Name: "homebrew/cask"},
		{Type: "brew", Name: "ripgrep"},
		{Type: "cask", Name: "ghostty"},
		{Type: "mas", Name: "Xcode"},
	}
	cli, gui := SplitBrewfileByPhase(items)
	if len(cli) != 2 || len(gui) != 2 {
		t.Fatalf("expected 2 cli and 2 gui items, got %d and %d", len(cli), len(gui))
	}
}

func TestRehydrateReposWithEnvAndWIP(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	tmp := t.TempDir()
	bareOrigin := filepath.Join(tmp, "origin.git")
	srcWork := filepath.Join(tmp, "work-src")
	targetRepo := filepath.Join(tmp, "restored", "my-app")
	extractDir := filepath.Join(tmp, "extracted")

	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGit("init", "--bare", bareOrigin)
	runGit("clone", bareOrigin, srcWork)
	runGit("-C", srcWork, "config", "user.email", "test@example.com")
	runGit("-C", srcWork, "config", "user.name", "Test")
	runGit("-C", srcWork, "config", "commit.gpgsign", "false")
	_ = os.WriteFile(filepath.Join(srcWork, "app.txt"), []byte("v1\n"), 0644)
	runGit("-C", srcWork, "add", "app.txt")
	runGit("-C", srcWork, "commit", "-m", "init")
	runGit("-C", srcWork, "push", "origin", "HEAD")

	// Create dirty WIP in srcWork and vault it under targetRepo path
	_ = os.WriteFile(filepath.Join(srcWork, "app.txt"), []byte("v1-wip\n"), 0644)
	bundle, err := gittracker.VaultWIP(gittracker.GitRepo{Path: srcWork, Dirty: true}, filepath.Join(extractDir, "git-wip"))
	if err != nil || bundle == nil {
		t.Fatalf("VaultWIP failed: %v", err)
	}
	// Point manifest RepoPath to targetRepo so RehydrateRepos matches it
	manifestPath := filepath.Join(extractDir, "git-wip", bundle.BundleID, "wip-manifest.json")
	raw, _ := os.ReadFile(manifestPath)
	updated := string(raw)
	// Replace srcWork path with targetRepo path in JSON
	_ = os.WriteFile(manifestPath, []byte(replaceAll(updated, srcWork, targetRepo)), 0644)

	// Stage backed-up .env file
	_ = os.MkdirAll(filepath.Join(extractDir, "env-files"), 0755)
	_ = os.WriteFile(filepath.Join(extractDir, "env-files", "my-app-.env"), []byte("API_KEY=demo\n"), 0600)

	files := []metadata.FileInfo{
		{
			OriginalPath: filepath.Join(targetRepo, ".env"),
			BackupPath:   "env-files/my-app-.env",
			Mode:         0600,
		},
	}

	repos := []gittracker.GitRepo{
		{
			Path:      targetRepo,
			RemoteURL: bareOrigin,
		},
	}

	rep := RehydrateRepos(repos, files, extractDir, 2, false, security.NewRestoreGuard(tmp))
	if len(rep.ClonedRepos) != 1 || rep.InjectedEnvs != 1 || rep.RestoredWIPs != 1 {
		t.Fatalf("unexpected rehydrate report: %+v", rep)
	}

	envGot, err := os.ReadFile(filepath.Join(targetRepo, ".env"))
	if err != nil || string(envGot) != "API_KEY=demo\n" {
		t.Fatalf(".env not injected cleanly: err=%v content=%q", err, string(envGot))
	}
	appGot, _ := os.ReadFile(filepath.Join(targetRepo, "app.txt"))
	if string(appGot) != "v1-wip\n" {
		t.Fatalf("WIP diff not applied cleanly: %q", string(appGot))
	}
}

func replaceAll(s, old, new string) string {
	out := ""
	for {
		idx := -1
		for i := 0; i+len(old) <= len(s); i++ {
			if s[i:i+len(old)] == old {
				idx = i
				break
			}
		}
		if idx == -1 {
			return out + s
		}
		out += s[:idx] + new
		s = s[idx+len(old):]
	}
}

func TestRehydrateReposRejectsUnsafeDestinations(t *testing.T) {
	tmp := t.TempDir()
	guard := security.NewRestoreGuard(filepath.Join(tmp, "home"))
	repos := []gittracker.GitRepo{
		{Path: "/etc/evil", RemoteURL: "https://example.invalid/x.git"},
		{Path: filepath.Join(tmp, "home", "..", "outside"), RemoteURL: "https://example.invalid/y.git"},
	}
	rep := RehydrateRepos(repos, nil, tmp, 2, false, guard)
	if len(rep.ClonedRepos) != 0 || len(rep.SkippedRepos) != 2 {
		t.Fatalf("unsafe repo paths must be skipped, got %+v", rep)
	}
}

func TestSafeBranchName(t *testing.T) {
	for _, b := range []string{"main", "feature/x", "v1.2"} {
		if !safeBranchName(b) {
			t.Errorf("%q should be safe", b)
		}
	}
	for _, b := range []string{"", "-b", "--orphan=x"} {
		if safeBranchName(b) {
			t.Errorf("%q should be rejected", b)
		}
	}
}

func TestRewriteHTTPSToSSH(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://github.com/HarshPatel5940/stash", "git@github.com:HarshPatel5940/stash.git"},
		{"https://github.com/HarshPatel5940/stash.git", "git@github.com:HarshPatel5940/stash.git"},
		{"https://harsh@github.com/HarshPatel5940/stash/", "git@github.com:HarshPatel5940/stash.git"},
		{"https://gitlab.com/org/sub/repo", "git@gitlab.com:org/sub/repo.git"},
		{"https://bitbucket.org/team/app.git", "git@bitbucket.org:team/app.git"},
		{"git@github.com:HarshPatel5940/stash.git", "git@github.com:HarshPatel5940/stash.git"},
		{"https://selfhosted.internal/foo/bar.git", "https://selfhosted.internal/foo/bar.git"},
		{"/tmp/local.git", "/tmp/local.git"},
	}
	for _, tc := range cases {
		if got := RewriteHTTPSToSSH(tc.in); got != tc.want {
			t.Errorf("RewriteHTTPSToSSH(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStripHTTPSUserinfo(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"https://dw@github.com/org/repo.git", "https://github.com/org/repo.git"},
		{"https://harsh@github.com/HarshPatel5940/stash", "https://github.com/HarshPatel5940/stash"},
		{"https://github.com/HarshPatel5940/stash.git", "https://github.com/HarshPatel5940/stash.git"},
		{"git@github.com:HarshPatel5940/stash.git", "git@github.com:HarshPatel5940/stash.git"},
	}
	for _, tc := range cases {
		if got := StripHTTPSUserinfo(tc.in); got != tc.want {
			t.Errorf("StripHTTPSUserinfo(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestNonInteractiveGitEnv(t *testing.T) {
	env := NonInteractiveGitEnv([]string{"PATH=/usr/bin", "GIT_TERMINAL_PROMPT=1"})
	seen := map[string]string{}
	for _, kv := range env {
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				seen[kv[:i]] = kv[i+1:]
				break
			}
		}
	}
	if seen["GIT_TERMINAL_PROMPT"] != "0" {
		t.Fatalf("expected GIT_TERMINAL_PROMPT=0, got %q", seen["GIT_TERMINAL_PROMPT"])
	}
	if seen["GCM_INTERACTIVE"] != "never" {
		t.Fatalf("expected GCM_INTERACTIVE=never, got %q", seen["GCM_INTERACTIVE"])
	}
	if seen["GIT_SSH_COMMAND"] == "" {
		t.Fatal("expected default GIT_SSH_COMMAND to be set")
	}
}

func TestRehydrateReposProgressCallback(t *testing.T) {
	tmp := t.TempDir()
	guard := security.NewRestoreGuard(tmp)
	repos := []gittracker.GitRepo{
		{Path: filepath.Join(tmp, "a"), RemoteURL: ""},
		{Path: filepath.Join(tmp, "b"), RemoteURL: "https://github.com/org/b.git"},
	}

	var calls int
	var lastDone, lastTotal int
	rep := RehydrateReposWithOptions(repos, nil, tmp, RehydrateOptions{
		Concurrency: 2,
		DryRun:      true,
		Guard:       guard,
		AuthMode:    GitAuthSSH,
		OnProgress: func(done, total int, repoName, status string) {
			calls++
			lastDone = done
			lastTotal = total
		},
	})
	if calls != 2 || lastDone != 2 || lastTotal != 2 {
		t.Fatalf("expected 2 progress callbacks (2/2), got calls=%d last=%d/%d", calls, lastDone, lastTotal)
	}
	if len(rep.ClonedRepos) != 1 || len(rep.SkippedRepos) != 1 {
		t.Fatalf("unexpected dry-run report: %+v", rep)
	}
}
