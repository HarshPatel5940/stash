package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/cloud"
	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/keychain"
	"github.com/harshpatel5940/stash/internal/metadata"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	syncBucket        string
	syncRegion        string
	syncEndpoint      string
	syncPrefix        string
	syncPreset        string
	syncAccessKey     string
	syncSecretKey     string
	syncAutoSync      bool
	syncKeepCount     int
	syncMachinePrefix bool
	syncVerbose       bool
)

var syncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Sync backups with cloud storage",
	Long: `Synchronize backups with S3-compatible cloud storage.

Supports AWS S3, Cloudflare R2, Backblaze B2, DigitalOcean Spaces, and MinIO.
Credentials can be stored securely in the macOS Keychain via 'stash sync setup'.`,
}

var syncUpCmd = &cobra.Command{
	Use:   "up [backup-file]",
	Short: "Upload backup(s) to cloud",
	Long: `Upload one or all local backups to cloud storage.

Examples:
  stash sync up                    # Upload all
  stash sync up backup.tar.gz.age  # Upload specific`,
	RunE: runSyncUp,
}

var syncDownCmd = &cobra.Command{
	Use:   "down <backup-name>",
	Short: "Download backup from cloud",
	Args:  cobra.ExactArgs(1),
	RunE:  runSyncDown,
}

var syncListCmd = &cobra.Command{
	Use:   "list",
	Short: "List backups in cloud storage",
	RunE:  runSyncList,
}

var syncTestCmd = &cobra.Command{
	Use:   "test",
	Short: "Test connectivity and bucket permissions for configured cloud storage",
	RunE:  runSyncTest,
}

var syncSetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Configure S3-compatible cloud destination and store credentials in macOS Keychain",
	RunE:  runSyncSetup,
}

func init() {
	rootCmd.AddCommand(syncCmd)
	syncCmd.AddCommand(syncUpCmd)
	syncCmd.AddCommand(syncDownCmd)
	syncCmd.AddCommand(syncListCmd)
	syncCmd.AddCommand(syncTestCmd)
	syncCmd.AddCommand(syncSetupCmd)

	syncCmd.PersistentFlags().StringVar(&syncBucket, "bucket", "", "S3 bucket name")
	syncCmd.PersistentFlags().StringVar(&syncRegion, "region", "", "AWS/S3 region")
	syncCmd.PersistentFlags().StringVar(&syncEndpoint, "endpoint", "", "Custom S3 endpoint")
	syncCmd.PersistentFlags().StringVar(&syncPrefix, "prefix", "", "Path prefix in bucket")
	syncCmd.PersistentFlags().BoolVarP(&syncVerbose, "verbose", "v", false, "Show detailed output")

	syncSetupCmd.Flags().StringVar(&syncPreset, "preset", "r2", "Provider preset: r2, b2, aws, spaces, custom")
	syncSetupCmd.Flags().StringVar(&syncAccessKey, "access-key", "", "Access Key ID (stored in macOS Keychain)")
	syncSetupCmd.Flags().StringVar(&syncSecretKey, "secret-key", "", "Secret Access Key (stored in macOS Keychain)")
	syncSetupCmd.Flags().BoolVar(&syncAutoSync, "auto-sync", true, "Automatically upload after every backup")
	syncSetupCmd.Flags().IntVar(&syncKeepCount, "keep", 10, "Number of remote backups to retain (0 = unlimited)")
	syncSetupCmd.Flags().BoolVar(&syncMachinePrefix, "machine-prefix", true, "Prefix bucket paths with this Mac's hostname")
}

// buildCloudProvider constructs a cloud.Provider from config, Keychain credentials,
// and optional CLI overrides.
func buildCloudProvider(cfg *config.Config, overrides cloud.Config) (cloud.Provider, error) {
	cloudCfg := cloud.Config{Provider: "s3"}
	account := keychain.DefaultAccount
	machinePrefix := false

	if cfg != nil && cfg.Cloud != nil {
		if cfg.Cloud.Provider != "" {
			cloudCfg.Provider = cfg.Cloud.Provider
		}
		cloudCfg.Preset = cfg.Cloud.Preset
		cloudCfg.Bucket = cfg.Cloud.Bucket
		cloudCfg.Region = cfg.Cloud.Region
		cloudCfg.Endpoint = cfg.Cloud.Endpoint
		cloudCfg.BasePrefix = cfg.Cloud.Prefix
		cloudCfg.Prefix = cfg.Cloud.Prefix
		machinePrefix = cfg.Cloud.MachinePrefix
		if cfg.Cloud.KeychainAccount != "" {
			account = cfg.Cloud.KeychainAccount
		}
	}

	if overrides.Preset != "" {
		cloudCfg.Preset = overrides.Preset
	}
	if overrides.Bucket != "" {
		cloudCfg.Bucket = overrides.Bucket
	}
	if overrides.Region != "" {
		cloudCfg.Region = overrides.Region
	}
	if overrides.Endpoint != "" {
		cloudCfg.Endpoint = overrides.Endpoint
	}
	if overrides.Prefix != "" {
		cloudCfg.BasePrefix = overrides.Prefix
		cloudCfg.Prefix = overrides.Prefix
	}
	if cloudCfg.Preset == "icloud" || cloudCfg.Preset == "folder" || cloudCfg.Provider == "folder" {
		cloudCfg.Provider = "folder"
		if cloudCfg.Bucket == "" {
			cloudCfg.Bucket = cloud.DefaultICloudDir()
		}
		if cloudCfg.Region == "" {
			cloudCfg.Region = "local"
		}
	}
	if cloudCfg.Region == "" && cloudCfg.Preset != "" {
		cloudCfg.Region = cloud.LookupPreset(cloudCfg.Preset).DefaultRegion
	}
	if cloudCfg.Bucket == "" {
		return nil, fmt.Errorf("bucket not configured (use 'stash sync setup' or --bucket)")
	}
	if cloudCfg.Provider != "folder" && cloudCfg.Region == "" {
		return nil, fmt.Errorf("region not configured (use 'stash sync setup' or --region)")
	}
	cloudCfg.Prefix = cloud.BuildMachinePrefix(cloudCfg.Prefix, machinePrefix, "")

	if creds, err := keychain.LoadCloudCredentials(nil, account); err == nil && creds != nil {
		cloudCfg.AccessKeyID = creds.AccessKeyID
		cloudCfg.SecretAccessKey = creds.SecretAccessKey
	}

	return cloud.NewProvider(cloudCfg)
}

func getCloudProvider() (cloud.Provider, *config.Config, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to load config: %w", err)
	}
	cfg.ExpandPaths()

	provider, err := buildCloudProvider(cfg, cloud.Config{
		Bucket:   syncBucket,
		Region:   syncRegion,
		Endpoint: syncEndpoint,
		Prefix:   syncPrefix,
	})
	if err != nil {
		return nil, nil, err
	}
	return provider, cfg, nil
}

// syncBackupAndEscrow uploads a backup file (and stash-key.age escrow if present)
// and applies remote retention pruning when configured.
func syncBackupAndEscrow(cfg *config.Config, backupPath string) error {
	provider, err := buildCloudProvider(cfg, cloud.Config{})
	if err != nil {
		return err
	}
	if err := provider.Upload(backupPath, filepath.Base(backupPath)); err != nil {
		return err
	}
	if cfg.Cloud != nil && cfg.Cloud.SyncEscrow {
		escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
		if _, err := os.Stat(escrowPath); err == nil {
			_ = provider.Upload(escrowPath, crypto.DefaultEscrowFilename)
		}
	}
	if cfg.Cloud != nil && cfg.Cloud.KeepCount > 0 {
		_, _ = provider.Prune(cfg.Cloud.KeepCount)
	}
	return nil
}

func runSyncSetup(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	preset := cloud.LookupPreset(syncPreset)
	providerType := "s3"
	bucket := strings.TrimSpace(syncBucket)
	if preset.ID == "icloud" {
		providerType = "folder"
		if bucket == "" {
			bucket = cloud.DefaultICloudDir()
		}
	}
	if bucket == "" {
		return fmt.Errorf("--bucket is required (or use --preset icloud for zero-config iCloud Drive)")
	}
	region := strings.TrimSpace(syncRegion)
	if region == "" {
		region = preset.DefaultRegion
	}
	endpoint := strings.TrimSpace(syncEndpoint)
	if preset.EndpointRequired && endpoint == "" {
		return fmt.Errorf("--endpoint is required for %s (example: %s)", preset.Name, preset.EndpointPlaceholder)
	}

	account := keychain.DefaultAccount
	if providerType != "folder" && (syncAccessKey != "" || syncSecretKey != "") {
		if err := keychain.SaveCloudCredentials(nil, account, keychain.CloudCredentials{
			AccessKeyID:     strings.TrimSpace(syncAccessKey),
			SecretAccessKey: strings.TrimSpace(syncSecretKey),
		}); err != nil {
			return fmt.Errorf("failed storing credentials in macOS Keychain: %w", err)
		}
		ui.PrintSuccess("Stored cloud credentials securely in macOS Keychain (never written to ~/.stash.yaml)")
	}

	cfg.Cloud = &config.CloudConfig{
		Enabled:         true,
		Provider:        providerType,
		Preset:          preset.ID,
		Bucket:          bucket,
		Region:          region,
		Endpoint:        endpoint,
		Prefix:          strings.TrimSpace(syncPrefix),
		AutoSync:        syncAutoSync,
		KeepCount:       syncKeepCount,
		SyncEscrow:      true,
		MachinePrefix:   syncMachinePrefix,
		KeychainAccount: account,
	}

	cfgPath, err := config.ConfigPath()
	if err != nil {
		return err
	}
	if err := cfg.Save(cfgPath); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	ui.PrintSuccess("Configured cloud destination: %s (bucket=%s, region=%s, auto-sync=%v)",
		preset.Name, bucket, region, syncAutoSync)
	ui.PrintDim("  Verify connection: stash sync test")
	return nil
}

func runSyncTest(cmd *cobra.Command, args []string) error {
	provider, _, err := getCloudProvider()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	spinner := ui.NewSpinner(fmt.Sprintf("Testing connection to %s", provider.GetName()))
	spinner.Start()
	if err := provider.TestConnection(ctx); err != nil {
		spinner.Fail()
		return err
	}
	spinner.Stop()
	ui.PrintSuccess("Connected to %s successfully", provider.GetName())
	return nil
}

func runSyncUp(cmd *cobra.Command, args []string) error {
	ui.Verbose = syncVerbose

	provider, cfg, err := getCloudProvider()
	if err != nil {
		return err
	}

	if len(args) > 0 {
		backupFile := args[0]
		if !filepath.IsAbs(backupFile) {
			backupFile = filepath.Join(cfg.BackupDir, backupFile)
		}

		if _, err := os.Stat(backupFile); err != nil {
			return fmt.Errorf("backup not found: %s", backupFile)
		}

		return uploadBackup(provider, backupFile)
	}

	entries, err := os.ReadDir(cfg.BackupDir)
	if err != nil {
		return fmt.Errorf("failed to read backup dir: %w", err)
	}

	var backups []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".tar.gz.age") || strings.HasSuffix(name, ".tar.gz") {
			backups = append(backups, filepath.Join(cfg.BackupDir, name))
		}
	}

	if len(backups) == 0 {
		ui.PrintInfo("No backups to upload")
		return nil
	}

	uploaded := 0
	skipped := 0
	for _, backup := range backups {
		name := filepath.Base(backup)
		exists, err := provider.Exists(name)
		if err != nil {
			ui.PrintVerbose("Error checking %s: %v", name, err)
			continue
		}

		if exists {
			ui.PrintVerbose("Skipped %s (exists)", name)
			skipped++
			continue
		}

		if err := uploadBackup(provider, backup); err != nil {
			ui.PrintError("Failed: %s - %v", name, err)
		} else {
			uploaded++
		}
	}

	// Also sync passphrase escrow if present
	if cfg.Cloud == nil || cfg.Cloud.SyncEscrow {
		escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
		if _, err := os.Stat(escrowPath); err == nil {
			if err := provider.Upload(escrowPath, crypto.DefaultEscrowFilename); err == nil {
				ui.PrintDim("  Synced passphrase escrow (%s)", crypto.DefaultEscrowFilename)
			}
		}
	}

	if cfg.Cloud != nil && cfg.Cloud.KeepCount > 0 {
		if pruned, err := provider.Prune(cfg.Cloud.KeepCount); err == nil && len(pruned) > 0 {
			ui.PrintDim("  Pruned %d old remote backup(s)", len(pruned))
		}
	}

	ui.PrintSuccess("Uploaded %d, skipped %d", uploaded, skipped)
	return nil
}

func uploadBackup(provider cloud.Provider, backupPath string) error {
	name := filepath.Base(backupPath)
	info, _ := os.Stat(backupPath)

	spinner := ui.NewSpinner(fmt.Sprintf("Uploading %s (%s)", name, metadata.FormatSize(info.Size())))
	spinner.Start()

	if err := provider.Upload(backupPath, name); err != nil {
		spinner.Fail()
		return err
	}

	spinner.Stop()
	return nil
}

func runSyncDown(cmd *cobra.Command, args []string) error {
	ui.Verbose = syncVerbose

	provider, cfg, err := getCloudProvider()
	if err != nil {
		return err
	}

	backupName := args[0]

	exists, err := provider.Exists(backupName)
	if err != nil {
		return fmt.Errorf("failed to check cloud: %w", err)
	}
	if !exists {
		return fmt.Errorf("not found in cloud: %s", backupName)
	}

	localPath := filepath.Join(cfg.BackupDir, backupName)

	if _, err := os.Stat(localPath); err == nil {
		ui.PrintWarning("Already exists locally: %s", localPath)
		return nil
	}

	spinner := ui.NewSpinner(fmt.Sprintf("Downloading %s", backupName))
	spinner.Start()

	if err := provider.Download(backupName, localPath); err != nil {
		spinner.Fail()
		return fmt.Errorf("download failed: %w", err)
	}

	spinner.Stop()
	ui.PrintDim("  Saved: %s", localPath)
	return nil
}

func runSyncList(cmd *cobra.Command, args []string) error {
	ui.Verbose = syncVerbose

	provider, _, err := getCloudProvider()
	if err != nil {
		return err
	}

	entries, err := provider.List("")
	if err != nil {
		return fmt.Errorf("failed to list: %w", err)
	}

	if len(entries) == 0 {
		ui.PrintInfo("No backups in cloud")
		ui.PrintDim("  Upload: stash sync up")
		return nil
	}

	sort.Slice(entries, func(i, j int) bool {
		return entries[i].LastModified.After(entries[j].LastModified)
	})

	headers := []string{"NAME", "SIZE", "DATE"}
	var rows [][]string
	for _, entry := range entries {
		name := entry.Name
		if len(name) > 35 {
			name = name[:32] + "..."
		}
		rows = append(rows, []string{
			name,
			metadata.FormatSize(entry.Size),
			entry.LastModified.Format("2006-01-02 15:04"),
		})
	}

	ui.PrintTable(headers, rows)
	fmt.Println()
	ui.PrintDim("%d backup(s) in %s", len(entries), provider.GetName())

	return nil
}
