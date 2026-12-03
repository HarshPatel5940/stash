package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/harshpatel5940/stash/internal/dashboard"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	startPort   int
	startNoOpen bool
)

var startCmd = &cobra.Command{
	Use:     "start",
	Aliases: []string{"ui", "dashboard"},
	Short:   "Launch the local Stash web dashboard UI",
	Long: `Starts a lightweight, localhost-only web dashboard embedded directly
inside the Stash binary (zero Electron bloat, works offline, protected by a
random per-session token) and opens it in your browser.

Gives you a friendly Mac Control Center for:
  - Reset Readiness Flight Deck & Disk/Bloat Forensics
  - 1-click Backups (+ Git WIP Vault) & 3-Phase Phoenix Restore
  - External Drive Auto-Sync & Rescue Kit management
  - Passphrase Key Escrow & Printable QR Recovery Card
  - macOS Post-Reset Privacy Concierge & Secret-Redacted Debug Logs`,
	RunE: runStart,
}

func init() {
	rootCmd.AddCommand(startCmd)
	startCmd.Flags().IntVarP(&startPort, "port", "p", 7827, "Localhost port for the dashboard (falls back automatically if busy)")
	startCmd.Flags().BoolVar(&startNoOpen, "no-open", false, "Do not automatically open the browser")
}

func runStart(cmd *cobra.Command, args []string) error {
	exe, _ := os.Executable()
	srv, err := dashboard.NewServer(dashboard.Options{
		Port:      startPort,
		StashBin:  exe,
		Version:   Version,
		DebugMode: globalDebug || globalDebugLog != "",
	})
	if err != nil {
		return fmt.Errorf("failed to initialize dashboard: %w", err)
	}

	url, err := srv.Start()
	if err != nil {
		return err
	}

	ui.PrintSuccess("Stash Dashboard running (localhost only)")
	fmt.Printf("  URL : %s\n", url)
	ui.PrintDim("  Press Ctrl+C to stop the dashboard server.")

	if !startNoOpen {
		openBrowser(url)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	fmt.Println()
	ui.PrintInfo("Shutting down Stash Dashboard...")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := srv.Shutdown(ctx); err != nil {
		debuglog.Warnf("dashboard", "shutdown error: %v", err)
	}
	return nil
}

func openBrowser(url string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		c = exec.Command("open", url)
	case "linux":
		c = exec.Command("xdg-open", url)
	default:
		return
	}
	_ = c.Start()
}
