package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBloatCleanRejectsUnknownAndCleansAllowListedDir(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	// Create fake Xcode DerivedData dir inside tmpHome
	dd := filepath.Join(tmpHome, "Library", "Developer", "Xcode", "DerivedData")
	_ = os.MkdirAll(filepath.Join(dd, "App-123"), 0755)
	_ = os.WriteFile(filepath.Join(dd, "App-123", "cache.bin"), []byte("123456"), 0644)

	srv, err := NewServer(Options{Version: "test", SkipLaunchctl: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Unknown ID rejected
	req := httptest.NewRequest(http.MethodPost, "/api/bloat/clean", bytes.NewBufferString(`{"id":"rm -rf /"}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown clean id, got %d", rec.Code)
	}

	// Allow-listed xcode-derived cleans contents safely
	req = httptest.NewRequest(http.MethodPost, "/api/bloat/clean", bytes.NewBufferString(`{"id":"xcode-derived"}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("xcode-derived clean failed: %d %s", rec.Code, rec.Body.String())
	}
	entries, _ := os.ReadDir(dd)
	if len(entries) != 0 {
		t.Fatalf("expected DerivedData emptied, still has %d entries", len(entries))
	}
}

func TestGitActionsCommitPushAndStash(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	bare := filepath.Join(tmpHome, "origin.git")
	repo := filepath.Join(tmpHome, "projects", "demo")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "--bare", bare)
	run("clone", bare, repo)
	run("-C", repo, "config", "user.email", "test@example.com")
	run("-C", repo, "config", "user.name", "Tester")
	run("-C", repo, "config", "commit.gpgsign", "false")
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello\n"), 0644)
	run("-C", repo, "add", "a.txt")
	run("-C", repo, "commit", "-m", "init")
	run("-C", repo, "push", "origin", "HEAD")

	// Make repo dirty
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hello v2\n"), 0644)

	srv, err := NewServer(Options{Version: "test", SkipLaunchctl: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Inspect git status
	req := httptest.NewRequest(http.MethodGet, "/api/git/inspect?path="+repo, nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect failed: %d %s", rec.Code, rec.Body.String())
	}

	// Commit + Push via API
	body, _ := json.Marshal(map[string]string{
		"action":  "commit_push",
		"path":    repo,
		"message": "feat: quick save from stash UI",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/git/action", bytes.NewReader(body))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("commit_push failed: %d %s", rec.Code, rec.Body.String())
	}

	// Reject repo path outside home
	badBody, _ := json.Marshal(map[string]string{"action": "push", "path": "/etc"})
	req = httptest.NewRequest(http.MethodPost, "/api/git/action", bytes.NewReader(badBody))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for outside path, got %d", rec.Code)
	}
}
