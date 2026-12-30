package cmd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/harshpatel5940/stash/internal/archiver"
	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/defaults"
	"github.com/harshpatel5940/stash/internal/dockprefs"
	"github.com/harshpatel5940/stash/internal/firewall"
	"github.com/harshpatel5940/stash/internal/incremental"
	"github.com/harshpatel5940/stash/internal/metadata"
	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/harshpatel5940/stash/internal/phoenix"
	"github.com/harshpatel5940/stash/internal/security"
	"github.com/harshpatel5940/stash/internal/tui"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/harshpatel5940/stash/internal/usage"
	"github.com/harshpatel5940/stash/internal/wallpaper"
	"github.com/spf13/cobra"
)

var (
	restoreDecryptKey  string
	restorePassphrase  string
	restoreDryRun      bool
	restoreEditor      bool
	restoreNoDecrypt   bool
	restoreNoTUI       bool
	restoreVerbose     bool
	restorePhoenix     bool
	restorePhase       string
	restorePruneUnused bool
	restorePlanFile    string
	restoreGitAuth     string
)

type RestoreOptions struct {
	RestoreFiles         bool
	RestoreMacOSDefaults bool
	InstallHomebrew      bool
	InstallMAS           bool
	InstallVSCode        bool
	InstallNPM           bool
	RestoreShellHistory  bool
}

var restoreCmd = &cobra.Command{
	Use:   "restore <backup-id|name>",
	Short: "Restore from a backup",
	Long: `Restores files from an encrypted backup to their original locations.

The restore process:
  1. Decrypts the backup file (if encrypted)
  2. Extracts the archive
  3. Interactive multi-select menu to choose what to restore/install
  4. Optional file-by-file selection
  5. Executes selected actions automatically:
     - Restore files (dotfiles, SSH, GPG, configs)
     - Restore macOS system preferences
     - Install Homebrew packages
     - Install Mac App Store apps
     - Install VS Code extensions
     - Install NPM global packages

Use --dry-run to preview what would be restored without making changes.
Use --editor to pick/drop individual files in your editor (git-rebase style).
Use --no-tui for simple Y/n prompts instead of interactive multi-select.`,
	Args: cobra.ExactArgs(1),
	RunE: runRestore,
}

func init() {
	rootCmd.AddCommand(restoreCmd)
	restoreCmd.Flags().StringVarP(&restoreDecryptKey, "decrypt-key", "k", "", "Path to decryption key (default: ~/.stash.key)")
	restoreCmd.Flags().StringVar(&restorePassphrase, "passphrase", "", "Recovery passphrase (uses stash-key.age escrow if ~/.stash.key is missing)")
	restoreCmd.Flags().BoolVar(&restoreDryRun, "dry-run", false, "Preview what would be restored")
	restoreCmd.Flags().BoolVar(&restoreKeepComputerName, "keep-computer-name", false, "Do not change this Mac's computer name to the backed-up one")
	restoreCmd.Flags().BoolVar(&restoreEditor, "editor", false, "Pick files in editor (git-rebase style)")
	restoreCmd.Flags().BoolVar(&restoreNoDecrypt, "no-decrypt", false, "Skip decryption")
	restoreCmd.Flags().BoolVar(&restoreNoTUI, "no-tui", false, "Use Y/n prompts instead of TUI")
	restoreCmd.Flags().BoolVarP(&restoreVerbose, "verbose", "v", false, "Show detailed output")
	restoreCmd.Flags().BoolVar(&restorePhoenix, "phoenix", false, "Run 3-phase Phoenix fresh-Mac restore (90s terminal -> dev stack + repos -> GUI apps)")
	restoreCmd.Flags().StringVar(&restorePhase, "phase", "all", "Phoenix phase to run: 1, 2, 3, or all")
	restoreCmd.Flags().BoolVar(&restorePruneUnused, "prune-unused", false, "Automatically skip stale/unused apps (>180d) and inactive repos (>1yr)")
	restoreCmd.Flags().StringVar(&restorePlanFile, "plan-file", "", "Path to JSON interactive restore plan")
	restoreCmd.Flags().StringVar(&restoreGitAuth, "git-auth", "", "Git auth for HTTPS remotes: ssh, gh, or https-skip-private")
}

func runRestore(cmd *cobra.Command, args []string) error {
	ui.Verbose = restoreVerbose
	backupRef := args[0]

	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}
	cfg.ExpandPaths()

	resolvedBackup, err := resolveBackupInput(backupRef, cfg.BackupDir)
	if err != nil {
		return err
	}
	backupFile := resolvedBackup.Path
	ui.PrintVerbose("Using backup: %s", backupFile)

	if restoreDryRun {
		ui.PrintInfo("DRY RUN - No changes will be made")
	}

	keyPath := strings.TrimSpace(restoreDecryptKey)
	if keyPath == "" {
		keyPath = strings.TrimSpace(cfg.EncryptionKey)
	}
	if keyPath == "" {
		homeDir, _ := os.UserHomeDir()
		keyPath = filepath.Join(homeDir, ".stash.key")
	}

	tempDir, err := os.MkdirTemp("", "stash-restore-*")
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer os.RemoveAll(tempDir)

	var archivePath string
	escrowPath := crypto.FindEscrowNearby(backupFile, cfg.BackupDir)
	activePassphrase := passphraseOrEnv(restorePassphrase)

	if restoreNoDecrypt {
		archivePath = backupFile
		ui.PrintVerbose("Skipping decryption")
	} else if strings.HasSuffix(backupFile, ".age") {
		ui.PrintVerbose("Decrypting...")
		encryptor := crypto.NewEncryptor(keyPath)
		archivePath = filepath.Join(tempDir, "backup.tar.gz")

		if encryptor.KeyExists() {
			if err := encryptor.Decrypt(backupFile, archivePath); err != nil {
				return wrapDecryptError(err, backupRef, keyPath)
			}
		} else if activePassphrase != "" || escrowPath != "" {
			if activePassphrase == "" {
				ui.PrintInfo("No key at %s — found passphrase escrow %s", keyPath, filepath.Base(escrowPath))
				var err error
				activePassphrase, err = promptPassphrase("Enter recovery passphrase: ")
				if err != nil {
					return err
				}
			}
			debuglog.Infof("restore", "decrypting via passphrase escrow=%s", escrowPath)
			if err := encryptor.DecryptWithPassphrase(backupFile, archivePath, activePassphrase, escrowPath); err != nil {
				return fmt.Errorf("passphrase decryption failed: %w", err)
			}
		} else {
			return fmt.Errorf("decryption key not found: %s\nRestore the original key from your password manager, pass it with -k, or use --passphrase with stash-key.age", keyPath)
		}
	} else {
		archivePath = backupFile
		ui.PrintVerbose("Not encrypted")
	}

	ui.PrintVerbose("Extracting...")
	extractDir := filepath.Join(tempDir, "extracted")
	arch := archiver.NewArchiver()

	if err := arch.Extract(archivePath, extractDir); err != nil {
		return fmt.Errorf("failed to extract: %w", err)
	}

	metadataPath := filepath.Join(extractDir, "metadata.json")
	meta, err := metadata.Load(metadataPath)
	if err != nil {
		return fmt.Errorf("failed to load metadata: %w", err)
	}

	ui.PrintVerbose("Backup: %s (%s)", meta.Timestamp.Format("2006-01-02"), meta.Hostname)

	// Check if this is an incremental backup
	if meta.IsIncremental() {
		ui.PrintVerbose("Incremental backup, resolving chain...")

		chain, err := incremental.GetRestoreChain(backupFile)
		if err != nil {
			return fmt.Errorf("failed to resolve backup chain: %w", err)
		}

		if err := chain.Validate(); err != nil {
			return fmt.Errorf("backup chain validation failed: %w", err)
		}

		ui.PrintVerbose("Chain: %s", chain.Summary())

		// Extract and merge all backups in the chain
		for i, backupPath := range chain.GetBackupsInOrder() {
			ui.PrintVerbose("Extracting %d/%d: %s", i+1, chain.GetTotalBackups(), filepath.Base(backupPath))

			var chainArchivePath string
			if strings.HasSuffix(backupPath, ".age") {
				encryptor := crypto.NewEncryptor(keyPath)
				chainArchivePath = filepath.Join(tempDir, fmt.Sprintf("backup-%d.tar.gz", i))
				if encryptor.KeyExists() {
					if err := encryptor.Decrypt(backupPath, chainArchivePath); err != nil {
						return wrapDecryptError(err, filepath.Base(backupPath), keyPath)
					}
				} else if activePassphrase != "" {
					if err := encryptor.DecryptWithPassphrase(backupPath, chainArchivePath, activePassphrase, escrowPath); err != nil {
						return fmt.Errorf("failed to decrypt %s via passphrase: %w", filepath.Base(backupPath), err)
					}
				} else {
					return fmt.Errorf("decryption key not found: %s", keyPath)
				}
			} else {
				chainArchivePath = backupPath
			}

			if err := arch.Extract(chainArchivePath, extractDir); err != nil {
				return fmt.Errorf("failed to extract %s: %w", filepath.Base(backupPath), err)
			}
		}

		meta, err = metadata.Load(metadataPath)
		if err != nil {
			return fmt.Errorf("failed to reload metadata: %w", err)
		}
	}

	ui.PrintVerbose("Files: %d", len(meta.Files))
	debuglog.Infof("restore", "loaded backup meta host=%s files=%d phoenix=%v phase=%s", meta.Hostname, len(meta.Files), restorePhoenix, restorePhase)

	if restorePhoenix {
		return runPhoenixRestore(extractDir, tempDir, meta, cfg, restoreNoTUI || !cfg.IsRestoreTUIEnabled(), restoreDryRun, restorePhase, restorePruneUnused)
	}
	if strings.TrimSpace(restorePlanFile) != "" {
		return runPlannedRestore(extractDir, tempDir, meta, strings.TrimSpace(restorePlanFile), restoreDryRun, newRestoreGuard(cfg))
	}

	packagesDir := filepath.Join(extractDir, "packages")
	macosDefaultsFile := filepath.Join(extractDir, "macos-defaults", "macos-defaults.json")
	dockPrefsFile := filepath.Join(extractDir, "dock", "dock.json")
	wallpaperFile := filepath.Join(extractDir, "wallpaper", "wallpaper.json")
	firewallFile := filepath.Join(extractDir, "firewall", "firewall.json")

	hasBrewfile := fileExists(filepath.Join(packagesDir, "Brewfile"))
	hasMAS := fileExists(filepath.Join(packagesDir, "mas-apps.txt"))
	hasVSCode := fileExists(filepath.Join(packagesDir, "vscode-extensions.txt"))
	hasNPM := fileExists(filepath.Join(packagesDir, "npm-global.txt"))
	hasMacOSDefaults := fileExists(macosDefaultsFile)
	hasShellHistory := fileExists(filepath.Join(extractDir, "shell-history"))

	useNoTUI := restoreNoTUI || !cfg.IsRestoreTUIEnabled()

	var options RestoreOptions
	if !restoreDryRun {
		available := tui.AvailableOptions{
			HasBrewfile:      hasBrewfile,
			HasMAS:           hasMAS,
			HasVSCode:        hasVSCode,
			HasNPM:           hasNPM,
			HasMacOSDefaults: hasMacOSDefaults,
			HasShellHistory:  hasShellHistory,
		}

		if useNoTUI {
			// Use simple Y/n prompts
			var err error
			options, err = promptRestoreOptions(hasBrewfile, hasMAS, hasVSCode, hasNPM, hasMacOSDefaults, hasShellHistory)
			if err != nil {
				return fmt.Errorf("failed to get restore options: %w", err)
			}
		} else {
			// Use TUI multi-select
			tuiOpts, err := tui.RestoreOptionsForm(available)
			if err != nil {
				return fmt.Errorf("failed to get restore options: %w", err)
			}
			options = RestoreOptions{
				RestoreFiles:         tuiOpts.RestoreFiles,
				RestoreMacOSDefaults: tuiOpts.RestoreMacOSDefaults,
				InstallHomebrew:      tuiOpts.InstallHomebrew,
				InstallMAS:           tuiOpts.InstallMAS,
				InstallVSCode:        tuiOpts.InstallVSCode,
				InstallNPM:           tuiOpts.InstallNPM,
				RestoreShellHistory:  tuiOpts.RestoreShellHistory,
			}
		}
	} else {
		// Dry run - use default options
		options = RestoreOptions{
			RestoreFiles:         true,
			RestoreMacOSDefaults: hasMacOSDefaults,
			InstallHomebrew:      hasBrewfile,
			InstallMAS:           hasMAS,
			InstallVSCode:        hasVSCode,
			InstallNPM:           hasNPM,
			RestoreShellHistory:  hasShellHistory,
		}
	}

	// Dry run: show summary and exit
	if restoreDryRun {
		fileCount := 0
		for _, f := range meta.Files {
			if !f.IsDir {
				fileCount++
			}
		}
		ui.PrintInfo("DRY RUN: Would restore %d files", fileCount)
		if restoreVerbose {
			for _, f := range meta.Files {
				fmt.Printf("  %s\n", f.OriginalPath)
			}
		}
		// Preview the extra steps (runtimes, toolchains, LaunchAgents,
		// computer name). Nothing is installed or changed.
		x := extrasContext{extractDir: extractDir, dryRun: true, guard: newRestoreGuard(cfg)}
		restoreRuntimesStep(x)
		restoreLaunchAgentsStep(x)
		restoreComputerNameStep(x)
		return nil
	}

	filesToRestore := meta.Files
	if restoreEditor {
		// Interactive editor mode - pick files AND packages/actions
		selected, editorOptions, err := interactivePickAll(meta.Files, tempDir, hasBrewfile, hasMAS, hasVSCode, hasNPM, hasMacOSDefaults, hasShellHistory)
		if err != nil {
			return fmt.Errorf("interactive selection failed: %w", err)
		}
		// Only exit if user selected no files AND editor doesn't install/restore packages/defaults/etc.
		if len(selected) == 0 && editorOptions.RestoreFiles &&
			!editorOptions.InstallHomebrew && !editorOptions.InstallMAS &&
			!editorOptions.InstallVSCode && !editorOptions.InstallNPM &&
			!editorOptions.RestoreMacOSDefaults && !editorOptions.RestoreShellHistory {
			ui.PrintInfo("No restore options selected")
			return nil
		}
		filesToRestore = selected
		// Override options from editor
		options = editorOptions
	} else if !useNoTUI && options.RestoreFiles {
		// Use TUI multi-select for file selection (only for smaller backups and if user chose to restore files)
		if len(meta.Files) <= cfg.GetRestoreFilePickerThreshold() {
			selected, err := tui.FilePickerForm(meta.Files)
			if err != nil {
				return fmt.Errorf("file selection failed: %w", err)
			}
			if len(selected) == 0 {
				ui.PrintInfo("No files selected, but other restore options will continue")
			} else {
				filesToRestore = selected
			}
		}
	}

	// Start restore
	ui.PrintVerbose("Restoring %d files...", len(filesToRestore))

	successCount := 0
	skippedCount := 0
	skippedSynthetic := 0
	var restoreWarnings []string
	card := ui.NewReportCard()
	extras := extrasContext{extractDir: extractDir, guard: newRestoreGuard(cfg), card: card, warnings: &restoreWarnings}

	if options.RestoreFiles {
		guard := extras.guard
		for _, fileInfo := range filesToRestore {
			// Settings, Dock, wallpaper, firewall and repo lists are applied
			// by their own restore steps, not copied as files.
			if isSyntheticRestoreEntry(fileInfo.BackupPath) {
				skippedSynthetic++
				continue
			}

			// Validate that the backup path doesn't escape the extraction directory
			cleanedBackupPath := filepath.Clean(fileInfo.BackupPath)
			backupFilePath := filepath.Join(extractDir, cleanedBackupPath)

			// Ensure the resolved path stays within extractDir
			rel, err := filepath.Rel(extractDir, backupFilePath)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				ui.PrintVerbose("Skipping file with unsafe backup path: %s", fileInfo.BackupPath)
				skippedCount++
				continue
			}

			destPath, err := guard.Resolve(fileInfo.OriginalPath)
			if err != nil {
				ui.PrintWarning("Skipped %s: %v", fileInfo.OriginalPath, err)
				skippedCount++
				continue
			}

			if fileInfo.IsDir {
				if err := arch.CopyDir(backupFilePath, destPath); err != nil {
					ui.PrintVerbose("Failed: %s - %v", fileInfo.OriginalPath, err)
					skippedCount++
					continue
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
					ui.PrintVerbose("Failed to create dir for %s", fileInfo.OriginalPath)
					skippedCount++
					continue
				}

				if err := arch.CopyFile(backupFilePath, destPath); err != nil {
					ui.PrintVerbose("Failed: %s - %v", fileInfo.OriginalPath, err)
					skippedCount++
					continue
				}

				if fileInfo.Mode != 0 {
					_ = os.Chmod(destPath, fileInfo.Mode)
				}
			}

			ui.PrintVerbose("Restored: %s", fileInfo.OriginalPath)
		}

		successCount = len(filesToRestore) - skippedCount - skippedSynthetic
		addFilesResult(card, successCount, skippedCount)
		if homeDir, err := os.UserHomeDir(); err == nil {
			_ = phoenix.FixSSHPermissions(homeDir)
		}
	}

	homeDir, _ := os.UserHomeDir()
	stashBackupsDir := filepath.Join(homeDir, "stash-backups")
	persistentPackagesDir := filepath.Join(stashBackupsDir, "packages")

	if _, err := os.Stat(packagesDir); err == nil {
		_ = os.MkdirAll(stashBackupsDir, 0755)
		os.RemoveAll(persistentPackagesDir)
		arch := archiver.NewArchiver()
		_ = arch.CopyDir(packagesDir, persistentPackagesDir)
	}

	if options.RestoreMacOSDefaults && fileExists(macosDefaultsFile) {
		ui.PrintVerbose("Restoring macOS defaults...")
		dm := defaults.NewDefaultsManager("")
		if err := dm.RestoreAll(macosDefaultsFile); err != nil {
			ui.PrintVerbose("macOS defaults failed: %v", err)
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("macOS defaults: %v", err))
		}
	}

	// Gate these on the same checkbox as macOS defaults — conceptually they
	// belong to the same "system settings" bucket and the user already chose
	// to restore them by ticking that box.
	if options.RestoreMacOSDefaults && fileExists(dockPrefsFile) {
		ui.PrintVerbose("Restoring Dock layout...")
		err := dockprefs.NewManager("").Restore(dockPrefsFile)
		if err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("Dock: %v", err))
		}
		addDockResult(card, err)
	}
	if options.RestoreMacOSDefaults && fileExists(wallpaperFile) {
		ui.PrintVerbose("Restoring wallpaper...")
		if err := wallpaper.NewManager("").Restore(wallpaperFile); err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("Wallpaper: %v", err))
		}
	}
	if options.RestoreMacOSDefaults && fileExists(firewallFile) {
		ui.PrintVerbose("Restoring firewall state (sudo will prompt)...")
		if err := firewall.NewManager("").Restore(firewallFile); err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("Firewall: %v", err))
		}
	}
	if options.RestoreMacOSDefaults {
		restoreComputerNameStep(extras)
	}

	installer := packager.NewInstaller(false)

	if options.InstallHomebrew && fileExists(filepath.Join(persistentPackagesDir, "Brewfile")) {
		brewfilePath := filepath.Join(persistentPackagesDir, "Brewfile")
		appUsage, _ := usage.Load(filepath.Join(persistentPackagesDir, "app-usage.json"))

		// Parse Brewfile into individual items
		items, err := packager.ParseBrewfile(brewfilePath)
		if err != nil {
			ui.PrintWarning("Failed to parse Brewfile: %v", err)
		} else if !useNoTUI && len(items) > 0 {
			// Show package picker with Spotlight usage badges if available
			var tuiItems []tui.BrewPackageItem
			for _, item := range items {
				label := packager.FormatBrewfileItem(item)
				unselected := false
				if item.Type == "cask" && len(appUsage) > 0 {
					if u, ok := usage.MatchCask(item.Name, appUsage); ok {
						label += " " + usage.FormatBadge(u)
						unselected = u.ShouldPruneByDefault()
					}
				}
				tuiItems = append(tuiItems, tui.BrewPackageItem{
					Type:              item.Type,
					Name:              item.Name,
					Label:             label,
					RawLine:           item.RawLine,
					DefaultUnselected: unselected,
				})
			}

			selectedItems, err := tui.BrewPackagePickerForm(tuiItems)
			if err != nil {
				ui.PrintWarning("Package selection failed: %v", err)
				restoreWarnings = append(restoreWarnings, fmt.Sprintf("Homebrew package selection failed, nothing installed: %v", err))
			} else if len(selectedItems) == 0 || countBrewApps(rawLinesOf(selectedItems)) == 0 {
				ui.PrintWarning(noBrewAppsSelectedMsg)
				restoreWarnings = append(restoreWarnings, noBrewAppsSelectedMsg)
			}
			if err == nil && len(selectedItems) > 0 {
				// Create filtered Brewfile with selected packages
				var filteredItems []packager.BrewfileItem
				for _, tuiItem := range selectedItems {
					filteredItems = append(filteredItems, packager.BrewfileItem{
						Type:    tuiItem.Type,
						Name:    tuiItem.Name,
						RawLine: tuiItem.RawLine,
					})
				}

				tempBrewfile := filepath.Join(tempDir, "Brewfile.filtered")
				if err := packager.CreateFilteredBrewfile(filteredItems, tempBrewfile); err != nil {
					ui.PrintWarning("Failed to create filtered Brewfile: %v", err)
				} else {
					ui.PrintVerbose("Installing %d selected packages...", len(selectedItems))
					if err := installer.InstallBrewPackages(tempBrewfile); err != nil {
						ui.PrintWarning("Homebrew failed: %v", err)
						if brewErr, ok := err.(*packager.BrewInstallError); ok && len(brewErr.FailedPackages) > 0 {
							restoreWarnings = append(restoreWarnings, fmt.Sprintf("Homebrew failed packages: %s", strings.Join(brewErr.FailedPackages, ", ")))
						} else {
							restoreWarnings = append(restoreWarnings, fmt.Sprintf("Homebrew: %v", err))
						}
					}
					if parsed, err := packager.ParseBrewfile(tempBrewfile); err == nil {
						if w := reportMissingBrewItems(parsed, card); w != "" {
							restoreWarnings = append(restoreWarnings, w)
						}
					}
				}
			}
		} else {
			// Install all packages (no-TUI mode or parse error)
			ui.PrintVerbose("Installing Homebrew packages...")
			if err := installer.InstallBrewPackages(brewfilePath); err != nil {
				ui.PrintWarning("Homebrew failed: %v", err)
				if brewErr, ok := err.(*packager.BrewInstallError); ok && len(brewErr.FailedPackages) > 0 {
					restoreWarnings = append(restoreWarnings, fmt.Sprintf("Homebrew failed packages: %s", strings.Join(brewErr.FailedPackages, ", ")))
				} else {
					restoreWarnings = append(restoreWarnings, fmt.Sprintf("Homebrew: %v", err))
				}
			}
			if w := reportMissingBrewItems(items, card); w != "" {
				restoreWarnings = append(restoreWarnings, w)
			}
		}
	}

	if options.InstallMAS && fileExists(filepath.Join(persistentPackagesDir, "mas-apps.txt")) {
		ui.PrintVerbose("Installing Mac App Store apps...")
		count, err := installer.InstallMASApps(filepath.Join(persistentPackagesDir, "mas-apps.txt"))
		if err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("MAS: %v", err))
		} else {
			ui.PrintSuccess("Installed %d Mac App Store app(s)", count)
		}
		addCountResult(card, cardMAS, count, err)
	}

	if options.InstallVSCode && fileExists(filepath.Join(persistentPackagesDir, "vscode-extensions.txt")) {
		ui.PrintVerbose("Installing VS Code extensions...")
		count, err := installer.InstallVSCodeExtensions(filepath.Join(persistentPackagesDir, "vscode-extensions.txt"))
		if err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("VS Code extensions: %v", err))
		} else {
			ui.PrintSuccess("Installed %d VS Code extension(s)", count)
		}
		addCountResult(card, cardVSCode, count, err)
	}

	// Runtimes after Homebrew (which installs nvm/pyenv/...) and before npm
	// globals (which need a Node).
	if options.InstallHomebrew || options.InstallNPM {
		restoreRuntimesStep(extras)
	}

	if options.InstallNPM && fileExists(filepath.Join(persistentPackagesDir, "npm-global.txt")) {
		ui.PrintVerbose("Installing NPM packages...")
		if err := installer.InstallNPMPackages(filepath.Join(persistentPackagesDir, "npm-global.txt")); err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("NPM globals: %v", err))
		}
	}

	// Apps now exist: rebuild pinned Dock entries (restored earlier, before casks).
	if options.RestoreMacOSDefaults && fileExists(dockPrefsFile) {
		err := dockprefs.NewManager("").Restore(dockPrefsFile)
		if err != nil {
			restoreWarnings = append(restoreWarnings, fmt.Sprintf("Dock (post-install): %v", err))
		}
		addDockResult(card, err)
	}
	if options.RestoreMacOSDefaults {
		restoreLoginShell(extractDir, &restoreWarnings, card)
	}
	if options.RestoreFiles {
		// Last, so the programs the agents point at are installed.
		restoreLaunchAgentsStep(extras)
	}

	// Final output
	ui.PrintSuccess("Restored %d files", successCount)
	if skippedCount > 0 {
		ui.PrintDim("  Skipped: %d", skippedCount)
	}
	if len(restoreWarnings) > 0 {
		fmt.Println()
		ui.PrintWarning("Restore completed with warnings:")
		for _, warning := range restoreWarnings {
			ui.PrintDim("  - %s", warning)
		}
	}
	card.Print()

	return nil
}

func interactivePickAll(files []metadata.FileInfo, tempDir string, hasBrewfile, hasMAS, hasVSCode, hasNPM, hasMacOSDefaults, hasShellHistory bool) ([]metadata.FileInfo, RestoreOptions, error) {
	planPath := filepath.Join(tempDir, "RESTORE_PLAN")

	var content strings.Builder
	content.WriteString("# Stash Restore Plan\n")
	content.WriteString("# \n")
	content.WriteString("# Commands:\n")
	content.WriteString("#   pick = restore/install this item\n")
	content.WriteString("#   drop = skip this item\n")
	content.WriteString("# \n")
	content.WriteString("# Lines starting with # are ignored\n")
	content.WriteString("#\n\n")

	// Add package installation options
	content.WriteString("# === PACKAGES & SETTINGS ===\n\n")

	if hasBrewfile {
		content.WriteString("pick [BREW] Install Homebrew packages (may take a while)\n")
	}
	if hasMAS {
		content.WriteString("drop [MAS ] Install Mac App Store apps\n")
	}
	if hasVSCode {
		content.WriteString("pick [CODE] Install VS Code extensions\n")
	}
	if hasNPM {
		content.WriteString("drop [NPM ] Install NPM global packages\n")
	}
	if hasMacOSDefaults {
		content.WriteString("pick [PREF] Restore macOS defaults (Dock, Finder, etc.)\n")
	}
	if hasShellHistory {
		content.WriteString("pick [HIST] Restore shell history\n")
	}

	content.WriteString("\n# === FILES & DIRECTORIES ===\n\n")

	for _, fileInfo := range files {
		fileType := "FILE"
		if fileInfo.IsDir {
			fileType = "DIR "
		}
		size := metadata.FormatSize(fileInfo.Size)
		content.WriteString(fmt.Sprintf("pick [%s] %s (%s)\n", fileType, fileInfo.OriginalPath, size))
	}

	if err := os.WriteFile(planPath, []byte(content.String()), 0644); err != nil {
		return nil, RestoreOptions{}, fmt.Errorf("failed to create restore plan: %w", err)
	}

	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = os.Getenv("VISUAL")
	}
	if editor == "" {
		editor = "vim"
	}

	fmt.Println("\n📝 Opening restore plan in editor...")
	fmt.Printf("   Editor: %s\n", editor)
	fmt.Println("   Change 'pick' to 'drop' to skip items")
	fmt.Println("   Save and close when done")

	cmd := exec.Command(editor, planPath)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if err := cmd.Run(); err != nil {
		return nil, RestoreOptions{}, fmt.Errorf("editor failed: %w", err)
	}

	planContent, err := os.ReadFile(planPath)
	if err != nil {
		return nil, RestoreOptions{}, fmt.Errorf("failed to read restore plan: %w", err)
	}

	fileMap := make(map[string]metadata.FileInfo)
	for _, f := range files {
		fileMap[f.OriginalPath] = f
	}

	var selected []metadata.FileInfo
	options := RestoreOptions{RestoreFiles: true}

	scanner := bufio.NewScanner(strings.NewReader(string(planContent)))
	lineNum := 0

	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		parts := strings.Fields(line)
		if len(parts) < 2 {
			fmt.Printf("⚠️  Warning: skipping malformed line %d: %s\n", lineNum, line)
			continue
		}

		action := parts[0]
		if action != "pick" && action != "drop" {
			fmt.Printf("⚠️  Warning: unknown action '%s' on line %d, treating as 'drop'\n", action, lineNum)
			continue
		}

		itemType := strings.Trim(parts[1], "[]")

		// Handle package/settings items
		switch itemType {
		case "BREW":
			options.InstallHomebrew = (action == "pick")
			continue
		case "MAS":
			options.InstallMAS = (action == "pick")
			continue
		case "CODE":
			options.InstallVSCode = (action == "pick")
			continue
		case "NPM":
			options.InstallNPM = (action == "pick")
			continue
		case "PREF":
			options.RestoreMacOSDefaults = (action == "pick")
			continue
		case "HIST":
			options.RestoreShellHistory = (action == "pick")
			continue
		}

		// Handle file items
		if len(parts) < 3 {
			fmt.Printf("⚠️  Warning: skipping malformed file line %d: %s\n", lineNum, line)
			continue
		}

		restOfLine := strings.Join(parts[1:], " ")
		startIdx := strings.Index(restOfLine, "]")
		endIdx := strings.LastIndex(restOfLine, "(")

		if startIdx == -1 || endIdx == -1 || startIdx >= endIdx {
			fmt.Printf("⚠️  Warning: couldn't parse path on line %d\n", lineNum)
			continue
		}

		path := strings.TrimSpace(restOfLine[startIdx+1 : endIdx])

		if action == "pick" {
			if fileInfo, ok := fileMap[path]; ok {
				selected = append(selected, fileInfo)
			} else {
				fmt.Printf("⚠️  Warning: file not found in backup: %s\n", path)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, RestoreOptions{}, fmt.Errorf("failed to parse restore plan: %w", err)
	}

	return selected, options, nil
}

func interactivePickFiles(files []metadata.FileInfo, tempDir string) ([]metadata.FileInfo, error) {
	// Kept for backwards compatibility - just calls the new function
	selected, _, err := interactivePickAll(files, tempDir, false, false, false, false, false, false)
	return selected, err
}

func promptRestoreOptions(hasBrewfile, hasMAS, hasVSCode, hasNPM, hasMacOSDefaults, hasShellHistory bool) (RestoreOptions, error) {
	reader := bufio.NewReader(os.Stdin)
	options := RestoreOptions{}

	fmt.Println("\n" + strings.Repeat("=", 50))
	fmt.Println("🎯 Restore Options")
	fmt.Println(strings.Repeat("=", 50))
	fmt.Println("\nSelect what to restore/install:")

	options.RestoreFiles = true
	fmt.Println("\n✓ Files (dotfiles, SSH, GPG, configs, etc.) - Always included")

	if hasMacOSDefaults {
		fmt.Print("\n🔧 Restore macOS defaults (Dock, Finder, trackpad, etc.)? [Y/n]: ")
		response, _ := reader.ReadString('\n')
		options.RestoreMacOSDefaults = !strings.EqualFold(strings.TrimSpace(response), "n")
	}

	if hasShellHistory {
		fmt.Print("\n📜 Restore shell history? [Y/n]: ")
		response, _ := reader.ReadString('\n')
		options.RestoreShellHistory = !strings.EqualFold(strings.TrimSpace(response), "n")
	}

	if hasBrewfile {
		fmt.Print("\n🍺 Install Homebrew packages (this may take a while)? [Y/n]: ")
		response, _ := reader.ReadString('\n')
		options.InstallHomebrew = !strings.EqualFold(strings.TrimSpace(response), "n")
	}

	if hasMAS {
		fmt.Print("\n🏪 Install Mac App Store apps? [y/N]: ")
		response, _ := reader.ReadString('\n')
		options.InstallMAS = strings.EqualFold(strings.TrimSpace(response), "y") || strings.EqualFold(strings.TrimSpace(response), "yes")
	}

	if hasVSCode {
		fmt.Print("\n💻 Install VS Code extensions? [Y/n]: ")
		response, _ := reader.ReadString('\n')
		options.InstallVSCode = !strings.EqualFold(strings.TrimSpace(response), "n")
	}

	if hasNPM {
		fmt.Print("\n📦 Install NPM global packages? [y/N]: ")
		response, _ := reader.ReadString('\n')
		options.InstallNPM = strings.EqualFold(strings.TrimSpace(response), "y") || strings.EqualFold(strings.TrimSpace(response), "yes")
	}

	fmt.Println("\n" + strings.Repeat("=", 50))
	return options, nil
}

// newRestoreGuard limits restore destinations to the home directory plus the
// configured .env/.pem search paths and git search dirs (both may be set
// outside home and are where backup collected files from).
func newRestoreGuard(cfg *config.Config) *security.RestoreGuard {
	homeDir, _ := os.UserHomeDir()
	var extra []string
	if cfg != nil {
		extra = append(extra, cfg.SearchPaths...)
		extra = append(extra, cfg.GetGitSearchDirs()...)
	}
	return security.NewRestoreGuard(homeDir, extra...)
}

// isSyntheticRestoreEntry reports metadata entries that describe settings
// snapshots (applied by dedicated restore steps) rather than files to copy.
func isSyntheticRestoreEntry(backupPath string) bool {
	// Login shell and computer name records are applied by their own steps.
	if backupPath == "shell/login-shell.json" || backupPath == "system/computer-name.json" {
		return true
	}
	for _, prefix := range []string{"macos-defaults/", "dock/", "wallpaper/", "firewall/", "git-repos/"} {
		if strings.HasPrefix(backupPath, prefix) {
			return true
		}
	}
	return false
}

// passphraseEnv lets callers such as the dashboard hand over the recovery
// passphrase without putting it on the command line.
const passphraseEnv = "STASH_PASSPHRASE"

func passphraseOrEnv(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	return os.Getenv(passphraseEnv)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func commandExists(cmd string) bool {
	_, err := exec.LookPath(cmd)
	return err == nil
}

func runCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func wrapDecryptError(err error, backupRef, keyPath string) error {
	errMsg := err.Error()
	if strings.Contains(errMsg, "identity did not match any of the recipients") ||
		strings.Contains(errMsg, "incorrect identity for recipient block") {
		return fmt.Errorf("failed to decrypt %s with key %s\nThis backup was encrypted with a different key.\nRestore the original key from your password manager and retry:\n  stash restore %s -k /path/to/original.stash.key", backupRef, keyPath, backupRef)
	}
	return fmt.Errorf("failed to decrypt: %w", err)
}

func rawLinesOf(items []tui.BrewPackageItem) []string {
	lines := make([]string, 0, len(items))
	for _, it := range items {
		lines = append(lines, it.RawLine)
	}
	return lines
}
