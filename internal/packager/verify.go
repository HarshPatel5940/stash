package packager

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

// InstalledSet is a snapshot of what Homebrew and mas report as installed.
type InstalledSet struct {
	Formulae map[string]bool
	Casks    map[string]bool
	Taps     map[string]bool
	MAS      map[string]bool // App Store IDs
}

// LoadInstalledSet queries brew and mas once for everything installed.
// Missing tools simply yield empty sets.
func LoadInstalledSet() InstalledSet {
	set := InstalledSet{
		Formulae: map[string]bool{},
		Casks:    map[string]bool{},
		Taps:     map[string]bool{},
		MAS:      map[string]bool{},
	}
	if commandExists("brew") {
		addNames(set.Formulae, commandOutput("brew", "list", "--formula", "--full-name"))
		addNames(set.Casks, commandOutput("brew", "list", "--cask", "--full-name"))
		addNames(set.Taps, commandOutput("brew", "tap"))
	}
	if commandExists("mas") {
		for _, line := range strings.Split(commandOutput("mas", "list"), "\n") {
			if f := strings.Fields(line); len(f) > 0 {
				set.MAS[f[0]] = true
			}
		}
	}
	return set
}

func commandOutput(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}
	return string(out)
}

// addNames records every whitespace-separated token plus its short form
// (the part after the last "/"), so tap-qualified names match either way.
func addNames(dst map[string]bool, out string) {
	for _, tok := range strings.Fields(out) {
		tok = strings.ToLower(tok)
		dst[tok] = true
		dst[shortName(tok)] = true
	}
}

func shortName(name string) string {
	if idx := strings.LastIndex(name, "/"); idx != -1 {
		return name[idx+1:]
	}
	return name
}

// MissingItems returns the Brewfile entries not present in installed.
func MissingItems(items []BrewfileItem, installed InstalledSet) []BrewfileItem {
	var missing []BrewfileItem
	for _, it := range items {
		name := strings.ToLower(strings.TrimSpace(it.Name))
		var ok bool
		switch it.Type {
		case "brew":
			ok = installed.Formulae[name] || installed.Formulae[shortName(name)]
		case "cask":
			ok = installed.Casks[name] || installed.Casks[shortName(name)]
		case "tap":
			ok = installed.Taps[name]
		case "mas":
			id := extractMASID(it.RawLine)
			ok = id != "" && installed.MAS[id]
		default:
			continue
		}
		if !ok {
			missing = append(missing, it)
		}
	}
	return missing
}

// FindMissingBrewfileItems checks the live system for entries in items that
// are still not installed after a restore.
func FindMissingBrewfileItems(items []BrewfileItem) []BrewfileItem {
	if len(items) == 0 {
		return nil
	}
	return MissingItems(items, LoadInstalledSet())
}

// FormatMissingItems renders entries as "cask foo, brew bar" for summaries.
func FormatMissingItems(items []BrewfileItem) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf("%s %s", it.Type, it.Name))
	}
	return strings.Join(parts, ", ")
}

// MASSignInStatus reports whether the user is signed in to the App Store.
// known is false when mas cannot tell (mas 1.8.7+ / 2.x removed or broke
// "mas account" on recent macOS); callers should then try and detect
// sign-in failures from install output instead.
func MASSignInStatus() (signedIn, known bool) {
	if !commandExists("mas") {
		return false, false
	}
	out, err := exec.Command("mas", "account").CombinedOutput()
	return parseMASAccount(string(out), err)
}

func parseMASAccount(out string, err error) (signedIn, known bool) {
	lower := strings.ToLower(strings.TrimSpace(out))
	if strings.Contains(lower, "not signed in") || strings.Contains(lower, "no account") {
		return false, true
	}
	if err == nil && strings.Contains(lower, "@") {
		return true, true
	}
	return false, false
}

// IsMASSignInError reports whether mas install output indicates that the
// App Store account is not signed in.
func IsMASSignInError(out string) bool {
	lower := strings.ToLower(out)
	for _, needle := range []string{
		"not signed in",
		"sign in to the app store",
		"signed out",
		"no account",
		"not logged in",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

// IsMASNotOwnedError reports whether mas install failed because the app was
// never obtained ("gotten"/purchased) with the signed-in Apple ID.
func IsMASNotOwnedError(out string) bool {
	lower := strings.ToLower(out)
	for _, needle := range []string{
		"not purchased",
		"has not been purchased",
		"not been gotten",
		"never been gotten",
		"not gotten",
		"no previous purchase",
		"not owned",
		"mas get",
		"mas purchase",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

var (
	masGetOnce      sync.Once
	masGetSupported bool
)

// masSupportsGet reports whether the installed mas has the "get" subcommand
// (mas 2+; older versions call it "purchase" with different semantics).
func masSupportsGet() bool {
	masGetOnce.Do(func() {
		if !commandExists("mas") {
			return
		}
		// "mas help <unknown>" exits 0 too, so check the usage line itself.
		out, _ := exec.Command("mas", "help", "get").CombinedOutput()
		masGetSupported = parseMASGetHelp(string(out))
	})
	return masGetSupported
}

func parseMASGetHelp(out string) bool {
	return strings.Contains(strings.ToLower(out), "usage: mas get")
}

// masSignInGate tracks App Store sign-in during a batch of mas installs so
// that, once sign-in is known to be missing, remaining apps are skipped with
// one clear warning instead of failing one by one.
type masSignInGate struct {
	checked  bool
	blocked  bool
	warned   bool
	skipped  []string
	checkFor func() (bool, bool)
}

func newMASSignInGate() *masSignInGate {
	return &masSignInGate{checkFor: MASSignInStatus}
}

// allow reports whether a mas install should be attempted.
func (g *masSignInGate) allow() bool {
	if !g.checked {
		g.checked = true
		if signedIn, known := g.checkFor(); known && !signedIn {
			g.blocked = true
		}
	}
	return !g.blocked
}

// recordFailure inspects install output; returns true if it was a sign-in error.
func (g *masSignInGate) recordFailure(out string) bool {
	if IsMASSignInError(out) {
		g.blocked = true
		return true
	}
	return false
}

func (g *masSignInGate) skip(label string) {
	g.skipped = append(g.skipped, label)
}

// printWarning emits one summary line for skipped App Store installs.
func (g *masSignInGate) printWarning() {
	if len(g.skipped) == 0 || g.warned {
		return
	}
	g.warned = true
	fmt.Printf("  ⚠ Not signed in to the App Store: skipped %d Mac App Store app(s): %s\n",
		len(g.skipped), strings.Join(g.skipped, ", "))
	fmt.Println("    Sign in via App Store.app, then re-run the restore or 'mas install <id>'.")
}
