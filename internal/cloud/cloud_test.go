package cloud

import (
	"testing"
)

func TestNewProvider_S3(t *testing.T) {
	cfg := Config{
		Provider: "s3",
		Bucket:   "test-bucket",
		Region:   "us-east-1",
	}

	// This will fail without AWS credentials, but tests the provider creation logic
	provider, err := NewProvider(cfg)
	if err != nil {
		// Expected to fail without credentials in CI, but the type should be correct
		t.Skipf("Skipping S3 provider test (likely no AWS credentials): %v", err)
	}

	if provider.GetName() != "AWS S3" {
		t.Errorf("Expected provider name 'AWS S3', got %q", provider.GetName())
	}
}

func TestNewProvider_S3Compatible(t *testing.T) {
	cfg := Config{
		Provider: "s3",
		Bucket:   "test-bucket",
		Region:   "us-east-1",
		Endpoint: "https://s3.example.com",
	}

	provider, err := NewProvider(cfg)
	if err != nil {
		t.Skipf("Skipping S3-compatible provider test: %v", err)
	}

	if provider.GetName() != "S3-compatible" {
		t.Errorf("Expected provider name 'S3-compatible', got %q", provider.GetName())
	}
}

func TestNewProvider_UnsupportedProvider(t *testing.T) {
	cfg := Config{
		Provider: "unsupported",
		Bucket:   "test-bucket",
		Region:   "us-east-1",
	}

	_, err := NewProvider(cfg)
	if err == nil {
		t.Error("Expected error for unsupported provider, got nil")
	}
}

func TestNewProvider_EmptyProviderDefaultsToS3(t *testing.T) {
	cfg := Config{
		Provider: "", // Empty should default to S3
		Bucket:   "test-bucket",
		Region:   "us-east-1",
	}

	provider, err := NewProvider(cfg)
	if err != nil {
		t.Skipf("Skipping empty provider test: %v", err)
	}

	// Empty provider should default to S3
	if provider.GetName() != "AWS S3" {
		t.Errorf("Expected provider name 'AWS S3' for empty provider, got %q", provider.GetName())
	}
}

func TestBackupEntry(t *testing.T) {
	entry := BackupEntry{
		Name: "backup-2024-01-15.tar.gz.age",
		Key:  "stash/backup-2024-01-15.tar.gz.age",
		Size: 1024 * 1024 * 100, // 100MB
	}

	if entry.Name != "backup-2024-01-15.tar.gz.age" {
		t.Errorf("Unexpected name: %s", entry.Name)
	}

	if entry.Size != 104857600 {
		t.Errorf("Unexpected size: %d", entry.Size)
	}
}

func TestPresetsAndMachinePrefix(t *testing.T) {
	presets := Presets()
	if len(presets) < 4 {
		t.Fatalf("expected at least 4 presets, got %d", len(presets))
	}
	r2 := LookupPreset("r2")
	if r2.DefaultRegion != "auto" || !r2.EndpointRequired {
		t.Fatalf("unexpected R2 preset: %+v", r2)
	}

	got := BuildMachinePrefix("stash", true, "Harshs-MacBook-Pro.local")
	if got != "stash/harshs-macbook-pro" {
		t.Fatalf("BuildMachinePrefix = %q, want %q", got, "stash/harshs-macbook-pro")
	}
	if same := BuildMachinePrefix("stash/my-mac", true, "my-mac.local"); same != "stash/my-mac" {
		t.Fatalf("should not double-append hostname: got %q", same)
	}
	if noHost := BuildMachinePrefix("stash/", false, "my-mac"); noHost != "stash" {
		t.Fatalf("machinePrefix=false got %q, want %q", noHost, "stash")
	}
}

func TestNewS3ProviderWithStaticCreds(t *testing.T) {
	p, err := NewProvider(Config{
		Provider:        "s3",
		Preset:          "r2",
		Bucket:          "backups",
		Region:          "auto",
		Endpoint:        "https://acct.r2.cloudflarestorage.com",
		Prefix:          "macbook",
		AccessKeyID:     "test-access",
		SecretAccessKey: "test-secret",
	})
	if err != nil {
		t.Fatalf("NewProvider with static creds failed: %v", err)
	}
	if p.GetName() != "Cloudflare R2" {
		t.Fatalf("GetName() = %q, want %q", p.GetName(), "Cloudflare R2")
	}
}
