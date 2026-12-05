package ui

import (
	"bytes"
	"strings"
	"testing"
)

func TestReportCard(t *testing.T) {
	r := NewReportCard()
	r.Add("Login shell", StatusPass, "/opt/homebrew/bin/fish")
	r.Add("Homebrew", StatusFail, "2 missing")
	r.Add("Login shell", StatusSkip, "replaced")
	if len(r.Items()) != 2 || r.Status("Login shell") != StatusSkip {
		t.Fatalf("Add should replace existing lines: %+v", r.Items())
	}
	var buf bytes.Buffer
	r.Fprint(&buf)
	out := buf.String()
	for _, want := range []string{"Restore report card", "Homebrew", "fail", "2 missing", "Manual steps left", "stash finish"} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
	var nilCard *ReportCard
	nilCard.Add("x", StatusPass, "") // must not panic
}
