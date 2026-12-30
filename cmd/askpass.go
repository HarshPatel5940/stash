package cmd

import (
	"fmt"

	"github.com/harshpatel5940/stash/internal/packager"
	"github.com/spf13/cobra"
)

// askpassCmd is an internal hidden helper invoked by SUDO_ASKPASS during
// privileged Homebrew cask installs. It fetches the in-memory admin password
// from the active AskpassSession Unix domain socket and writes it to stdout.
var askpassCmd = &cobra.Command{
	Use:    "__askpass <socket-path> <nonce>",
	Short:  "Internal SUDO_ASKPASS socket client",
	Hidden: true,
	Args:   cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		pw, err := packager.ReadAskpassSocket(args[0], args[1])
		if err != nil {
			return err
		}
		fmt.Println(pw)
		return nil
	},
}

func init() {
	rootCmd.AddCommand(askpassCmd)
}
