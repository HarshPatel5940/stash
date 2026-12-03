package cmd

import (
	"fmt"
	"os"

	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var logsCmd = &cobra.Command{
	Use:   "logs",
	Short: "View and manage saved debug logs",
	Long: `Lists, inspects, and cleans up secret-redacted debug logs generated
when running stash commands with --debug or --debug-log.`,
	RunE: runLogsList,
}

var logsLatestCmd = &cobra.Command{
	Use:   "latest",
	Short: "Print the most recent debug log",
	RunE:  runLogsLatest,
}

var logsCleanCmd = &cobra.Command{
	Use:   "clean",
	Short: "Delete all saved debug logs",
	RunE:  runLogsClean,
}

var logsPathOnly bool

func init() {
	rootCmd.AddCommand(logsCmd)
	logsCmd.AddCommand(logsLatestCmd)
	logsCmd.AddCommand(logsCleanCmd)

	logsLatestCmd.Flags().BoolVar(&logsPathOnly, "path", false, "Print only the path to the latest debug log")
}

func runLogsList(cmd *cobra.Command, args []string) error {
	dir, err := debuglog.DefaultLogDir()
	if err != nil {
		return err
	}
	logs, err := debuglog.ListLogs(dir)
	if err != nil {
		return err
	}
	if len(logs) == 0 {
		ui.PrintInfo("No debug logs found in %s", dir)
		ui.PrintDim("  Run any command with --debug to capture a diagnostic log")
		return nil
	}

	ui.PrintHeader(fmt.Sprintf("Debug logs (%d) in %s", len(logs), dir))
	var rows [][]string
	for i, l := range logs {
		rows = append(rows, []string{
			fmt.Sprintf("%d", i+1),
			l.Name,
			ui.FormatBytes(l.Size),
			l.ModTime.Format("2006-01-02 15:04:05"),
		})
	}
	ui.PrintTable([]string{"#", "FILE", "SIZE", "MODIFIED"}, rows)
	ui.PrintDim("\nView latest: stash logs latest  |  Share safely (secrets are redacted)")
	return nil
}

func runLogsLatest(cmd *cobra.Command, args []string) error {
	logs, err := debuglog.ListLogs("")
	if err != nil {
		return err
	}
	if len(logs) == 0 {
		ui.PrintInfo("No debug logs found")
		return nil
	}
	latest := logs[0]
	if logsPathOnly {
		fmt.Println(latest.Path)
		return nil
	}
	data, err := os.ReadFile(latest.Path)
	if err != nil {
		return fmt.Errorf("failed to read log %s: %w", latest.Path, err)
	}
	fmt.Printf("# %s\n", latest.Path)
	fmt.Print(string(data))
	return nil
}

func runLogsClean(cmd *cobra.Command, args []string) error {
	logs, err := debuglog.ListLogs("")
	if err != nil {
		return err
	}
	if len(logs) == 0 {
		ui.PrintInfo("No debug logs to clean")
		return nil
	}
	removed := 0
	for _, l := range logs {
		if err := os.Remove(l.Path); err == nil {
			removed++
		}
	}
	ui.PrintSuccess("Removed %d debug log(s)", removed)
	return nil
}
