package cloud

import (
	"os"
	"strings"
)

// ProviderPreset describes a common S3-compatible cloud storage provider.
type ProviderPreset struct {
	ID                  string `json:"id"`
	Name                string `json:"name"`
	DefaultRegion       string `json:"default_region"`
	EndpointPlaceholder string `json:"endpoint_placeholder"`
	EndpointRequired    bool   `json:"endpoint_required"`
	HelpText            string `json:"help_text"`
}

// Presets returns supported cloud provider presets for CLI and UI wizards.
func Presets() []ProviderPreset {
	return []ProviderPreset{
		{
			ID:                  "icloud",
			Name:                "iCloud Drive",
			DefaultRegion:       "local",
			EndpointPlaceholder: DefaultICloudDir(),
			EndpointRequired:    false,
			HelpText:            "Zero API keys or buckets. Encrypted .tar.gz.age backups sync automatically via Apple iCloud Drive.",
		},
		{
			ID:                  "r2",
			Name:                "Cloudflare R2",
			DefaultRegion:       "auto",
			EndpointPlaceholder: "https://<account-id>.r2.cloudflarestorage.com",
			EndpointRequired:    true,
			HelpText:            "Zero egress fees. Create an R2 API token with Object Read & Write access.",
		},
		{
			ID:                  "b2",
			Name:                "Backblaze B2",
			DefaultRegion:       "us-west-004",
			EndpointPlaceholder: "https://s3.us-west-004.backblazeb2.com",
			EndpointRequired:    true,
			HelpText:            "Use an Application Key scoped to your backup bucket.",
		},
		{
			ID:                  "aws",
			Name:                "AWS S3",
			DefaultRegion:       "us-east-1",
			EndpointPlaceholder: "",
			EndpointRequired:    false,
			HelpText:            "Leave endpoint blank for standard AWS S3.",
		},
		{
			ID:                  "spaces",
			Name:                "DigitalOcean Spaces",
			DefaultRegion:       "nyc3",
			EndpointPlaceholder: "https://nyc3.digitaloceanspaces.com",
			EndpointRequired:    true,
			HelpText:            "Use a Spaces access key pair and your region endpoint.",
		},
		{
			ID:                  "custom",
			Name:                "Custom S3 / MinIO",
			DefaultRegion:       "us-east-1",
			EndpointPlaceholder: "https://s3.example.com",
			EndpointRequired:    true,
			HelpText:            "Any S3-compatible endpoint (MinIO, Wasabi, Scaleway, etc.).",
		},
	}
}

// LookupPreset finds a preset by ID (defaults to custom if unknown).
func LookupPreset(id string) ProviderPreset {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, p := range Presets() {
		if p.ID == id {
			return p
		}
	}
	return Presets()[len(Presets())-1]
}

// BuildMachinePrefix combines an optional base prefix with a sanitized machine hostname
// when machinePrefix is enabled so multiple Macs can share one bucket cleanly.
func BuildMachinePrefix(basePrefix string, machinePrefix bool, hostname string) string {
	base := strings.Trim(strings.TrimSpace(basePrefix), "/")
	if !machinePrefix {
		return base
	}
	if strings.TrimSpace(hostname) == "" {
		hostname, _ = os.Hostname()
	}
	host := sanitizeHostPrefix(hostname)
	if host == "" {
		return base
	}
	if base == "" {
		return host
	}
	if strings.HasSuffix(base, "/"+host) || base == host {
		return base
	}
	return base + "/" + host
}

func sanitizeHostPrefix(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	h = strings.TrimSuffix(h, ".local")
	var b strings.Builder
	for _, r := range h {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else if r == ' ' || r == '.' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}
