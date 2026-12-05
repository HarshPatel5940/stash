package preflight

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/harshpatel5940/stash/internal/archiver"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/metadata"
)

// VerifyResult contains the detailed integrity report of a backup archive.
type VerifyResult struct {
	BackupPath        string   `json:"backup_path"`
	Encrypted         bool     `json:"encrypted"`
	DecryptedOK       bool     `json:"decrypted_ok"`
	ArchiveOK         bool     `json:"archive_ok"`
	MetadataLoaded    bool     `json:"metadata_loaded"`
	BackupType        string   `json:"backup_type"`
	Hostname          string   `json:"hostname"`
	TotalFiles        int      `json:"total_files"`
	VerifiedChecksums int      `json:"verified_checksums"`
	MismatchedFiles   []string `json:"mismatched_files,omitempty"`
	MissingFiles      []string `json:"missing_files,omitempty"`
	HasBrewfile       bool     `json:"has_brewfile"`
	HasGitRepos       bool     `json:"has_git_repos"`
	HasDevConfigs     bool     `json:"has_dev_configs"`
	HasAppUsage       bool     `json:"has_app_usage"`
	HasGitWIP         bool     `json:"has_git_wip"`
	Errors            []string `json:"errors,omitempty"`
}

// OK reports whether the backup passed every critical check.
func (r *VerifyResult) OK() bool {
	return r.DecryptedOK && r.ArchiveOK && r.MetadataLoaded &&
		len(r.MismatchedFiles) == 0 && len(r.MissingFiles) == 0 && len(r.Errors) == 0
}

// VerifyBackup decrypts (into a temporary sandbox), extracts, parses metadata,
// and validates SHA-256 checksums for every recorded file in the archive.
func VerifyBackup(backupPath, keyPath, passphrase, escrowPath string) (*VerifyResult, error) {
	res := &VerifyResult{
		BackupPath: backupPath,
		Encrypted:  strings.HasSuffix(backupPath, ".age"),
	}

	if _, err := os.Stat(backupPath); err != nil {
		return res, fmt.Errorf("backup file not found: %w", err)
	}

	tempDir, err := os.MkdirTemp("", "stash-verify-*")
	if err != nil {
		return res, fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tempDir)

	archivePath := backupPath
	if res.Encrypted {
		archivePath = filepath.Join(tempDir, "backup.tar.gz")
		enc := crypto.NewEncryptor(keyPath)
		var decErr error
		if enc.KeyExists() {
			decErr = enc.Decrypt(backupPath, archivePath)
		} else {
			decErr = fmt.Errorf("key not found at %s", keyPath)
		}
		if decErr != nil && passphrase != "" {
			decErr = enc.DecryptWithPassphrase(backupPath, archivePath, passphrase, escrowPath)
		}
		if decErr != nil {
			res.Errors = append(res.Errors, fmt.Sprintf("decryption failed: %v", decErr))
			return res, decErr
		}
	}
	res.DecryptedOK = true

	extractDir := filepath.Join(tempDir, "extracted")
	arch := archiver.NewArchiver()
	if err := arch.Extract(archivePath, extractDir); err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("archive extraction failed: %v", err))
		return res, err
	}
	res.ArchiveOK = true

	metaPath := filepath.Join(extractDir, "metadata.json")
	meta, err := metadata.Load(metaPath)
	if err != nil {
		res.Errors = append(res.Errors, fmt.Sprintf("metadata.json missing or corrupt: %v", err))
		return res, err
	}
	res.MetadataLoaded = true
	res.BackupType = meta.BackupType
	if res.BackupType == "" {
		res.BackupType = "full"
	}
	res.Hostname = meta.Hostname
	res.TotalFiles = len(meta.Files)

	for _, f := range meta.Files {
		if f.IsDir || f.BackupPath == "" {
			continue
		}
		cleaned := filepath.Clean(f.BackupPath)
		full := filepath.Join(extractDir, cleaned)
		info, err := os.Stat(full)
		if err != nil {
			res.MissingFiles = append(res.MissingFiles, f.BackupPath)
			continue
		}
		if info.IsDir() || f.Checksum == "" {
			continue
		}
		gotHash, err := sha256File(full)
		if err != nil {
			res.MismatchedFiles = append(res.MismatchedFiles, f.BackupPath)
			continue
		}
		if gotHash != f.Checksum {
			res.MismatchedFiles = append(res.MismatchedFiles, f.BackupPath)
		} else {
			res.VerifiedChecksums++
		}
	}

	_, err = os.Stat(filepath.Join(extractDir, "packages", "Brewfile"))
	res.HasBrewfile = err == nil
	_, err = os.Stat(filepath.Join(extractDir, "git-repos", "git-repos.json"))
	res.HasGitRepos = err == nil
	_, err = os.Stat(filepath.Join(extractDir, "dev-configs", "manifest.json"))
	res.HasDevConfigs = err == nil
	_, err = os.Stat(filepath.Join(extractDir, "packages", "app-usage.json"))
	res.HasAppUsage = err == nil
	if info, err := os.Stat(filepath.Join(extractDir, "git-wip")); err == nil && info.IsDir() {
		res.HasGitWIP = true
	}

	return res, nil
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
