package loginshell

import "testing"

func TestParseUserShell(t *testing.T) {
	if got := parseUserShell("UserShell: /opt/homebrew/bin/fish\n"); got != "/opt/homebrew/bin/fish" {
		t.Fatalf("got %q", got)
	}
	if parseUserShell("nothing here") != "" {
		t.Fatal("expected empty")
	}
}
