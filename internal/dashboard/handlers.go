package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/harshpatel5940/stash/internal/appstate"
	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/drive"
	"github.com/harshpatel5940/stash/internal/gittracker"
	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/harshpatel5940/stash/internal/phoenix"
	"github.com/harshpatel5940/stash/internal/preflight"
	"github.com/harshpatel5940/stash/internal/qrcode"
	"github.com/harshpatel5940/stash/internal/scheduler"
)

const (
	ttlFast   = 20 * time.Second
	ttlMedium = 45 * time.Second
	ttlSlow   = 90 * time.Second
)

// startBackgroundWarmer pre-populates all expensive dashboard caches in parallel
// on startup and keeps them warm periodically in the background so switching tabs
// never triggers synchronous CLI/filesystem scans.
func (s *Server) startBackgroundWarmer(ctx context.Context) {
	// Initial parallel warm on startup
	s.warmAllAsync()

	go func() {
		fastTicker := time.NewTicker(25 * time.Second)
		slowTicker := time.NewTicker(75 * time.Second)
		defer fastTicker.Stop()
		defer slowTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-fastTicker.C:
				s.cache.WarmAsync("backups", s.computeBackups)
				s.cache.WarmAsync("drives", s.computeDrives)
				s.cache.WarmAsync("key", s.computeKey)
				s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })
			case <-slowTicker.C:
				s.cache.WarmAsync("git", s.computeGit)
				s.cache.WarmAsync("bloat", s.computeBloat)
				s.cache.WarmAsync("finish", s.computeFinish)
			}
		}
	}()
}

func (s *Server) warmAllAsync() {
	s.cache.WarmAsync("backups", s.computeBackups)
	s.cache.WarmAsync("drives", s.computeDrives)
	s.cache.WarmAsync("key", s.computeKey)
	s.cache.WarmAsync("git", func() (any, error) {
		val, err := s.computeGit()
		// Once git is warm, refresh overview so its git counts are fresh too.
		s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })
		return val, err
	})
	s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })
	s.cache.WarmAsync("bloat", s.computeBloat)
	s.cache.WarmAsync("finish", s.computeFinish)
}

func (s *Server) warmAfterJob() {
	s.cache.WarmAsync("backups", s.computeBackups)
	s.cache.WarmAsync("drives", s.computeDrives)
	s.cache.WarmAsync("key", s.computeKey)
	s.cache.WarmAsync("git", func() (any, error) {
		val, err := s.computeGit()
		s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })
		return val, err
	})
}

func isForceRefresh(r *http.Request) bool {
	v := r.URL.Query().Get("refresh")
	return v == "1" || strings.EqualFold(v, "true")
}

func writeCachedJSON(w http.ResponseWriter, val any, cachedAt time.Time, refreshing bool) {
	if !cachedAt.IsZero() {
		w.Header().Set("X-Stash-Cached-At", cachedAt.Format(time.RFC3339))
	}
	if refreshing {
		w.Header().Set("X-Stash-Refreshing", "true")
	}
	writeJSON(w, http.StatusOK, val)
}

type backupEntry struct {
	Index     int       `json:"index"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	ModTime   time.Time `json:"mod_time"`
	Age       string    `json:"age"`
	Encrypted bool      `json:"encrypted"`
}

func listBackupEntries(backupDir string) []backupEntry {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return nil
	}
	var list []backupEntry
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, "backup-") || (!strings.HasSuffix(name, ".tar.gz.age") && !strings.HasSuffix(name, ".tar.gz")) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, backupEntry{
			Name:      name,
			Path:      filepath.Join(backupDir, name),
			Size:      info.Size(),
			ModTime:   info.ModTime(),
			Age:       humanAge(time.Since(info.ModTime())),
			Encrypted: strings.HasSuffix(name, ".age"),
		})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ModTime.After(list[j].ModTime)
	})
	for i := range list {
		list[i].Index = i + 1
	}
	return list
}

func humanAge(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

type gitScanSummary struct {
	Total     int       `json:"total"`
	Attention int       `json:"attention"`
	Repos     []repoDTO `json:"repos"`
}

type repoDTO struct {
	Path             string   `json:"path"`
	ShortPath        string   `json:"short_path"`
	RemoteURL        string   `json:"remote_url"`
	Branch           string   `json:"branch"`
	Dirty            bool     `json:"dirty"`
	UnpushedCount    int      `json:"unpushed_count"`
	StashCount       int      `json:"stash_count"`
	LocalOnly        bool     `json:"local_only"`
	UnpushedBranches []string `json:"unpushed_branches,omitempty"`
	HasUpstream      bool     `json:"has_upstream"`
	NeedsAttention   bool     `json:"needs_attention"`
	Summary          string   `json:"summary"`
}

func (s *Server) computeOverview(forceGit bool) (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	cfg.ExpandPaths()
	homeDir, _ := os.UserHomeDir()
	hostname, _ := os.Hostname()

	var diskTotal, diskUsed, diskFree uint64
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil {
		bsize := uint64(st.Bsize)
		diskTotal = st.Blocks * bsize
		diskFree = st.Bavail * bsize
		if diskTotal >= diskFree {
			diskUsed = diskTotal - diskFree
		}
	}

	backups := listBackupEntries(cfg.BackupDir)
	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	hasKey := enc.KeyExists()
	escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
	_, escrowErr := os.Stat(escrowPath)
	hasEscrow := escrowErr == nil

	mountedDrives := drive.FindMountedDrives(cfg.Drives, "")
	hasOffDevice := (cfg.Cloud != nil && cfg.Cloud.Enabled) || len(cfg.Drives) > 0

	// Reuse cached git scan instead of re-scanning git repos on every overview load!
	gitTotal, gitAttention := 0, 0
	if rawGit, _, _, err := s.cache.GetOrCompute("git", ttlMedium, forceGit, s.computeGit); err == nil {
		if gs, ok := rawGit.(*gitScanSummary); ok && gs != nil {
			gitTotal = gs.Total
			gitAttention = gs.Attention
		}
	}

	score := 0
	var blockers []map[string]string
	if hasKey {
		score += 15
	} else {
		blockers = append(blockers, map[string]string{"text": "Encryption key missing", "action": "init", "label": "Initialize Stash"})
	}
	if hasEscrow {
		score += 15
	} else {
		blockers = append(blockers, map[string]string{"text": "No passphrase escrow (stash-key.age)", "action": "tab:key", "label": "Create Escrow"})
	}
	if len(backups) > 0 {
		if time.Since(backups[0].ModTime) < 24*time.Hour {
			score += 35
		} else {
			score += 15
			blockers = append(blockers, map[string]string{"text": fmt.Sprintf("Latest backup is %s", backups[0].Age), "action": "backup", "label": "Backup Now"})
		}
	} else {
		blockers = append(blockers, map[string]string{"text": "No backups created yet", "action": "backup", "label": "Create First Backup"})
	}
	if gitAttention == 0 {
		score += 20
	} else {
		blockers = append(blockers, map[string]string{"text": fmt.Sprintf("%d git repo(s) have uncommitted, stashed, or unpushed work", gitAttention), "action": "tab:git", "label": "Review Git"})
	}
	if hasOffDevice {
		score += 15
	} else {
		blockers = append(blockers, map[string]string{"text": "No external drive or cloud sync configured", "action": "tab:drives", "label": "Add Drive"})
	}

	var latest *backupEntry
	if len(backups) > 0 {
		latest = &backups[0]
	}

	driveDaemonInstalled := false
	if plistPath, err := drive.LaunchAgentPath(); err == nil {
		if _, err := os.Stat(plistPath); err == nil {
			driveDaemonInstalled = true
		}
	}
	sc := cfg.GetSchedule()
	cloudBucket := ""
	cloudPreset := ""
	cloudAutoSync := false
	if cfg.Cloud != nil {
		cloudBucket = cfg.Cloud.Bucket
		cloudPreset = cfg.Cloud.Preset
		cloudAutoSync = cfg.Cloud.AutoSync
	}

	return map[string]any{
		"version":                   s.opts.Version,
		"hostname":                  hostname,
		"home_dir":                  homeDir,
		"backup_dir":                cfg.BackupDir,
		"readiness_score":           score,
		"blockers":                  blockers,
		"disk_total_bytes":          diskTotal,
		"disk_used_bytes":           diskUsed,
		"disk_free_bytes":           diskFree,
		"has_key":                   hasKey,
		"has_escrow":                hasEscrow,
		"backup_count":              len(backups),
		"latest_backup":             latest,
		"git_total":                 gitTotal,
		"git_attention":             gitAttention,
		"drives_registered":         len(cfg.Drives),
		"drives_mounted":            len(mountedDrives),
		"drive_daemon_installed":    driveDaemonInstalled,
		"cloud_enabled":             cfg.Cloud != nil && cfg.Cloud.Enabled,
		"cloud_bucket":              cloudBucket,
		"cloud_preset":              cloudPreset,
		"cloud_auto_sync":           cloudAutoSync,
		"schedule_daemon_installed": scheduler.IsInstalled(""),
		"schedule_interval":         sc.Interval,
		"power":                     scheduler.CurrentPowerStatus(),
		"needs_onboarding":          appstate.NeedsOnboarding(homeDir),
	}, nil
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	force := isForceRefresh(r)
	val, ts, ref, err := s.cache.GetOrCompute("overview", ttlFast, force, func() (any, error) {
		return s.computeOverview(force)
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) computeBackups() (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	cfg.ExpandPaths()
	return map[string]any{
		"backup_dir": cfg.BackupDir,
		"backups":    listBackupEntries(cfg.BackupDir),
	}, nil
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("backups", ttlFast, isForceRefresh(r), s.computeBackups)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) computeBloat() (any, error) {
	homeDir, _ := os.UserHomeDir()
	bloat := preflight.AnalyzeBloat(homeDir)
	orphanRoots := []string{
		filepath.Join(homeDir, "Desktop"),
		filepath.Join(homeDir, "Downloads"),
		filepath.Join(homeDir, "Documents"),
	}
	orphans, orphanBytes := preflight.ScanOrphans(orphanRoots, 4)

	return map[string]any{
		"bloat":        bloat,
		"orphans":      orphans,
		"orphan_bytes": orphanBytes,
	}, nil
}

func (s *Server) handleBloat(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("bloat", ttlSlow, isForceRefresh(r), s.computeBloat)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) handleVaultOrphans(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Destination string   `json:"destination"`
		Categories  []string `json:"categories"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	dest := strings.TrimSpace(req.Destination)
	if dest == "" {
		writeJSONError(w, http.StatusBadRequest, "destination path is required")
		return
	}
	homeDir, _ := os.UserHomeDir()
	if strings.HasPrefix(dest, "~") {
		dest = filepath.Join(homeDir, dest[1:])
	}
	orphanRoots := []string{
		filepath.Join(homeDir, "Desktop"),
		filepath.Join(homeDir, "Downloads"),
		filepath.Join(homeDir, "Documents"),
	}
	orphans, _ := preflight.ScanOrphans(orphanRoots, 4)
	copied, total, err := preflight.VaultOrphans(orphans, req.Categories, homeDir, dest)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	debuglog.Infof("dashboard", "vaulted %d orphan files (%d bytes) to %s", copied, total, dest)
	writeJSON(w, http.StatusOK, map[string]any{
		"copied_files": copied,
		"copied_bytes": total,
		"destination":  dest,
	})
}

func (s *Server) computeGit() (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	cfg.ExpandPaths()
	homeDir, _ := os.UserHomeDir()

	gt := gittracker.NewGitTrackerWithConfig("", cfg.GetGitMaxDepth(), cfg.GetGitSkipDirs())
	_ = gt.ScanDirectories(cfg.GetGitSearchDirs())
	repos := gt.GetRepos()

	out := make([]repoDTO, 0, len(repos))
	attentionCount := 0
	for _, repo := range repos {
		short := repo.Path
		if strings.HasPrefix(short, homeDir) {
			short = "~" + short[len(homeDir):]
		}
		na := repo.NeedsAttention()
		if na {
			attentionCount++
		}
		out = append(out, repoDTO{
			Path:             repo.Path,
			ShortPath:        short,
			RemoteURL:        repo.RemoteURL,
			Branch:           repo.Branch,
			Dirty:            repo.Dirty,
			UnpushedCount:    repo.UnpushedCount,
			StashCount:       repo.StashCount,
			LocalOnly:        repo.LocalOnly,
			UnpushedBranches: repo.UnpushedBranches,
			HasUpstream:      repo.HasUpstream,
			NeedsAttention:   na,
			Summary:          repo.GetStatusSummary(),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NeedsAttention != out[j].NeedsAttention {
			return out[i].NeedsAttention
		}
		return out[i].ShortPath < out[j].ShortPath
	})

	return &gitScanSummary{
		Total:     len(out),
		Attention: attentionCount,
		Repos:     out,
	}, nil
}

func (s *Server) handleGit(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("git", ttlMedium, isForceRefresh(r), s.computeGit)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) computeDrives() (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}

	mounted := drive.FindMountedDrives(cfg.Drives, "")
	mountedByUUID := map[string]drive.MountedDrive{}
	for _, m := range mounted {
		mountedByUUID[strings.ToLower(m.Config.UUID)] = m
	}

	type driveDTO struct {
		Name       string `json:"name"`
		UUID       string `json:"uuid"`
		MountPath  string `json:"mount_path"`
		Subdir     string `json:"subdir"`
		Mounted    bool   `json:"mounted"`
		FreeBytes  uint64 `json:"free_bytes"`
		TotalBytes uint64 `json:"total_bytes"`
		AutoSync   bool   `json:"auto_sync"`
		RescueKit  bool   `json:"rescue_kit"`
		LastSync   string `json:"last_sync"`
	}

	regList := make([]driveDTO, 0, len(cfg.Drives))
	regPaths := map[string]bool{}
	for _, d := range cfg.Drives {
		item := driveDTO{
			Name:      d.Name,
			UUID:      d.UUID,
			MountPath: d.MountPath,
			Subdir:    d.Subdir,
			AutoSync:  d.AutoSync,
			RescueKit: d.RescueKit,
			LastSync:  d.LastSync,
		}
		if m, ok := mountedByUUID[strings.ToLower(d.UUID)]; ok {
			item.Mounted = true
			item.MountPath = m.MountPath
			item.FreeBytes = m.FreeBytes
			item.TotalBytes = m.TotalBytes
			regPaths[m.MountPath] = true
		}
		regList = append(regList, item)
	}

	type volCandidate struct {
		Name      string `json:"name"`
		MountPath string `json:"mount_path"`
		FreeBytes uint64 `json:"free_bytes"`
	}
	var available []volCandidate
	if entries, err := os.ReadDir("/Volumes"); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") || e.Name() == "Macintosh HD" || e.Name() == "Recovery" {
				continue
			}
			full := filepath.Join("/Volumes", e.Name())
			if regPaths[full] {
				continue
			}
			if target, err := os.Readlink(full); err == nil && target == "/" {
				continue
			}
			info, err := os.Stat(full)
			if err != nil || !info.IsDir() {
				continue
			}
			var freeB uint64
			var st syscall.Statfs_t
			if syscall.Statfs(full, &st) == nil {
				freeB = st.Bavail * uint64(st.Bsize)
			}
			available = append(available, volCandidate{Name: e.Name(), MountPath: full, FreeBytes: freeB})
		}
	}

	plistPath, _ := drive.LaunchAgentPath()
	_, plistErr := os.Stat(plistPath)

	return map[string]any{
		"drives":            regList,
		"available_volumes": available,
		"daemon_installed":  plistErr == nil,
		"daemon_plist_path": plistPath,
	}, nil
}

func (s *Server) handleDrives(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("drives", ttlFast, isForceRefresh(r), s.computeDrives)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) handleDriveRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		MountPath string `json:"mount_path"`
		AutoSync  bool   `json:"auto_sync"`
		RescueKit bool   `json:"rescue_kit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if strings.TrimSpace(req.MountPath) == "" {
		writeJSONError(w, http.StatusBadRequest, "mount_path required")
		return
	}

	info, err := drive.IdentifyDrive(req.MountPath)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	entry := config.DriveConfig{
		Name:       info.Name,
		UUID:       info.UUID,
		MountPath:  info.MountPath,
		Subdir:     drive.DefaultSubdir,
		AutoSync:   req.AutoSync,
		RescueKit:  req.RescueKit,
		AutoVerify: true,
	}

	updated := false
	for i, existing := range cfg.Drives {
		if strings.EqualFold(existing.UUID, entry.UUID) || strings.EqualFold(existing.Name, entry.Name) {
			cfg.Drives[i] = entry
			updated = true
			break
		}
	}
	if !updated {
		cfg.Drives = append(cfg.Drives, entry)
	}
	cfgPath, err := config.ConfigPath()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := cfg.Save(cfgPath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	daemonMsg := ""
	if entry.AutoSync {
		if err := drive.InstallLaunchAgent(s.opts.StashBin, "", true); err != nil {
			daemonMsg = err.Error()
		}
	}

	s.cache.Invalidate("drives", "overview")
	s.cache.WarmAsync("drives", s.computeDrives)
	s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })

	writeJSON(w, http.StatusOK, map[string]any{
		"drive":          entry,
		"daemon_warning": daemonMsg,
	})
}

func (s *Server) handleDriveUnregister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Target string `json:"target"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.Target) == "" {
		writeJSONError(w, http.StatusBadRequest, "target required")
		return
	}
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var remaining []config.DriveConfig
	for _, d := range cfg.Drives {
		if strings.EqualFold(d.Name, req.Target) || strings.EqualFold(d.UUID, req.Target) || d.MountPath == req.Target {
			continue
		}
		remaining = append(remaining, d)
	}
	cfg.Drives = remaining
	cfgPath, err := config.ConfigPath()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := cfg.Save(cfgPath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(cfg.Drives) == 0 {
		_ = drive.UninstallLaunchAgent("")
	}

	s.cache.Invalidate("drives", "overview")
	s.cache.WarmAsync("drives", s.computeDrives)
	s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })

	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) computeKey() (any, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	cfg.ExpandPaths()

	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	exists := enc.KeyExists()
	pub := ""
	if exists {
		pub, _ = enc.PublicKey()
	}
	escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
	_, escrowErr := os.Stat(escrowPath)

	return map[string]any{
		"key_path":         cfg.EncryptionKey,
		"exists":           exists,
		"public_key":       pub,
		"extra_recipients": cfg.GetExtraRecipients(),
		"escrow_exists":    escrowErr == nil,
		"escrow_path":      escrowPath,
	}, nil
}

func (s *Server) handleKey(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("key", ttlFast, isForceRefresh(r), s.computeKey)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) handleKeyQR(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.ExpandPaths()
	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	if !enc.KeyExists() {
		writeJSONError(w, http.StatusNotFound, "encryption key not found")
		return
	}

	isSecret := r.URL.Query().Get("secret") == "1"
	var payload string
	if isSecret {
		payload, err = enc.RawSecretKey()
	} else {
		payload, err = enc.PublicKey()
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	qr, err := qrcode.Encode([]byte(payload))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"svg":       renderQRSVG(qr),
		"is_secret": isSecret,
		"label":     payload,
	})
}

func renderQRSVG(q *qrcode.QR) string {
	const quiet = 2
	total := q.Size + quiet*2
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, total, total)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#0b0f19" d="`)
	for y := 0; y < q.Size; y++ {
		for x := 0; x < q.Size; x++ {
			if q.Modules[y][x] {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}

func (s *Server) handleKeyEscrow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Passphrase string `json:"passphrase"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(strings.TrimSpace(req.Passphrase)) < 6 {
		writeJSONError(w, http.StatusBadRequest, "passphrase must be at least 6 characters")
		return
	}
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg.ExpandPaths()
	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	outPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
	if err := enc.EscrowKey(req.Passphrase, outPath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.cache.Invalidate("key", "overview")
	s.cache.WarmAsync("key", s.computeKey)
	s.cache.WarmAsync("overview", func() (any, error) { return s.computeOverview(false) })

	debuglog.Infof("dashboard", "created passphrase escrow at %s", outPath)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"escrow_path": outPath,
	})
}

func (s *Server) computeFinish() (any, error) {
	installed := map[string]string{}
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	for _, d := range dirs {
		if entries, err := os.ReadDir(d); err == nil {
			for _, e := range entries {
				if strings.HasSuffix(e.Name(), ".app") {
					name := strings.TrimSuffix(e.Name(), ".app")
					installed[strings.ToLower(name)] = name
				}
			}
		}
	}
	matchApps := func(candidates ...string) []string {
		var found []string
		for _, c := range candidates {
			if actual, ok := installed[strings.ToLower(c)]; ok {
				found = append(found, actual)
			}
		}
		return found
	}

	tidEnabled, _ := phoenix.TouchIDSudoStatus()
	gitName, _ := exec.Command("git", "config", "--global", "user.name").Output()
	gitEmail, _ := exec.Command("git", "config", "--global", "user.email").Output()
	gitOK := strings.TrimSpace(string(gitName)) != "" && strings.TrimSpace(string(gitEmail)) != ""

	sshLoaded := false
	if out, err := exec.Command("ssh-add", "-l").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
		sshLoaded = true
	}

	editorCLIs := []string{}
	for _, bin := range []string{"code", "cursor", "zed"} {
		if _, err := exec.LookPath(bin); err == nil {
			editorCLIs = append(editorCLIs, bin)
		}
	}

	items := []map[string]any{
		{
			"title":       "Full Disk Access",
			"description": "Allows terminals, launchers, and Stash to back up ~/Library & Safari data.",
			"deep_link":   "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles",
			"apps":        matchApps("Ghostty", "iTerm", "Warp", "Raycast", "Alfred 5", "Alacritty", "Kitty", "WezTerm"),
			"done":        false,
		},
		{
			"title":       "Accessibility Permissions",
			"description": "Required for window managers, launchers, and keyboard remappers.",
			"deep_link":   "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
			"apps":        matchApps("Raycast", "AeroSpace", "Rectangle", "BetterTouchTool", "Magnet", "AltTab", "Ice", "Karabiner-Elements"),
			"done":        false,
		},
		{
			"title":       "Screen & Audio Recording",
			"description": "Required for screen-sharing, screenshots, and menu bar managers.",
			"deep_link":   "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
			"apps":        matchApps("Slack", "zoom.us", "Discord", "Loom", "OBS", "CleanShot X", "Shottr", "Ice", "Raycast"),
			"done":        false,
		},
		{
			"title":       "Input Monitoring",
			"description": "Required for global hotkeys and keyboard/mouse tools.",
			"deep_link":   "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
			"apps":        matchApps("Karabiner-Elements", "BetterTouchTool", "LinearMouse", "Raycast"),
			"done":        false,
		},
		{
			"title":       "Login Items & Extensions",
			"description": "Re-enable apps that should launch automatically at login.",
			"deep_link":   "x-apple.systempreferences:com.apple.LoginItems-Settings.extension",
			"apps":        matchApps("Raycast", "AeroSpace", "Rectangle", "OrbStack", "Docker", "1Password", "Tailscale", "Ice"),
			"done":        false,
		},
		{
			"title":       "Touch ID for sudo",
			"description": "Use your fingerprint for sudo in Terminal (persists across macOS updates).",
			"done":        tidEnabled,
			"hint":        `sudo sh -c 'sed "s/^#auth/auth/" /etc/pam.d/sudo_local.template > /etc/pam.d/sudo_local'`,
		},
		{
			"title":       "SSH Keys in Apple Keychain",
			"description": "Verifies restored SSH keys are loaded in ssh-agent.",
			"done":        sshLoaded,
			"hint":        "ssh-add --apple-use-keychain ~/.ssh/id_ed25519",
		},
		{
			"title":       "Git Global Identity",
			"description": fmt.Sprintf("user.name=%q  user.email=%q", strings.TrimSpace(string(gitName)), strings.TrimSpace(string(gitEmail))),
			"done":        gitOK,
			"hint":        "git config --global user.name 'Your Name' && git config --global user.email 'you@example.com'",
		},
		{
			"title":       "Editor Shell CLIs",
			"description": fmt.Sprintf("Found in PATH: %s", strings.Join(editorCLIs, ", ")),
			"done":        len(editorCLIs) > 0,
			"hint":        "Cmd+Shift+P in VS Code/Cursor -> Shell Command: Install command in PATH",
		},
	}

	return map[string]any{
		"is_macos": runtime.GOOS == "darwin",
		"items":    items,
	}, nil
}

func (s *Server) handleFinish(w http.ResponseWriter, r *http.Request) {
	val, ts, ref, err := s.cache.GetOrCompute("finish", ttlSlow, isForceRefresh(r), s.computeFinish)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeCachedJSON(w, val, ts, ref)
}

func (s *Server) handleFinishOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		DeepLink string `json:"deep_link"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if !strings.HasPrefix(req.DeepLink, "x-apple.systempreferences:") {
		writeJSONError(w, http.StatusBadRequest, "only macOS System Settings deep-links are allowed")
		return
	}
	if runtime.GOOS != "darwin" {
		writeJSONError(w, http.StatusBadRequest, "System Settings deep-links are only supported on macOS")
		return
	}
	if err := exec.Command("open", req.DeepLink).Run(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	dir, _ := debuglog.DefaultLogDir()
	logs, err := debuglog.ListLogs(dir)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"dir":  dir,
		"logs": logs,
	})
}

func (s *Server) handleLogView(w http.ResponseWriter, r *http.Request) {
	name := filepath.Base(strings.TrimSpace(r.URL.Query().Get("name")))
	if name == "" || name == "." || name == "/" || !strings.HasSuffix(name, ".log") {
		writeJSONError(w, http.StatusBadRequest, "invalid log filename")
		return
	}
	dir, err := debuglog.DefaultLogDir()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "log file not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":    name,
		"content": string(raw),
	})
}

func (s *Server) handleLogsClean(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	logs, err := debuglog.ListLogs("")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	removed := 0
	for _, l := range logs {
		if os.Remove(l.Path) == nil {
			removed++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

func (s *Server) handleRunJob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Action        string `json:"action"`
		Backup        string `json:"backup"`
		Message       string `json:"message"`
		VaultWIP      bool   `json:"vault_wip"`
		Incremental   bool   `json:"incremental"`
		SkipBrowsers  bool   `json:"skip_browsers"`
		DryRun        bool   `json:"dry_run"`
		Phase         string `json:"phase"`
		PruneUnused   bool   `json:"prune_unused"`
		Passphrase    string `json:"passphrase"`
		GitAuth       string `json:"git_auth"`
		AdminPassword string `json:"admin_password"`
		Drive         string `json:"drive"`
		BackupFirst   bool   `json:"backup_first"`
		Verify        bool   `json:"verify"`
		Debug         bool   `json:"debug"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	if isFlagLike(req.Backup) || isFlagLike(req.Drive) || isFlagLike(req.Phase) || isFlagLike(req.GitAuth) {
		writeJSONError(w, http.StatusBadRequest, "invalid backup, drive, phase or git_auth value")
		return
	}

	var args []string
	var env []string
	var title string
	var askSess *packager.AskpassSession

	switch req.Action {
	case "init":
		title = "Initialize Stash"
		args = []string{"init", "--skip-deps"}
	case "init-deps":
		title = "Install Minimal Helpers (Homebrew, mas, dockutil, terminal-notifier)"
		args = []string{"init"}
	case "cloud-sync":
		title = "Sync Backups to Cloud"
		args = []string{"sync", "up", "--verbose"}
	case "backup":
		title = "Create Backup"
		args = []string{"backup", "-v"}
		if strings.TrimSpace(req.Message) != "" {
			args = append(args, "-m", strings.TrimSpace(req.Message))
		}
		if req.VaultWIP {
			args = append(args, "--vault-wip")
		}
		if req.Incremental {
			args = append(args, "--incremental")
		}
		if req.SkipBrowsers {
			args = append(args, "--skip-browsers")
		}
		if req.DryRun {
			args = append(args, "--dry-run")
		}
	case "verify":
		target := strings.TrimSpace(req.Backup)
		if target == "" {
			target = "1"
		}
		title = "Verify Backup " + target
		args = []string{"verify", target}
		if req.Passphrase != "" {
			env = append(env, passphraseEnv+"="+req.Passphrase)
		}
	case "preflight":
		title = "Pre-Nuke Flight Check"
		args = []string{"preflight"}
	case "drive-sync":
		title = "Sync External Drive(s)"
		args = []string{"drive", "sync"}
		if strings.TrimSpace(req.Drive) != "" {
			args = append(args, "--drive", strings.TrimSpace(req.Drive))
		}
		if req.BackupFirst {
			args = append(args, "--backup-first")
		}
		if req.Verify {
			args = append(args, "--verify")
		}
	case "phoenix":
		target := strings.TrimSpace(req.Backup)
		if target == "" {
			target = "1"
		}
		title = "Phoenix Restore (" + target + ")"
		args = []string{"phoenix", target, "--no-tui", "-v"}
		if req.DryRun {
			title = "Phoenix Dry-Run (" + target + ")"
			args = append(args, "--dry-run")
		}
		if req.Phase != "" && req.Phase != "all" {
			args = append(args, "--phase", req.Phase)
		}
		if req.PruneUnused {
			args = append(args, "--prune-unused")
		}
		if strings.TrimSpace(req.GitAuth) != "" {
			args = append(args, "--git-auth", strings.TrimSpace(req.GitAuth))
		}
		if req.Passphrase != "" {
			env = append(env, passphraseEnv+"="+req.Passphrase)
		}
		if req.AdminPassword != "" && !req.DryRun {
			if sess, err := packager.NewAskpassSession([]byte(req.AdminPassword), s.opts.StashBin); err == nil {
				askSess = sess
				env = append(env, sess.Env()...)
			}
		}
	default:
		writeJSONError(w, http.StatusBadRequest, "unsupported action: "+req.Action)
		return
	}

	if req.Debug || s.opts.DebugMode {
		args = append(args, "--debug")
	}

	job, err := s.startJob(title, args, env...)
	if err != nil {
		if askSess != nil {
			_ = askSess.Close()
		}
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if askSess != nil {
		go func(sess *packager.AskpassSession, done <-chan struct{}) {
			<-done
			_ = sess.Close()
		}(askSess, job.Done())
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID,
		"title":  job.Title,
	})
}

// isFlagLike reports values that would be parsed as CLI flags when passed
// as positional arguments to the stash subprocess.
func isFlagLike(v string) bool {
	return strings.HasPrefix(strings.TrimSpace(v), "-")
}
