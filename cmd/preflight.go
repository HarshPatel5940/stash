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
	"github.com/harshpatel5940/stash/internal/gittracker"
	"github.com/harshpatel5940/stash/internal/preflight"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	preflightSkipVerify   bool
	preflightVaultOrphans string
	preflightOrphanCats   []string
	preflightVaultWIPDir  string
)

var preflightCmd = &cobra.Command{
	Use:   "preflight",
	Short: "Pre-nuke flight check & Reset Readiness scorecard",
	Long: `Runs a comprehensive pre-reset audit of your Mac before wiping:
  1. Disk & macOS "System Data" bloat forensics (APFS snapshots, Docker, Xcode, LLMs)
  2. Deep Git safety net (dirty, unpushed, git stashes, local-only repos)
  3. Orphan & unsynced personal file radar (Desktop, Downloads, Documents)
  4. Encryption key, passphrase escrow, and live archive verification
  5. Manual checklist for macOS SIP/Keychain items

Gives you a 0-100 Reset Readiness score so you never forget anything.`,
	RunE: runPreflight,
}

var bloatCmd = &cobra.Command{
	Use:   "bloat",
	Short: "Analyze macOS storage black holes & APFS snapshots (the Mole bridge)",
	Long: `Inspects hidden macOS storage culprits that standard cleaners often miss:
APFS local snapshots, Docker/OrbStack/Colima disk images, Xcode DerivedData &
Simulators, iOS device backups, and local LLM model caches.`,
	RunE: runBloat,
}

func init() {
	rootCmd.AddCommand(preflightCmd)
	rootCmd.AddCommand(bloatCmd)

	preflightCmd.Flags().BoolVar(&preflightSkipVerify, "skip-verify", false, "Skip decrypting & verifying the latest backup")
	preflightCmd.Flags().StringVar(&preflightVaultOrphans, "vault-orphans", "", "Copy detected orphan files to this directory (e.g. /Volumes/MySSD/orphans)")
	preflightCmd.Flags().StringSliceVar(&preflightOrphanCats, "orphan-categories", nil, "Limit --vault-orphans to specific categories (e.g. 'Documents & PDFs,Local Databases')")
	preflightCmd.Flags().StringVar(&preflightVaultWIPDir, "vault-wip", "", "Save emergency WIP patches/stashes from dirty repos into this directory")
}

func runBloat(cmd *cobra.Command, args []string) error {
	homeDir, _ := os.UserHomeDir()
	spinner := ui.NewSpinner("Scanning macOS storage & APFS snapshots")
	spinner.Start()
	report := preflight.AnalyzeBloat(homeDir)
	spinner.Stop()

	printBloatSection(report, 0, 0)
	return nil
}

func runPreflight(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	cfg.ExpandPaths()
	homeDir, _ := os.UserHomeDir()

	debuglog.Infof("preflight", "starting preflight audit")

	ui.PrintHeader("Stash Pre-Nuke Flight Check")
	ui.PrintDivider()

	score := 0
	var blockers []string

	// 1. Storage & Bloat Forensics
	spinner := ui.NewSpinner("Scanning storage bloat, git repos, and orphan files")
	spinner.Start()

	bloatReport := preflight.AnalyzeBloat(homeDir)

	// 2. Git Safety Net
	gt := gittracker.NewGitTrackerWithConfig("", cfg.GetGitMaxDepth(), cfg.GetGitSkipDirs())
	_ = gt.ScanDirectories(cfg.GetGitSearchDirs())
	allRepos := gt.GetRepos()
	dirtyRepos := gt.GetReposNeedingAttention()

	// 3. Orphan File Radar
	orphanRoots := []string{
		filepath.Join(homeDir, "Desktop"),
		filepath.Join(homeDir, "Downloads"),
		filepath.Join(homeDir, "Documents"),
	}
	orphanGroups, orphanBytes := preflight.ScanOrphans(orphanRoots, 4)

	// 4. Backup & Key Check
	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	hasKey := enc.KeyExists()
	escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
	_, escrowErr := os.Stat(escrowPath)
	hasEscrow := escrowErr == nil

	latestBackup, latestSize, latestAge := findLatestBackupInfo(cfg.BackupDir)
	hasFreshBackup := latestBackup != "" && latestAge < 24*time.Hour
	verifiedOK := false
	var verifyRes *preflight.VerifyResult
	if latestBackup != "" && !preflightSkipVerify && hasKey {
		if res, err := preflight.VerifyBackup(latestBackup, cfg.EncryptionKey, "", escrowPath); err == nil && res.OK() {
			verifiedOK = true
			verifyRes = res
		}
	}
	driveMatched, driveStale := latestBackupOnDrives(latestBackup, latestSize, drive.FindMountedDrives(cfg.Drives, ""))

	hasOffDevice := (cfg.Cloud != nil && cfg.Cloud.Enabled) || len(cfg.Drives) > 0
	spinner.Stop()

	// Compute Readiness Score (max 100)
	if hasKey {
		score += 15
	} else {
		blockers = append(blockers, "Encryption key missing (run 'stash init')")
	}
	if hasEscrow {
		score += 15
	} else {
		blockers = append(blockers, "No passphrase escrow (run 'stash key escrow' so you can't get locked out)")
	}
	if hasFreshBackup {
		score += 15
	} else if latestBackup == "" {
		blockers = append(blockers, "No backup found (run 'stash backup')")
	} else {
		score += 5
		blockers = append(blockers, fmt.Sprintf("Latest backup is %s old (run 'stash backup' right before wiping)", latestAge.Round(time.Hour)))
	}
	if preflightSkipVerify {
		score += 10
	} else if verifiedOK {
		score += 20
	} else if latestBackup != "" {
		blockers = append(blockers, "Latest backup failed integrity verification (run 'stash verify')")
	}
	if verifyRes != nil && !verifyRes.HasBrewfile {
		blockers = append(blockers, "Latest backup has no Brewfile: Homebrew apps would not be reinstalled")
	}
	if verifyRes != nil && len(dirtyRepos) > 0 && !verifyRes.HasGitWIP {
		blockers = append(blockers, "Latest backup has no git-wip vault for your uncommitted work (run 'stash backup --vault-wip')")
	}
	for _, name := range driveStale {
		blockers = append(blockers, fmt.Sprintf("Drive %s does not have the latest backup (run 'stash drive sync')", name))
	}
	if len(dirtyRepos) == 0 {
		score += 20
	} else {
		blockers = append(blockers, fmt.Sprintf("%d git repo(s) have uncommitted, stashed, unpushed, or local-only work", len(dirtyRepos)))
	}
	if hasOffDevice {
		score += 15
	} else {
		blockers = append(blockers, "No off-device target configured (register an external SSD via 'stash drive register' or enable cloud sync)")
	}

	// Print Storage & Bloat Section
	fmt.Println()
	printBloatSection(bloatReport, orphanBytes, latestSize)

	// Print Git Safety Net Section
	fmt.Println()
	ui.PrintHeader(fmt.Sprintf("2. Git Safety Net (%d repos scanned)", len(allRepos)))
	if len(dirtyRepos) == 0 {
		ui.PrintSuccess("All %d git repositories are clean & pushed", len(allRepos))
	} else {
		ui.PrintWarning("%d repo(s) need attention before wiping:", len(dirtyRepos))
		for _, r := range dirtyRepos {
			short := shortenRemindPath(r.Path, homeDir)
			fmt.Printf("  %s %s — %s\n", ui.IconWarning, short, r.GetStatusSummary())
		}
		if preflightVaultWIPDir != "" {
			vaulted := 0
			for _, r := range dirtyRepos {
				if b, err := gittracker.VaultWIP(r, preflightVaultWIPDir); err == nil && b != nil {
					vaulted++
				}
			}
			ui.PrintSuccess("Vaulted emergency WIP bundles for %d repo(s) into %s", vaulted, preflightVaultWIPDir)
		} else {
			ui.PrintDim("  Tip: Run 'stash backup --vault-wip' or 'stash preflight --vault-wip /Volumes/SSD/wip' to save messy WIP without pushing.")
		}
	}

	// Print Orphan File Radar Section
	fmt.Println()
	ui.PrintHeader("3. Orphan & Unsynced File Radar (Desktop, Downloads, Documents)")
	if len(orphanGroups) == 0 {
		ui.PrintSuccess("No unsynced orphan files detected")
	} else {
		var rows [][]string
		for _, g := range orphanGroups {
			sample := ""
			if len(g.SamplePaths) > 0 {
				sample = filepath.Base(g.SamplePaths[0])
			}
			rows = append(rows, []string{
				g.Category,
				fmt.Sprintf("%d", g.Count),
				ui.FormatBytes(g.TotalBytes),
				sample,
			})
		}
		ui.PrintTable([]string{"CATEGORY", "FILES", "SIZE", "EXAMPLE"}, rows)
		if preflightVaultOrphans != "" {
			copied, total, err := preflight.VaultOrphans(orphanGroups, preflightOrphanCats, homeDir, preflightVaultOrphans)
			if err != nil {
				ui.PrintWarning("Failed to vault orphans: %v", err)
			} else {
				ui.PrintSuccess("Vaulted %d orphan file(s) (%s) to %s", copied, ui.FormatBytes(total), preflightVaultOrphans)
			}
		} else {
			ui.PrintDim("  Tip: Vault personal files to an SSD with: stash preflight --vault-orphans /Volumes/MySSD/orphans")
		}
	}

	// Print Backup & Key Section
	fmt.Println()
	ui.PrintHeader("4. Backup & Key Recovery")
	if hasKey {
		ui.PrintSuccess("Primary key present: %s", cfg.EncryptionKey)
	} else {
		ui.PrintError("Primary key missing: %s", cfg.EncryptionKey)
	}
	if hasEscrow {
		ui.PrintSuccess("Passphrase escrow ready: %s", escrowPath)
	} else {
		ui.PrintWarning("No passphrase escrow — run 'stash key escrow' or 'stash key qr'")
	}
	if latestBackup != "" {
		status := "not verified"
		if verifiedOK {
			status = "decrypted & checksums verified"
		} else if preflightSkipVerify {
			status = "verification skipped"
		}
		ui.PrintSuccess("Latest backup: %s (%s, %s ago — %s)",
			filepath.Base(latestBackup), ui.FormatBytes(latestSize), latestAge.Round(time.Minute), status)
	} else {
		ui.PrintError("No backups found in %s", cfg.BackupDir)
	}
	if verifyRes != nil {
		ui.PrintDim("  Contains Brewfile: %v  |  git-wip vault: %v", verifyRes.HasBrewfile, verifyRes.HasGitWIP)
	}
	for _, name := range driveMatched {
		ui.PrintSuccess("Drive %s has a matching copy of the latest backup", name)
	}
	for _, name := range driveStale {
		ui.PrintWarning("Drive %s is missing the latest backup or its copy differs in size", name)
	}

	// Manual Checklist
	fmt.Println()
	ui.PrintHeader("5. Manual Reset Checklist (macOS SIP / Keychain items)")
	fmt.Println("  [ ] Apple ID & iCloud Keychain synced (Wi-Fi passwords, Passkeys, Safari)")
	fmt.Println("  [ ] 2FA Authenticator apps exported / backed up (Authy, 1Password, Google Auth)")
	fmt.Println("  [ ] Paid software license keys saved (Raycast, CleanShot, JetBrains, etc.)")
	fmt.Println("  [ ] QR recovery card saved or printed ('stash key qr')")

	// Final Readiness Banner
	fmt.Println()
	ui.PrintDivider()
	bar := renderScoreBar(score)
	if score >= 90 {
		ui.PrintSuccess("RESET READINESS: %d/100 %s — CLEARED TO WIPE!", score, bar)
	} else if score >= 65 {
		ui.PrintWarning("RESET READINESS: %d/100 %s — Almost ready", score, bar)
	} else {
		ui.PrintError("RESET READINESS: %d/100 %s — Do NOT wipe yet!", score, bar)
	}
	for _, b := range blockers {
		fmt.Printf("  - %s\n", b)
	}
	debuglog.Infof("preflight", "completed preflight score=%d blockers=%d", score, len(blockers))
	return nil
}

func printBloatSection(report *preflight.BloatReport, orphanBytes, stashSize int64) {
	ui.PrintHeader("1. Storage & Bloat Forensics (The Mole Bridge)")
	if report.DiskTotalBytes > 0 {
		pct := float64(report.DiskUsedBytes) / float64(report.DiskTotalBytes) * 100
		fmt.Printf("  Disk: %s used / %s total (%.0f%% full, %s free)\n",
			ui.FormatBytes(int64(report.DiskUsedBytes)),
			ui.FormatBytes(int64(report.DiskTotalBytes)),
			pct,
			ui.FormatBytes(int64(report.DiskFreeBytes)),
		)
	}
	if report.TotalReclaimableBytes > 0 || stashSize > 0 {
		fmt.Printf("  Breakdown: %s regenerable bloat  |  %s personal orphans  |  %s your entire Stash identity\n",
			ui.Warning(ui.FormatBytes(report.TotalReclaimableBytes)),
			ui.Info(ui.FormatBytes(orphanBytes)),
			ui.Success(ui.FormatBytes(stashSize)),
		)
	}

	if len(report.APFSSnapshots) > 0 {
		ui.PrintWarning("Found %d APFS local snapshot(s) — often 50-150 GB of invisible 'System Data'!", len(report.APFSSnapshots))
		ui.PrintDim("  Reclaim immediately: sudo tmutil deletelocalsnapshots /")
	}

	if len(report.Items) > 0 {
		fmt.Println()
		var rows [][]string
		for _, it := range report.Items {
			rows = append(rows, []string{it.Name, ui.FormatBytes(it.Bytes), it.ReclaimHint})
		}
		ui.PrintTable([]string{"BLOAT SOURCE", "SIZE", "QUICK RECLAIM"}, rows)
	} else {
		ui.PrintSuccess("No major regenerable bloat directories detected")
	}
}

func findLatestBackupInfo(backupDir string) (string, int64, time.Duration) {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return "", 0, 0
	}
	var latestPath string
	var latestMod time.Time
	var latestSize int64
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
		if latestPath == "" || info.ModTime().After(latestMod) {
			latestPath = filepath.Join(backupDir, name)
			latestMod = info.ModTime()
			latestSize = info.Size()
		}
	}
	if latestPath == "" {
		return "", 0, 0
	}
	return latestPath, latestSize, time.Since(latestMod)
}

// latestBackupOnDrives compares the latest local backup with the copies on
// mounted registered drives (same file name and size).
func latestBackupOnDrives(latestBackup string, latestSize int64, mounted []drive.MountedDrive) (matched, stale []string) {
	if latestBackup == "" {
		return nil, nil
	}
	name := filepath.Base(latestBackup)
	for _, m := range mounted {
		subdir := strings.TrimSpace(m.Config.Subdir)
		if subdir == "" {
			subdir = drive.DefaultSubdir
		}
		label := m.Config.Name
		if label == "" {
			label = m.MountPath
		}
		info, err := os.Stat(filepath.Join(m.MountPath, subdir, name))
		if err == nil && info.Size() == latestSize {
			matched = append(matched, label)
		} else {
			stale = append(stale, label)
		}
	}
	return matched, stale
}

func renderScoreBar(score int) string {
	filled := score / 10
	if filled > 10 {
		filled = 10
	}
	if filled < 0 {
		filled = 0
	}
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", 10-filled) + "]"
}
