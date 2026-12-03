package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/qrcode"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var (
	keyQRPublic       bool
	keyEscrowOutput   string
	keyPassphrase     string
	keyRecoverOutput  string
	keyRecoverForce   bool
)

var keyCmd = &cobra.Command{
	Use:   "key",
	Short: "Manage encryption keys, passphrase escrow, and QR recovery cards",
	Long: `Inspect your Stash age encryption key, render a scannable QR recovery card,
or create/recover a passphrase-protected key escrow (stash-key.age) stored
alongside backups so you never get locked out after a Mac reset.`,
	RunE: runKeyShow,
}

var keyShowCmd = &cobra.Command{
	Use:   "show",
	Short: "Show key status, public recipient, and escrow info",
	RunE:  runKeyShow,
}

var keyQRCmd = &cobra.Command{
	Use:   "qr",
	Short: "Render a scannable terminal QR code recovery card",
	Long: `Renders a scannable QR code of your encryption key right in your terminal
so you can save it to a password manager or print a paper recovery card
before wiping your Mac.`,
	RunE: runKeyQR,
}

var keyEscrowCmd = &cobra.Command{
	Use:   "escrow",
	Short: "Create a passphrase-protected escrow copy of ~/.stash.key",
	Long: `Wraps ~/.stash.key with a strong memorable passphrase into stash-key.age
inside your backup directory (and copies it onto any mounted registered drives).

During restore on a fresh Mac, if ~/.stash.key is missing, stash automatically
uses stash-key.age + your passphrase to decrypt your backups.`,
	RunE: runKeyEscrow,
}

var keyRecoverCmd = &cobra.Command{
	Use:   "recover <stash-key.age>",
	Short: "Recover ~/.stash.key from a passphrase-protected escrow file",
	Args:  cobra.ExactArgs(1),
	RunE:  runKeyRecover,
}

var keyVerifyCmd = &cobra.Command{
	Use:   "verify",
	Short: "Verify your encryption key and optional escrow file",
	RunE:  runKeyVerify,
}

func init() {
	rootCmd.AddCommand(keyCmd)
	keyCmd.AddCommand(keyShowCmd)
	keyCmd.AddCommand(keyQRCmd)
	keyCmd.AddCommand(keyEscrowCmd)
	keyCmd.AddCommand(keyRecoverCmd)
	keyCmd.AddCommand(keyVerifyCmd)

	keyQRCmd.Flags().BoolVar(&keyQRPublic, "public", false, "Render QR code for public recipient key only (safe to share)")
	keyEscrowCmd.Flags().StringVarP(&keyEscrowOutput, "output", "o", "", "Output path for escrow file (default: <backup_dir>/stash-key.age)")
	keyEscrowCmd.Flags().StringVar(&keyPassphrase, "passphrase", "", "Passphrase (omit to prompt securely)")
	keyRecoverCmd.Flags().StringVarP(&keyRecoverOutput, "output", "o", "", "Destination path for recovered key (default: ~/.stash.key)")
	keyRecoverCmd.Flags().StringVar(&keyPassphrase, "passphrase", "", "Passphrase (omit to prompt securely)")
	keyRecoverCmd.Flags().BoolVar(&keyRecoverForce, "force", false, "Overwrite existing key file")
}

func runKeyShow(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	if !enc.KeyExists() {
		ui.PrintWarning("No encryption key found at %s", cfg.EncryptionKey)
		ui.PrintDim("  Run 'stash init' to generate one, or 'stash key recover <stash-key.age>' to restore from escrow.")
		return nil
	}

	pub, err := enc.PublicKey()
	if err != nil {
		return fmt.Errorf("key file invalid: %w", err)
	}

	ui.PrintHeader("Stash Encryption Key")
	fmt.Printf("  Key path   : %s\n", cfg.EncryptionKey)
	fmt.Printf("  Public key : %s\n", pub)

	if extras := cfg.GetExtraRecipients(); len(extras) > 0 {
		fmt.Printf("  Extra keys : %d configured\n", len(extras))
		for _, r := range extras {
			fmt.Printf("               - %s\n", r)
		}
	}

	escrowPath := filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
	if _, err := os.Stat(escrowPath); err == nil {
		ui.PrintSuccess("Passphrase escrow present: %s", escrowPath)
	} else {
		ui.PrintWarning("No passphrase escrow found (run 'stash key escrow' before wiping your Mac!)")
	}

	return nil
}

func runKeyQR(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	if !enc.KeyExists() {
		return fmt.Errorf("encryption key not found at %s (run 'stash init' first)", cfg.EncryptionKey)
	}

	var payload string
	var title string
	if keyQRPublic {
		pub, err := enc.PublicKey()
		if err != nil {
			return err
		}
		payload = pub
		title = "Stash Public Recipient QR"
	} else {
		sec, err := enc.RawSecretKey()
		if err != nil {
			return err
		}
		payload = sec
		title = "STASH SECRET RECOVERY KEY CARD"
	}

	qr, err := qrcode.Encode([]byte(payload))
	if err != nil {
		return fmt.Errorf("failed to generate QR code: %w", err)
	}

	debuglog.Infof("key", "generated QR code (version=%d, public=%v)", qr.Version, keyQRPublic)

	ui.PrintHeader(title)
	if !keyQRPublic {
		ui.PrintWarning("KEEP THIS PRIVATE — anyone with this QR code can decrypt your backups!")
	}
	fmt.Println()
	fmt.Print(qr.RenderTerminal())
	fmt.Println()

	pub, _ := enc.PublicKey()
	fmt.Printf("  Public : %s\n", pub)
	if !keyQRPublic {
		fmt.Printf("  Secret : %s\n", payload)
		ui.PrintDim("  Tip: Scan into 1Password / Apple Notes (locked) or print before erasing your Mac.")
	}
	return nil
}

func runKeyEscrow(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	enc := crypto.NewEncryptor(cfg.EncryptionKey)
	if !enc.KeyExists() {
		return fmt.Errorf("encryption key not found at %s", cfg.EncryptionKey)
	}

	pass := keyPassphrase
	if pass == "" {
		var err error
		pass, err = promptPassphraseConfirm("Enter recovery passphrase: ", "Confirm recovery passphrase: ")
		if err != nil {
			return err
		}
	}

	outPath := strings.TrimSpace(keyEscrowOutput)
	if outPath == "" {
		outPath = filepath.Join(cfg.BackupDir, crypto.DefaultEscrowFilename)
	}

	if err := enc.EscrowKey(pass, outPath); err != nil {
		return err
	}
	debuglog.Infof("key", "created passphrase escrow at %s", outPath)

	ui.PrintSuccess("Passphrase key escrow saved: %s", outPath)
	ui.PrintDim("  You can now restore on a fresh Mac even without ~/.stash.key by using your passphrase!")
	ui.PrintDim("  Tip: 'stash drive sync' automatically copies stash-key.age to registered drives.")
	return nil
}

func runKeyRecover(cmd *cobra.Command, args []string) error {
	escrowPath := args[0]
	if _, err := os.Stat(escrowPath); err != nil {
		return fmt.Errorf("escrow file not found: %s", escrowPath)
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	outPath := strings.TrimSpace(keyRecoverOutput)
	if outPath == "" {
		outPath = cfg.EncryptionKey
	}

	if _, err := os.Stat(outPath); err == nil && !keyRecoverForce {
		return fmt.Errorf("key already exists at %s (pass --force to overwrite)", outPath)
	}

	pass := keyPassphrase
	if pass == "" {
		var err error
		pass, err = promptPassphrase("Enter recovery passphrase: ")
		if err != nil {
			return err
		}
	}

	if err := crypto.RecoverKey(escrowPath, pass, outPath); err != nil {
		return err
	}
	debuglog.Infof("key", "recovered key from %s to %s", escrowPath, outPath)
	ui.PrintSuccess("Recovered encryption key to %s (chmod 600)", outPath)
	return nil
}

func runKeyVerify(cmd *cobra.Command, args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.ExpandPaths()

	enc := crypto.NewEncryptorWithRecipients(cfg.EncryptionKey, cfg.GetExtraRecipients())
	if !enc.KeyExists() {
		return fmt.Errorf("encryption key not found at %s", cfg.EncryptionKey)
	}

	pub, err := enc.PublicKey()
	if err != nil {
		return fmt.Errorf("primary key verification failed: %w", err)
	}
	ui.PrintSuccess("Primary key valid: %s", pub)

	// Test round-trip encrypt/decrypt in temp file
	tmpDir, err := os.MkdirTemp("", "stash-key-verify-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)

	plain := filepath.Join(tmpDir, "plain.txt")
	ct := filepath.Join(tmpDir, "cipher.age")
	dec := filepath.Join(tmpDir, "dec.txt")
	testPayload := "stash-key-self-test-ok"
	if err := os.WriteFile(plain, []byte(testPayload), 0600); err != nil {
		return err
	}
	if err := enc.Encrypt(plain, ct); err != nil {
		return fmt.Errorf("encryption self-test failed: %w", err)
	}
	if err := enc.Decrypt(ct, dec); err != nil {
		return fmt.Errorf("decryption self-test failed: %w", err)
	}
	got, _ := os.ReadFile(dec)
	if string(got) != testPayload {
		return fmt.Errorf("round-trip payload mismatch")
	}
	ui.PrintSuccess("Encrypt/decrypt round-trip self-test passed")
	return nil
}

func promptPassphrase(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if term.IsTerminal(int(os.Stdin.Fd())) {
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", err
		}
		pass := strings.TrimSpace(string(b))
		if pass == "" {
			return "", fmt.Errorf("passphrase cannot be empty")
		}
		return pass, nil
	}
	// Non-TTY fallback (e.g. piped input in scripts/tests)
	var line string
	if _, err := fmt.Scanln(&line); err != nil {
		return "", fmt.Errorf("failed to read passphrase: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func promptPassphraseConfirm(prompt1, prompt2 string) (string, error) {
	p1, err := promptPassphrase(prompt1)
	if err != nil {
		return "", err
	}
	p2, err := promptPassphrase(prompt2)
	if err != nil {
		return "", err
	}
	if p1 != p2 {
		return "", fmt.Errorf("passphrases do not match")
	}
	return p1, nil
}
