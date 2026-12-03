// Package preflight implements pre-wipe readiness checks: macOS storage &
// APFS snapshot bloat forensics, orphan non-git file radar, and archive
// decrypt/checksum verification.
package preflight

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"
)

// BloatItem represents a regenerable macOS storage black hole.
type BloatItem struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Path        string `json:"path"`
	Bytes       int64  `json:"bytes"`
	ReclaimHint string `json:"reclaim_hint"`
}

// BloatReport summarizes disk usage, APFS local snapshots, and regenerable bloat.
type BloatReport struct {
	DiskTotalBytes        uint64      `json:"disk_total_bytes"`
	DiskUsedBytes         uint64      `json:"disk_used_bytes"`
	DiskFreeBytes         uint64      `json:"disk_free_bytes"`
	APFSSnapshots         []string    `json:"apfs_snapshots,omitempty"`
	Items                 []BloatItem `json:"items"`
	TotalReclaimableBytes int64       `json:"total_reclaimable_bytes"`
}

// AnalyzeBloat inspects disk usage, APFS local snapshots, and major regenerable
// macOS "System Data" / developer bloat directories.
func AnalyzeBloat(homeDir string) *BloatReport {
	report := &BloatReport{}

	// 1. Disk usage via statfs
	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil {
		bsize := uint64(st.Bsize)
		report.DiskTotalBytes = st.Blocks * bsize
		report.DiskFreeBytes = st.Bavail * bsize
		if report.DiskTotalBytes >= report.DiskFreeBytes {
			report.DiskUsedBytes = report.DiskTotalBytes - report.DiskFreeBytes
		}
	}

	// 2. APFS local snapshots (macOS only — huge hidden System Data culprit)
	if runtime.GOOS == "darwin" {
		report.APFSSnapshots = listAPFSSnapshots()
	}

	// 3. Known macOS developer / System Data black holes
	candidates := []struct {
		name     string
		category string
		relPath  string
		hint     string
	}{
		{"Xcode DerivedData", "xcode", "Library/Developer/Xcode/DerivedData", "rm -rf ~/Library/Developer/Xcode/DerivedData"},
		{"iOS Simulators & Runtimes", "xcode", "Library/Developer/CoreSimulator", "xcrun simctl delete unavailable"},
		{"Xcode Archives", "xcode", "Library/Developer/Xcode/Archives", "Clean old archives in Xcode Organizer"},
		{"Docker Desktop Disk Image", "containers", "Library/Containers/com.docker.docker/Data", "docker system prune -a --volumes"},
		{"OrbStack Data", "containers", "Library/Group Containers/HUAQ24HBR6.dev.orbstack", "orbctl prune / docker system prune"},
		{"Colima VMs", "containers", ".colima", "colima delete"},
		{"iOS Device Backups", "ios-backups", "Library/Application Support/MobileSync/Backup", "Remove old iPhone/iPad backups in Finder"},
		{"Ollama Local Models", "ai-models", ".ollama/models", "Backed up as manifest only — safe to wipe & re-pull"},
		{"LM Studio Models", "ai-models", ".lmstudio/models", "Re-download models after reset"},
		{"HuggingFace Model Cache", "ai-models", ".cache/huggingface", "rm -rf ~/.cache/huggingface"},
		{"Homebrew Download Cache", "caches", "Library/Caches/Homebrew", "brew cleanup --prune=all"},
		{"npm / pnpm / yarn Caches", "caches", ".npm", "npm cache clean --force"},
		{"pnpm Store", "caches", "Library/pnpm/store", "pnpm store prune"},
		{"Go Module & Build Cache", "caches", "Library/Caches/go-build", "go clean -cache -modcache"},
		{"User Trash", "caches", ".Trash", "Empty Trash"},
	}

	// Bound each directory walk so a slow/dying disk never stalls preflight.
	for _, c := range candidates {
		full := filepath.Join(homeDir, c.relPath)
		if _, err := os.Stat(full); err != nil {
			continue
		}
		sz := boundedDirSize(full, 1500*time.Millisecond)
		if sz < 1024*1024 { // ignore < 1 MB noise
			continue
		}
		report.Items = append(report.Items, BloatItem{
			Name:        c.name,
			Category:    c.category,
			Path:        full,
			Bytes:       sz,
			ReclaimHint: c.hint,
		})
		report.TotalReclaimableBytes += sz
	}

	sort.Slice(report.Items, func(i, j int) bool {
		return report.Items[i].Bytes > report.Items[j].Bytes
	})

	return report
}

func listAPFSSnapshots() []string {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tmutil", "listlocalsnapshots", "/")
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var snaps []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "com.apple.") {
			snaps = append(snaps, line)
		}
	}
	return snaps
}

func boundedDirSize(root string, timeout time.Duration) int64 {
	deadline := time.Now().Add(timeout)
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if time.Now().After(deadline) {
			return filepath.SkipAll
		}
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
