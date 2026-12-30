package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/phoenix"
)

// handleTouchIDSudo enables macOS Touch ID for sudo via /etc/pam.d/sudo_local
// using macOS's native administrator authorization dialog.
func (s *Server) handleTouchIDSudo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if runtime.GOOS != "darwin" {
		writeJSONError(w, http.StatusBadRequest, "Touch ID for sudo is only available on macOS")
		return
	}
	enabled, tplExists := phoenix.TouchIDSudoStatus()
	if enabled {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "already_enabled": true})
		return
	}
	if !tplExists {
		writeJSONError(w, http.StatusBadRequest, "/etc/pam.d/sudo_local.template not found on this macOS version")
		return
	}

	// Hardcoded command with zero user input interpolated.
	appleScript := `do shell script "sed -e 's/^#auth/auth/' /etc/pam.d/sudo_local.template > /etc/pam.d/sudo_local && chmod 444 /etc/pam.d/sudo_local" with administrator privileges`
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-e", appleScript).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "-128") || strings.Contains(strings.ToLower(msg), "user canceled") {
			writeJSONError(w, http.StatusBadRequest, "administrator prompt cancelled")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "failed enabling Touch ID sudo: "+msg)
		return
	}
	s.cache.Invalidate("finish")
	nowEnabled, _ := phoenix.TouchIDSudoStatus()
	writeJSON(w, http.StatusOK, map[string]any{"enabled": nowEnabled})
}

// handleThinAPFS runs `tmutil thinlocalsnapshots` via macOS native admin authorization
// to reclaim invisible System Data space without copy-pasting terminal commands.
func (s *Server) handleThinAPFS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if runtime.GOOS != "darwin" {
		writeJSONError(w, http.StatusBadRequest, "APFS snapshot thinning is only available on macOS")
		return
	}

	appleScript := `do shell script "/usr/bin/tmutil thinlocalsnapshots / 20000000000 4" with administrator privileges`
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "osascript", "-e", appleScript).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "-128") || strings.Contains(strings.ToLower(msg), "user canceled") {
			writeJSONError(w, http.StatusBadRequest, "administrator prompt cancelled")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "APFS thin failed: "+msg)
		return
	}
	s.cache.Invalidate("bloat", "overview")
	writeJSON(w, http.StatusOK, map[string]any{
		"thinned": true,
		"output":  strings.TrimSpace(string(out)),
	})
}

// handleConfigScope gets or updates visual backup scope settings in ~/.stash.yaml.
func (s *Server) handleConfigScope(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.Method == http.MethodGet {
		keep := cfg.GetBackupKeepCount()
		autoClean := true
		if cfg.Backup != nil {
			autoClean = cfg.Backup.AutoCleanup
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"keep_count":          keep,
			"auto_cleanup":        autoClean,
			"macos_defaults":      cfg.IsMacOSDefaultsEnabled(),
			"dev_configs":         cfg.IsDevConfigsEnabled(),
			"browsers":            cfg.IsBrowsersEnabled(),
			"secret_dirs":         cfg.GetSecretDirs(),
			"git_search_dirs":     cfg.GetGitSearchDirs(),
			"additional_dotfiles": cfg.AdditionalDotfiles,
		})
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}
	var req struct {
		KeepCount          int      `json:"keep_count"`
		AutoCleanup        bool     `json:"auto_cleanup"`
		MacOSDefaults      bool     `json:"macos_defaults"`
		DevConfigs         bool     `json:"dev_configs"`
		Browsers           bool     `json:"browsers"`
		SecretDirs         []string `json:"secret_dirs"`
		GitSearchDirs      []string `json:"git_search_dirs"`
		AdditionalDotfiles []string `json:"additional_dotfiles"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.KeepCount < 1 {
		req.KeepCount = 5
	}
	if cfg.Backup == nil {
		cfg.Backup = &config.BackupConfig{}
	}
	cfg.Backup.KeepCount = req.KeepCount
	cfg.Backup.AutoCleanup = req.AutoCleanup

	if cfg.MacOSDefaults == nil {
		cfg.MacOSDefaults = &config.MacOSDefaultsConfig{Domains: config.DefaultConfig().GetMacOSDefaultsDomains()}
	}
	cfg.MacOSDefaults.Enabled = req.MacOSDefaults

	if cfg.DevConfigs == nil {
		cfg.DevConfigs = &config.DevConfigsConfig{}
	}
	cfg.DevConfigs.Enabled = req.DevConfigs

	if cfg.Browsers == nil {
		cfg.Browsers = &config.BrowsersConfig{}
	}
	cfg.Browsers.Enabled = req.Browsers

	if len(req.SecretDirs) > 0 {
		cfg.Secrets = &config.SecretsConfig{Directories: trimNonEmpty(req.SecretDirs)}
	}
	if len(req.GitSearchDirs) > 0 {
		if cfg.Git == nil {
			cfg.Git = config.DefaultConfig().Git
		}
		cfg.Git.SearchDirs = trimNonEmpty(req.GitSearchDirs)
	}
	cfg.AdditionalDotfiles = trimNonEmpty(req.AdditionalDotfiles)

	cfgPath, err := config.ConfigPath()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := cfg.Save(cfgPath); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.cache.Invalidate("overview", "git")
	writeJSON(w, http.StatusOK, map[string]any{"saved": true})
}

func trimNonEmpty(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Cached GitHub release update check (6h TTL, silent offline fallback).
var updateCache struct {
	mu        sync.Mutex
	checkedAt time.Time
	latestTag string
	url       string
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	current := strings.TrimPrefix(strings.TrimSpace(s.opts.Version), "v")
	if current == "" {
		current = "0.0.0"
	}

	updateCache.mu.Lock()
	stale := time.Since(updateCache.checkedAt) > 6*time.Hour || updateCache.latestTag == ""
	cachedTag := updateCache.latestTag
	cachedURL := updateCache.url
	updateCache.mu.Unlock()

	if stale {
		tag, releaseURL, err := fetchLatestGitHubRelease(r.Context())
		if err == nil && tag != "" {
			updateCache.mu.Lock()
			updateCache.checkedAt = time.Now()
			updateCache.latestTag = tag
			updateCache.url = releaseURL
			updateCache.mu.Unlock()
			cachedTag = tag
			cachedURL = releaseURL
		}
	}

	latest := strings.TrimPrefix(cachedTag, "v")
	avail := latest != "" && isNewerSemver(latest, current)
	writeJSON(w, http.StatusOK, map[string]any{
		"current_version":  current,
		"latest_version":   latest,
		"update_available": avail,
		"release_url":      cachedURL,
	})
}

func fetchLatestGitHubRelease(ctx context.Context) (string, string, error) {
	c, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, http.MethodGet, "https://api.github.com/repos/HarshPatel5940/stash/releases/latest", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "stash-app")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("status %d", resp.StatusCode)
	}
	var payload struct {
		TagName string `json:"tag_name"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", "", err
	}
	return payload.TagName, payload.HTMLURL, nil
}

// isNewerSemver returns true when candidate > current (e.g. "2.3.0" > "2.2.0").
func isNewerSemver(candidate, current string) bool {
	parse := func(v string) [3]int {
		v = strings.TrimPrefix(strings.TrimSpace(v), "v")
		if idx := strings.IndexAny(v, "-+"); idx != -1 {
			v = v[:idx]
		}
		parts := strings.Split(v, ".")
		var out [3]int
		for i := 0; i < 3 && i < len(parts); i++ {
			out[i], _ = strconv.Atoi(parts[i])
		}
		return out
	}
	a, b := parse(candidate), parse(current)
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}
