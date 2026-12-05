package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// Report card statuses.
const (
	StatusPass = "pass"
	StatusFail = "fail"
	StatusWarn = "warn"
	StatusSkip = "skipped"
)

// ReportItem is one line of the end-of-restore checklist.
type ReportItem struct {
	Name   string
	Status string
	Detail string
}

// ReportCard collects a pass/fail/skipped checklist across restore steps and
// prints it once at the end. Safe for concurrent use.
type ReportCard struct {
	mu    sync.Mutex
	items []ReportItem
	index map[string]int
}

// NewReportCard returns an empty report card.
func NewReportCard() *ReportCard {
	return &ReportCard{index: map[string]int{}}
}

// Add records (or replaces) the line for name. A nil card ignores the call so
// helpers can be used without a card.
func (r *ReportCard) Add(name, status, detail string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if i, ok := r.index[name]; ok {
		r.items[i] = ReportItem{name, status, detail}
		return
	}
	r.index[name] = len(r.items)
	r.items = append(r.items, ReportItem{name, status, detail})
}

// Items returns a copy of the recorded lines in insertion order.
func (r *ReportCard) Items() []ReportItem {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ReportItem(nil), r.items...)
}

// Status returns the status recorded for name ("" if none).
func (r *ReportCard) Status(name string) string {
	for _, it := range r.Items() {
		if it.Name == name {
			return it.Status
		}
	}
	return ""
}

// ManualSteps are things no tool can restore for the user.
var ManualSteps = []string{
	"Sign in to iCloud / Keychain (passwords, Wi-Fi, passkeys sync from there)",
	"Grant privacy permissions (Accessibility, Full Disk Access, Screen Recording): run 'stash finish'",
	"Sign in to the App Store if Mac App Store apps were skipped",
	"Re-link 2FA / authenticator apps and hardware keys",
}

// Print writes the checklist and manual steps to stdout.
func (r *ReportCard) Print() {
	r.Fprint(os.Stdout)
}

// Fprint writes the checklist and manual steps to w.
func (r *ReportCard) Fprint(w io.Writer) {
	items := r.Items()
	if len(items) == 0 {
		return
	}
	width := 0
	for _, it := range items {
		if len(it.Name) > width {
			width = len(it.Name)
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, accentStyle.Render("Restore report card"))
	for _, it := range items {
		icon, label := statusIcon(it.Status)
		line := fmt.Sprintf("  %s %-*s  %-7s", icon, width, it.Name, label)
		if it.Detail != "" {
			line += "  " + dimStyle.Render(it.Detail)
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, boldStyle.Render("Manual steps left"))
	for _, s := range ManualSteps {
		fmt.Fprintf(w, "  - %s\n", s)
	}
}

func statusIcon(status string) (string, string) {
	switch status {
	case StatusPass:
		return IconSuccess, "pass"
	case StatusFail:
		return IconError, "fail"
	case StatusWarn:
		return IconWarning, "warn"
	default:
		return dimStyle.Render("-"), "skipped"
	}
}
