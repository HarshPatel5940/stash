package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/harshpatel5940/stash/internal/computername"
	"github.com/harshpatel5940/stash/internal/execx"
	"github.com/harshpatel5940/stash/internal/launchagents"
	"github.com/harshpatel5940/stash/internal/loginshell"
	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/harshpatel5940/stash/internal/runtimes"
	"github.com/harshpatel5940/stash/internal/security"
	"github.com/harshpatel5940/stash/internal/ui"
)

// Report card line names, shared by all restore paths.
const (
	cardLoginShell = "Login shell"
	cardDock       = "Dock"
	cardHomebrew   = "Homebrew formulae/casks"
	cardMAS        = "MAS apps"
	cardVSCode     = "VS Code extensions"
	cardRuntimes   = "Language runtimes"
	cardToolchains = "Toolchains & crontab"
	cardRepos      = "Git repos cloned"
	cardAgents     = "LaunchAgents loaded"
	cardComputer   = "Computer name"
	cardFiles      = "Files restored"
)

// extrasRunner runs the external commands used by the extra restore steps.
// Tests swap it for an execx.Fake.
var extrasRunner execx.Runner = execx.OS{}

// warmSudoForExtras is swapped in tests so no real sudo prompt appears.
var warmSudoForExtras = func() func() {
	return packager.WarmSudo("Setting the computer name needs admin rights. Enter your password once (not stored):")
}

// restoreKeepComputerName opts out of restoring the computer name.
var restoreKeepComputerName bool

type extrasContext struct {
	extractDir string
	dryRun     bool
	guard      *security.RestoreGuard
	card       *ui.ReportCard
	warnings   *[]string
}

func (x extrasContext) warn(format string, a ...any) {
	msg := fmt.Sprintf(format, a...)
	if x.warnings != nil {
		*x.warnings = append(*x.warnings, msg)
	}
}

func (x extrasContext) home() string {
	h, _ := os.UserHomeDir()
	return h
}

// homeWritable reports whether the restore guard allows writing below dir.
func (x extrasContext) homeWritable(dir string) bool {
	if x.guard == nil {
		return true
	}
	_, err := x.guard.Resolve(filepath.Join(dir, "probe"))
	return err == nil
}

// restoreRuntimesStep reinstalls language runtimes (nvm, fnm, pyenv, rbenv,
// volta, mise, asdf) and then rustup toolchains, uv tools, the crontab and
// /etc/hosts suggestions. It must run after Homebrew (which provides the
// managers) and before npm globals (which need a Node).
func restoreRuntimesStep(x extrasContext) {
	home := x.home()
	if p := filepath.Join(x.extractDir, runtimes.ManifestRelPath); fileExists(p) {
		m, err := runtimes.Load(p)
		if err != nil {
			x.warn("Language runtimes: unreadable manifest: %v", err)
			x.card.Add(cardRuntimes, ui.StatusFail, "unreadable manifest")
		} else {
			if !x.dryRun {
				ui.PrintInfo("Reinstalling language runtimes (slow installs are capped per version)...")
			}
			res := runtimes.Restore(m, extrasRunner, runtimes.Options{
				Home:     home,
				DryRun:   x.dryRun,
				Progress: func(s string) { ui.PrintDim("  %s", s) },
			})
			for _, p := range res.Planned {
				fmt.Printf("  [RUNTIME] Would run: %s\n", p)
			}
			for _, f := range res.Failed {
				x.warn("Runtime: %s", f)
			}
			if len(res.MissingManagers) > 0 {
				x.warn("Runtime managers in backup but not installed: %s (install them, then re-run restore)", strings.Join(res.MissingManagers, ", "))
			}
			switch {
			case x.dryRun:
			case len(res.Failed) > 0:
				x.card.Add(cardRuntimes, ui.StatusFail, fmt.Sprintf("%d installed, %d failed", len(res.Installed), len(res.Failed)))
			case len(res.MissingManagers) > 0:
				x.card.Add(cardRuntimes, ui.StatusWarn, fmt.Sprintf("%d installed; not installed: %s", len(res.Installed), strings.Join(res.MissingManagers, ", ")))
			default:
				x.card.Add(cardRuntimes, ui.StatusPass, fmt.Sprintf("%d version(s)", len(res.Installed)))
			}
		}
	} else {
		x.card.Add(cardRuntimes, ui.StatusSkip, "none in backup")
	}

	saveHome := home
	if !x.homeWritable(filepath.Join(home, ".stash", "restore")) {
		saveHome = ""
	}
	tres := runtimes.RestoreToolchains(extrasRunner, runtimes.ToolchainOptions{
		ExtractDir: x.extractDir,
		Home:       saveHome,
		DryRun:     x.dryRun,
		Progress:   func(s string) { ui.PrintDim("  %s", s) },
	})
	for _, p := range tres.Planned {
		fmt.Printf("  [TOOLCHAIN] Would run: %s\n", p)
	}
	for _, n := range tres.Notes {
		ui.PrintInfo("%s", n)
	}
	for _, f := range tres.Failed {
		x.warn("Toolchain: %s", f)
	}
	if !x.dryRun {
		switch {
		case len(tres.Failed) > 0:
			x.card.Add(cardToolchains, ui.StatusFail, fmt.Sprintf("%d ok, %d failed", len(tres.Installed), len(tres.Failed)))
		case len(tres.Installed) > 0:
			x.card.Add(cardToolchains, ui.StatusPass, strings.Join(tres.Installed, ", "))
		}
	}
}

// restoreLaunchAgentsStep copies and loads the backed-up user LaunchAgents.
// Run it last, after Homebrew, so their programs exist.
func restoreLaunchAgentsStep(x extrasContext) {
	src := filepath.Join(x.extractDir, launchagents.BackupRelDir)
	if !fileExists(src) {
		x.card.Add(cardAgents, ui.StatusSkip, "none in backup")
		return
	}
	home := x.home()
	if !x.homeWritable(filepath.Join(home, "Library", "LaunchAgents")) {
		x.card.Add(cardAgents, ui.StatusSkip, "destination not allowed")
		return
	}
	res := launchagents.Restore(extrasRunner, launchagents.Options{SourceDir: src, Home: home, UID: os.Getuid(), DryRun: x.dryRun})
	for _, p := range res.Planned {
		fmt.Printf("  [AGENT] Would run: %s\n", p)
	}
	for _, s := range res.Skipped {
		ui.PrintDim("  LaunchAgent skipped: %s", s)
	}
	for _, f := range res.Failed {
		x.warn("LaunchAgent: %s", f)
	}
	if x.dryRun {
		return
	}
	detail := fmt.Sprintf("%d loaded, %d already running, %d skipped", len(res.Loaded), len(res.AlreadyLoaded), len(res.Skipped))
	switch {
	case len(res.Failed) > 0:
		x.card.Add(cardAgents, ui.StatusFail, fmt.Sprintf("%s, %d failed", detail, len(res.Failed)))
	case len(res.Skipped) > 0 && len(res.Loaded)+len(res.AlreadyLoaded) == 0:
		x.card.Add(cardAgents, ui.StatusWarn, detail)
	default:
		x.card.Add(cardAgents, ui.StatusPass, detail)
	}
}

// restoreComputerNameStep sets ComputerName/LocalHostName/HostName from the
// backup when they differ (one sudo prompt).
func restoreComputerNameStep(x extrasContext) {
	p := filepath.Join(x.extractDir, computername.BackupRelPath)
	if !fileExists(p) {
		x.card.Add(cardComputer, ui.StatusSkip, "not in backup")
		return
	}
	if restoreKeepComputerName {
		x.card.Add(cardComputer, ui.StatusSkip, "--keep-computer-name")
		return
	}
	st, err := computername.Load(p)
	if err != nil {
		x.warn("Computer name: %v", err)
		x.card.Add(cardComputer, ui.StatusFail, "unreadable record")
		return
	}
	res := computername.Restore(extrasRunner, st, x.dryRun, warmSudoForExtras)
	for _, p := range res.Planned {
		fmt.Printf("  [NAME] Would run: %s\n", p)
	}
	for _, f := range res.Failed {
		x.warn("Computer name: %s", f)
	}
	switch {
	case x.dryRun:
	case res.Same:
		ui.PrintDim("  Computer name already matches the backup (%s)", st["ComputerName"])
		x.card.Add(cardComputer, ui.StatusPass, "already "+st["ComputerName"])
	case len(res.Failed) > 0:
		x.card.Add(cardComputer, ui.StatusFail, strings.Join(res.Failed, "; "))
	default:
		for _, c := range res.Changed {
			ui.PrintSuccess("Computer name: %s", c)
		}
		x.card.Add(cardComputer, ui.StatusPass, st["ComputerName"])
	}
}

// restoreLoginShell switches to the backed-up login shell (e.g. fish) once the
// Homebrew formulae that provide it are installed.
func restoreLoginShell(extractDir string, warnings *[]string, card *ui.ReportCard) {
	p := filepath.Join(extractDir, "shell", "login-shell.json")
	if !fileExists(p) {
		card.Add(cardLoginShell, ui.StatusSkip, "not in backup")
		return
	}
	msg, err := loginshell.Restore(p)
	if err != nil {
		*warnings = append(*warnings, fmt.Sprintf("Login shell: %v", err))
		card.Add(cardLoginShell, ui.StatusFail, err.Error())
		return
	}
	if msg != "" {
		ui.PrintSuccess("%s", msg)
		card.Add(cardLoginShell, ui.StatusPass, "changed")
		return
	}
	card.Add(cardLoginShell, ui.StatusPass, "already set")
}

// addDockResult records a Dock restore outcome on the card.
func addDockResult(card *ui.ReportCard, err error) {
	if err != nil {
		card.Add(cardDock, ui.StatusFail, err.Error())
		return
	}
	card.Add(cardDock, ui.StatusPass, "")
}

// addCountResult records an "installed N" style outcome.
func addCountResult(card *ui.ReportCard, name string, count int, err error) {
	if err != nil {
		card.Add(name, ui.StatusFail, err.Error())
		return
	}
	card.Add(name, ui.StatusPass, fmt.Sprintf("%d installed", count))
}

// addFilesResult records restored vs skipped file counts.
func addFilesResult(card *ui.ReportCard, restored, skipped int) {
	status := ui.StatusPass
	if skipped > 0 {
		status = ui.StatusWarn
	}
	card.Add(cardFiles, status, fmt.Sprintf("%d restored, %d skipped", restored, skipped))
}

// addReposResult records the git rehydration outcome.
func addReposResult(card *ui.ReportCard, cloned, skipped, failed int) {
	status := ui.StatusPass
	if failed > 0 {
		status = ui.StatusFail
	}
	card.Add(cardRepos, status, fmt.Sprintf("%d cloned, %d skipped, %d failed", cloned, skipped, failed))
}

// addBrewResults splits missing entries into Homebrew and App Store lines.
func addBrewResults(card *ui.ReportCard, intended, missing []packager.BrewfileItem) {
	var brewWant, masWant int
	var brewMissing, masMissing []packager.BrewfileItem
	for _, it := range intended {
		if it.Type == "mas" {
			masWant++
		} else if it.Type != "tap" {
			brewWant++
		}
	}
	for _, it := range missing {
		if it.Type == "mas" {
			masMissing = append(masMissing, it)
		} else if it.Type != "tap" {
			brewMissing = append(brewMissing, it)
		}
	}
	if brewWant > 0 {
		if len(brewMissing) > 0 {
			card.Add(cardHomebrew, ui.StatusFail, fmt.Sprintf("%d of %d missing: %s", len(brewMissing), brewWant, packager.FormatMissingItems(brewMissing)))
		} else {
			card.Add(cardHomebrew, ui.StatusPass, fmt.Sprintf("%d installed", brewWant))
		}
	}
	if masWant > 0 {
		if len(masMissing) > 0 {
			card.Add(cardMAS, ui.StatusFail, fmt.Sprintf("%d of %d missing (App Store sign-in?)", len(masMissing), masWant))
		} else {
			card.Add(cardMAS, ui.StatusPass, fmt.Sprintf("%d installed", masWant))
		}
	}
}
