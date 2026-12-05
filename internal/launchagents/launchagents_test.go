package launchagents

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/execx"
)

func TestRestoreLaunchAgents(t *testing.T) {
	src := t.TempDir()
	home := t.TempDir()
	bin := filepath.Join(t.TempDir(), "myjob")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"com.user.myjob.plist", "com.user.loaded.plist", "com.user.missing.plist", "com.stash.drive-sync.plist", "com.user.broken.plist"} {
		if err := os.WriteFile(filepath.Join(src, n), []byte("<plist/>"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	f := execx.NewFake()
	conv := func(n string) string { return "plutil -convert json -o - " + filepath.Join(src, n) }
	f.Outputs[conv("com.user.myjob.plist")] = `{"Label":"com.user.myjob","ProgramArguments":["` + bin + `","--serve"]}`
	f.Outputs[conv("com.user.loaded.plist")] = `{"Label":"com.user.loaded","Program":"` + bin + `"}`
	f.Outputs[conv("com.user.missing.plist")] = `{"Label":"com.user.missing","ProgramArguments":["/opt/homebrew/bin/not-there"]}`
	f.Errors[conv("com.user.broken.plist")] = errors.New("bad plist")
	f.Errors["launchctl print gui/501/com.user.myjob"] = errors.New("not loaded")

	res := Restore(f, Options{SourceDir: src, Home: home, UID: 501})

	dest := filepath.Join(home, "Library", "LaunchAgents", "com.user.myjob.plist")
	if !f.Called("launchctl bootstrap gui/501 " + dest) {
		t.Errorf("myjob not bootstrapped: %v", f.Calls)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Errorf("plist not copied: %v", err)
	}
	if len(res.Loaded) != 1 || len(res.AlreadyLoaded) != 1 {
		t.Errorf("loaded=%v already=%v", res.Loaded, res.AlreadyLoaded)
	}
	skipped := strings.Join(res.Skipped, "\n")
	for _, want := range []string{"com.stash.drive-sync.plist", "not-there is not installed yet", "com.user.broken.plist: unreadable"} {
		if !strings.Contains(skipped, want) {
			t.Errorf("skipped missing %q: %v", want, res.Skipped)
		}
	}
	for _, c := range f.Calls {
		if strings.Contains(c, "com.stash.") {
			t.Errorf("stash agent touched: %s", c)
		}
	}

	f2 := execx.NewFake()
	f2.Outputs[conv("com.user.myjob.plist")] = f.Outputs[conv("com.user.myjob.plist")]
	res = Restore(f2, Options{SourceDir: src, Home: t.TempDir(), UID: 501, DryRun: true})
	if len(f2.CallsWithPrefix("launchctl")) != 0 || len(res.Planned) != 1 {
		t.Errorf("dry run: calls=%v planned=%v", f2.Calls, res.Planned)
	}
}

func TestSafeDest(t *testing.T) {
	dir := "/Users/dev/Library/LaunchAgents"
	if _, ok := safeDest(dir, "com.user.x.plist"); !ok {
		t.Fatal("plain name rejected")
	}
	for _, bad := range []string{"../evil.plist", "sub/x.plist", ".hidden.plist", "a..b.plist"} {
		if _, ok := safeDest(dir, bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
