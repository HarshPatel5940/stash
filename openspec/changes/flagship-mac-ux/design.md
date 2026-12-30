# Design

## Context

See `proposal.md`. Stash v2.2.0 already has:
- `internal/cloud` (`Provider` interface, `S3Provider`, `Presets`, `BuildMachinePrefix`)
- `internal/dashboard` (localhost HTTP/SSE server + Hallmark light/dark/dusk Web UI + actionable Bloat & Git endpoints)
- `cmd/stash-app` (native Cocoa `NSStatusItem` + `WKWebView` macOS app with zero third-party GUI deps)

## Goals / Non-Goals

**Goals:**
- Keep zero new external Go dependencies and keep `CGO_ENABLED=0 go build .` green.
- Share the same embedded Web UI (`/?popover=1` compact mode) inside the native macOS `NSPopover` so popover styling automatically matches Light/Dark/Dusk themes and requires zero duplicated Cocoa layout code.
- Never embed secrets or accept arbitrary shell strings from HTTP requests.

**Non-Goals:**
- Automatic silent binary self-replacement of signed `.app` bundles (the update checker notifies and opens the release `.dmg` download cleanly so macOS Gatekeeper/code-signing remains predictable).

## Decisions

### 1. Folder / iCloud Drive Cloud Provider (`internal/cloud/folder.go`)
- Add `FolderProvider` implementing `cloud.Provider` when `cfg.Provider == "folder"` or `cfg.Preset == "icloud"` (or `cfg.Preset == "folder"`).
- Default iCloud Drive path: `~/Library/Mobile Documents/com~apple~CloudDocs/StashBackups` (detected via `DefaultICloudDir()` and `IsICloudAvailable()`).
- Store per-Mac backups under `<rootDir>/<prefix>` using atomic `.tmp` write + `os.Rename` so iCloud Drive / Dropbox never syncs half-written `.tar.gz.age` files.
- Add `ListMachines(ctx)` helper for both `FolderProvider` (lists subdirectories containing backups) and `S3Provider` (`ListObjectsV2` with `Delimiter: "/"` on base prefix) so `GET /api/cloud/machines` works uniformly across iCloud and S3/R2/B2!

### 2. Wipe-Safe Autopilot & Drift (`internal/dashboard/autopilot.go`)
- **Autopilot (`POST /api/autopilot/run`)**: Spawns a tracked `*Job` (reusing the exact same SSE `/api/jobs/<id>` stream drawer!) running a Go goroutine orchestrating 4 crisp stages:
  1. Push all clean unpushed Git repos (via non-interactive `git push` with `GIT_TERMINAL_PROMPT=0`)
  2. Run `stash backup --vault-wip -v`
  3. Run `stash verify 1`
  4. Sync to configured Cloud (`stash sync up`) and any mounted registered external drive (`stash drive sync --verify`)
- **Drift (`GET /api/drift`)**: Fast non-blocking summary combining cached backup age, cached Git dirty/unpushed counts, and current vs recorded Brewfile count (when a local index/latest backup metadata is available or quick `brew list --formula` / `--cask` count).

### 3. 1-Click macOS Maintenance & Visual Scope Editor (`internal/dashboard/maintenance.go`)
- **Touch ID for `sudo` (`POST /api/system/touchid-sudo`)**: Runs a fixed, hardcoded AppleScript `do shell script "sed -e 's/^#auth/auth/' /etc/pam.d/sudo_local.template > /etc/pam.d/sudo_local && chmod 444 /etc/pam.d/sudo_local" with administrator privileges` — zero user input interpolated into shell!
- **APFS Local Snapshot Thinning (`POST /api/bloat/thin-apfs`)**: Runs fixed `do shell script "/usr/bin/tmutil thinlocalsnapshots / 20000000000 4" with administrator privileges` — zero user input interpolated!
- **Visual Backup Scope (`GET/POST /api/config/scope`)**: Reads/writes typed fields in `~/.stash.yaml` (`Backup.KeepCount`, `Backup.AutoCleanup`, `MacOSDefaults.Enabled`, `DevConfigs.Enabled`, `Browsers.Enabled`, `Secrets.Directories`, `Git.SearchDirs`, `AdditionalDotfiles`).

### 4. Native Menu Bar `NSPopover`, `⌘K` Command Palette & Update Checker
- **`NSPopover` in `cmd/stash-app/darwin_app.m`**:
  - Status button handles left-click (toggle `NSPopover` anchored to `statusItem.button` with `behavior = NSPopoverBehaviorTransient`, size `348×440`, hosting a `WKWebView` loaded with `<initialURL>&popover=1`) and right-click (`NSMenu` with Open Control Center & Quit Stash).
  - Add a tiny `WKScriptMessageHandler` (`window.webkit.messageHandlers.stashHost.postMessage(...)`) so buttons inside the popover can trigger `openWindow(tab)`, `quickAction(action)`, or `quitApp()` natively!
- **Compact Popover Mode in `internal/dashboard/web/`**: When `?popover=1` is present on the URL, `body.popover-mode` renders a sleek, ultra-clean mini dashboard (Readiness Ring, Score & Headline, Backup Age, and 5 tactile 1-click buttons: **Make Mac Wipe-Safe**, **Back Up Now**, **Sync Cloud**, **Clean Safe Caches**, **Open Control Center** + **Quit**).
- **`⌘K` Command Palette**: Pure vanilla JS + Hallmark-tokenized modal (`#cmd-palette`) bound to `Meta+K` / `Ctrl+K` and `Escape`, with arrow-key navigation and instant execution of navigation, theme swaps, cache cleanup, Git push-all, autopilot, and backup actions.
- **Update Checker (`GET /api/system/update-check`)**: Queries GitHub Releases API with a 4s timeout, caches the result in memory for 6 hours, compares semver tags cleanly, and returns `{update_available, latest_version, current_version, release_url}`.

## Risks / Trade-offs

- **[iCloud Drive file placeholders / offline eviction]** → Always write atomically to `.tmp` then rename; report clear errors if iCloud Drive directory isn't mounted/signed in.
- **[`osascript` admin prompts when user cancels]** → Detect AppleScript user-cancel error (`-128`) and return a friendly `"cancelled by user"` status rather than an ugly shell error.
- **[Popover memory footprint]** → Lazily load or reuse a single lightweight `WKWebView` for the popover; refresh its data cleanly via `document.visibilityState` / JS hook whenever opened.
