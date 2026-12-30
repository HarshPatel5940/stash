package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/drive"
	"github.com/harshpatel5940/stash/internal/preflight"
	"github.com/harshpatel5940/stash/internal/scheduler"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	driveSubdir      string
	driveNoAuto      bool
	driveNoRescue    bool
	driveNoAgent     bool
	driveSyncTarget  string
	driveOnMount     bool
	driveBackupFirst bool
	driveVerify      bool
)

var driveCmd = &cobra.Command{
	Use:   "drive",
	Short: "Manage auto-syncing external backup & rescue drives",
	Long: `Register external SSDs/USB drives so macOS automatically syncs your
encrypted Stash backups and a self-bootstrapping Rescue Kit whenever the drive
is plugged in (powered by a lightweight macOS StartOnMount LaunchAgent).`,
	RunE: runDriveStatus,
}

var driveRegisterCmd = &cobra.Command{
	Use:   "register <mount-path>",
	Short: "Register an external drive for auto-sync + Rescue Kit",
	Args:  cobra.ExactArgs(1),
	RunE:  runDriveRegister,
}

var driveUnregisterCmd = &cobra.Command{
	Use:   "unregister <name|uuid>",
	Short: "Unregister an external drive",
	Args:  cobra.ExactArgs(1),
	RunE:  runDriveUnregister,
}

var driveSyncCmd = &cobra.Command{
	Use:   "sync",
	Short: "Sync backups & Rescue Kit to mounted registered drive(s)",
	RunE:  runDriveSync,
}

var driveStatusCmd = &cobra.Command{
	Use:     "status",
	Aliases: []string{"list"},
	Short:   "Show registered drives, mount state, and auto-sync daemon status",
	RunE:    runDriveStatus,
}

var driveDaemonCmd = &cobra.Command{
	Use:   "daemon",
	Short: "Install, uninstall, or inspect the StartOnMount auto-sync LaunchAgent",
	RunE:  runDriveDaemonStatus,
}

var driveDaemonInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install and load the StartOnMount LaunchAgent",
	RunE:  runDriveDaemonInstall,
}

var driveDaemonUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Unload and remove the StartOnMount LaunchAgent",
	RunE:  runDriveDaemonUninstall,
}

var driveDaemonStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Check whether the StartOnMount LaunchAgent is installed",
	RunE:  runDriveDaemonStatus,
}

func init() {
	rootCmd.AddCommand(driveCmd)
	driveCmd.AddCommand(driveRegisterCmd)
	driveCmd.AddCommand(driveUnregisterCmd)
	driveCmd.AddCommand(driveSyncCmd)
	driveCmd.AddCommand(driveStatusCmd)
	driveCmd.AddCommand(driveDaemonCmd)
	driveDaemonCmd.AddCommand(driveDaemonInstallCmd)
	driveDaemonCmd.AddCommand(driveDaemonUninstallCmd)
	driveDaemonCmd.AddCommand(driveDaemonStatusCmd)

	driveRegisterCmd.Flags().StringVar(&driveSubdir, "subdir", drive.DefaultSubdir, "Backup subdirectory on the drive")
	driveRegisterCmd.Flags().BoolVar(&driveNoAuto, "no-auto", false, "Disable automatic sync on mount")
	driveRegisterCmd.Flags().BoolVar(&driveNoRescue, "no-rescue", false, "Do not write RESTORE_MY_MAC.command Rescue Kit")
	driveRegisterCmd.Flags().BoolVar(&driveNoAgent, "no-agent", false, "Skip installing the macOS StartOnMount LaunchAgent")

	driveSyncCmd.Flags().StringVar(&driveSyncTarget, "drive", "", "Sync only a specific drive (by name or path)")
	driveSyncCmd.Flags().BoolVar(&driveOnMount, "on-mount", false, "Internal flag used by StartOnMount LaunchAgent")
	driveSyncCmd.Flags().BoolVar(&driveBackupFirst, "backup-first", false, "Create a fresh incremental backup before syncing to drive")
	driveSyncCmd.Flags().BoolVar(&driveVerify, "verify", false, "Verify latest synced archive on the drive after copying")
}

func runDriveRegister(cmd *cobra.Command, args []string) error {
	mountPath := args[0]
	info, err := drive.IdentifyDrive(mountPath)
	if err != nil {
		return err
	}

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	entry := config.DriveConfig{
		Name:       info.Name,
		UUID:       info.UUID,
		MountPath:  info.MountPath,
		Subdir:     driveSubdir,
		AutoSync:   !driveNoAuto,
		RescueKit:  !driveNoRescue,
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
		return err
	}
	if err := cfg.Save(cfgPath); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	debuglog.Infof("drive", "registered drive name=%s uuid=%s path=%s", entry.Name, entry.UUID, entry.MountPath)
	ui.PrintSuccess("Registered drive: %s (%s)", entry.Name, entry.MountPath)
	ui.PrintDim("  UUID: %s  |  Subdir: %s  |  Auto-sync: %v  |  Rescue Kit: %v",
		entry.UUID, entry.Subdir, entry.AutoSync, entry.RescueKit)

	if entry.AutoSync && !driveNoAgent {
		exe, _ := os.Executable()
		if exe == "" {
			exe = "stash"
		} else {
			exe = drive.StableBinary(exe)
		}
		if err := drive.InstallLaunchAgent(exe, "", true); err != nil {
			ui.PrintWarning("Auto-sync LaunchAgent note: %v", err)
		} else {
			plistPath, _ := drive.LaunchAgentPath()
			ui.PrintSuccess("Installed macOS StartOnMount auto-sync LaunchAgent: %s", plistPath)
			ui.PrintDim("  Whenever you plug in %s, Stash will auto-sync & notify you.", entry.Name)
		}
	}

	ui.PrintDim("  Run 'stash drive sync' now to perform your initial sync + write RESTORE_MY_MAC.command.")
	return nil
}

func runDriveUnregister(cmd *cobra.Command, args []string) error {
	target := strings.TrimSpace(args[0])
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	var remaining []config.DriveConfig
	removed := false
	for _, d := range cfg.Drives {
		if strings.EqualFold(d.Name, target) || strings.EqualFold(d.UUID, target) || d.MountPath == target {
			removed = true
			continue
		}
		remaining = append(remaining, d)
	}
	if !removed {
		return fmt.Errorf("no registered drive matching %q", target)
	}

	cfg.Drives = remaining
	cfgPath, err := config.ConfigPath()
	if err != nil {
		return err
	}
	if err := cfg.Save(cfgPath); err != nil {
		return err
	}

	ui.PrintSuccess("Unregistered drive: %s", target)
	if len(cfg.Drives) == 0 {
		_ = drive.UninstallLaunchAgent("")
		ui.PrintDim("  Removed StartOnMount LaunchAgent (no registered drives remain).")
	}
	return nil
}

func runDriveStatus(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if len(cfg.Drives) == 0 {
		ui.PrintInfo("No external drives registered yet")
		ui.PrintDim("  Register an SSD: stash drive register /Volumes/MySSD")
		return nil
	}

	mounted := drive.FindMountedDrives(cfg.Drives, "")
	mountedByUUID := map[string]drive.MountedDrive{}
	for _, m := range mounted {
		mountedByUUID[strings.ToLower(m.Config.UUID)] = m
	}

	ui.PrintHeader("Registered Stash Drives")
	var rows [][]string
	for _, d := range cfg.Drives {
		status := "Disconnected"
		free := "-"
		if m, ok := mountedByUUID[strings.ToLower(d.UUID)]; ok {
			status = "Mounted (" + m.MountPath + ")"
			if m.FreeBytes > 0 {
				free = ui.FormatBytes(int64(m.FreeBytes))
			}
		}
		lastSync := d.LastSync
		if lastSync == "" {
			lastSync = "never"
		}
		rows = append(rows, []string{d.Name, status, free, lastSync, fmt.Sprintf("%v", d.AutoSync)})
	}
	ui.PrintTable([]string{"DRIVE", "STATUS", "FREE", "LAST SYNC", "AUTO-SYNC"}, rows)

	plistPath, _ := drive.LaunchAgentPath()
	if _, err := os.Stat(plistPath); err == nil {
		ui.PrintSuccess("StartOnMount auto-sync daemon installed: %s", plistPath)
	} else {
		ui.PrintDim("  StartOnMount daemon not installed (run 'stash drive register <path>' to enable)")
	}
	return nil
}

func runDriveSync(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	if len(cfg.Drives) == 0 {
		if driveOnMount {
			return nil
		}
		return fmt.Errorf("no drives registered (run 'stash drive register /Volumes/MySSD' first)")
	}

	mounted := drive.FindMountedDrives(cfg.Drives, "")
	if len(mounted) == 0 {
		if driveOnMount {
			debuglog.Debugf("drive", "on-mount trigger: no registered drives currently mounted")
			return nil
		}
		ui.PrintWarning("No registered drives are currently mounted")
		return nil
	}

	// Filter if --drive specified
	var targets []drive.MountedDrive
	for _, m := range mounted {
		if driveOnMount && !m.Config.AutoSync {
			continue
		}
		if driveSyncTarget != "" &&
			!strings.EqualFold(m.Config.Name, driveSyncTarget) &&
			m.MountPath != driveSyncTarget {
			continue
		}
		targets = append(targets, m)
	}
	if len(targets) == 0 {
		if driveOnMount {
			return nil
		}
		return fmt.Errorf("no mounted drive matched %q", driveSyncTarget)
	}

	// On-mount or --backup-first: ensure we have a recent backup before mirroring
	if driveOnMount {
		release, acquired, err := scheduler.AcquireLock("")
		if err == nil {
			if !acquired {
				debuglog.Infof("drive", "another backup is running; skipping on-mount trigger")
				return nil
			}
			defer release()
		}
	}
	latestBackup, _, age := findLatestBackupInfo(cfg.BackupDir)
	shouldBackup := driveBackupFirst || (driveOnMount && (latestBackup == "" || age > 30*time.Minute))
	if shouldBackup {
		debuglog.Infof("drive", "creating fresh backup before drive sync (latest age=%s)", age)
		prevIncr := backupIncremental
		prevVault := backupVaultWIP
		backupVaultWIP = true // drive attached: also vault dirty/unpushed git WIP
		if latestBackup != "" {
			backupIncremental = true
		}
		err := runBackup(cmd, nil)
		backupIncremental = prevIncr
		backupVaultWIP = prevVault
		if err == nil && driveKeepCount(cfg) > 0 {
			// One backup per day: later backups replace earlier ones from today.
			if pruned := drive.PruneBackups(cfg.BackupDir, driveKeepCount(cfg)); len(pruned) > 0 {
				debuglog.Infof("drive", "collapsed %d older local backup(s)", len(pruned))
			}
		}
		if err != nil {
			debuglog.Warnf("drive", "pre-sync backup failed: %v", err)
			ui.PrintWarning("Pre-sync backup failed (will still mirror existing backups): %v", err)
		}
	}

	exePath, _ := os.Executable()
	escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)

	for _, t := range targets {
		debuglog.Infof("drive", "syncing %s -> %s", cfg.BackupDir, t.MountPath)
		rep, err := drive.SyncToDrive(cfg.BackupDir, t, exePath, t.Config.RescueKit, driveKeepCount(cfg))
		if err != nil {
			ui.PrintError("Sync to %s failed: %v", t.Config.Name, err)
			drive.Notify("Stash Sync Failed", fmt.Sprintf("%s: %v", t.Config.Name, err))
			continue
		}

		// Optional archive verification directly on the external drive
		verifiedMsg := ""
		if (driveVerify || (driveOnMount && t.Config.AutoVerify)) && rep.LatestBackupPath != "" {
			if vr, err := preflight.VerifyBackup(rep.LatestBackupPath, cfg.EncryptionKey, "", escrowPath); err == nil && vr.OK() {
				verifiedMsg = " (verified OK)"
			} else {
				verifiedMsg = " (verify warning!)"
			}
		}

		// Record LastSync timestamp
		nowStr := time.Now().Format("2006-01-02 15:04")
		for i := range cfg.Drives {
			if strings.EqualFold(cfg.Drives[i].UUID, t.Config.UUID) {
				cfg.Drives[i].LastSync = nowStr
				cfg.Drives[i].MountPath = t.MountPath
			}
		}

		summary := fmt.Sprintf("Synced %d file(s) (%s) to %s in %s%s",
			len(rep.CopiedFiles),
			ui.FormatBytes(rep.CopiedBytes),
			t.Config.Name,
			rep.Duration.Round(100*time.Millisecond),
			verifiedMsg,
		)
		ui.PrintSuccess("%s", summary)
		if rep.RescueKitUpdated {
			ui.PrintDim("  Rescue Kit ready: %s/RESTORE_MY_MAC.command", t.MountPath)
		}
		if rep.EscrowCopied {
			ui.PrintDim("  Passphrase escrow synced: %s/%s", rep.TargetDir, crypto.DefaultEscrowFilename)
		}

		if len(rep.PrunedFiles) > 0 {
			ui.PrintDim("  Pruned %d old backup(s) from drive", len(rep.PrunedFiles))
		}

		// Mounts fire this agent often; only notify when something changed.
		if !driveOnMount || len(rep.CopiedFiles) > 0 || shouldBackup || strings.Contains(verifiedMsg, "warning") {
			drive.Notify("Stash Sync Complete", summary+" — Safe to nuke anytime.")
		}
	}

	if cfgPath, err := config.ConfigPath(); err == nil {
		_ = cfg.Save(cfgPath)
	}
	return nil
}

// driveKeepCount returns how many backups to retain on the drive (0 = keep all).
func driveKeepCount(cfg *config.Config) int {
	if !cfg.Backup.AutoCleanup || cfg.Backup.KeepCount <= 0 {
		return 0
	}
	if cfg.Backup.KeepCount < 2 {
		return 2
	}
	return cfg.Backup.KeepCount
}

func runDriveDaemonInstall(cmd *cobra.Command, args []string) error {
	exe, _ := os.Executable()
	if exe == "" {
		exe = "stash"
	} else {
		exe = drive.StableBinary(exe)
	}
	if err := drive.InstallLaunchAgent(exe, "", true); err != nil {
		return err
	}
	plistPath, _ := drive.LaunchAgentPath()
	ui.PrintSuccess("Installed StartOnMount auto-sync daemon: %s", plistPath)
	return nil
}

func runDriveDaemonUninstall(cmd *cobra.Command, args []string) error {
	if err := drive.UninstallLaunchAgent(""); err != nil {
		return err
	}
	ui.PrintSuccess("Uninstalled StartOnMount auto-sync daemon")
	return nil
}

func runDriveDaemonStatus(cmd *cobra.Command, args []string) error {
	plistPath, _ := drive.LaunchAgentPath()
	if _, err := os.Stat(plistPath); err == nil {
		ui.PrintSuccess("StartOnMount auto-sync daemon: Active (%s)", plistPath)
	} else {
		ui.PrintWarning("StartOnMount auto-sync daemon: Not Installed (run 'stash drive daemon install')")
	}
	return nil
}
