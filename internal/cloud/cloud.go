// Package cloud provides cloud storage integration for backup synchronization.
// It supports S3-compatible storage providers including AWS S3, Backblaze B2,
// MinIO, DigitalOcean Spaces, and Cloudflare R2.
package cloud

import (
	"context"
	"fmt"
	"time"
)

// Provider defines the interface for cloud storage providers
type Provider interface {
	// Upload uploads a local file to the remote storage
	Upload(localPath, remotePath string) error

	// Download downloads a remote file to a local path
	Download(remotePath, localPath string) error

	// List lists all backups in the remote storage
	List(prefix string) ([]BackupEntry, error)

	// Delete deletes a file from remote storage
	Delete(remotePath string) error

	// Exists checks if a file exists in remote storage
	Exists(remotePath string) (bool, error)

	// TestConnection verifies bucket reachability and list permissions
	TestConnection(ctx context.Context) error

	// Prune deletes oldest remote backups exceeding keepCount and returns deleted names
	Prune(keepCount int) ([]string, error)

	// GetName returns the provider name
	GetName() string
}

// BackupEntry represents a backup file in cloud storage
type BackupEntry struct {
	Name         string    `json:"name"`          // File name
	Key          string    `json:"key"`           // Full path/key in storage
	Size         int64     `json:"size"`          // File size in bytes
	LastModified time.Time `json:"last_modified"` // Last modification time
}

// MachineLister is optionally implemented by providers that support multi-Mac prefixes.
type MachineLister interface {
	ListMachines(ctx context.Context) ([]string, error)
}

// Config holds cloud storage configuration
type Config struct {
	Provider        string `yaml:"provider"` // "s3" or "folder" (iCloud Drive / Dropbox / synced dir)
	Preset          string `yaml:"preset,omitempty"`
	Bucket          string `yaml:"bucket"`
	Region          string `yaml:"region"`
	Endpoint        string `yaml:"endpoint,omitempty"` // Custom endpoint for S3-compatible services
	BasePrefix      string `yaml:"-"`                  // Base prefix before machine hostname (for ListMachines)
	Prefix          string `yaml:"prefix,omitempty"`   // Path prefix for backups
	AccessKeyID     string `yaml:"-"`                  // Loaded from macOS Keychain at runtime (never serialized)
	SecretAccessKey string `yaml:"-"`                  // Loaded from macOS Keychain at runtime (never serialized)
}

// NewProvider creates a new cloud storage provider based on configuration
func NewProvider(cfg Config) (Provider, error) {
	if cfg.Provider == "folder" || cfg.Preset == "icloud" || cfg.Preset == "folder" {
		return NewFolderProvider(cfg)
	}
	switch cfg.Provider {
	case "s3", "":
		return NewS3Provider(cfg)
	default:
		return nil, fmt.Errorf("unsupported cloud provider: %s", cfg.Provider)
	}
}
