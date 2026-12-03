package crypto

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"filippo.io/age"
)

// DefaultEscrowFilename is the standard filename used for a passphrase-wrapped
// copy of ~/.stash.key stored alongside backups and on rescue drives.
const DefaultEscrowFilename = "stash-key.age"

type Encryptor struct {
	keyPath         string
	extraRecipients []string
}

func NewEncryptor(keyPath string) *Encryptor {
	return &Encryptor{
		keyPath: keyPath,
	}
}

// NewEncryptorWithRecipients creates an Encryptor that encrypts backups to both
// the primary X25519 key and any additional age public keys (age1...).
func NewEncryptorWithRecipients(keyPath string, extraRecipients []string) *Encryptor {
	return &Encryptor{
		keyPath:         keyPath,
		extraRecipients: extraRecipients,
	}
}

func (e *Encryptor) GenerateKey() error {
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return fmt.Errorf("failed to generate key: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(e.keyPath), 0700); err != nil {
		return fmt.Errorf("failed to create key parent dir: %w", err)
	}

	keyFile, err := os.OpenFile(e.keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("failed to create key file: %w", err)
	}
	defer keyFile.Close()

	if _, err := fmt.Fprintf(keyFile, "# created: %s\n", identity.Recipient()); err != nil {
		return fmt.Errorf("failed to write key file: %w", err)
	}
	if _, err := fmt.Fprintf(keyFile, "%s\n", identity); err != nil {
		return fmt.Errorf("failed to write key file: %w", err)
	}

	return nil
}

func (e *Encryptor) Encrypt(inputPath, outputPath string) error {
	recipients, err := e.loadAllRecipients()
	if err != nil {
		return err
	}
	return encryptToRecipients(inputPath, outputPath, recipients...)
}

// EncryptWithPassphrase encrypts inputPath directly with an age scrypt passphrase.
func (e *Encryptor) EncryptWithPassphrase(inputPath, outputPath, passphrase string) error {
	if strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty")
	}
	recipient, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return fmt.Errorf("failed to create passphrase recipient: %w", err)
	}
	return encryptToRecipients(inputPath, outputPath, recipient)
}

func encryptToRecipients(inputPath, outputPath string, recipients ...age.Recipient) error {
	inputFile, err := os.Open(inputPath)
	if err != nil {
		return fmt.Errorf("failed to open input file: %w", err)
	}
	defer inputFile.Close()

	outputFile, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("failed to create output file: %w", err)
	}
	defer outputFile.Close()

	w, err := age.Encrypt(outputFile, recipients...)
	if err != nil {
		return fmt.Errorf("failed to create encryptor: %w", err)
	}

	if _, err := io.Copy(w, inputFile); err != nil {
		return fmt.Errorf("failed to encrypt: %w", err)
	}

	if err := w.Close(); err != nil {
		return fmt.Errorf("failed to finalize encryption: %w", err)
	}

	return nil
}

func (e *Encryptor) Decrypt(inputPath, outputPath string) error {
	identity, err := e.loadIdentity()
	if err != nil {
		return err
	}
	return decryptWithIdentities(inputPath, outputPath, identity)
}

// DecryptWithPassphrase decrypts an archive using either:
//  1. An escrowed key file (stash-key.age) unwrapped with passphrase, OR
//  2. Direct scrypt passphrase decryption (if archive was encrypted with passphrase).
func (e *Encryptor) DecryptWithPassphrase(inputPath, outputPath, passphrase, escrowPath string) error {
	if strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty")
	}

	// If an escrow file exists, unwrap the X25519 identity in memory first.
	if escrowPath != "" {
		if _, err := os.Stat(escrowPath); err == nil {
			identities, err := UnwrapEscrowIdentities(escrowPath, passphrase)
			if err != nil {
				return fmt.Errorf("failed to unwrap escrowed key %s: %w", escrowPath, err)
			}
			if err := decryptWithIdentities(inputPath, outputPath, identities...); err == nil {
				return nil
			}
		}
	}

	// Fall back to direct scrypt decryption.
	scryptID, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return fmt.Errorf("failed to initialize passphrase decryptor: %w", err)
	}
	return decryptWithIdentities(inputPath, outputPath, scryptID)
}

func decryptWithIdentities(inputPath, outputPath string, identities ...age.Identity) error {
	inputFile, err := os.Open(inputPath)
	if err != nil {
		return fmt.Errorf("failed to open input file: %w", err)
	}
	defer inputFile.Close()

	r, err := age.Decrypt(inputFile, identities...)
	if err != nil {
		return fmt.Errorf("failed to decrypt: %w", err)
	}

	outputFile, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("failed to create output file: %w", err)
	}
	defer outputFile.Close()

	if _, err := io.Copy(outputFile, r); err != nil {
		return fmt.Errorf("failed to write decrypted content: %w", err)
	}

	return nil
}

// EscrowKey wraps the primary keyfile with an age scrypt passphrase and saves it
// to escrowPath (e.g. ~/stash-backups/stash-key.age) so backups remain recoverable
// even if ~/.stash.key is lost during a Mac wipe.
func (e *Encryptor) EscrowKey(passphrase, escrowPath string) error {
	if strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty")
	}
	if !e.KeyExists() {
		return fmt.Errorf("encryption key not found at %s", e.keyPath)
	}
	// Validate key parses cleanly before escrowing.
	if _, err := e.loadIdentity(); err != nil {
		return fmt.Errorf("invalid key file: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(escrowPath), 0700); err != nil {
		return fmt.Errorf("failed to create escrow directory: %w", err)
	}
	if err := e.EncryptWithPassphrase(e.keyPath, escrowPath, passphrase); err != nil {
		return fmt.Errorf("failed to encrypt key escrow: %w", err)
	}
	_ = os.Chmod(escrowPath, 0600)
	return nil
}

// RecoverKey decrypts an escrowed key file back to outputKeyPath with 0600 permissions.
func RecoverKey(escrowPath, passphrase, outputKeyPath string) error {
	if strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty")
	}
	raw, err := decryptEscrowBytes(escrowPath, passphrase)
	if err != nil {
		return err
	}
	// Verify recovered bytes parse as valid age identities.
	ids, err := age.ParseIdentities(bytes.NewReader(raw))
	if err != nil || len(ids) == 0 {
		return fmt.Errorf("decrypted escrow did not contain a valid age key")
	}
	if err := os.MkdirAll(filepath.Dir(outputKeyPath), 0700); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}
	if err := os.WriteFile(outputKeyPath, raw, 0600); err != nil {
		return fmt.Errorf("failed to write recovered key: %w", err)
	}
	return nil
}

// UnwrapEscrowIdentities decrypts stash-key.age in memory and returns its age identities.
func UnwrapEscrowIdentities(escrowPath, passphrase string) ([]age.Identity, error) {
	raw, err := decryptEscrowBytes(escrowPath, passphrase)
	if err != nil {
		return nil, err
	}
	ids, err := age.ParseIdentities(bytes.NewReader(raw))
	if err != nil || len(ids) == 0 {
		return nil, fmt.Errorf("no valid identities found in escrow file")
	}
	return ids, nil
}

func decryptEscrowBytes(escrowPath, passphrase string) ([]byte, error) {
	f, err := os.Open(escrowPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open escrow file: %w", err)
	}
	defer f.Close()

	id, err := age.NewScryptIdentity(passphrase)
	if err != nil {
		return nil, fmt.Errorf("failed to create scrypt identity: %w", err)
	}
	r, err := age.Decrypt(f, id)
	if err != nil {
		return nil, fmt.Errorf("wrong passphrase or corrupted escrow: %w", err)
	}
	return io.ReadAll(r)
}

// PublicKey returns the age1... public recipient string for this keyfile.
func (e *Encryptor) PublicKey() (string, error) {
	r, err := e.loadRecipient()
	if err != nil {
		return "", err
	}
	return fmt.Sprint(r), nil
}

// RawSecretKey returns the AGE-SECRET-KEY-1... line from the keyfile.
func (e *Encryptor) RawSecretKey() (string, error) {
	f, err := os.Open(e.keyPath)
	if err != nil {
		return "", fmt.Errorf("failed to open key file: %w", err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "AGE-SECRET-KEY-") {
			return line, nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("no AGE-SECRET-KEY line found in %s", e.keyPath)
}

// FindEscrowNearby checks backupDir and backupFile's parent directory for stash-key.age.
func FindEscrowNearby(backupFile, backupDir string) string {
	candidates := []string{}
	if backupFile != "" {
		candidates = append(candidates, filepath.Join(filepath.Dir(backupFile), DefaultEscrowFilename))
	}
	if backupDir != "" {
		candidates = append(candidates, filepath.Join(backupDir, DefaultEscrowFilename))
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func (e *Encryptor) KeyExists() bool {
	_, err := os.Stat(e.keyPath)
	return err == nil
}

func (e *Encryptor) loadIdentity() (age.Identity, error) {
	keyFile, err := os.Open(e.keyPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open key file: %w", err)
	}
	defer keyFile.Close()

	identities, err := age.ParseIdentities(keyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to parse identities: %w", err)
	}

	if len(identities) == 0 {
		return nil, fmt.Errorf("no identities found in key file")
	}

	return identities[0], nil
}

func (e *Encryptor) loadRecipient() (age.Recipient, error) {
	identity, err := e.loadIdentity()
	if err != nil {
		return nil, err
	}

	x25519Identity, ok := identity.(*age.X25519Identity)
	if !ok {
		return nil, fmt.Errorf("key is not an X25519 identity")
	}

	return x25519Identity.Recipient(), nil
}

func (e *Encryptor) loadAllRecipients() ([]age.Recipient, error) {
	primary, err := e.loadRecipient()
	if err != nil {
		return nil, err
	}
	recipients := []age.Recipient{primary}
	seen := map[string]bool{fmt.Sprint(primary): true}

	for _, raw := range e.extraRecipients {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || seen[trimmed] {
			continue
		}
		r, err := age.ParseX25519Recipient(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid extra recipient %q: %w", trimmed, err)
		}
		recipients = append(recipients, r)
		seen[trimmed] = true
	}
	return recipients, nil
}
