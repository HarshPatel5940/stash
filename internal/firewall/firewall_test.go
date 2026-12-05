package firewall

import (
	"reflect"
	"testing"
)

var validFlags = map[string]bool{
	"--setglobalstate":    true,
	"--setblockall":       true,
	"--setstealthmode":    true,
	"--setallowsigned":    true,
	"--setallowsignedapp": true,
	"--add":               true,
	"--remove":            true,
	"--blockapp":          true,
	"--unblockapp":        true,
}

func TestRestoreCommands(t *testing.T) {
	state := State{
		GlobalEnabled:  true,
		StealthMode:    false,
		BlockAll:       false,
		AllowSigned:    true,
		AllowSignedApp: false,
		LoggingMode:    true,
		Apps: []AppRule{
			{Path: "/Applications/A.app", Allowed: true},
			{Path: "/Applications/B.app", Allowed: false},
			{Path: "/Applications/Missing.app", Allowed: true},
		},
	}
	exists := func(p string) bool { return p != "/Applications/Missing.app" }

	got := restoreCommands(state, exists)
	want := [][]string{
		{"--setglobalstate", "on"},
		{"--setstealthmode", "off"},
		{"--setblockall", "off"},
		{"--setallowsigned", "on"},
		{"--setallowsignedapp", "off"},
		{"--add", "/Applications/A.app"},
		{"--unblockapp", "/Applications/A.app"},
		{"--add", "/Applications/B.app"},
		{"--blockapp", "/Applications/B.app"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("restoreCommands mismatch\n got: %v\nwant: %v", got, want)
	}

	for _, args := range got {
		if !validFlags[args[0]] {
			t.Errorf("flag %q is not accepted by socketfilterfw", args[0])
		}
		if len(args) != 2 {
			t.Errorf("expected flag plus one value, got %v", args)
		}
	}
}

func TestParseEnabled(t *testing.T) {
	cases := map[string]bool{
		"Firewall is enabled. (State = 1)\n":               true,
		"Firewall is disabled. (State = 0)\n":              false,
		"Firewall has block all state set to disabled.\n":  false,
		"Firewall has block all state set to enabled.\n":   true,
		"Firewall stealth mode is on\n":                    true,
		"Firewall stealth mode is off\n":                   false,
		"usage: socketfilterfw [-h] ... is enabled or not": false,
		"": false,
	}
	for in, want := range cases {
		if got := parseEnabled(in); got != want {
			t.Errorf("parseEnabled(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestParseAllowSigned(t *testing.T) {
	out := "Automatically allow built-in signed software ENABLED.\nAutomatically allow downloaded signed software DISABLED.\n"
	b, d := parseAllowSigned(out)
	if !b || d {
		t.Fatalf("got builtin=%v downloaded=%v, want true/false", b, d)
	}
}
