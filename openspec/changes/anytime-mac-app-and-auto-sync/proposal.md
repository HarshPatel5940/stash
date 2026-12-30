# Proposal

## Why

Stash already backs up and restores nearly an entire macOS developer environment, but switching to a brand-new Mac at any moment still requires too much terminal babysitting and manual setup. Restores hit interactive prompt storms and silent hangs (GitHub issue #11), `stash start` only displays a passive `"StartOnMount Daemon: Not Installed"` badge with no S3/cloud auto-backup controls, and new users must install CLI tools manually instead of downloading a self-contained macOS `.app` that sits in the menu bar, keeps cloud and drive backups fresh on a battery-aware schedule, and rebuilds a fresh Mac with minimal friction.

## What Changes

- **Phase 1 — Frictionless Restore & Minimal Bootstrap (`restore-auth-and-progress`)**:
  - Eliminate repeated `Password:` prompts during Homebrew cask installs by replacing fragile `sudo -v` warming with a scoped `SUDO_ASKPASS` flow (and Touch ID guidance) across sub-processes.
  - Fix parallel Git repo cloning prompt storms by prompting once upfront for Git authorization mode (auto-rewrite GitHub HTTPS remotes to SSH using restored keys, authenticate via `gh`, or skip private HTTPS repos), enforcing `GIT_TERMINAL_PROMPT=0` on all parallel clones, and rendering a live progress bar with cloned/skipped/failed counts.
  - Enforce minimal dependency bootstrapping during init and onboarding: install Homebrew and lightweight helpers (`dockutil`, `mas`, `terminal-notifier`) only, never heavyweight user applications such as VS Code or Node.js unless explicitly requested.
- **Phase 2 — Automated Cloud & Drive Daemons (`scheduled-cloud-and-drive-sync`)**:
  - Add a battery-aware scheduled backup LaunchAgent (`com.stash.auto-backup`) with configurable interval (e.g., hourly, every 6h, daily), AC/battery threshold & Low Power Mode gating, automatic catch-up, and optional post-backup cloud upload (`cloud.auto_sync`).
  - Upgrade S3-compatible cloud storage (AWS S3, Cloudflare R2, Backblaze B2, DigitalOcean Spaces, MinIO) with provider presets, macOS Keychain-backed credential storage, connection testing, per-Mac bucket prefixing, passphrase key-escrow (`stash-key.age`) sync, and remote retention pruning.
  - Add unified daemon management (CLI + API + dashboard parity) so users can inspect, install, and toggle both the `StartOnMount` external-drive daemon and the scheduled cloud auto-backup daemon in one click instead of seeing a dead `"Not Installed"` label.
- **Phase 3 — Unified Apple-Native Web UI, Featherweight Cocoa Menu Bar `Stash.app` & Automated `.dmg` Releases (`macos-menubar-app`, `app-release-packaging`)**:
  - Upgrade the embedded quiet light/dark Web UI (`internal/dashboard/web/`) into a complete macOS Control Center featuring First-Run Onboarding, a Cloud (R2/B2/S3/Spaces/MinIO) & Battery-Aware Schedule studio with remote backup browser, 1-click daemon toggles, Settings (Launch at Login, CLI PATH install), and a guided New-Mac 3-Phase Phoenix Restore flow with upfront single-prompt admin & Git auth.
  - Wrap that exact embedded dashboard server inside a featherweight native macOS `Stash.app` (`cmd/stash-app`) using Apple's built-in **Cocoa (`NSStatusItem` menu bar) + `WKWebView` (native macOS window)** with zero third-party GUI framework dependencies, so one polished UI powers both `stash start` and `Stash.app`.
  - Extend the GitHub Actions release pipeline to build and publish a universal macOS `Stash.app` / `Stash.dmg` artifact on every `v*.*.*` tag alongside the existing zero-CGO `stash` CLI binaries and Homebrew tap.

## Capabilities

### New Capabilities

- `restore-auth-and-progress`: Non-interactive parallel Git cloning with upfront auth selection and live progress reporting, single-prompt privilege escalation for Homebrew cask installs, and minimal dependency bootstrapping without unwanted user apps.
- `scheduled-cloud-and-drive-sync`: Battery-aware scheduled background backups, Keychain-backed S3-compatible cloud auto-sync with provider presets and escrow replication, and one-click lifecycle management for both scheduled-backup and `StartOnMount` LaunchAgents across CLI and UI.
- `macos-menubar-app`: Unified Apple-native embedded Web UI wrapped in a featherweight native macOS Cocoa menu bar (`NSStatusItem`) + `WKWebView` application providing live backup readiness status, zero-CLI onboarding, destination and daemon management, and a guided New-Mac Phoenix restore workflow.
- `app-release-packaging`: Automated macOS `.app` bundle and `.dmg` build and GitHub Release publishing alongside the pure-Go CLI and Homebrew tap.

### Modified Capabilities

<!-- None: this repository is initializing its OpenSpec baseline with this change. -->

## Impact

- **Affected Packages**:
  - `cmd/init.go`, `cmd/backup.go`, `cmd/phoenix.go`, `cmd/restore.go`, `cmd/sync.go`, `cmd/drive.go`, new `cmd/schedule.go` (or daemon subcommands)
  - `internal/packager/sudo.go`, `internal/packager/installer.go`
  - `internal/phoenix/phoenix.go`, `internal/phoenix/ssh.go`
  - `internal/config/config.go`, `internal/cloud/s3.go`, new `internal/scheduler/`, new `internal/keychain/`
  - `internal/dashboard/` (`server.go`, `handlers.go`, `web/index.html`, `web/app.js`) for daemon toggle & cloud config parity
  - New `cmd/stash-app/` (native Cocoa `NSStatusItem` + `WKWebView` shell), `internal/appstate/`, and `internal/appicon/`
- **Dependencies**: Zero third-party GUI dependencies (`Stash.app` links only macOS system `Cocoa` and `WebKit` frameworks via CGO, while the `stash` CLI remains `CGO_ENABLED=0` and lightweight).
- **CI / Release**: `.github/workflows/release.yml`, `.github/workflows/test.yml`, `Makefile`, and `.goreleaser.yml` (adds macOS CGO build + `Stash.app`/`Stash.dmg` packaging step on `macos-latest`).
- **Backwards Compatibility**: Fully backwards-compatible with existing `~/.stash.yaml`, `~/.stash.key`, existing `.tar.gz.age` archives, and all existing `stash` CLI commands.
