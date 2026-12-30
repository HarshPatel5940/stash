package cmd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/harshpatel5940/stash/internal/archiver"
	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/defaults"
	"github.com/harshpatel5940/stash/internal/dockprefs"
	"github.com/harshpatel5940/stash/internal/firewall"
	"github.com/harshpatel5940/stash/internal/gittracker"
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

var phoenixCmd = &cobra.Command{
	Use:   "phoenix <backup-id|name>",
	Short: "3-phase fresh-Mac restore (90s identity -> dev stack & repos -> pruned GUI apps)",
	Long: `Shorthand for 'stash restore --phoenix <backup>'.

Rebuilds a freshly wiped Mac in three fast phases:
  Phase 1 (0-90s) : Dotfiles, SSH/GPG/AWS secrets, modern AI/dev configs, macOS defaults, Dock & wallpaper
  Phase 2 (2-5m)  : CLI Homebrew formulae, editor extensions, parallel Git repo clone + .env & WIP re-hydration
  Phase 3         : GUI Homebrew casks & MAS apps with Spotlight usage pruning (stale/unused apps unchecked!)`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		restorePhoenix = true
		return runRestore(cmd, args)
	},
}

func init() {
	rootCmd.AddCommand(phoenixCmd)
	phoenixCmd.Flags().StringVarP(&restoreDecryptKey, "decrypt-key", "k", "", "Path to decryption key (default: ~/.stash.key)")
	phoenixCmd.Flags().StringVar(&restorePassphrase, "passphrase", "", "Recovery passphrase (uses stash-key.age escrow if ~/.stash.key is missing)")
	phoenixCmd.Flags().BoolVar(&restoreDryRun, "dry-run", false, "Preview Phoenix restore plan without modifying files")
	phoenixCmd.Flags().BoolVar(&restoreNoTUI, "no-tui", false, "Run non-interactively without TUI pickers")
	phoenixCmd.Flags().StringVar(&restorePhase, "phase", "all", "Phase to execute: 1, 2, 3, or all")
	phoenixCmd.Flags().BoolVar(&restorePruneUnused, "prune-unused", false, "Auto-skip stale/unused apps (>180d) and inactive repos (>1yr)")
	phoenixCmd.Flags().BoolVarP(&restoreVerbose, "verbose", "v", false, "Verbose output")
	phoenixCmd.Flags().BoolVar(&restoreKeepComputerName, "keep-computer-name", false, "Do not change this Mac's computer name to the backed-up one")
	phoenixCmd.Flags().StringVar(&restoreGitAuth, "git-auth", "", "Git auth for HTTPS remotes: ssh, gh, or https-skip-private")
}

func runPhoenixRestore(extractDir, tempDir string, meta *metadata.Metadata, cfg *config.Config, useNoTUI, dryRun bool, phase string, pruneUnused bool) error {
	phase = strings.ToLower(strings.TrimSpace(phase))
	if phase == "" {
		phase = "all"
	}
	runP1 := phase == "all" || phase == "1"
	runP2 := phase == "all" || phase == "2"
	runP3 := phase == "all" || phase == "3"

	homeDir, _ := os.UserHomeDir()
	arch := archiver.NewArchiver()
	packagesDir := filepath.Join(extractDir, "packages")
	appUsage, _ := usage.Load(filepath.Join(packagesDir, "app-usage.json"))
	guard := newRestoreGuard(cfg)
	var warnings []string
	card := ui.NewReportCard()
	x := extrasContext{extractDir: extractDir, dryRun: dryRun, guard: guard, card: card, warnings: &warnings}

	ui.PrintHeader("Stash Phoenix Fresh-Mac Restore")
	fmt.Printf("  Source : %s (%s)  |  Phase: %s  |  Dry-run: %v\n",
		meta.Hostname, meta.Timestamp.Format("2006-01-02 15:04"), phase, dryRun)
	ui.PrintDivider()

	// =========================================================================
	// PHASE 1: Instant Identity (<90s)
	// =========================================================================
	if runP1 {
		p1Start := time.Now()
		ui.PrintHeader("Phase 1/3 — Instant Identity (Dotfiles, Secrets, Dev/AI Configs, System Prefs)")

		restored := 0
		skipped := 0
		for _, f := range meta.Files {
			// Skip repo .env/.pem files here if Phase 2 will inject them cleanly after cloning
			if isSyntheticRestoreEntry(f.BackupPath) {
				continue
			}

			cleaned := filepath.Clean(f.BackupPath)
			src := filepath.Join(extractDir, cleaned)
			rel, err := filepath.Rel(extractDir, src)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				skipped++
				continue
			}

			dest, err := guard.Resolve(f.OriginalPath)
			if err != nil {
				ui.PrintWarning("Skipped %s: %v", f.OriginalPath, err)
				skipped++
				continue
			}
			if dryRun {
				restored++
				continue
			}
			if f.IsDir {
				if err := arch.CopyDir(src, dest); err != nil {
					skipped++
					continue
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
					skipped++
					continue
				}
				if err := arch.CopyFile(src, dest); err != nil {
					skipped++
					continue
				}
				if f.Mode != 0 {
					_ = os.Chmod(dest, f.Mode)
				}
			}
			restored++
		}

		if !dryRun {
			_ = phoenix.FixSSHPermissions(homeDir)

			// Load SSH keys into macOS keychain silently if ssh-add available
			if commandExists("ssh-add") {
				_ = exec.Command("ssh-add", "--apple-load-keychain").Run()
			}

			// Restore macOS defaults, Dock, wallpaper
			if p := filepath.Join(extractDir, "macos-defaults", "macos-defaults.json"); fileExists(p) {
				if err := defaults.NewDefaultsManager("").RestoreAll(p); err != nil {
					warnings = append(warnings, fmt.Sprintf("macOS defaults: %v", err))
				}
			}
			if p := filepath.Join(extractDir, "dock", "dock.json"); fileExists(p) {
				err := dockprefs.NewManager("").Restore(p)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("Dock: %v", err))
				}
				addDockResult(card, err)
			}
			if p := filepath.Join(extractDir, "wallpaper", "wallpaper.json"); fileExists(p) {
				if err := wallpaper.NewManager("").Restore(p); err != nil {
					warnings = append(warnings, fmt.Sprintf("Wallpaper: %v", err))
				}
			}
			if p := filepath.Join(extractDir, "firewall", "firewall.json"); fileExists(p) {
				if err := firewall.NewManager("").Restore(p); err != nil {
					warnings = append(warnings, fmt.Sprintf("Firewall: %v", err))
				}
			}
		}

		restoreComputerNameStep(x)
		if !dryRun {
			addFilesResult(card, restored, skipped)
		}

		// Touch ID sudo check
		if tidEnabled, tpl := phoenix.TouchIDSudoStatus(); !tidEnabled && tpl {
			ui.PrintDim("  Tip: Enable Touch ID for sudo via 'stash finish' (or sudo cp /etc/pam.d/sudo_local.template /etc/pam.d/sudo_local)")
		}

		debuglog.Infof("phoenix", "phase 1 complete restored=%d skipped=%d duration=%s", restored, skipped, time.Since(p1Start))
		ui.PrintSuccess("Phase 1 complete in %s (%d items restored) — your terminal & identity are LIVE!",
			time.Since(p1Start).Round(100*time.Millisecond), restored)
		fmt.Println()
	}

	// =========================================================================
	// PHASE 2: Fast CLI Dev Stack & Parallel Repo + .env + WIP Re-Hydration
	// =========================================================================
	var guiBrewItems []packager.BrewfileItem
	var intendedBrew []packager.BrewfileItem
	brewfilePath := filepath.Join(packagesDir, "Brewfile")
	if fileExists(brewfilePath) {
		if allItems, err := packager.ParseBrewfile(brewfilePath); err == nil {
			cliItems, guiItems := phoenix.SplitBrewfileByPhase(allItems)
			guiBrewItems = guiItems

			if runP2 {
				ui.PrintHeader("Phase 2/3 — Core Dev Stack (CLI Brews, Extensions, Parallel Repo Re-Hydration)")
				if len(cliItems) > 0 {
					if dryRun {
						ui.PrintInfo("DRY RUN: Would install %d CLI Brewfile entries (taps & formulae)", len(cliItems))
					} else {
						cliBrewfile := filepath.Join(tempDir, "Brewfile.cli")
						if err := packager.CreateFilteredBrewfile(cliItems, cliBrewfile); err != nil {
							warnings = append(warnings, fmt.Sprintf("CLI Homebrew: %v", err))
						} else {
							intendedBrew = append(intendedBrew, cliItems...)
							installer := packager.NewInstaller(restoreVerbose)
							if err := installer.InstallBrewPackages(cliBrewfile); err != nil {
								warnings = append(warnings, fmt.Sprintf("CLI Homebrew: %v", err))
							}
						}
					}
				}
			}
		}
	} else if runP2 {
		ui.PrintHeader("Phase 2/3 — Core Dev Stack & Parallel Repo Re-Hydration")
	}

	if runP2 {
		// Runtimes need the CLI managers from Homebrew; run them before anything
		// that needs a Node or Python.
		restoreRuntimesStep(x)

		// VS Code extensions
		if extPath := filepath.Join(packagesDir, "vscode-extensions.txt"); fileExists(extPath) {
			if dryRun {
				ui.PrintInfo("DRY RUN: Would install VS Code extensions")
			} else if commandExists("code") {
				installer := packager.NewInstaller(restoreVerbose)
				count, err := installer.InstallVSCodeExtensions(extPath)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("VS Code extensions: %v", err))
				} else if count > 0 {
					ui.PrintSuccess("Installed %d VS Code extension(s)", count)
				}
				addCountResult(card, cardVSCode, count, err)
			} else {
				card.Add(cardVSCode, ui.StatusSkip, "'code' command not found")
			}
		}

		// Parallel Git repo clone + .env/.pem + WIP patch re-hydration
		if repos, err := phoenix.LoadGitRepos(extractDir); err == nil && len(repos) > 0 {
			selectedRepos := selectReposForPhoenix(repos, useNoTUI, dryRun, pruneUnused, homeDir)
			if len(selectedRepos) > 0 {
				rep := runRepoRehydration(selectedRepos, meta.Files, extractDir, homeDir, useNoTUI, dryRun, guard)
				ui.PrintSuccess("Repos: %d cloned, %d skipped, %d .env/.pem injected, %d WIP patch(es) reapplied",
					len(rep.ClonedRepos), len(rep.SkippedRepos), rep.InjectedEnvs, rep.RestoredWIPs)
				for _, fail := range rep.FailedRepos {
					warnings = append(warnings, "Git clone: "+fail)
				}
				if !dryRun {
					addReposResult(card, len(rep.ClonedRepos), len(rep.SkippedRepos), len(rep.FailedRepos))
				}
			}
		}
		fmt.Println()
	}

	// =========================================================================
	// PHASE 3: Heavy GUI Apps with Spotlight No-Bloat Pruning
	// =========================================================================
	if runP3 {
		ui.PrintHeader("Phase 3/3 — GUI Apps & Casks (No-Bloat Spring Cleaning Mode)")
		if len(guiBrewItems) == 0 {
			ui.PrintInfo("No GUI casks or MAS apps found in Brewfile")
		} else {
			selectedGUI := selectGUIAppsForPhoenix(guiBrewItems, appUsage, useNoTUI, dryRun, pruneUnused)
			prunedCount := len(guiBrewItems) - len(selectedGUI)
			if len(selectedGUI) == 0 {
				ui.PrintWarning(noBrewAppsSelectedMsg)
				warnings = append(warnings, noBrewAppsSelectedMsg)
			} else if prunedCount > 0 {
				ui.PrintInfo("Spring Cleaning pruned %d stale/unselected app(s) — coming back lighter!", prunedCount)
			}
			if len(selectedGUI) > 0 {
				if dryRun {
					ui.PrintInfo("DRY RUN: Would install %d GUI app(s)/cask(s)", len(selectedGUI))
				} else {
					guiBrewfile := filepath.Join(tempDir, "Brewfile.gui")
					if err := packager.CreateFilteredBrewfile(selectedGUI, guiBrewfile); err != nil {
						warnings = append(warnings, fmt.Sprintf("GUI Homebrew: %v", err))
					} else {
						intendedBrew = append(intendedBrew, selectedGUI...)
						installer := packager.NewInstaller(restoreVerbose)
						if err := installer.InstallBrewPackages(guiBrewfile); err != nil {
							warnings = append(warnings, fmt.Sprintf("GUI Homebrew: %v", err))
						}
						// Apps now exist: rebuild pinned Dock entries skipped in Phase 1.
						if p := filepath.Join(extractDir, "dock", "dock.json"); fileExists(p) {
							err := dockprefs.NewManager("").Restore(p)
							if err != nil {
								warnings = append(warnings, fmt.Sprintf("Dock (post-install): %v", err))
							}
							addDockResult(card, err)
						}
					}
				}
			}
		}
	}

	if !dryRun {
		if w := reportMissingBrewItems(intendedBrew, card); w != "" {
			warnings = append(warnings, w)
		}
	}

	if !dryRun && (runP2 || runP3) {
		restoreLoginShell(extractDir, &warnings, card)
	}
	if runP3 {
		// Last, so the programs the agents point at are installed.
		restoreLaunchAgentsStep(x)
	}
	if !dryRun && runP3 {
		// Used by drive auto-sync for in-place replacing notifications.
		packager.EnsureBrewFormula("terminal-notifier", "terminal-notifier")
	}

	fmt.Println()
	ui.PrintDivider()
	if len(warnings) > 0 {
		ui.PrintWarning("Phoenix restore completed with %d warning(s):", len(warnings))
		for _, w := range warnings {
			ui.PrintDim("  - %s", w)
		}
	} else {
		ui.PrintSuccess("Phoenix restore completed cleanly!")
	}
	if !dryRun {
		card.Print()
	}
	ui.PrintDim("  Next step: run 'stash finish' to walk through macOS Privacy permissions & Touch ID sudo.")
	return nil
}

func selectReposForPhoenix(repos []gittracker.GitRepo, useNoTUI, dryRun, pruneUnused bool, homeDir string) []gittracker.GitRepo {
	cutoff := time.Now().Add(-365 * 24 * time.Hour)
	var cloneable []gittracker.GitRepo
	for _, r := range repos {
		if r.RemoteURL != "" {
			cloneable = append(cloneable, r)
		}
	}
	if len(cloneable) == 0 {
		return nil
	}

	if dryRun || useNoTUI {
		if !pruneUnused {
			return cloneable
		}
		var active []gittracker.GitRepo
		for _, r := range cloneable {
			if r.LastCommitTime.IsZero() || r.LastCommitTime.After(cutoff) {
				active = append(active, r)
			}
		}
		return active
	}

	var opts []tui.GitRepoOption
	byPath := map[string]gittracker.GitRepo{}
	for _, r := range cloneable {
		byPath[r.Path] = r
		stale := !r.LastCommitTime.IsZero() && r.LastCommitTime.Before(cutoff)
		badge := "[active]"
		if stale {
			badge = fmt.Sprintf("[inactive since %s]", r.LastCommitTime.Format("2006-01"))
		}
		label := fmt.Sprintf("%s (%s) %s", shortenRemindPath(r.Path, homeDir), r.Branch, badge)
		opts = append(opts, tui.GitRepoOption{
			Label:             label,
			Path:              r.Path,
			DefaultUnselected: stale,
		})
	}

	picked, err := tui.GitRepoPickerForm(opts)
	if err != nil {
		return nil
	}
	var result []gittracker.GitRepo
	for _, p := range picked {
		if r, ok := byPath[p]; ok {
			result = append(result, r)
		}
	}
	return result
}

func selectGUIAppsForPhoenix(guiItems []packager.BrewfileItem, appUsage []usage.AppUsage, useNoTUI, dryRun, pruneUnused bool) []packager.BrewfileItem {
	if dryRun || useNoTUI {
		if !pruneUnused || len(appUsage) == 0 {
			return guiItems
		}
		var kept []packager.BrewfileItem
		for _, it := range guiItems {
			if it.Type == "cask" {
				if u, ok := usage.MatchCask(it.Name, appUsage); ok && u.ShouldPruneByDefault() {
					continue
				}
			}
			kept = append(kept, it)
		}
		return kept
	}

	var tuiItems []tui.BrewPackageItem
	for _, it := range guiItems {
		label := packager.FormatBrewfileItem(it)
		unselected := false
		if it.Type == "cask" && len(appUsage) > 0 {
			if u, ok := usage.MatchCask(it.Name, appUsage); ok {
				label += " " + usage.FormatBadge(u)
				unselected = u.ShouldPruneByDefault()
			}
		}
		tuiItems = append(tuiItems, tui.BrewPackageItem{
			Type:              it.Type,
			Name:              it.Name,
			Label:             label,
			RawLine:           it.RawLine,
			DefaultUnselected: unselected,
		})
	}

	picked, err := tui.BrewPackagePickerForm(tuiItems)
	if err != nil {
		return nil
	}
	var result []packager.BrewfileItem
	for _, p := range picked {
		result = append(result, packager.BrewfileItem{
			Type:    p.Type,
			Name:    p.Name,
			RawLine: p.RawLine,
		})
	}
	return result
}

func runPlannedRestore(extractDir, tempDir string, meta *metadata.Metadata, planPath string, dryRun bool, guard *security.RestoreGuard) error {
	plan, err := phoenix.LoadPlan(planPath)
	if err != nil {
		return fmt.Errorf("failed to load restore plan %s: %w", planPath, err)
	}

	homeDir, _ := os.UserHomeDir()
	arch := archiver.NewArchiver()
	packagesDir := filepath.Join(extractDir, "packages")
	var warnings []string
	card := ui.NewReportCard()
	x := extrasContext{extractDir: extractDir, dryRun: dryRun, guard: guard, card: card, warnings: &warnings}

	ui.PrintHeader("Stash Interactive Selective Restore")
	ui.PrintDivider()

	// 1. Selected Files
	if plan.RestoreFiles {
		allowed := make(map[string]bool, len(plan.SelectedBackupPaths))
		for _, p := range plan.SelectedBackupPaths {
			allowed[p] = true
		}

		restored := 0
		skipped := 0
		for _, f := range meta.Files {
			if !allowed[f.BackupPath] {
				continue
			}
			cleaned := filepath.Clean(f.BackupPath)
			src := filepath.Join(extractDir, cleaned)
			rel, err := filepath.Rel(extractDir, src)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				skipped++
				continue
			}

			if isSyntheticRestoreEntry(f.BackupPath) {
				continue
			}
			dest, err := guard.Resolve(f.OriginalPath)
			if err != nil {
				ui.PrintWarning("Skipped %s: %v", f.OriginalPath, err)
				skipped++
				continue
			}

			if dryRun {
				fmt.Printf("  [FILE] Would restore %s\n", f.OriginalPath)
				restored++
				continue
			}

			if f.IsDir {
				if err := arch.CopyDir(src, dest); err != nil {
					skipped++
					continue
				}
			} else {
				if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
					skipped++
					continue
				}
				if err := arch.CopyFile(src, dest); err != nil {
					skipped++
					continue
				}
				if f.Mode != 0 {
					_ = os.Chmod(dest, f.Mode)
				}
			}
			ui.PrintVerbose("Restored: %s", f.OriginalPath)
			restored++
		}

		if !dryRun {
			_ = phoenix.FixSSHPermissions(homeDir)
			ui.PrintSuccess("Restored %d selected file(s)/folder(s)", restored)
			addFilesResult(card, restored, skipped)
		} else {
			ui.PrintInfo("DRY RUN: Would restore %d selected file(s)/folder(s)", restored)
		}
		if skipped > 0 {
			ui.PrintDim("  Skipped: %d", skipped)
		}
	}

	// 2. macOS Defaults, Dock, Wallpaper, Firewall
	if plan.RestoreMacOSDefaults {
		if dryRun {
			ui.PrintInfo("DRY RUN: Would restore macOS defaults, Dock layout, wallpaper, and firewall rules")
		} else {
			if p := filepath.Join(extractDir, "macos-defaults", "macos-defaults.json"); fileExists(p) {
				if err := defaults.NewDefaultsManager("").RestoreAll(p); err != nil {
					warnings = append(warnings, fmt.Sprintf("macOS defaults: %v", err))
				}
			}
			if p := filepath.Join(extractDir, "dock", "dock.json"); fileExists(p) {
				err := dockprefs.NewManager("").Restore(p)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("Dock: %v", err))
				}
				addDockResult(card, err)
			}
			if p := filepath.Join(extractDir, "wallpaper", "wallpaper.json"); fileExists(p) {
				if err := wallpaper.NewManager("").Restore(p); err != nil {
					warnings = append(warnings, fmt.Sprintf("Wallpaper: %v", err))
				}
			}
			if p := filepath.Join(extractDir, "firewall", "firewall.json"); fileExists(p) {
				if err := firewall.NewManager("").Restore(p); err != nil {
					warnings = append(warnings, fmt.Sprintf("Firewall: %v", err))
				}
			}
			ui.PrintSuccess("Restored macOS system preferences")
		}
		restoreComputerNameStep(x)
	}

	// 3. Selected Git Repositories + .env + WIP Re-hydration
	if plan.CloneRepos && len(plan.SelectedRepoPaths) > 0 {
		if repos, err := phoenix.LoadGitRepos(extractDir); err == nil {
			wanted := make(map[string]bool, len(plan.SelectedRepoPaths))
			for _, rp := range plan.SelectedRepoPaths {
				wanted[rp] = true
			}
			var selectedRepos []gittracker.GitRepo
			for _, r := range repos {
				if wanted[r.Path] && r.RemoteURL != "" {
					selectedRepos = append(selectedRepos, r)
				}
			}
			if len(selectedRepos) > 0 {
				if dryRun {
					ui.PrintInfo("DRY RUN: Would clone & re-hydrate %d selected Git repo(s):", len(selectedRepos))
					for _, r := range selectedRepos {
						fmt.Printf("  [REPO] %s (%s)\n", r.Path, r.RemoteURL)
					}
				} else {
					rep := runRepoRehydration(selectedRepos, meta.Files, extractDir, homeDir, restoreNoTUI, false, guard)
					ui.PrintSuccess("Repos: %d cloned, %d skipped, %d .env/.pem injected, %d WIP patch(es) reapplied",
						len(rep.ClonedRepos), len(rep.SkippedRepos), rep.InjectedEnvs, rep.RestoredWIPs)
					for _, fail := range rep.FailedRepos {
						warnings = append(warnings, "Git clone: "+fail)
					}
					addReposResult(card, len(rep.ClonedRepos), len(rep.SkippedRepos), len(rep.FailedRepos))
				}
			}
		}
	}

	// 4. Selected Homebrew Entries
	installer := packager.NewInstaller(restoreVerbose)
	if countBrewApps(plan.SelectedBrewLines) == 0 && brewfileHasApps(filepath.Join(packagesDir, "Brewfile")) {
		ui.PrintWarning(noBrewAppsSelectedMsg)
		warnings = append(warnings, noBrewAppsSelectedMsg)
	}
	if plan.InstallHomebrew && len(plan.SelectedBrewLines) > 0 {
		var items []packager.BrewfileItem
		for _, raw := range plan.SelectedBrewLines {
			raw = strings.TrimSpace(raw)
			if raw != "" {
				items = append(items, packager.BrewfileItem{RawLine: raw})
			}
		}
		filteredPath := filepath.Join(tempDir, "Brewfile.interactive")
		if err := packager.CreateFilteredBrewfile(items, filteredPath); err != nil {
			warnings = append(warnings, fmt.Sprintf("Homebrew: %v", err))
		} else if parsed, err := packager.ParseBrewfile(filteredPath); err != nil {
			warnings = append(warnings, fmt.Sprintf("Homebrew: %v", err))
		} else if dryRun {
			ui.PrintInfo("DRY RUN: Would install %d selected Homebrew item(s):", len(parsed))
			for _, it := range parsed {
				fmt.Printf("  [BREW] %s %s\n", it.Type, it.Name)
			}
		} else {
			if err := installer.InstallBrewPackages(filteredPath); err != nil {
				warnings = append(warnings, fmt.Sprintf("Homebrew: %v", err))
			}
			if w := reportMissingBrewItems(parsed, card); w != "" {
				warnings = append(warnings, w)
			}
			if p := filepath.Join(extractDir, "dock", "dock.json"); plan.RestoreMacOSDefaults && fileExists(p) {
				err := dockprefs.NewManager("").Restore(p)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("Dock (post-install): %v", err))
				}
				addDockResult(card, err)
			}
		}
	}

	// 5. VS Code, MAS, NPM
	if plan.InstallVSCode && fileExists(filepath.Join(packagesDir, "vscode-extensions.txt")) {
		if dryRun {
			ui.PrintInfo("DRY RUN: Would install VS Code extensions")
		} else {
			count, err := installer.InstallVSCodeExtensions(filepath.Join(packagesDir, "vscode-extensions.txt"))
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("VS Code: %v", err))
			} else {
				ui.PrintSuccess("Installed %d VS Code extension(s)", count)
			}
			addCountResult(card, cardVSCode, count, err)
		}
	}
	if plan.InstallMAS && fileExists(filepath.Join(packagesDir, "mas-apps.txt")) {
		if dryRun {
			ui.PrintInfo("DRY RUN: Would install Mac App Store apps")
		} else {
			count, err := installer.InstallMASApps(filepath.Join(packagesDir, "mas-apps.txt"))
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("MAS: %v", err))
			} else {
				ui.PrintSuccess("Installed %d Mac App Store app(s)", count)
			}
			addCountResult(card, cardMAS, count, err)
		}
	}
	// Runtimes after Homebrew (which installs the managers) and before npm
	// globals (which need a Node).
	if plan.InstallHomebrew || plan.InstallNPM {
		restoreRuntimesStep(x)
	}
	if plan.InstallNPM && fileExists(filepath.Join(packagesDir, "npm-global.txt")) {
		if dryRun {
			ui.PrintInfo("DRY RUN: Would install NPM global packages")
		} else if err := installer.InstallNPMPackages(filepath.Join(packagesDir, "npm-global.txt")); err != nil {
			warnings = append(warnings, fmt.Sprintf("NPM: %v", err))
		}
	}

	if plan.RestoreMacOSDefaults {
		restoreLaunchAgentsStep(x)
	}
	if !dryRun {
		restoreLoginShell(extractDir, &warnings, card)
		packager.EnsureBrewFormula("terminal-notifier", "terminal-notifier")
	}

	if len(warnings) > 0 {
		fmt.Println()
		ui.PrintWarning("Interactive restore completed with warnings:")
		for _, w := range warnings {
			ui.PrintDim("  - %s", w)
		}
	} else {
		ui.PrintSuccess("Interactive restore finished cleanly!")
	}
	if !dryRun {
		card.Print()
	}
	return nil
}

// noBrewAppsSelectedMsg is shown whenever a restore would install no Homebrew
// formulae, casks or App Store apps even though the backup has some.
const noBrewAppsSelectedMsg = "0 Homebrew apps selected, nothing will be installed"

// countBrewApps counts selected Brewfile lines that install something (taps
// alone install nothing).
func countBrewApps(rawLines []string) int {
	n := 0
	for _, raw := range rawLines {
		fields := strings.Fields(raw)
		if len(fields) >= 2 && fields[0] != "tap" {
			n++
		}
	}
	return n
}

func brewfileHasApps(brewfilePath string) bool {
	items, err := packager.ParseBrewfile(brewfilePath)
	if err != nil {
		return false
	}
	for _, it := range items {
		if it.Type != "tap" {
			return true
		}
	}
	return false
}

// reportMissingBrewItems checks which intended Brewfile entries are still not
// installed after the install step, prints them, and returns a warning line
// (empty when everything is present).
func reportMissingBrewItems(intended []packager.BrewfileItem, card *ui.ReportCard) string {
	if len(intended) == 0 {
		return ""
	}
	missing := packager.FindMissingBrewfileItems(intended)
	addBrewResults(card, intended, missing)
	if len(missing) == 0 {
		ui.PrintSuccess("All %d selected Homebrew entries are installed", len(intended))
		return ""
	}
	ui.PrintWarning("%d of %d selected Homebrew entries are still missing:", len(missing), len(intended))
	for _, it := range missing {
		ui.PrintDim("  - %s %s", it.Type, it.Name)
	}
	return "Still missing after install: " + packager.FormatMissingItems(missing)
}

func runRepoRehydration(selectedRepos []gittracker.GitRepo, backupFiles []metadata.FileInfo, extractDir, homeDir string, useNoTUI, dryRun bool, guard *security.RestoreGuard) *phoenix.RehydrateReport {
	authMode, err := phoenix.ParseGitAuthMode(restoreGitAuth)
	if err != nil {
		ui.PrintWarning("%v; defaulting to non-interactive mode", err)
		authMode = phoenix.GitAuthSkipPrivate
	}

	if !dryRun {
		httpsCount := phoenix.CountHTTPSRemotes(selectedRepos)
		if authMode == phoenix.GitAuthAuto && httpsCount > 0 && !useNoTUI && term.IsTerminal(int(os.Stdin.Fd())) {
			authMode = promptGitAuthMode(httpsCount)
		}
		switch authMode {
		case phoenix.GitAuthGH:
			if err := phoenix.EnsureGHAuth(); err != nil {
				ui.PrintWarning("%v", err)
			}
			phoenix.EnsureSSHKeysLoaded(homeDir)
		default:
			phoenix.EnsureSSHKeysLoaded(homeDir)
		}
	}

	ui.PrintInfo("Re-hydrating %d Git repo(s) in parallel (clone + branch + .env + WIP)...", len(selectedRepos))
	var bar = ui.NewProgressBar(len(selectedRepos), "Git repos")
	if dryRun {
		bar = nil
	}

	rep := phoenix.RehydrateReposWithOptions(selectedRepos, backupFiles, extractDir, phoenix.RehydrateOptions{
		Concurrency: 4,
		DryRun:      dryRun,
		Guard:       guard,
		AuthMode:    authMode,
		OnProgress: func(done, total int, repoName, status string) {
			if bar != nil {
				bar.Describe(fmt.Sprintf("Git · %s (%s)", repoName, status))
				_ = bar.Add(1)
			}
		},
	})
	if bar != nil {
		_ = bar.Finish()
		fmt.Println()
	}
	return rep
}

func promptGitAuthMode(httpsCount int) phoenix.GitAuthMode {
	fmt.Println()
	ui.PrintInfo("Found %d Git repo(s) with HTTPS remotes. Choose how to authorize parallel clones:", httpsCount)
	fmt.Println("  [1] SSH (Recommended) — rewrite GitHub/GitLab/Bitbucket HTTPS remotes to SSH using restored SSH keys")
	fmt.Println("  [2] GitHub CLI (gh)   — authenticate once via 'gh auth login' + 'gh auth setup-git'")
	fmt.Println("  [3] Non-interactive   — keep HTTPS as-is (public repos clone; private ones skip without prompting)")
	fmt.Print("  Choice [1/2/3] (default 1): ")

	reader := bufio.NewReader(os.Stdin)
	line, _ := reader.ReadString('\n')
	switch strings.TrimSpace(line) {
	case "2", "gh":
		return phoenix.GitAuthGH
	case "3", "skip", "https-skip-private":
		return phoenix.GitAuthSkipPrivate
	default:
		return phoenix.GitAuthSSH
	}
}
