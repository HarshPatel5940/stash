package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/computername"
	"github.com/harshpatel5940/stash/internal/execx"
	"github.com/harshpatel5940/stash/internal/launchagents"
	"github.com/harshpatel5940/stash/internal/runtimes"
	"github.com/harshpatel5940/stash/internal/security"
	"github.com/harshpatel5940/stash/internal/ui"
)

// withFakeExtras swaps the extras runner and sudo warm-up for fakes and
// points HOME at a temp dir, so no real command or prompt can run.
func withFakeExtras(t *testing.T, commands ...string) (*execx.Fake, string, *bool) {
	t.Helper()
	fake := execx.NewFake(commands...)
	home := t.TempDir()
	t.Setenv("HOME", home)
	oldRunner, oldSudo, oldKeep := extrasRunner, warmSudoForExtras, restoreKeepComputerName
	warmed := false
	extrasRunner = fake
	warmSudoForExtras = func() func() { warmed = true; return func() {} }
	restoreKeepComputerName = false
	t.Cleanup(func() {
		extrasRunner, warmSudoForExtras, restoreKeepComputerName = oldRunner, oldSudo, oldKeep
	})
	return fake, home, &warmed
}

func newTestExtras(t *testing.T, home string, dryRun bool) (extrasContext, *ui.ReportCard, *[]string) {
	t.Helper()
	card := ui.NewReportCard()
	var warnings []string
	return extrasContext{
		extractDir: t.TempDir(),
		dryRun:     dryRun,
		guard:      security.NewRestoreGuard(home),
		card:       card,
		warnings:   &warnings,
	}, card, &warnings
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRuntimesStepInstallsAndReportsMissingManagers(t *testing.T) {
	fake, home, _ := withFakeExtras(t, "pyenv")
	x, card, warnings := newTestExtras(t, home, false)
	m := runtimes.Manifest{Managers: []runtimes.Manager{
		{Name: "pyenv", Versions: []string{"3.12.1"}, Default: "3.12.1"},
		{Name: "rbenv", Versions: []string{"3.3.0"}},
	}}
	if err := runtimes.Save(filepath.Join(x.extractDir, runtimes.ManifestRelPath), m); err != nil {
		t.Fatal(err)
	}

	restoreRuntimesStep(x)

	if !fake.Called("pyenv install --skip-existing 3.12.1") || !fake.Called("pyenv global 3.12.1") {
		t.Fatalf("pyenv not driven through the runner: %v", fake.Calls)
	}
	if got := card.Status(cardRuntimes); got != ui.StatusWarn {
		t.Errorf("card status = %q, want warn (rbenv missing)", got)
	}
	if !strings.Contains(strings.Join(*warnings, "\n"), "rbenv") {
		t.Errorf("missing manager not reported: %v", *warnings)
	}
}

func TestRestoreRuntimesStepDryRunRunsNothing(t *testing.T) {
	fake, home, _ := withFakeExtras(t, "pyenv")
	x, card, _ := newTestExtras(t, home, true)
	m := runtimes.Manifest{Managers: []runtimes.Manager{{Name: "pyenv", Versions: []string{"3.12.1"}}}}
	if err := runtimes.Save(filepath.Join(x.extractDir, runtimes.ManifestRelPath), m); err != nil {
		t.Fatal(err)
	}
	restoreRuntimesStep(x)
	if got := fake.CallsWithPrefix("pyenv install"); len(got) != 0 {
		t.Fatalf("dry run installed runtimes: %v", got)
	}
	if card.Status(cardRuntimes) != "" {
		t.Errorf("dry run should not add a card line")
	}
}

func TestRestoreLaunchAgentsStepLoadsUserAgentsOnly(t *testing.T) {
	fake, home, _ := withFakeExtras(t)
	x, card, _ := newTestExtras(t, home, false)
	src := filepath.Join(x.extractDir, launchagents.BackupRelDir)
	userPlist := filepath.Join(src, "com.user.job.plist")
	stashPlist := filepath.Join(src, "com.stash.drive.plist")
	writeTestFile(t, userPlist, "<plist/>")
	writeTestFile(t, stashPlist, "<plist/>")
	fake.Outputs["plutil -convert json -o - "+userPlist] = `{"Label":"com.user.job","ProgramArguments":["/bin/sh","-c","true"]}`
	fake.Errors["launchctl print gui/"+strconv.Itoa(os.Getuid())+"/com.user.job"] = errors.New("not loaded")

	restoreLaunchAgentsStep(x)

	dest := filepath.Join(home, "Library", "LaunchAgents", "com.user.job.plist")
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("plist not copied under ~/Library/LaunchAgents: %v", err)
	}
	if !fake.Called("launchctl bootstrap gui/" + strconv.Itoa(os.Getuid()) + " " + dest) {
		t.Fatalf("agent not bootstrapped: %v", fake.Calls)
	}
	for _, c := range fake.Calls {
		if strings.Contains(c, "com.stash.") {
			t.Fatalf("com.stash agent must be skipped, got call %q", c)
		}
	}
	if card.Status(cardAgents) != ui.StatusPass {
		t.Errorf("card status = %q", card.Status(cardAgents))
	}
}

func TestRestoreComputerNameStepChangesOnlyDifferentNames(t *testing.T) {
	fake, home, warmed := withFakeExtras(t)
	x, card, _ := newTestExtras(t, home, false)
	st := computername.State{"ComputerName": "Work Mac", "LocalHostName": "Work-Mac", "HostName": "work-mac"}
	if err := computername.Save(filepath.Join(x.extractDir, computername.BackupRelPath), st); err != nil {
		t.Fatal(err)
	}
	fake.Outputs["scutil --get ComputerName"] = "MacBook Pro\n"
	fake.Outputs["scutil --get LocalHostName"] = "Work-Mac\n"
	fake.Outputs["scutil --get HostName"] = "work-mac\n"

	restoreComputerNameStep(x)

	if !*warmed {
		t.Error("sudo was not warmed once before scutil --set")
	}
	sets := fake.CallsWithPrefix("sudo scutil --set")
	if len(sets) != 1 || sets[0] != "sudo scutil --set ComputerName Work Mac" {
		t.Fatalf("expected only ComputerName to change, got %v", sets)
	}
	if card.Status(cardComputer) != ui.StatusPass {
		t.Errorf("card status = %q", card.Status(cardComputer))
	}
}

func TestRestoreComputerNameStepOptOutAndSame(t *testing.T) {
	fake, home, warmed := withFakeExtras(t)
	x, card, _ := newTestExtras(t, home, false)
	st := computername.State{"ComputerName": "Work Mac"}
	if err := computername.Save(filepath.Join(x.extractDir, computername.BackupRelPath), st); err != nil {
		t.Fatal(err)
	}

	restoreKeepComputerName = true
	restoreComputerNameStep(x)
	if len(fake.Calls) != 0 || card.Status(cardComputer) != ui.StatusSkip {
		t.Fatalf("--keep-computer-name must skip: calls=%v status=%q", fake.Calls, card.Status(cardComputer))
	}

	restoreKeepComputerName = false
	fake.Outputs["scutil --get ComputerName"] = "Work Mac"
	restoreComputerNameStep(x)
	if *warmed || len(fake.CallsWithPrefix("sudo")) != 0 {
		t.Fatalf("matching names must not prompt for sudo: %v", fake.Calls)
	}
}

func TestSyntheticEntriesSkipLoginShellAndComputerName(t *testing.T) {
	for _, p := range []string{"shell/login-shell.json", "system/computer-name.json", "dock/dock.json"} {
		if !isSyntheticRestoreEntry(p) {
			t.Errorf("%s should be applied by its own step, not copied", p)
		}
	}
	if isSyntheticRestoreEntry("shell-history/zsh_history") {
		t.Error("shell history is a real file")
	}
}

func TestReportCardLines(t *testing.T) {
	card := ui.NewReportCard()
	addFilesResult(card, 10, 2)
	addReposResult(card, 3, 1, 0)
	addCountResult(card, cardVSCode, 0, errors.New("code not found"))
	var buf bytes.Buffer
	card.Fprint(&buf)
	out := buf.String()
	for _, want := range []string{"10 restored, 2 skipped", "3 cloned", "code not found", "Manual steps left"} {
		if !strings.Contains(out, want) {
			t.Errorf("report card missing %q:\n%s", want, out)
		}
	}
	if card.Status(cardFiles) != ui.StatusWarn || card.Status(cardVSCode) != ui.StatusFail {
		t.Errorf("unexpected statuses: %+v", card.Items())
	}
}
