package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/gittracker"
	"github.com/harshpatel5940/stash/internal/phoenix"
)

// handleBloatClean executes an allow-listed safe cache/bloat cleanup action by ID.
// It never executes arbitrary shell strings from the HTTP request.
func (s *Server) handleBloatClean(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	id := strings.TrimSpace(req.ID)
	homeDir, err := os.UserHomeDir()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	output, err := runAllowedBloatClean(ctx, id, homeDir)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	debuglog.Infof("dashboard", "cleaned bloat item id=%s", id)
	s.cache.Invalidate("bloat", "overview")
	writeJSON(w, http.StatusOK, map[string]any{
		"cleaned": true,
		"id":      id,
		"output":  strings.TrimSpace(output),
	})
}

func runAllowedBloatClean(ctx context.Context, id, homeDir string) (string, error) {
	runCmd := func(name string, args ...string) (string, error) {
		if _, err := exec.LookPath(name); err != nil {
			return "", fmt.Errorf("%s is not installed", name)
		}
		cmd := exec.CommandContext(ctx, name, args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("%s failed: %s", name, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}

	clearDirContents := func(dir string) (string, error) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				return "already clean", nil
			}
			return "", err
		}
		removed := 0
		for _, e := range entries {
			if err := os.RemoveAll(filepath.Join(dir, e.Name())); err == nil {
				removed++
			}
		}
		return fmt.Sprintf("removed %d item(s) from %s", removed, dir), nil
	}

	switch id {
	case "npm-cache":
		if _, err := exec.LookPath("npm"); err == nil {
			out, err := runCmd("npm", "cache", "clean", "--force")
			if err == nil {
				return out, nil
			}
		}
		return clearDirContents(filepath.Join(homeDir, ".npm", "_cacache"))
	case "pnpm-store":
		return runCmd("pnpm", "store", "prune")
	case "brew-cache":
		return runCmd("brew", "cleanup", "--prune=all")
	case "go-cache":
		return runCmd("go", "clean", "-cache", "-modcache")
	case "xcode-derived":
		return clearDirContents(filepath.Join(homeDir, "Library", "Developer", "Xcode", "DerivedData"))
	case "ios-simulators":
		return runCmd("xcrun", "simctl", "delete", "unavailable")
	case "docker-prune":
		return runCmd("docker", "system", "prune", "-af", "--volumes")
	case "hf-cache":
		return clearDirContents(filepath.Join(homeDir, ".cache", "huggingface"))
	case "user-trash":
		return clearDirContents(filepath.Join(homeDir, ".Trash"))
	default:
		return "", fmt.Errorf("unsupported or non-automated cleanup target: %q", id)
	}
}

// handleBloatReveal reveals a bloat directory in Finder (restricted under homeDir).
func (s *Server) handleBloatReveal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	homeDir, _ := os.UserHomeDir()
	clean := filepath.Clean(strings.TrimSpace(req.Path))
	if !isPathInside(clean, homeDir) {
		writeJSONError(w, http.StatusForbidden, "path must reside inside home directory")
		return
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", clean).Start()
	}
	writeJSON(w, http.StatusOK, map[string]any{"opened": clean})
}

// validateRepoPath verifies that targetPath is a real Git repo under the user's home directory.
func validateRepoPath(targetPath string) (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	clean := filepath.Clean(strings.TrimSpace(targetPath))
	if !isPathInside(clean, homeDir) {
		return "", errors.New("repository path must reside inside home directory")
	}
	info, err := os.Stat(filepath.Join(clean, ".git"))
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return "", errors.New("target path is not a Git repository")
	}
	return clean, nil
}

func isPathInside(target, root string) bool {
	if target == "" || root == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

// handleGitInspect returns live `git status --short`, `git diff --stat`, and unpushed commits for a repo.
func (s *Server) handleGitInspect(w http.ResponseWriter, r *http.Request) {
	repoPath, err := validateRepoPath(r.URL.Query().Get("path"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	statusOut, _ := exec.CommandContext(ctx, "git", "-C", repoPath, "status", "--short", "-b").CombinedOutput()
	diffOut, _ := exec.CommandContext(ctx, "git", "-C", repoPath, "diff", "--stat").CombinedOutput()
	unpushedOut, _ := exec.CommandContext(ctx, "git", "-C", repoPath, "log", "@{u}..HEAD", "--oneline", "-n", "15").CombinedOutput()

	writeJSON(w, http.StatusOK, map[string]any{
		"path":     repoPath,
		"status":   strings.TrimSpace(string(statusOut)),
		"diff":     strings.TrimSpace(string(diffOut)),
		"unpushed": strings.TrimSpace(string(unpushedOut)),
	})
}

// handleGitAction runs a 1-click Git action (push, commit, commit_push, stash,
// open_finder, open_terminal, push_all) on validated repositories.
func (s *Server) handleGitAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Action  string `json:"action"` // push, commit, commit_push, stash, open_finder, open_terminal, push_all
		Path    string `json:"path"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	gitEnv := phoenix.NonInteractiveGitEnv(os.Environ())

	runGit := func(repo string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			return string(out), fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), nil
	}

	if action == "push_all" {
		cfg, err := config.Load()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		cfg.ExpandPaths()
		gt := gittracker.NewGitTrackerWithConfig("", cfg.GetGitMaxDepth(), cfg.GetGitSkipDirs())
		_ = gt.ScanDirectories(cfg.GetGitSearchDirs())
		pushed := 0
		var failed []string
		for _, repo := range gt.GetRepos() {
			if repo.UnpushedCount > 0 && !repo.LocalOnly && repo.RemoteURL != "" {
				var err error
				if repo.HasUpstream {
					_, err = runGit(repo.Path, "push")
				} else if repo.Branch != "" && repo.Branch != "HEAD" {
					_, err = runGit(repo.Path, "push", "-u", "origin", repo.Branch)
				}
				if err != nil {
					failed = append(failed, filepath.Base(repo.Path)+": "+err.Error())
				} else {
					pushed++
				}
			}
		}
		s.cache.Invalidate("git", "overview")
		writeJSON(w, http.StatusOK, map[string]any{
			"pushed": pushed,
			"failed": failed,
		})
		return
	}

	repoPath, err := validateRepoPath(req.Path)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	switch action {
	case "open_finder":
		if runtime.GOOS == "darwin" {
			_ = exec.Command("open", repoPath).Start()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return

	case "open_terminal":
		if runtime.GOOS == "darwin" {
			_ = exec.Command("open", "-a", "Terminal", repoPath).Start()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return

	case "stash":
		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			msg = "stash-ui quick stash " + time.Now().Format("2006-01-02 15:04")
		}
		out, err := runGit(repoPath, "stash", "push", "-u", "-m", msg)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "git stash failed: "+err.Error())
			return
		}
		s.cache.Invalidate("git", "overview")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out})
		return

	case "push":
		// Check if current branch has an upstream; if not, push -u origin <branch>.
		var out string
		if _, err := runGit(repoPath, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
			out, err = runGit(repoPath, "push")
		} else {
			branch, bErr := runGit(repoPath, "rev-parse", "--abbrev-ref", "HEAD")
			if bErr != nil || branch == "" || branch == "HEAD" {
				writeJSONError(w, http.StatusBadRequest, "cannot push detached HEAD; checkout a branch first")
				return
			}
			out, err = runGit(repoPath, "push", "-u", "origin", branch)
		}
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "git push failed: "+err.Error())
			return
		}
		s.cache.Invalidate("git", "overview")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out})
		return

	case "commit", "commit_push":
		msg := strings.TrimSpace(req.Message)
		if msg == "" {
			msg = "wip: save changes via Stash"
		}
		if _, err := runGit(repoPath, "add", "-A"); err != nil {
			writeJSONError(w, http.StatusBadRequest, "git add failed: "+err.Error())
			return
		}
		commitOut, err := runGit(repoPath, "commit", "-m", msg)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, "git commit failed: "+err.Error())
			return
		}
		pushOut := ""
		if action == "commit_push" {
			if _, uErr := runGit(repoPath, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); uErr == nil {
				pushOut, err = runGit(repoPath, "push")
			} else {
				branch, _ := runGit(repoPath, "rev-parse", "--abbrev-ref", "HEAD")
				if branch != "" && branch != "HEAD" {
					pushOut, err = runGit(repoPath, "push", "-u", "origin", branch)
				}
			}
			if err != nil {
				s.cache.Invalidate("git", "overview")
				writeJSONError(w, http.StatusBadRequest, "committed locally, but push failed: "+err.Error())
				return
			}
		}
		s.cache.Invalidate("git", "overview")
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": strings.TrimSpace(commitOut + "\n" + pushOut)})
		return

	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported git action: "+action)
	}
}
