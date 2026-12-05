package debuglog

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedact(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "age secret key",
			input: "key is AGE-SECRET-KEY-1QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ",
			want:  "key is [REDACTED_AGE_KEY]",
		},
		{
			name:  "aws access key",
			input: "aws=AKIAIOSFODNN7EXAMPLE",
			want:  "aws=[REDACTED_AWS_KEY]",
		},
		{
			name:  "github token",
			input: "tok ghp_abc123XYZ7890",
			want:  "tok [REDACTED_GH_TOKEN]",
		},
		{
			name:  "bearer token",
			input: "Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.abc.def",
			want:  "Authorization: Bearer [REDACTED]",
		},
		{
			name:  "passphrase assignment",
			input: "passphrase=supersecretvalue123",
			want:  "passphrase=[REDACTED]",
		},
		{
			name:  "safe text untouched",
			input: "backed up 42 files in 1.2s",
			want:  "backed up 42 files in 1.2s",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.input)
			if got != tc.want {
				t.Fatalf("Redact(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestInitWriteCloseAndList(t *testing.T) {
	tmpDir := t.TempDir()
	target := filepath.Join(tmpDir, "test-debug.log")

	p, err := Init(target, "1.5.0", "stash backup", []string{"backup", "--debug"})
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if p != target {
		t.Fatalf("expected path %s, got %s", target, p)
	}
	if !Enabled() {
		t.Fatalf("expected Enabled() == true")
	}

	Infof("backup", "starting backup with token=supersecret123")
	Warnf("git", "repo dirty")
	saved := Close(errors.New("simulated error with AGE-SECRET-KEY-1ABCDEF123456"))
	if saved != target {
		t.Fatalf("expected Close to return %s, got %s", target, saved)
	}
	if Enabled() {
		t.Fatalf("expected Enabled() == false after Close")
	}

	raw, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("failed reading log: %v", err)
	}
	content := string(raw)
	if strings.Contains(content, "supersecret123") {
		t.Fatalf("secret leaked into debug log:\n%s", content)
	}
	if strings.Contains(content, "AGE-SECRET-KEY-1ABCDEF123456") {
		t.Fatalf("age key leaked into debug log:\n%s", content)
	}
	if !strings.Contains(content, "[REDACTED]") || !strings.Contains(content, "[REDACTED_AGE_KEY]") {
		t.Fatalf("expected redaction markers in log:\n%s", content)
	}

	logs, err := ListLogs(tmpDir)
	if err != nil {
		t.Fatalf("ListLogs failed: %v", err)
	}
	if len(logs) != 1 || logs[0].Name != "test-debug.log" {
		t.Fatalf("unexpected logs list: %+v", logs)
	}
}

func TestRedactPassphraseFlag(t *testing.T) {
	got := RedactArgs([]string{"restore", "1", "--passphrase", "hunter2", "-v"})
	if got[3] != "[REDACTED]" || got[4] != "-v" {
		t.Fatalf("RedactArgs = %v", got)
	}
	msg := Redact("args=[restore 1 --passphrase hunter2 -v]")
	if strings.Contains(msg, "hunter2") {
		t.Fatalf("passphrase leaked: %s", msg)
	}
}
