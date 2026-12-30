# Proposal

## Why

Stash v2.2.0 ships a native Cocoa menu bar app (`Stash.app`), Keychain-backed S3 cloud auto-sync, battery-aware scheduling, and Hallmark-styled actionable Disk Space and Git tools. However, non-S3 users still have to configure buckets manually, taking a Mac to "100% safe to wipe" still takes multiple separate clicks, APFS snapshots and Touch ID for `sudo` still instruct users to paste terminal commands, `~/.stash.yaml` still requires manual YAML editing for backup scope, and clicking the menu bar icon shows a plain text menu instead of an interactive macOS popover.

## What Changes

- **Zero-Config iCloud Drive & Multi-Mac Cloud Switcher (`icloud-and-multi-mac-sync`)**:
  - Add a local/synced folder cloud provider (`provider: "folder"`, preset `icloud` defaulting to iCloud Drive `~/Library/Mobile Documents/com~apple~CloudDocs/StashBackups`) implementing `cloud.Provider` so backups and `stash-key.age` replicate across Macs with zero API keys or bucket setup.
  - Add multi-Mac prefix discovery (`GET /api/cloud/machines`) and a Machine Switcher in the Cloud Backups browser so users sharing one bucket or iCloud folder across multiple Macs can browse and restore from any machine.
- **1-Click Wipe-Safe Autopilot & Live Drift View (`wipe-safe-autopilot-and-drift`)**:
  - Add a single **"Make Mac Wipe-Safe"** autopilot workflow (`POST /api/autopilot/run`) that chains pushing clean unpushed Git repos, running an encrypted `--vault-wip` backup, verifying decrypt integrity, and syncing to Cloud and mounted external drives with live step progress.
  - Add a live **Drift Summary** (`GET /api/drift`) comparing current Mac state against the latest backup (dirty/unpushed Git repos, newly installed/removed Homebrew entries, and elapsed time) directly on Overview.
- **1-Click macOS Maintenance & Visual Scope Editor (`one-click-macos-maintenance`)**:
  - Add 1-click **Enable Touch ID for `sudo`** (`POST /api/system/touchid-sudo`) and 1-click **Thin APFS Local Snapshots** (`POST /api/bloat/thin-apfs`) backed by macOS native administrator authorization dialogs instead of copy-paste terminal hints.
  - Add a **Visual Backup Scope Editor** (`GET/POST /api/config/scope`) in Settings to toggle dotfiles, secrets directories, macOS defaults, AI/dev configs, browsers, Git search paths, and backup retention without editing `~/.stash.yaml`.
- **Native Menu Bar `NSPopover`, `⌘K` Command Palette & Update Checker (`command-palette-popover-and-updater`)**:
  - Upgrade the `Stash.app` menu bar click from a plain `NSMenu` to a native translucent macOS `NSPopover` mini-dashboard (`WKWebView` compact popover mode) with readiness ring, live status, and 1-click quick actions (with right-click context menu for fast Quit).
  - Add a global **`⌘K` Command Palette** inside the Web UI for instant keyboard navigation, theme switching, cache cleanup, repo actions, and autopilot execution.
  - Add a cached, non-blocking **GitHub Release Update Checker** (`GET /api/system/update-check`) surfacing a subtle update pill linking directly to the latest universal `.dmg`.

## Capabilities

### New Capabilities

- `icloud-and-multi-mac-sync`: Zero-config iCloud Drive / synced-folder cloud destination and multi-Mac remote backup browser.
- `wipe-safe-autopilot-and-drift`: One-click end-to-end Wipe-Safe autopilot workflow and live drift detection since the last backup.
- `one-click-macos-maintenance`: Native admin-prompted 1-click Touch ID for `sudo` setup, APFS local snapshot thinning, and visual backup scope configuration without YAML editing.
- `command-palette-popover-and-updater`: Interactive native macOS menu bar `NSPopover` mini-dashboard, global `⌘K` command palette, and cached release update checker.

### Modified Capabilities

<!-- None -->

## Impact

- **Affected Packages**:
  - `internal/cloud/` (new `folder.go`, updated `cloud.go` & `presets.go`)
  - `cmd/sync.go` (support `folder`/`icloud` provider in CLI sync)
  - `internal/dashboard/` (new `autopilot.go`, `maintenance.go`, updated `cloud_schedule.go`, `server.go`, `web/index.html`, `web/style.css`, `web/app.js`)
  - `cmd/stash-app/` (`darwin_app.h`, `darwin_app.m`, `main.go` — `NSPopover` support)
- **Dependencies**: Zero new Go dependencies; `stash` CLI stays `CGO_ENABLED=0`.
- **Backwards Compatibility**: Fully compatible with existing `~/.stash.yaml`, S3/R2/B2 configs, and CLI workflows.
