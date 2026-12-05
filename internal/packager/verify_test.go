package packager

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseBrewfileLineQuotedAndOptions(t *testing.T) {
	cases := []struct {
		line, typ, name string
	}{
		{`brew "git"`, "brew", "git"},
		{`brew "postgresql@16", restart_service: true`, "brew", "postgresql@16"},
		{`cask "visual-studio-code"`, "cask", "visual-studio-code"},
		{`cask 'iterm2', greedy: true`, "cask", "iterm2"},
		{`mas "Xcode", id: 497799835`, "mas", "Xcode"},
		{`mas "Final Cut Pro", id: 424389933`, "mas", "Final Cut Pro"},
		{`tap "homebrew/bundle"`, "tap", "homebrew/bundle"},
		{`brew wget`, "brew", "wget"},
	}
	for _, c := range cases {
		it := parseBrewfileLine(c.line)
		if it == nil {
			t.Fatalf("parseBrewfileLine(%q) = nil", c.line)
		}
		if it.Type != c.typ || it.Name != c.name {
			t.Errorf("parseBrewfileLine(%q) = %s %q, want %s %q", c.line, it.Type, it.Name, c.typ, c.name)
		}
	}
	if parseBrewfileLine(`vscode "ms-python.python"`) != nil {
		t.Error("unknown entry types should be ignored")
	}
}

func TestMissingItems(t *testing.T) {
	items := []BrewfileItem{
		{Type: "tap", Name: "homebrew/bundle"},
		{Type: "brew", Name: "git"},
		{Type: "brew", Name: "hashicorp/tap/terraform"},
		{Type: "brew", Name: "ripgrep"},
		{Type: "cask", Name: "raycast"},
		{Type: "cask", Name: "Docker"},
		{Type: "mas", Name: "Xcode", RawLine: `mas "Xcode", id: 497799835`},
		{Type: "mas", Name: "Things", RawLine: `mas "Things", id: 904280696`},
	}
	inst := InstalledSet{
		Formulae: map[string]bool{},
		Casks:    map[string]bool{},
		Taps:     map[string]bool{},
		MAS:      map[string]bool{"497799835": true},
	}
	addNames(inst.Formulae, "git\nhashicorp/tap/terraform\n")
	addNames(inst.Casks, "docker\n")
	addNames(inst.Taps, "homebrew/bundle\n")

	got := MissingItems(items, inst)
	want := []BrewfileItem{
		{Type: "brew", Name: "ripgrep"},
		{Type: "cask", Name: "raycast"},
		{Type: "mas", Name: "Things", RawLine: `mas "Things", id: 904280696`},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("MissingItems = %+v, want %+v", got, want)
	}
	if s := FormatMissingItems(got); s != "brew ripgrep, cask raycast, mas Things" {
		t.Errorf("FormatMissingItems = %q", s)
	}
}

func TestParseMASAccount(t *testing.T) {
	if s, k := parseMASAccount("user@example.com\n", nil); !s || !k {
		t.Errorf("email output should be signed in, got %v %v", s, k)
	}
	if s, k := parseMASAccount("Error: Not signed in", errors.New("exit 1")); s || !k {
		t.Errorf("not signed in should be known false, got %v %v", s, k)
	}
	if _, k := parseMASAccount("Error: Unexpected argument 'account'", errors.New("exit 64")); k {
		t.Error("unsupported account command should be unknown")
	}
}

func TestMASSignInGate(t *testing.T) {
	g := &masSignInGate{checkFor: func() (bool, bool) { return false, true }}
	if g.allow() {
		t.Fatal("gate should block when sign-in is known missing")
	}

	g = &masSignInGate{checkFor: func() (bool, bool) { return false, false }}
	if !g.allow() {
		t.Fatal("gate should allow when sign-in state is unknown")
	}
	if !g.recordFailure("Error: Not signed in to the App Store") {
		t.Fatal("sign-in failure not detected")
	}
	if g.allow() {
		t.Fatal("gate should block after a sign-in failure")
	}
}

func TestCreateFilteredBrewfileRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "Brewfile")
	items := []BrewfileItem{{RawLine: `brew "git"`}, {RawLine: `cask "raycast"`}}
	if err := CreateFilteredBrewfile(items, p); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "brew \"git\"\ncask \"raycast\"\n" {
		t.Fatalf("unexpected Brewfile contents %q", raw)
	}
}

func TestMASNotOwnedAndGetHelp(t *testing.T) {
	if !IsMASNotOwnedError("Error: App 497799835 has not been purchased; use mas get") {
		t.Fatal("not-purchased error not detected")
	}
	if IsMASNotOwnedError("Error: network unreachable") {
		t.Fatal("network error misdetected as not owned")
	}
	if !parseMASGetHelp("OVERVIEW: Get & install free apps\n\nUSAGE: mas get [--force] <app-id> ...") {
		t.Fatal("mas 7 get help not recognised")
	}
	if parseMASGetHelp("OVERVIEW: Mac App Store command-line interface\n\nUSAGE: mas <subcommand>") {
		t.Fatal("generic help must not count as get support")
	}
}
