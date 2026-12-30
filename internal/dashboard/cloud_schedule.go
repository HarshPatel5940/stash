package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/appstate"
	"github.com/harshpatel5940/stash/internal/cloud"
	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/drive"
	"github.com/harshpatel5940/stash/internal/keychain"
	"github.com/harshpatel5940/stash/internal/scheduler"
)

func (s *Server) keychainStore() keychain.Store {
	if s.opts.KeychainStore != nil {
		return s.opts.KeychainStore
	}
	return keychain.DefaultStore()
}

func (s *Server) handleDriveDaemon(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Action string `json:"action"` // "install" or "uninstall"
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "install":
		exe := s.opts.StashBin
		if exe == "" {
			exe, _ = os.Executable()
		}
		exe = drive.StableBinary(exe)
		if err := drive.InstallLaunchAgent(exe, "", !s.opts.SkipLaunchctl); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.cache.Invalidate("drives", "overview")
		plistPath, _ := drive.LaunchAgentPath()
		writeJSON(w, http.StatusOK, map[string]any{
			"daemon_installed": true,
			"plist_path":       plistPath,
		})
	case "uninstall":
		if err := drive.UninstallLaunchAgent(""); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.cache.Invalidate("drives", "overview")
		writeJSON(w, http.StatusOK, map[string]any{
			"daemon_installed": false,
		})
	default:
		writeJSONError(w, http.StatusBadRequest, "action must be 'install' or 'uninstall'")
	}
}

func (s *Server) handleCloud(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.Method == http.MethodGet {
		cc := cfg.Cloud
		if cc == nil {
			cc = &config.CloudConfig{
				Provider:      "s3",
				Preset:        "r2",
				Region:        "auto",
				KeepCount:     10,
				SyncEscrow:    true,
				MachinePrefix: true,
			}
		}
		account := cc.KeychainAccount
		if account == "" {
			account = keychain.DefaultAccount
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"cloud":               cc,
			"has_credentials":     keychain.HasCloudCredentials(s.keychainStore(), account),
			"presets":             cloud.Presets(),
			"effective_prefix":    cloud.BuildMachinePrefix(cc.Prefix, cc.MachinePrefix, ""),
			"icloud_available":    cloud.IsICloudAvailable(),
			"icloud_default_path": cloud.DefaultICloudDir(),
		})
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}
	var req struct {
		Enabled         bool   `json:"enabled"`
		Preset          string `json:"preset"`
		Bucket          string `json:"bucket"`
		Region          string `json:"region"`
		Endpoint        string `json:"endpoint"`
		Prefix          string `json:"prefix"`
		AutoSync        bool   `json:"auto_sync"`
		KeepCount       int    `json:"keep_count"`
		SyncEscrow      bool   `json:"sync_escrow"`
		MachinePrefix   bool   `json:"machine_prefix"`
		AccessKeyID     string `json:"access_key_id"`
		SecretAccessKey string `json:"secret_access_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	preset := cloud.LookupPreset(req.Preset)
	providerType := "s3"
	bucket := strings.TrimSpace(req.Bucket)
	if preset.ID == "icloud" {
		providerType = "folder"
		if bucket == "" {
			bucket = cloud.DefaultICloudDir()
		}
	}
	region := strings.TrimSpace(req.Region)
	if region == "" {
		region = preset.DefaultRegion
	}
	account := keychain.DefaultAccount
	if cfg.Cloud != nil && cfg.Cloud.KeychainAccount != "" {
		account = cfg.Cloud.KeychainAccount
	}
	if providerType != "folder" && (strings.TrimSpace(req.AccessKeyID) != "" || strings.TrimSpace(req.SecretAccessKey) != "") {
		if err := keychain.SaveCloudCredentials(s.keychainStore(), account, keychain.CloudCredentials{
			AccessKeyID:     strings.TrimSpace(req.AccessKeyID),
			SecretAccessKey: strings.TrimSpace(req.SecretAccessKey),
		}); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	cfg.Cloud = &config.CloudConfig{
		Enabled:         req.Enabled,
		Provider:        providerType,
		Preset:          preset.ID,
		Bucket:          bucket,
		Region:          region,
		Endpoint:        strings.TrimSpace(req.Endpoint),
		Prefix:          strings.TrimSpace(req.Prefix),
		AutoSync:        req.AutoSync,
		KeepCount:       req.KeepCount,
		SyncEscrow:      req.SyncEscrow,
		MachinePrefix:   req.MachinePrefix,
		KeychainAccount: account,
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
	s.cache.Invalidate("overview")
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":           true,
		"cloud":           cfg.Cloud,
		"has_credentials": keychain.HasCloudCredentials(s.keychainStore(), account),
	})
}

func (s *Server) handleCloudTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	provider, cfg, err := s.buildCloudProviderForDashboard("")
	if err == http.ErrNoLocation {
		writeJSONError(w, http.StatusBadRequest, "cloud destination is not configured yet")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := provider.TestConnection(ctx); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"provider": provider.GetName(),
		"bucket":   cfg.Cloud.Bucket,
	})
}

func (s *Server) handleCloudSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	job, err := s.startJob("Sync backups to cloud", []string{"sync", "up", "--verbose"})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id": job.ID,
		"title":  job.Title,
	})
}

func (s *Server) handleSchedule(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.Load()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.Method == http.MethodGet {
		sc := cfg.GetSchedule()
		st, _ := scheduler.LoadState("")
		writeJSON(w, http.StatusOK, map[string]any{
			"schedule":         sc,
			"daemon_installed": scheduler.IsInstalled(""),
			"state":            st,
			"power":            scheduler.CurrentPowerStatus(),
		})
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}
	var req struct {
		Enabled           bool   `json:"enabled"`
		Interval          string `json:"interval"`
		MinBatteryPercent int    `json:"min_battery_percent"`
		SkipOnLowPower    bool   `json:"skip_on_low_power"`
		VaultWIP          bool   `json:"vault_wip"`
		AutoCloudSync     bool   `json:"auto_cloud_sync"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Interval != "" {
		if _, err := scheduler.ParseInterval(req.Interval); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		req.Interval = "6h"
	}
	if req.MinBatteryPercent <= 0 {
		req.MinBatteryPercent = 30
	}
	cfg.Schedule = &config.ScheduleConfig{
		Enabled:           req.Enabled,
		Interval:          req.Interval,
		MinBatteryPercent: req.MinBatteryPercent,
		SkipOnLowPower:    req.SkipOnLowPower,
		VaultWIP:          req.VaultWIP,
		AutoCloudSync:     req.AutoCloudSync,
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

	if req.Enabled {
		exe := s.opts.StashBin
		if exe == "" {
			exe, _ = os.Executable()
		}
		exe = drive.StableBinary(exe)
		if err := scheduler.InstallLaunchAgent(exe, "", !s.opts.SkipLaunchctl); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else {
		if err := scheduler.UninstallLaunchAgent(""); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}

	s.cache.Invalidate("overview")
	writeJSON(w, http.StatusOK, map[string]any{
		"schedule":         cfg.Schedule,
		"daemon_installed": scheduler.IsInstalled(""),
	})
}

func (s *Server) buildCloudProviderForDashboard(machineOverride string) (cloud.Provider, *config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	cfg.ExpandPaths()
	if cfg.Cloud == nil {
		return nil, cfg, http.ErrNoLocation
	}
	providerType := cfg.Cloud.Provider
	if providerType == "" {
		providerType = "s3"
	}
	if cfg.Cloud.Preset == "icloud" || cfg.Cloud.Preset == "folder" {
		providerType = "folder"
	}
	bucket := strings.TrimSpace(cfg.Cloud.Bucket)
	if providerType == "folder" && bucket == "" {
		bucket = cloud.DefaultICloudDir()
	}
	if bucket == "" {
		return nil, cfg, http.ErrNoLocation
	}
	account := cfg.Cloud.KeychainAccount
	if account == "" {
		account = keychain.DefaultAccount
	}
	effPrefix := cloud.BuildMachinePrefix(cfg.Cloud.Prefix, cfg.Cloud.MachinePrefix, "")
	if m := strings.Trim(strings.TrimSpace(machineOverride), "/"); m != "" && !strings.Contains(m, "..") {
		base := strings.Trim(strings.TrimSpace(cfg.Cloud.Prefix), "/")
		if base != "" {
			effPrefix = base + "/" + m
		} else {
			effPrefix = m
		}
	}
	cc := cloud.Config{
		Provider:   providerType,
		Preset:     cfg.Cloud.Preset,
		Bucket:     bucket,
		Region:     cfg.Cloud.Region,
		Endpoint:   cfg.Cloud.Endpoint,
		BasePrefix: cfg.Cloud.Prefix,
		Prefix:     effPrefix,
	}
	if providerType != "folder" {
		if creds, err := keychain.LoadCloudCredentials(s.keychainStore(), account); err == nil && creds != nil {
			cc.AccessKeyID = creds.AccessKeyID
			cc.SecretAccessKey = creds.SecretAccessKey
		}
	}
	p, err := cloud.NewProvider(cc)
	return p, cfg, err
}

func (s *Server) handleCloudMachines(w http.ResponseWriter, r *http.Request) {
	provider, _, err := s.buildCloudProviderForDashboard("")
	if err == http.ErrNoLocation {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "machines": []string{}})
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var machines []string
	if ml, ok := provider.(cloud.MachineLister); ok {
		machines, _ = ml.ListMachines(r.Context())
	}
	current := cloud.BuildMachinePrefix("", true, "")
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"current":    current,
		"machines":   machines,
	})
}

func (s *Server) handleCloudBackups(w http.ResponseWriter, r *http.Request) {
	machine := strings.TrimSpace(r.URL.Query().Get("machine"))
	provider, cfg, err := s.buildCloudProviderForDashboard(machine)
	if err == http.ErrNoLocation {
		writeJSON(w, http.StatusOK, map[string]any{"configured": false, "backups": []cloud.BackupEntry{}})
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	list, err := provider.List("")
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	sort.Slice(list, func(i, j int) bool { return list[i].LastModified.After(list[j].LastModified) })
	hasEscrow, _ := provider.Exists(crypto.DefaultEscrowFilename)
	var machines []string
	if ml, ok := provider.(cloud.MachineLister); ok {
		machines, _ = ml.ListMachines(r.Context())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"configured": true,
		"provider":   provider.GetName(),
		"bucket":     cfg.Cloud.Bucket,
		"machine":    machine,
		"machines":   machines,
		"has_escrow": hasEscrow,
		"backups":    list,
	})
}

func (s *Server) handleCloudPull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Name    string `json:"name"`
		Machine string `json:"machine"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	name := filepath.Base(strings.TrimSpace(req.Name))
	if name == "" || name == "." || name == ".." {
		writeJSONError(w, http.StatusBadRequest, "valid backup name required")
		return
	}
	provider, cfg, err := s.buildCloudProviderForDashboard(req.Machine)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "cloud storage not configured: "+err.Error())
		return
	}
	dst := filepath.Join(cfg.BackupDir, name)
	if err := provider.Download(name, dst); err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	escrowPulled := false
	if ok, _ := provider.Exists(crypto.DefaultEscrowFilename); ok {
		escrowDst := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
		if err := provider.Download(crypto.DefaultEscrowFilename, escrowDst); err == nil {
			escrowPulled = true
		}
	}
	s.cache.Invalidate("backups", "overview", "key")
	writeJSON(w, http.StatusOK, map[string]any{
		"downloaded":    true,
		"name":          name,
		"path":          dst,
		"escrow_pulled": escrowPulled,
	})
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	cliBin := s.opts.StashBin
	if cliBin == "" {
		cliBin = appstate.ResolveStashCLI()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"in_app_mode":      s.opts.InAppMode,
		"needs_onboarding": appstate.NeedsOnboarding(""),
		"launch_at_login":  appstate.IsLaunchAtLoginEnabled(""),
		"cli_path":         cliBin,
		"power":            scheduler.CurrentPowerStatus(),
	})
}

func (s *Server) handleSystemInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	cfgPath, keyPath, createdKey, err := appstate.EnsureConfigAndKey("")
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.cache.Invalidate("overview", "key")
	writeJSON(w, http.StatusOK, map[string]any{
		"config_path": cfgPath,
		"key_path":    keyPath,
		"created_key": createdKey,
	})
}

func (s *Server) handleSystemLoginItem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := appstate.SetLaunchAtLogin("", "", req.Enabled, !s.opts.SkipLaunchctl); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"launch_at_login": appstate.IsLaunchAtLoginEnabled(""),
	})
}

func (s *Server) handleSystemInstallCLI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	src := s.opts.StashBin
	if src == "" {
		src = appstate.ResolveStashCLI()
	}
	dst, err := appstate.InstallCLISymlink(src)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"installed_path": dst,
	})
}
