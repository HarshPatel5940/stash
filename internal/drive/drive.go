// Package drive manages registered external drives, macOS StartOnMount
// LaunchAgent auto-syncing, native desktop notifications, and self-bootstrapping
// Rescue Kits (RESTORE_MY_MAC.command + portable stash binary).
package drive

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/harshpatel5940/stash/internal/config"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/incremental"
)

const (
	LaunchAgentLabel = "com.stash.drive-sync"
	DriveMarkerFile  = ".stash-drive-id"
	DefaultSubdir    = "stash-backups"
)

// DriveInfo describes an identified storage volume.
type DriveInfo struct {
	Name       string
	UUID       string
	MountPath  string
	FreeBytes  uint64
	TotalBytes uint64
}

// MountedDrive pairs a configured drive with its live mount path and capacity.
type MountedDrive struct {
	Config     config.DriveConfig
	MountPath  string
	FreeBytes  uint64
	TotalBytes uint64
}

// SyncReport summarizes what was copied to an external drive.
type SyncReport struct {
	DriveName        string
	MountPath        string
	TargetDir        string
	CopiedFiles      []string
	SkippedFiles     int
	CopiedBytes      int64
	EscrowCopied     bool
	RescueKitUpdated bool
	LatestBackupPath string
	PrunedFiles      []string
	Duration         time.Duration
}

// IdentifyDrive resolves a drive's hardware UUID (via macOS diskutil) or
// creates/reads a persistent .stash-drive-id marker file at the drive root.
func IdentifyDrive(mountPath string) (*DriveInfo, error) {
	absPath, err := filepath.Abs(mountPath)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(absPath)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("mount path is not an accessible directory: %s", absPath)
	}

	di := &DriveInfo{
		Name:      filepath.Base(absPath),
		MountPath: absPath,
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs(absPath, &st); err == nil {
		bsize := uint64(st.Bsize)
		di.TotalBytes = st.Blocks * bsize
		di.FreeBytes = st.Bavail * bsize
	}

	// Try macOS diskutil for hardware Volume UUID & Name
	if runtime.GOOS == "darwin" {
		if uuid, volName := diskutilInfo(absPath); uuid != "" {
			di.UUID = uuid
			if volName != "" {
				di.Name = volName
			}
		}
	}

	// Always ensure/read marker file so exFAT/FAT/relocated mounts stay recognizable
	markerPath := filepath.Join(absPath, DriveMarkerFile)
	if raw, err := os.ReadFile(markerPath); err == nil {
		markerID := strings.TrimSpace(string(raw))
		if markerID != "" && di.UUID == "" {
			di.UUID = markerID
		}
	}
	if di.UUID == "" {
		di.UUID = generateDriveID()
	}
	_ = os.WriteFile(markerPath, []byte(di.UUID+"\n"), 0644)

	return di, nil
}

func diskutilInfo(mountPath string) (uuid, volName string) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "diskutil", "info", mountPath).Output()
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Volume UUID:") {
			uuid = strings.TrimSpace(strings.TrimPrefix(trimmed, "Volume UUID:"))
		} else if strings.HasPrefix(trimmed, "Volume Name:") {
			volName = strings.TrimSpace(strings.TrimPrefix(trimmed, "Volume Name:"))
		}
	}
	return uuid, volName
}

func generateDriveID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "stash-drv-" + hex.EncodeToString(b)
}

// FindMountedDrives scans registered drives against their recorded mount paths
// and mounted volumes under volumesRoot (defaults to /Volumes).
func FindMountedDrives(registered []config.DriveConfig, volumesRoot string) []MountedDrive {
	if volumesRoot == "" {
		volumesRoot = "/Volumes"
	}

	// Build candidate mount directories
	candidates := map[string]bool{}
	for _, d := range registered {
		if d.MountPath != "" {
			if info, err := os.Stat(d.MountPath); err == nil && info.IsDir() {
				candidates[d.MountPath] = true
			}
		}
	}
	if entries, err := os.ReadDir(volumesRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			candidates[filepath.Join(volumesRoot, e.Name())] = true
		}
	}

	// Map candidate path -> detected UUID (fast marker check first, diskutil fallback)
	pathUUID := map[string]string{}
	for p := range candidates {
		if raw, err := os.ReadFile(filepath.Join(p, DriveMarkerFile)); err == nil {
			if id := strings.TrimSpace(string(raw)); id != "" {
				pathUUID[p] = id
				continue
			}
		}
		if runtime.GOOS == "darwin" {
			if uuid, _ := diskutilInfo(p); uuid != "" {
				pathUUID[p] = uuid
			}
		}
	}

	var mounted []MountedDrive
	for _, reg := range registered {
		for p, uuid := range pathUUID {
			if uuid != "" && strings.EqualFold(uuid, reg.UUID) {
				var st syscall.Statfs_t
				var freeB, totalB uint64
				if err := syscall.Statfs(p, &st); err == nil {
					bsize := uint64(st.Bsize)
					totalB = st.Blocks * bsize
					freeB = st.Bavail * bsize
				}
				mounted = append(mounted, MountedDrive{
					Config:     reg,
					MountPath:  p,
					FreeBytes:  freeB,
					TotalBytes: totalB,
				})
				break
			}
		}
	}
	return mounted
}

// SyncToDrive mirrors backups and optional passphrase escrow (never raw key!)
// to target drive and optionally refreshes the self-bootstrapping Rescue Kit.
func SyncToDrive(backupDir string, target MountedDrive, stashBinaryPath string, createRescueKit bool, keep int) (*SyncReport, error) {
	start := time.Now()
	subdir := strings.TrimSpace(target.Config.Subdir)
	if subdir == "" {
		subdir = DefaultSubdir
	}
	destDir := filepath.Join(target.MountPath, subdir)
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create backup dir on drive %s: %w", target.MountPath, err)
	}

	report := &SyncReport{
		DriveName: target.Config.Name,
		MountPath: target.MountPath,
		TargetDir: destDir,
	}

	entries, err := os.ReadDir(backupDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("failed to read backup dir %s: %w", backupDir, err)
	}

	type backupCandidate struct {
		name    string
		src     string
		modTime time.Time
		size    int64
	}
	var backups []backupCandidate

	// Apply retention before copying so backups that the drive prune would
	// delete straight away are never copied in the first place.
	willPrune := map[string]bool{}
	if keep > 0 {
		var all []string
		seen := map[string]bool{}
		addName := func(n string) {
			if isPrunableBackupName(n) && !seen[n] {
				seen[n] = true
				all = append(all, n)
			}
		}
		for _, e := range entries {
			if !e.IsDir() {
				addName(e.Name())
			}
		}
		if dstEntries, err := os.ReadDir(destDir); err == nil {
			for _, e := range dstEntries {
				if !e.IsDir() {
					addName(e.Name())
				}
			}
		}
		willPrune = pruneSet(all, keep)
	}

	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		isBackup := strings.HasPrefix(name, "backup-") &&
			(strings.HasSuffix(name, ".tar.gz.age") || strings.HasSuffix(name, ".tar.gz"))
		isEscrow := name == crypto.DefaultEscrowFilename
		if !isBackup && !isEscrow {
			continue
		}
		if isBackup && willPrune[name] {
			continue
		}

		info, err := e.Info()
		if err != nil {
			continue
		}
		src := filepath.Join(backupDir, name)
		dst := filepath.Join(destDir, name)

		if isBackup {
			backups = append(backups, backupCandidate{name: name, src: src, modTime: info.ModTime(), size: info.Size()})
		}

		// Skip unchanged files (same size and modtime >= source)
		if dstInfo, err := os.Stat(dst); err == nil && dstInfo.Size() == info.Size() && !dstInfo.ModTime().Before(info.ModTime().Truncate(2*time.Second)) {
			report.SkippedFiles++
			if isEscrow {
				report.EscrowCopied = true
			}
			continue
		}

		n, err := copyFileAtomic(src, dst, info.ModTime())
		if err != nil {
			return report, fmt.Errorf("failed copying %s to drive: %w", name, err)
		}
		report.CopiedFiles = append(report.CopiedFiles, name)
		report.CopiedBytes += n
		if isEscrow {
			report.EscrowCopied = true
		}
	}

	if len(backups) > 0 {
		sort.Slice(backups, func(i, j int) bool {
			return backups[i].modTime.After(backups[j].modTime)
		})
		report.LatestBackupPath = filepath.Join(destDir, backups[0].name)
	}

	if keep > 0 {
		report.PrunedFiles = PruneBackups(destDir, keep)
	}

	if createRescueKit {
		if err := WriteRescueKit(target.MountPath, subdir, stashBinaryPath); err == nil {
			report.RescueKitUpdated = true
		}
	}

	report.Duration = time.Since(start)
	return report, nil
}

// PruneBackups trims a directory of backup archives: first keeps only the
// newest archive per calendar day (the day's first backup is replaced by
// later ones), then keeps only the newest `keep` days. Only touches files
// named backup-YYYY-MM-DD-HHMMSS.tar.gz[.age]; never the escrow file.
// Returns deleted names.
func PruneBackups(dir string, keep int) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && isPrunableBackupName(e.Name()) {
			names = append(names, e.Name())
		}
	}

	var deleted []string
	for n := range pruneSet(names, keep) {
		if os.Remove(filepath.Join(dir, n)) == nil {
			deleted = append(deleted, n)
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(deleted)))
	return deleted
}

func isPrunableBackupName(n string) bool {
	return len(n) >= len("backup-2006-01-02-") && strings.HasPrefix(n, "backup-") &&
		(strings.HasSuffix(n, ".tar.gz.age") || strings.HasSuffix(n, ".tar.gz"))
}

// pruneSet applies the retention policy (newest archive per day, newest
// `keep` days) to names and returns the ones to delete. Bases of kept
// incremental backups are never selected: deleting them would make the
// incremental unrestorable.
func pruneSet(names []string, keep int) map[string]bool {
	sorted := append([]string(nil), names...)
	sort.Sort(sort.Reverse(sort.StringSlice(sorted)))

	seenDay := map[string]bool{}
	var kept, planned []string
	for _, n := range sorted {
		day := n[len("backup-") : len("backup-")+10]
		if seenDay[day] {
			planned = append(planned, n)
			continue
		}
		seenDay[day] = true
		kept = append(kept, n)
	}
	if keep > 0 && len(kept) > keep {
		planned = append(planned, kept[keep:]...)
		kept = kept[:keep]
	}

	out := map[string]bool{}
	for _, n := range incremental.FilterProtected(planned, kept) {
		out[n] = true
	}
	return out
}

// StableBinary returns a path for the stash binary that will survive the
// user tidying Downloads: binaries already in a package-managed or user bin
// dir are used as-is, anything else is copied to ~/.stash/bin/stash.
func StableBinary(exe string) string {
	home, err := os.UserHomeDir()
	if err != nil || exe == "" {
		return exe
	}
	for _, prefix := range []string{"/opt/homebrew/", "/usr/local/", filepath.Join(home, "go", "bin"), filepath.Join(home, ".stash", "bin")} {
		if strings.HasPrefix(exe, prefix) {
			return exe
		}
	}
	dst := filepath.Join(home, ".stash", "bin", "stash")
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return exe
	}
	info, err := os.Stat(exe)
	if err != nil {
		return exe
	}
	if _, err := copyFileAtomic(exe, dst, info.ModTime()); err != nil {
		return exe
	}
	_ = os.Chmod(dst, 0755)
	return dst
}

// WriteRescueKit places a portable stash binary, a double-clickable
// RESTORE_MY_MAC.command script, and README_RESCUE.txt onto the external drive.
func WriteRescueKit(mountPath, backupSubdir, stashBinaryPath string) error {
	rescueDir := filepath.Join(mountPath, "stash-rescue")
	if err := os.MkdirAll(rescueDir, 0755); err != nil {
		return err
	}

	// Copy current stash executable into stash-rescue/stash if available
	if stashBinaryPath == "" {
		if exe, err := os.Executable(); err == nil {
			stashBinaryPath = exe
		}
	}
	if stashBinaryPath != "" {
		if info, err := os.Stat(stashBinaryPath); err == nil && !info.IsDir() {
			dstBin := filepath.Join(rescueDir, "stash")
			if _, err := copyFileAtomic(stashBinaryPath, dstBin, info.ModTime()); err == nil {
				_ = os.Chmod(dstBin, 0755)
			}
		}
	}

	commandScript := fmt.Sprintf(`#!/bin/bash
# ==============================================================================
# Stash Self-Bootstrapping Rescue Script
# Double-click this file on a freshly wiped Mac to restore everything!
# ==============================================================================
set -e

DRIVE_ROOT="$(cd "$(dirname "$0")" && pwd)"
STASH_BIN="$DRIVE_ROOT/stash-rescue/stash"
BACKUP_DIR="$DRIVE_ROOT/%s"
ESCROW_FILE="$BACKUP_DIR/%s"
KEY_PATH="$HOME/.stash.key"

echo ""
echo "=============================================="
echo "  Stash Mac Phoenix Rescue"
echo "=============================================="
echo "  Drive: $DRIVE_ROOT"
echo ""

if [ ! -x "$STASH_BIN" ]; then
  if command -v stash >/dev/null 2>&1; then
    STASH_BIN="$(command -v stash)"
  else
    echo "Installing stash CLI..."
    curl -fsSL https://raw.githubusercontent.com/harshpatel5940/stash/main/install.sh | bash
    STASH_BIN="stash"
  fi
fi

# Recover ~/.stash.key from passphrase escrow if missing on fresh Mac
if [ ! -f "$KEY_PATH" ] && [ -f "$ESCROW_FILE" ]; then
  echo "No ~/.stash.key found on this fresh Mac — found passphrase escrow!"
  "$STASH_BIN" key recover "$ESCROW_FILE" -o "$KEY_PATH"
fi

# Find latest backup archive on this drive
LATEST_BACKUP="$(ls -t "$BACKUP_DIR"/backup-*.tar.gz.age "$BACKUP_DIR"/backup-*.tar.gz 2>/dev/null | head -n 1 || true)"
if [ -z "$LATEST_BACKUP" ]; then
  echo "No backup archives found in $BACKUP_DIR"
  exit 1
fi

echo "Found latest backup: $(basename "$LATEST_BACKUP")"
echo ""
"$STASH_BIN" restore --phoenix "$LATEST_BACKUP"

echo ""
echo "Launching macOS post-reset permission concierge..."
"$STASH_BIN" finish
`, backupSubdir, crypto.DefaultEscrowFilename)

	cmdPath := filepath.Join(mountPath, "RESTORE_MY_MAC.command")
	if err := os.WriteFile(cmdPath, []byte(commandScript), 0755); err != nil {
		return err
	}

	readme := fmt.Sprintf(`STASH RESCUE DRIVE
==================

This drive contains encrypted Stash backups in: ./%s/

HOW TO RESTORE ON A BRAND-NEW / FRESHLY WIPED MAC:
1. Plug this drive into your freshly reset Mac.
2. Double-click "RESTORE_MY_MAC.command" in Finder (or run it from Terminal).
3. If ~/.stash.key is not present yet, enter your recovery passphrase to unwrap
   %s/%s automatically (or copy ~/.stash.key from your password manager / QR card).
4. Stash Phoenix mode will restore your terminal & identity in ~90 seconds,
   clone active repos with .env + WIP patches, prune unused apps, and launch
   'stash finish' to walk through macOS Privacy permissions.

Generated by Stash on %s
`, backupSubdir, backupSubdir, crypto.DefaultEscrowFilename, time.Now().Format(time.RFC3339))

	return os.WriteFile(filepath.Join(rescueDir, "README_RESCUE.txt"), []byte(readme), 0644)
}

// LaunchAgentPath returns ~/Library/LaunchAgents/com.stash.drive-sync.plist.
func LaunchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", LaunchAgentLabel+".plist"), nil
}

// GenerateLaunchAgentPlist renders a macOS StartOnMount LaunchAgent plist XML.
func GenerateLaunchAgentPlist(stashBin, logFile string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>drive</string>
		<string>sync</string>
		<string>--on-mount</string>
		<string>--debug</string>
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>PATH</key>
		<string>/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
	</dict>
	<key>StartOnMount</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>30</integer>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, LaunchAgentLabel, stashBin, logFile, logFile)
}

// InstallLaunchAgent writes and loads the macOS StartOnMount LaunchAgent.
func InstallLaunchAgent(stashBin, plistPath string, loadWithLaunchctl bool) error {
	if plistPath == "" {
		var err error
		plistPath, err = LaunchAgentPath()
		if err != nil {
			return err
		}
	}
	home, _ := os.UserHomeDir()
	logDir := filepath.Join(home, ".stash", "logs")
	_ = os.MkdirAll(logDir, 0700)
	logFile := filepath.Join(logDir, "drive-sync.log")

	if err := os.MkdirAll(filepath.Dir(plistPath), 0755); err != nil {
		return err
	}
	content := GenerateLaunchAgentPlist(stashBin, logFile)
	if err := os.WriteFile(plistPath, []byte(content), 0644); err != nil {
		return err
	}

	if loadWithLaunchctl && runtime.GOOS == "darwin" {
		_ = exec.Command("launchctl", "unload", plistPath).Run()
		if err := exec.Command("launchctl", "load", plistPath).Run(); err != nil {
			return fmt.Errorf("plist written to %s, but launchctl load failed: %w", plistPath, err)
		}
	}
	return nil
}

// UninstallLaunchAgent unloads and removes the StartOnMount LaunchAgent plist.
func UninstallLaunchAgent(plistPath string) error {
	if plistPath == "" {
		var err error
		plistPath, err = LaunchAgentPath()
		if err != nil {
			return err
		}
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("launchctl", "unload", plistPath).Run()
	}
	if err := os.Remove(plistPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Notify displays a native macOS notification banner (silent in tests/non-macOS).
func Notify(title, message string) {
	if runtime.GOOS != "darwin" || os.Getenv("STASH_NO_NOTIFY") == "1" {
		return
	}
	esc := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		return strings.ReplaceAll(s, `"`, `\"`)
	}
	if tn, err := exec.LookPath("terminal-notifier"); err == nil {
		// -group makes each new banner replace the previous Stash one
		// instead of stacking.
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if exec.CommandContext(ctx, tn, "-group", "stash-sync", "-title", title, "-message", message).Run() == nil {
			return
		}
	}
	script := fmt.Sprintf(`display notification "%s" with title "%s"`, esc(message), esc(title))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "osascript", "-e", script).Run()
}

func copyFileAtomic(src, dst string, modTime time.Time) (int64, error) {
	tmp := dst + ".tmp"
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()

	out, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	n, copyErr := io.Copy(out, in)
	if copyErr == nil {
		// Flush to the device before the rename: external drives are often
		// unplugged right after a sync.
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return 0, copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return 0, closeErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if !modTime.IsZero() {
		_ = os.Chtimes(dst, modTime, modTime)
	}
	return n, nil
}
