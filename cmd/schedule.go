package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/drive"
	"github.com/harshpatel5940/stash/internal/scheduler"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	schedInterval    string
	schedMinBattery  int
	schedSkipLowPwr  bool
	schedBackground  bool
	schedForce       bool
	schedNoLaunchctl bool
)

var scheduleCmd = &cobra.Command{
	Use:   "schedule",
	Short: "Manage battery-aware scheduled local & cloud backups",
	Long: `Install and manage a lightweight macOS LaunchAgent (com.stash.auto-backup)
that creates incremental encrypted backups on a configurable interval, respects
macOS battery level and Low Power Mode, catches up after sleep, and optionally
auto-syncs backups + passphrase escrow to S3-compatible cloud storage.`,
	RunE: runScheduleStatus,
}

var scheduleInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install and enable the battery-aware scheduled backup LaunchAgent",
	RunE:  runScheduleInstall,
}

var scheduleUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Unload and remove the scheduled backup LaunchAgent",
	RunE:  runScheduleUninstall,
}

var scheduleStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show scheduled backup daemon status, power state, and last run",
	RunE:  runScheduleStatus,
}

var scheduleRunCmd = &cobra.Command{
	Use:   "run",
	Short: "Execute a scheduled backup check (used by LaunchAgent or manually)",
	RunE:  runScheduleRun,
}

func init() {
	rootCmd.AddCommand(scheduleCmd)
	scheduleCmd.AddCommand(scheduleInstallCmd)
	scheduleCmd.AddCommand(scheduleUninstallCmd)
	scheduleCmd.AddCommand(scheduleStatusCmd)
	scheduleCmd.AddCommand(scheduleRunCmd)

	scheduleInstallCmd.Flags().StringVar(&schedInterval, "interval", "", "Backup interval (e.g. 1h, 6h, 24h, 1d)")
	scheduleInstallCmd.Flags().IntVar(&schedMinBattery, "min-battery", -1, "Minimum battery percent on battery power (default 30)")
	scheduleInstallCmd.Flags().BoolVar(&schedSkipLowPwr, "skip-low-power", true, "Defer scheduled runs when Low Power Mode is active on battery")
	scheduleInstallCmd.Flags().BoolVar(&schedNoLaunchctl, "no-load", false, "Write plist without loading via launchctl")

	scheduleRunCmd.Flags().BoolVar(&schedBackground, "background", false, "Internal flag used by the LaunchAgent")
	scheduleRunCmd.Flags().BoolVar(&schedForce, "force", false, "Run immediately even if interval has not elapsed")
}

func runScheduleInstall(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	sc := cfg.GetSchedule()
	sc.Enabled = true
	if schedInterval != "" {
		if _, err := scheduler.ParseInterval(schedInterval); err != nil {
			return err
		}
		sc.Interval = schedInterval
	}
	if schedMinBattery >= 0 {
		sc.MinBatteryPercent = schedMinBattery
	}
	if cmd.Flags().Changed("skip-low-power") {
		sc.SkipOnLowPower = schedSkipLowPwr
	}
	cfg.Schedule = sc

	cfgPath, err := config.ConfigPath()
	if err != nil {
		return err
	}
	if err := cfg.Save(cfgPath); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	exe, _ := os.Executable()
	if exe == "" {
		exe = "stash"
	} else {
		exe = drive.StableBinary(exe)
	}
	if err := scheduler.InstallLaunchAgent(exe, "", !schedNoLaunchctl); err != nil {
		return err
	}
	plistPath, _ := scheduler.LaunchAgentPath()
	ui.PrintSuccess("Installed battery-aware scheduled backup daemon: %s", plistPath)
	ui.PrintDim("  Interval: %s  |  Min Battery: %d%%  |  Skip Low Power: %v",
		sc.Interval, sc.MinBatteryPercent, sc.SkipOnLowPower)
	return nil
}

func runScheduleUninstall(cmd *cobra.Command, args []string) error {
	if err := scheduler.UninstallLaunchAgent(""); err != nil {
		return err
	}
	if cfg, err := config.Load(); err == nil {
		sc := cfg.GetSchedule()
		sc.Enabled = false
		cfg.Schedule = sc
		if cfgPath, err := config.ConfigPath(); err == nil {
			_ = cfg.Save(cfgPath)
		}
	}
	ui.PrintSuccess("Uninstalled scheduled backup daemon")
	return nil
}

func runScheduleStatus(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	sc := cfg.GetSchedule()
	st, _ := scheduler.LoadState("")
	power := scheduler.CurrentPowerStatus()
	installed := scheduler.IsInstalled("")

	ui.PrintHeader("Stash Scheduled Auto-Backup")
	if installed {
		plistPath, _ := scheduler.LaunchAgentPath()
		ui.PrintSuccess("Daemon: Active (%s)", plistPath)
	} else {
		ui.PrintWarning("Daemon: Not Installed (run 'stash schedule install' to enable)")
	}
	fmt.Printf("  Interval          : %s\n", sc.Interval)
	fmt.Printf("  Min Battery       : %d%% (skip Low Power Mode: %v)\n", sc.MinBatteryPercent, sc.SkipOnLowPower)
	fmt.Printf("  Vault Git WIP     : %v\n", sc.VaultWIP)
	fmt.Printf("  Auto Cloud Sync   : %v\n", sc.AutoCloudSync && cfg.Cloud != nil && cfg.Cloud.Enabled)
	if power.Known {
		source := "Battery"
		if power.OnAC {
			source = "AC Power"
		}
		fmt.Printf("  Power Now         : %s (%d%%, Low Power Mode: %v)\n", source, power.BatteryPercent, power.LowPowerMode)
	}
	if !st.LastSuccess.IsZero() {
		fmt.Printf("  Last Success      : %s\n", st.LastSuccess.Format("2006-01-02 15:04"))
	} else {
		fmt.Println("  Last Success      : never")
	}
	if !st.LastCloudSync.IsZero() {
		fmt.Printf("  Last Cloud Sync   : %s\n", st.LastCloudSync.Format("2006-01-02 15:04"))
	}
	if st.DeferredReason != "" {
		ui.PrintDim("  Last Note         : %s", st.DeferredReason)
	}
	if st.LastError != "" {
		ui.PrintWarning("  Last Error        : %s", st.LastError)
	}
	return nil
}

func runScheduleRun(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()
	sc := cfg.GetSchedule()
	st, _ := scheduler.LoadState("")
	now := time.Now()

	if !schedForce {
		power := scheduler.CurrentPowerStatus()
		shouldRun, reason := scheduler.ShouldRun(sc, st, now, power)
		if !shouldRun {
			debuglog.Debugf("schedule", "skipping scheduled run: %s", reason)
			if schedBackground {
				st.LastAttempt = now
				if reason != "" && reason[:minInt(8, len(reason))] == "deferred" {
					st.DeferredReason = reason
					_ = scheduler.SaveState("", st)
				}
				return nil
			}
			ui.PrintInfo("Scheduled backup skipped: %s (pass --force to run now)", reason)
			return nil
		}
	}

	release, acquired, err := scheduler.AcquireLock("")
	if err != nil {
		return fmt.Errorf("failed acquiring backup lock: %w", err)
	}
	if !acquired {
		debuglog.Infof("schedule", "another stash backup is already running; skipping")
		if !schedBackground {
			ui.PrintInfo("Another Stash backup is already in progress.")
		}
		return nil
	}
	defer release()

	st.LastAttempt = now
	st.DeferredReason = ""
	st.LastError = ""

	prevIncr := backupIncremental
	prevVault := backupVaultWIP
	latestBackup, _, _ := findLatestBackupInfo(cfg.BackupDir)
	if latestBackup != "" {
		backupIncremental = true
	}
	backupVaultWIP = sc.VaultWIP
	runErr := runBackup(cmd, nil)
	backupIncremental = prevIncr
	backupVaultWIP = prevVault

	if runErr != nil {
		st.LastError = runErr.Error()
		_ = scheduler.SaveState("", st)
		if schedBackground {
			drive.Notify("Stash Auto-Backup Failed", runErr.Error())
		}
		return runErr
	}

	st.LastSuccess = time.Now()
	if sc.AutoCloudSync && cfg.Cloud != nil && cfg.Cloud.Enabled {
		// Note: runBackup already auto-syncs when cfg.Cloud.AutoSync is true;
		// if schedule.AutoCloudSync is set without cloud.AutoSync, upload latest now.
		if !cfg.Cloud.AutoSync {
			if latest, _, _ := findLatestBackupInfo(cfg.BackupDir); latest != "" {
				if err := syncBackupAndEscrow(cfg, filepath.Join(cfg.BackupDir, latest)); err != nil {
					st.LastError = "cloud sync: " + err.Error()
					debuglog.Warnf("schedule", "cloud sync failed: %v", err)
					if schedBackground {
						drive.Notify("Stash Cloud Sync Failed", err.Error())
					}
				} else {
					st.LastCloudSync = time.Now()
				}
			}
		} else {
			st.LastCloudSync = time.Now()
		}
	}
	_ = scheduler.SaveState("", st)
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
