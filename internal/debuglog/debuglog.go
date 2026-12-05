// Package debuglog provides structured, secret-redacted diagnostic logging
// written to disk when --debug or --debug-log is enabled, so users can safely
// attach logs to bug reports and feature feedback.
package debuglog

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	mu        sync.Mutex
	logFile   *os.File
	logPath   string
	enabled   bool
	startTime time.Time
)

var redactionPatterns = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`AGE-SECRET-KEY-1[A-Za-z0-9]+`), "[REDACTED_AGE_KEY]"},
	{regexp.MustCompile(`AKIA[0-9A-Z]{16}`), "[REDACTED_AWS_KEY]"},
	{regexp.MustCompile(`(?:ghp_|gho_|ghu_|ghs_|ghr_|github_pat_)[A-Za-z0-9_]+`), "[REDACTED_GH_TOKEN]"},
	{regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`), "[REDACTED_API_KEY]"},
	{regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`), "Bearer [REDACTED]"},
	{regexp.MustCompile(`(?i)(password|passphrase|secret|token|api_key|apikey)(\s*[:=]\s*)(\S+)`), "${1}${2}[REDACTED]"},
	// "--passphrase hunter2" as it appears in logged argv slices.
	{regexp.MustCompile(`(?i)(--(?:password|passphrase|secret|token)\s+)([^\s\]]+)`), "${1}[REDACTED]"},
}

// Redact removes sensitive credentials, keys, and tokens from log text so debug
// logs are safe to share in GitHub issues.
func Redact(s string) string {
	out := s
	for _, p := range redactionPatterns {
		out = p.re.ReplaceAllString(out, p.repl)
	}
	return out
}

// RedactArgs redacts each argument and, for sensitive flags given as
// separate words ("--passphrase", "secret"), the value that follows.
func RedactArgs(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = Redact(a)
		if i > 0 && isSensitiveFlag(args[i-1]) {
			out[i] = "[REDACTED]"
		}
	}
	return out
}

func isSensitiveFlag(a string) bool {
	switch strings.ToLower(a) {
	case "--passphrase", "--password", "--secret", "--token":
		return true
	}
	return false
}

// DefaultLogDir returns ~/.stash/logs.
func DefaultLogDir() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(homeDir, ".stash", "logs"), nil
}

// Init opens a debug log file and writes an environment/diagnostics header.
// If customPath is empty, a timestamped log file is created in ~/.stash/logs.
func Init(customPath, version, command string, args []string) (string, error) {
	mu.Lock()
	defer mu.Unlock()

	if logFile != nil {
		_ = logFile.Close()
		logFile = nil
	}

	target := strings.TrimSpace(customPath)
	if target == "" {
		dir, err := DefaultLogDir()
		if err != nil {
			return "", fmt.Errorf("failed to resolve log dir: %w", err)
		}
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", fmt.Errorf("failed to create log dir: %w", err)
		}
		safeCmd := sanitizeFilename(command)
		if safeCmd == "" {
			safeCmd = "stash"
		}
		name := fmt.Sprintf("stash-%s-%s.log", time.Now().Format("2006-01-02-150405"), safeCmd)
		target = filepath.Join(dir, name)
	} else {
		if strings.HasPrefix(target, "~") {
			if homeDir, err := os.UserHomeDir(); err == nil {
				target = filepath.Join(homeDir, target[1:])
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return "", fmt.Errorf("failed to create parent directory for log: %w", err)
		}
	}

	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return "", fmt.Errorf("failed to open debug log %s: %w", target, err)
	}

	logFile = f
	logPath = target
	enabled = true
	startTime = time.Now()

	writeHeaderLocked(version, command, args)
	return target, nil
}

func writeHeaderLocked(version, command string, args []string) {
	if logFile == nil {
		return
	}
	sanitizedArgs := RedactArgs(args)
	macVer := detectOSVersion()

	fmt.Fprintf(logFile, "============================================================\n")
	fmt.Fprintf(logFile, "Stash Debug Log (secrets automatically redacted)\n")
	fmt.Fprintf(logFile, "============================================================\n")
	fmt.Fprintf(logFile, "Timestamp : %s\n", startTime.Format(time.RFC3339))
	fmt.Fprintf(logFile, "Version   : %s\n", version)
	fmt.Fprintf(logFile, "OS / Arch : %s/%s\n", runtime.GOOS, runtime.GOARCH)
	if macVer != "" {
		fmt.Fprintf(logFile, "OS Detail : %s\n", macVer)
	}
	fmt.Fprintf(logFile, "Go        : %s\n", runtime.Version())
	fmt.Fprintf(logFile, "Command   : %s\n", command)
	fmt.Fprintf(logFile, "Args      : %s\n", strings.Join(sanitizedArgs, " "))
	fmt.Fprintf(logFile, "============================================================\n")
}

func detectOSVersion() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	prod, err := exec.Command("sw_vers", "-productVersion").Output()
	if err != nil {
		return ""
	}
	build, _ := exec.Command("sw_vers", "-buildVersion").Output()
	ver := strings.TrimSpace(string(prod))
	bld := strings.TrimSpace(string(build))
	if bld != "" {
		return fmt.Sprintf("macOS %s (%s)", ver, bld)
	}
	return fmt.Sprintf("macOS %s", ver)
}

func sanitizeFilename(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '/' {
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// Enabled reports whether debug file logging is currently active.
func Enabled() bool {
	mu.Lock()
	defer mu.Unlock()
	return enabled && logFile != nil
}

// Path returns the active debug log file path, or empty string if inactive.
func Path() string {
	mu.Lock()
	defer mu.Unlock()
	return logPath
}

// Logf writes a redacted, timestamped log entry if debug logging is active.
func Logf(level, component, format string, args ...any) {
	mu.Lock()
	defer mu.Unlock()
	if !enabled || logFile == nil {
		return
	}
	msg := Redact(fmt.Sprintf(format, args...))
	msg = strings.TrimRight(msg, "\r\n")
	if component == "" {
		component = "stash"
	}
	ts := time.Now().Format("2006-01-02T15:04:05.000Z07:00")
	fmt.Fprintf(logFile, "[%s] [%-5s] [%s] %s\n", ts, strings.ToUpper(level), component, msg)
}

// Debugf writes a DEBUG entry.
func Debugf(component, format string, args ...any) {
	Logf("DEBUG", component, format, args...)
}

// Infof writes an INFO entry.
func Infof(component, format string, args ...any) {
	Logf("INFO", component, format, args...)
}

// Warnf writes a WARN entry.
func Warnf(component, format string, args ...any) {
	Logf("WARN", component, format, args...)
}

// Errorf writes an ERROR entry.
func Errorf(component, format string, args ...any) {
	Logf("ERROR", component, format, args...)
}

// Close writes a completion summary and closes the log file.
func Close(exitErr error) string {
	mu.Lock()
	defer mu.Unlock()
	if !enabled || logFile == nil {
		return ""
	}
	elapsed := time.Since(startTime).Round(time.Millisecond)
	status := "OK"
	if exitErr != nil {
		status = fmt.Sprintf("ERROR: %s", Redact(exitErr.Error()))
	}
	fmt.Fprintf(logFile, "============================================================\n")
	fmt.Fprintf(logFile, "Finished  : %s (duration: %s)\n", time.Now().Format(time.RFC3339), elapsed)
	fmt.Fprintf(logFile, "Status    : %s\n", status)
	fmt.Fprintf(logFile, "============================================================\n")

	savedPath := logPath
	_ = logFile.Close()
	logFile = nil
	enabled = false
	logPath = ""
	return savedPath
}

// LogFileInfo describes a saved debug log file on disk.
type LogFileInfo struct {
	Name    string
	Path    string
	Size    int64
	ModTime time.Time
}

// ListLogs returns saved debug log files sorted newest-first.
func ListLogs(dir string) ([]LogFileInfo, error) {
	if dir == "" {
		var err error
		dir, err = DefaultLogDir()
		if err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var logs []LogFileInfo
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		logs = append(logs, LogFileInfo{
			Name:    e.Name(),
			Path:    filepath.Join(dir, e.Name()),
			Size:    info.Size(),
			ModTime: info.ModTime(),
		})
	}
	sort.Slice(logs, func(i, j int) bool {
		return logs[i].ModTime.After(logs[j].ModTime)
	})
	return logs, nil
}
