package preflight

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/harshpatel5940/stash/internal/archiver"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/metadata"
)

func TestScanAndVaultOrphans(t *testing.T) {
	home := t.TempDir()
	downloads := filepath.Join(home, "Downloads")
	repoDir := filepath.Join(home, "Documents", "my-repo")
	cloudDir := filepath.Join(home, "Documents", "Dropbox")

	for _, d := range []string{downloads, filepath.Join(repoDir, ".git"), cloudDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Real orphans
	_ = os.WriteFile(filepath.Join(downloads, "taxes-2026.pdf"), []byte("pdfdata"), 0644)
	_ = os.WriteFile(filepath.Join(downloads, "local.sqlite"), []byte("sqlitedata"), 0644)
	_ = os.WriteFile(filepath.Join(downloads, "cert.p12"), []byte("certdata"), 0644)
	// Should be skipped (inside git repo / cloud folder)
	_ = os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("inside git"), 0644)
	_ = os.WriteFile(filepath.Join(cloudDir, "synced.pdf"), []byte("in dropbox"), 0644)

	groups, total := ScanOrphans([]string{downloads, filepath.Join(home, "Documents")}, 4)
	if total == 0 || len(groups) != 3 {
		t.Fatalf("expected 3 orphan groups, got %d (%+v)", len(groups), groups)
	}

	vaultDest := filepath.Join(t.TempDir(), "vault")
	copied, _, err := VaultOrphans(groups, []string{"Documents & PDFs", "Local Databases"}, home, vaultDest)
	if err != nil {
		t.Fatalf("VaultOrphans failed: %v", err)
	}
	if copied != 2 {
		t.Fatalf("expected 2 vaulted files, got %d", copied)
	}
	if _, err := os.Stat(filepath.Join(vaultDest, "Downloads", "taxes-2026.pdf")); err != nil {
		t.Fatalf("expected vaulted pdf to exist: %v", err)
	}
}

func TestVerifyBackupRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	keyPath := filepath.Join(tmp, "stash.key")
	escrowPath := filepath.Join(tmp, crypto.DefaultEscrowFilename)
	stageDir := filepath.Join(tmp, "stage")
	if err := os.MkdirAll(filepath.Join(stageDir, "dotfiles"), 0755); err != nil {
		t.Fatal(err)
	}

	srcFile := filepath.Join(tmp, ".zshrc")
	_ = os.WriteFile(srcFile, []byte("export PATH=/opt/homebrew/bin:$PATH\n"), 0644)
	dstFile := filepath.Join(stageDir, "dotfiles", ".zshrc")
	_ = os.WriteFile(dstFile, []byte("export PATH=/opt/homebrew/bin:$PATH\n"), 0644)

	meta := metadata.New()
	if err := meta.AddFile(srcFile, "dotfiles/.zshrc"); err != nil {
		t.Fatal(err)
	}
	if err := meta.Save(filepath.Join(stageDir, "metadata.json")); err != nil {
		t.Fatal(err)
	}

	tarPath := filepath.Join(tmp, "backup.tar.gz")
	agePath := tarPath + ".age"
	arch := archiver.NewArchiver()
	if err := arch.Create(stageDir, tarPath); err != nil {
		t.Fatal(err)
	}

	enc := crypto.NewEncryptor(keyPath)
	if err := enc.GenerateKey(); err != nil {
		t.Fatal(err)
	}
	if err := enc.EscrowKey("my-strong-pass", escrowPath); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encrypt(tarPath, agePath); err != nil {
		t.Fatal(err)
	}

	// Verify with keyfile
	res, err := VerifyBackup(agePath, keyPath, "", escrowPath)
	if err != nil {
		t.Fatalf("VerifyBackup failed: %v", err)
	}
	if !res.OK() || res.VerifiedChecksums != 1 {
		t.Fatalf("expected clean verify with 1 checksum, got %+v", res)
	}

	// Verify with passphrase escrow fallback (simulating missing keyfile)
	res2, err := VerifyBackup(agePath, filepath.Join(tmp, "missing.key"), "my-strong-pass", escrowPath)
	if err != nil {
		t.Fatalf("VerifyBackup via escrow failed: %v", err)
	}
	if !res2.OK() {
		t.Fatalf("expected escrow verify OK, got %+v", res2)
	}
}
