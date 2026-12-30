package dashboard

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/drive"
	"github.com/harshpatel5940/stash/internal/gittracker"
	"github.com/harshpatel5940/stash/internal/phoenix"
)

// handleAutopilotRun starts a single streaming SSE job that takes the Mac to a
// verified, off-device-synced wipe-safe state:
//  1. Push clean unpushed Git repos
//  2. Create encrypted backup (+ Git WIP vault)
//  3. Verify latest archive decryption & integrity
//  4. Sync to Cloud (iCloud/S3/R2/B2) and any mounted external rescue drive
func (s *Server) handleAutopilotRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	idBytes := make([]byte, 8)
	_, _ = rand.Read(idBytes)
	job := &Job{
		ID:          hex.EncodeToString(idBytes),
		Title:       "Make Mac Wipe-Safe Autopilot",
		Args:        []string{"autopilot"},
		StartedAt:   time.Now(),
		subscribers: make(map[chan string]struct{}),
		done:        make(chan struct{}),
	}

	s.jobsMu.Lock()
	s.pruneJobsLocked(time.Now())
	s.jobs[job.ID] = job
	s.jobsMu.Unlock()

	go s.executeAutopilot(job)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID,
		"title":  job.Title,
	})
}

func (s *Server) executeAutopilot(job *Job) {
	cfg, err := config.Load()
	if err != nil {
		job.appendLine("ERROR: failed loading config: " + err.Error())
		job.finish(1, err.Error())
		return
	}
	cfg.ExpandPaths()

	runSub := func(label string, args ...string) error {
		job.appendLine("")
		job.appendLine("==> " + label)
		bin := s.opts.StashBin
		if bin == "" {
			bin = "stash"
		}
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "STASH_NO_COLOR=1")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			return err
		}
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 512*1024)
		for sc.Scan() {
			job.appendLine("  " + sc.Text())
		}
		return cmd.Wait()
	}

	// Stage 1: Push all clean unpushed Git repos
	job.appendLine("==> Step 1/4: Pushing unpushed Git commits...")
	gt := gittracker.NewGitTrackerWithConfig("", cfg.GetGitMaxDepth(), cfg.GetGitSkipDirs())
	_ = gt.ScanDirectories(cfg.GetGitSearchDirs())
	gitEnv := phoenix.NonInteractiveGitEnv(os.Environ())
	pushed, skipped := 0, 0
	for _, repo := range gt.GetRepos() {
		if repo.UnpushedCount > 0 && !repo.LocalOnly && repo.RemoteURL != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			var cmd *exec.Cmd
			if repo.HasUpstream {
				cmd = exec.CommandContext(ctx, "git", "-C", repo.Path, "push")
			} else if repo.Branch != "" && repo.Branch != "HEAD" {
				cmd = exec.CommandContext(ctx, "git", "-C", repo.Path, "push", "-u", "origin", repo.Branch)
			}
			if cmd != nil {
				cmd.Env = gitEnv
				if out, err := cmd.CombinedOutput(); err != nil {
					skipped++
					job.appendLine(fmt.Sprintf("  ! %s: push skipped (%s)", filepath.Base(repo.Path), strings.TrimSpace(string(out))))
				} else {
					pushed++
					job.appendLine(fmt.Sprintf("  ✓ Pushed %s (%d commit(s))", filepath.Base(repo.Path), repo.UnpushedCount))
				}
			}
			cancel()
		}
	}
	if pushed == 0 && skipped == 0 {
		job.appendLine("  ✓ All Git remotes are up to date")
	}

	// Stage 2: Create encrypted backup (+ Git WIP vault)
	if err := runSub("Step 2/4: Creating encrypted backup (+ Git WIP vault)...", "backup", "--vault-wip", "-v"); err != nil {
		job.appendLine("ERROR: backup failed: " + err.Error())
		job.finish(1, "backup failed: "+err.Error())
		return
	}

	// Stage 3: Verify latest archive decryption & integrity
	if err := runSub("Step 3/4: Verifying latest archive decryption & integrity...", "verify", "1"); err != nil {
		job.appendLine("ERROR: verify failed: " + err.Error())
		job.finish(1, "verify failed: "+err.Error())
		return
	}

	// Stage 4: Sync to Cloud and any mounted external rescue drive
	job.appendLine("")
	job.appendLine("==> Step 4/4: Replicating off-device (Cloud & External Drives)...")
	syncedAny := false
	if cfg.Cloud != nil && cfg.Cloud.Enabled {
		if err := runSub("Syncing to Cloud...", "sync", "up", "--verbose"); err != nil {
			job.appendLine("  ! Cloud sync warning: " + err.Error())
		} else {
			syncedAny = true
		}
	} else {
		job.appendLine("  - Cloud storage not enabled (configure iCloud Drive, R2, B2, or S3 in Cloud & Schedule)")
	}

	mounted := drive.FindMountedDrives(cfg.Drives, "")
	if len(mounted) > 0 {
		if err := runSub("Syncing mounted external drive(s)...", "drive", "sync", "--verify"); err != nil {
			job.appendLine("  ! Drive sync warning: " + err.Error())
		} else {
			syncedAny = true
		}
	} else {
		job.appendLine("  - No registered external drives currently mounted")
	}

	job.appendLine("")
	if syncedAny {
		job.appendLine("✓ Mac is verified and synced off-device — safe to switch Macs anytime.")
	} else {
		job.appendLine("✓ Local backup verified! Enable iCloud Drive, S3/R2/B2, or plug in a rescue SSD for off-device safety.")
	}

	s.cache.Invalidate("backups", "overview", "git", "drives")
	s.warmAfterJob()
	job.finish(0, "")
}

// handleDrift returns a lightweight summary of what changed since the latest backup.
func (s *Server) handleDrift(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("drift", ttlMedium, isForceRefresh(r), s.computeDrift)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) computeDrift() (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	cfg.ExpandPaths()
	backups := listBackupEntries(cfg.BackupDir)

	var lastMod time.Time
	lastAge := "never"
	hoursSince := -1.0
	if len(backups) > 0 {
		lastMod = backups[0].ModTime
		lastAge = backups[0].Age
		hoursSince = time.Since(lastMod).Hours()
	}

	dirtyCount, unpushedCount := 0, 0
	if rawGit, _, _, err := s.cache.GetOrCompute("git", ttlMedium, false, s.computeGit); err == nil {
		if gs, ok := rawGit.(*gitScanSummary); ok && gs != nil {
			for _, repo := range gs.Repos {
				if repo.Dirty {
					dirtyCount++
				}
				if repo.UnpushedCount > 0 {
					unpushedCount++
				}
			}
		}
	}

	// Count modified dotfiles in $HOME since lastMod
	modifiedDotfiles := 0
	if !lastMod.IsZero() {
		homeDir, _ := os.UserHomeDir()
		for _, name := range []string{".zshrc", ".bashrc", ".gitconfig", ".zprofile", ".tmux.conf", ".stash.yaml"} {
			if info, err := os.Stat(filepath.Join(homeDir, name)); err == nil && info.ModTime().After(lastMod) {
				modifiedDotfiles++
			}
		}
	}

	brewCount := 0
	if out, err := exec.Command("brew", "list", "--formula", "-1").Output(); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l != "" {
				brewCount++
			}
		}
	}
	caskCount := 0
	if out, err := exec.Command("brew", "list", "--cask", "-1").Output(); err == nil {
		for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if l != "" {
				caskCount++
			}
		}
	}

	return map[string]any{
		"has_backup":        len(backups) > 0,
		"last_backup_age":   lastAge,
		"hours_since":       hoursSince,
		"dirty_repos":       dirtyCount,
		"unpushed_repos":    unpushedCount,
		"modified_dotfiles": modifiedDotfiles,
		"brew_formulae":     brewCount,
		"brew_casks":        caskCount,
	}, nil
}
