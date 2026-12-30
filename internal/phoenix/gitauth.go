package phoenix

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"github.com/harshpatel5940/stash/internal/gittracker"
)

// GitAuthMode controls how HTTPS Git remotes are authenticated during restore.
type GitAuthMode string

const (
	// GitAuthAuto keeps remote URLs as recorded and runs non-interactively.
	GitAuthAuto GitAuthMode = ""
	// GitAuthSSH rewrites supported HTTPS remotes (GitHub, GitLab, Bitbucket) to SSH.
	GitAuthSSH GitAuthMode = "ssh"
	// GitAuthGH configures GitHub CLI (gh) as the Git credential helper once upfront.
	GitAuthGH GitAuthMode = "gh"
	// GitAuthSkipPrivate keeps HTTPS URLs non-interactively so public repos clone
	// and private repos fail fast without hanging on credential prompts.
	GitAuthSkipPrivate GitAuthMode = "https-skip-private"
)

// ParseGitAuthMode normalizes CLI/UI values into a GitAuthMode.
func ParseGitAuthMode(raw string) (GitAuthMode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto":
		return GitAuthAuto, nil
	case "ssh":
		return GitAuthSSH, nil
	case "gh", "github", "https":
		return GitAuthGH, nil
	case "skip", "skip-private", "https-skip-private", "none":
		return GitAuthSkipPrivate, nil
	default:
		return "", fmt.Errorf("invalid git auth mode %q (valid: ssh, gh, https-skip-private)", raw)
	}
}

// CountHTTPSRemotes returns how many repos use an http(s):// remote URL.
func CountHTTPSRemotes(repos []gittracker.GitRepo) int {
	n := 0
	for _, r := range repos {
		u := strings.ToLower(strings.TrimSpace(r.RemoteURL))
		if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
			n++
		}
	}
	return n
}

// RewriteHTTPSToSSH rewrites GitHub, GitLab, and Bitbucket HTTPS clone URLs
// (including URLs with embedded usernames like https://user@github.com/a/b)
// into SSH URLs (`git@<host>:<owner>/<repo>.git`). Other URLs are returned unchanged.
func RewriteHTTPSToSSH(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(trimmed), "https://") &&
		!strings.HasPrefix(strings.ToLower(trimmed), "http://") {
		return raw
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return raw
	}
	host := strings.ToLower(parsed.Hostname())
	switch host {
	case "github.com", "gitlab.com", "bitbucket.org":
	default:
		return raw
	}
	repoPath := strings.Trim(parsed.Path, "/")
	parts := strings.Split(repoPath, "/")
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return raw
	}
	if !strings.HasSuffix(repoPath, ".git") {
		repoPath += ".git"
	}
	return fmt.Sprintf("git@%s:%s", host, repoPath)
}

// StripHTTPSUserinfo removes stale embedded usernames from HTTP(S) remotes
// (e.g. https://dw@github.com/org/repo.git -> https://github.com/org/repo.git)
// so GitHub CLI (gh) credential lookup matches the active authenticated account.
func StripHTTPSUserinfo(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(strings.ToLower(trimmed), "https://") &&
		!strings.HasPrefix(strings.ToLower(trimmed), "http://") {
		return raw
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User == nil {
		return raw
	}
	parsed.User = nil
	return parsed.String()
}

// NonInteractiveGitEnv returns an environment slice that guarantees `git clone`
// never blocks on interactive HTTPS credential or SSH host-key prompts.
func NonInteractiveGitEnv(base []string) []string {
	env := make([]string, 0, len(base)+3)
	hasSSHCommand := false
	for _, kv := range base {
		if strings.HasPrefix(kv, "GIT_TERMINAL_PROMPT=") || strings.HasPrefix(kv, "GCM_INTERACTIVE=") {
			continue
		}
		if strings.HasPrefix(kv, "GIT_SSH_COMMAND=") {
			hasSSHCommand = true
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never")
	if !hasSSHCommand {
		env = append(env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new")
	}
	return env
}

// EnsureGHAuth verifies GitHub CLI authentication once upfront (launching
// interactive `gh auth login` if needed) and wires `gh auth setup-git`.
func EnsureGHAuth() error {
	if _, err := exec.LookPath("gh"); err != nil {
		return fmt.Errorf("GitHub CLI ('gh') is not installed; install it with 'brew install gh' or choose SSH auth")
	}
	if exec.Command("gh", "auth", "status").Run() != nil {
		fmt.Println("  Authenticating GitHub CLI once so parallel HTTPS clones never prompt...")
		login := exec.Command("gh", "auth", "login")
		login.Stdin, login.Stdout, login.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := login.Run(); err != nil {
			return fmt.Errorf("gh auth login failed: %w", err)
		}
	}
	if out, err := exec.Command("gh", "auth", "setup-git").CombinedOutput(); err != nil {
		return fmt.Errorf("gh auth setup-git failed: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func isGitAuthFailure(output string) bool {
	lower := strings.ToLower(output)
	needles := []string{
		"terminal prompts disabled",
		"could not read username",
		"authentication failed",
		"permission denied (publickey)",
		"repository not found",
		"invalid username or password",
	}
	for _, n := range needles {
		if strings.Contains(lower, n) {
			return true
		}
	}
	return false
}
