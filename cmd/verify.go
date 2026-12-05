package cmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/preflight"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	verifyDecryptKey string
	verifyPassphrase string
)

var verifyCmd = &cobra.Command{
	Use:   "verify [backup-id|name]",
	Short: "Decrypt and verify integrity + checksums of a backup",
	Long: `Verifies that a backup can actually be decrypted with your key (or
passphrase escrow), extracts cleanly, and passes SHA-256 checksum validation
for every recorded file. Run before wiping your Mac!`,
	Args: cobra.MaximumNArgs(1),
	RunE: runVerify,
}

func init() {
	rootCmd.AddCommand(verifyCmd)
	verifyCmd.Flags().StringVarP(&verifyDecryptKey, "decrypt-key", "k", "", "Path to decryption key (default: ~/.stash.key)")
	verifyCmd.Flags().StringVar(&verifyPassphrase, "passphrase", "", "Recovery passphrase (uses stash-key.age escrow if keyfile missing)")
}

func runVerify(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	backupRef := "1"
	if len(args) > 0 {
		backupRef = args[0]
	}

	resolved, err := resolveBackupInput(backupRef, cfg.BackupDir)
	if err != nil {
		return err
	}

	keyPath := strings.TrimSpace(verifyDecryptKey)
	if keyPath == "" {
		keyPath = cfg.EncryptionKey
	}
	escrowPath := crypto.FindEscrowNearby(resolved.Path, cfg.BackupDir)

	spinner := ui.NewSpinner("Verifying " + filepath.Base(resolved.Path))
	spinner.Start()

	debuglog.Infof("verify", "verifying backup=%s key=%s escrow=%s", resolved.Path, keyPath, escrowPath)
	res, err := preflight.VerifyBackup(resolved.Path, keyPath, passphraseOrEnv(verifyPassphrase), escrowPath)
	if err != nil {
		spinner.Fail()
		debuglog.Errorf("verify", "verify failed: %v", err)
		return fmt.Errorf("verification failed: %w", err)
	}
	spinner.Stop()

	if res.OK() {
		ui.PrintSuccess("Verified: %s is intact and decryptable!", filepath.Base(res.BackupPath))
	} else {
		ui.PrintError("Verification found issues in %s", filepath.Base(res.BackupPath))
	}

	fmt.Printf("  Host / Type : %s (%s)\n", res.Hostname, res.BackupType)
	fmt.Printf("  Files       : %d tracked, %d SHA-256 checksums verified\n", res.TotalFiles, res.VerifiedChecksums)
	fmt.Printf("  Contents    : Brewfile=%v  GitRepos=%v  DevConfigs=%v  AppUsage=%v\n",
		res.HasBrewfile, res.HasGitRepos, res.HasDevConfigs, res.HasAppUsage)

	if len(res.MissingFiles) > 0 {
		ui.PrintWarning("Missing from archive (%d): %s", len(res.MissingFiles), strings.Join(res.MissingFiles, ", "))
	}
	if len(res.MismatchedFiles) > 0 {
		ui.PrintError("Checksum mismatches (%d): %s", len(res.MismatchedFiles), strings.Join(res.MismatchedFiles, ", "))
	}
	if !res.OK() {
		return fmt.Errorf("backup verification failed")
	}
	return nil
}
