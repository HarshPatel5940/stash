package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var Version = "2.1.3"

// launchd (the drive auto-sync LaunchAgent) starts us with a minimal PATH that
// has no Homebrew, so brew/mas/code/npm look "not installed" and their lists are
// silently skipped from backups. Make sure the usual locations are searched.
func init() {
	ensureToolPaths()
}

func ensureToolPaths() {
	path := os.Getenv("PATH")
	have := map[string]bool{}
	for _, d := range strings.Split(path, string(os.PathListSeparator)) {
		have[d] = true
	}
	for _, d := range []string{"/opt/homebrew/bin", "/opt/homebrew/sbin", "/usr/local/bin", "/usr/local/sbin"} {
		if have[d] {
			continue
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			path = path + string(os.PathListSeparator) + d
		}
	}
	_ = os.Setenv("PATH", path)
}

var (
	globalDebug    bool
	globalDebugLog string
)

var rootCmd = &cobra.Command{
	Use:   "stash",
	Short: "A Mac backup & reset toolkit",
	Long: `Stash is a Go CLI toolkit that helps you safely reset your Mac
and restore to a clean, fast state with all apps, configs, and secrets intact.

It covers the full Mac reset lifecycle:
  - Pre-flight audit, APFS/System Data bloat forensics, & archive verification
  - Encrypted backups (age + passphrase key escrow & QR recovery cards)
  - Auto-syncing external rescue drives (macOS StartOnMount + self-bootstrapping restore)
  - Phoenix phased restore with Spotlight app-usage pruning & repo/.env/WIP re-hydration
  - Post-reset macOS privacy permission concierge (stash finish)

Pass --debug (or --debug-log <path>) on any command to record a secret-redacted
diagnostic log you can attach to bug reports.`,
	Version: Version,
	PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
		envDebug := strings.EqualFold(os.Getenv("STASH_DEBUG"), "1") ||
			strings.EqualFold(os.Getenv("STASH_DEBUG"), "true")
		if globalDebug || strings.TrimSpace(globalDebugLog) != "" || envDebug {
			_, err := debuglog.Init(globalDebugLog, Version, cmd.CommandPath(), os.Args[1:])
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: could not initialize debug log: %v\n", err)
			} else {
				ui.LogHook = func(level, msg string) {
					debuglog.Logf(level, "ui", "%s", msg)
				}
				debuglog.Infof("cmd", "invoked %s", cmd.CommandPath())
			}
		}
		return nil
	},
}

func Execute() {
	err := rootCmd.Execute()
	if savedLog := debuglog.Close(err); savedLog != "" {
		ui.LogHook = nil
		fmt.Fprintf(os.Stderr, "\nDebug log saved: %s (secrets redacted — safe to share in issues)\n", savedLog)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func init() {
	rootCmd.CompletionOptions.DisableDefaultCmd = false
	rootCmd.SilenceErrors = true
	rootCmd.SilenceUsage = true

	rootCmd.PersistentFlags().BoolVar(&globalDebug, "debug", false, "Save secret-redacted debug log to ~/.stash/logs/")
	rootCmd.PersistentFlags().StringVar(&globalDebugLog, "debug-log", "", "Write secret-redacted debug log to a specific file path (implies --debug)")
}
