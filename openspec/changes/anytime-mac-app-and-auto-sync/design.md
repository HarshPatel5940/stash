# Design

## Context

See `proposal.md` for motivation and scope. Stash currently ships as a single zero-CGO Go binary (`main.go`, `cmd/*`, `internal/*`) released via GoReleaser on `macos-latest`. Key existing seams that shape this design:

- **Restore engine**: `cmd/phoenix.go`, `internal/phoenix/phoenix.go`, `internal/phoenix/ssh.go`, `internal/packager/installer.go`, and `internal/packager/sudo.go`.
- **Cloud & Drive subsystems**: `internal/cloud/s3.go` (AWS SDK v2, currently uses default credential chain only), `internal/drive/drive.go` (manages `com.stash.drive-sync` `StartOnMount` LaunchAgent and `RESTORE_MY_MAC.command`), and `internal/config/config.go` (`~/.stash.yaml`).
- **Local Web Dashboard**: `internal/dashboard/` (`server.go`, `handlers.go`, `web/*`) runs CLI subcommands as SSE jobs and caches subsystem state.
- **Release CI**: `.github/workflows/release.yml` already executes on `macos-latest`, making native macOS CGO compilation and `.dmg` packaging straightforward without extra runners.
- **Working tree baseline**: Local uncommitted changes in `cmd/init.go` and `README.md` already removed VS Code auto-install; Phase 1 builds directly on top of that work without reverting it.

## Goals / Non-Goals

**Goals:**
- Keep the `stash` CLI binary 100% `CGO_ENABLED=0`, fast, and independently buildable (`go build .`), while isolating native macOS `Cocoa`/`WebKit` CGO strictly to `cmd/stash-app` with zero third-party GUI dependencies.
- Share ONE unified, Apple-native Web UI (`internal/dashboard/web/`) and Go engine (`internal/*`) across both `stash start` and `Stash.app` so visual polish and capabilities never diverge.
- Guarantee zero plaintext credential persistence on disk (macOS Keychain for cloud secrets; ephemeral in-memory IPC for `SUDO_ASKPASS`).
- Make every phase independently testable and mergeable so work can be handed off cleanly across coding agents (e.g., Antigravity → Claude Code) at any task checkbox.

**Non-Goals:**
- Supporting Windows or Linux desktop builds for `Stash.app` (Stash is macOS-focused).
- Replacing Apple Migration Assistant or backing up full `/Applications` binaries or macOS Keychain passwords directly.
- Requiring paid Apple Developer ID notarization to build locally or cut releases (support Developer ID signing when CI secrets are present, with ad-hoc signing as default fallback).

## Decisions

### 1. Ephemeral Socket-Backed `SUDO_ASKPASS` for Single-Prompt Cask Elevation
- **Problem**: `internal/packager/sudo.go` warms `sudo -v` on the parent TTY, but `installer.go` runs `brew install --cask` via `exec.Command(...).CombinedOutput()` (no PTY) and macOS `sudoers` defaults to per-TTY timestamp tickets (`tty_tickets`). Privileged `.pkg` casks (`blackhole-*`, etc.) therefore prompt `Password:` on `/dev/tty` behind the progress bar.
- **Decision**: Introduce an `AskpassSession` in `internal/packager/sudo.go`:
  1. Prompt once upfront (via `term.ReadPassword` in CLI, or native password dialog callback in Fyne GUI) and verify the password immediately with `sudo -S -v`.
  2. Start an in-memory Unix domain socket (`0600`) inside a private `os.MkdirTemp("", "stash-askpass-*")` (`0700`) that returns the password on request and zeroes the byte slice on `Close()`.
  3. Write a tiny `0700` helper script in that temp dir that reads from the Unix socket (e.g. calling the current `stash` binary with an internal hidden `__askpass <socket-path>` subcommand, avoiding any external tools or plaintext secret on disk).
  4. Pass `SUDO_ASKPASS=<helper>` in the child environment of `brew install --cask` (and `sudo -A` where invoked directly), and destroy the socket, temp directory, and in-memory buffer in `defer` and on `SIGINT`/`SIGTERM`.
- **Alternatives considered**: Keeping `sudo -v` with a PTY wrapper (`creack/pty`) — brittle across cask installer subshells and harder to drive cleanly from a GUI window. Writing the password to a temp file — unacceptable security risk.

### 2. Upfront Git Auth Resolution + Non-Interactive Parallel Clones + Progress Callback
- **Decision**: Add `GitAuthMode` (`ssh`, `gh`, `https-non-interactive`) and `ProgressFunc(done, total int, repoName, status string)` to `phoenix.RehydrateRepos`:
  1. Before spawning workers, inspect `selectedRepos` for `https://` remotes.
  2. When HTTPS remotes exist and interactive mode is enabled (CLI or GUI), prompt once:
     - **`ssh` (Recommended when SSH keys exist)**: Call `EnsureSSHKeysLoaded`, then rewrite `https://github.com/<owner>/<repo>` URLs to `git@github.com:<owner>/<repo>.git` for clone execution (preserving remote hygiene or updating origin).
     - **`gh`**: Check `gh auth status`; if unauthenticated run `gh auth login` once, then run `gh auth setup-git`.
     - **`skip-private`**: Keep HTTPS remotes with `GIT_TERMINAL_PROMPT=0` so public repos clone and private ones fail fast with an actionable message.
  3. Every `git clone` command receives `GIT_TERMINAL_PROMPT=0` and `GCM_INTERACTIVE=never`.
  4. Emit progress updates thread-safely via `ProgressFunc` as each repo starts/completes; CLI renders `ui.NewProgressBar(len(repos), "Git repos")` and Fyne binds a live progress bar + status label.
- **Alternatives considered**: Serializing clones — too slow for 60+ repos.

### 3. Extracted Minimal Dependency Bootstrap (`internal/bootstrap`)
- **Decision**: Extract Homebrew and helper installation from `cmd/init.go` into `internal/bootstrap` with a `ProgressSink` callback so both `stash init` and the `Stash.app` Onboarding Wizard drive the exact same code.
- **Dependency set**: Homebrew + `dockutil`, `mas`, `terminal-notifier` only. Remove automatic `node` (`npm`) installation from default init (Node/nvm/fnm/volta are already managed by `internal/runtimes` or user choice) and keep VS Code permanently excluded.

### 4. Battery-Aware Scheduler (`internal/scheduler`) with Wake Catch-Up
- **Decision**:
  - Add `ScheduleConfig` to `internal/config/config.go`: `enabled`, `interval` (default `"6h"`), `min_battery_percent` (default `30`), `skip_on_low_power` (default `true`), `vault_wip` (default `true`), `auto_cloud_sync` (default `true`).
  - Install a macOS LaunchAgent at `~/Library/LaunchAgents/com.stash.auto-backup.plist` invoking `<stable-stash-bin> schedule run --background` on a lightweight 30-minute `StartInterval` (1800s).
  - Persist scheduler state in `~/.stash/scheduler-state.json` (`last_attempt`, `last_success`, `last_cloud_sync`, `deferred_reason`).
  - On each tick: if elapsed time since `last_success` < configured `interval`, exit immediately (<10ms). Otherwise check macOS power state via `pmset -g batt` (AC vs Battery + %) and `pmset -g` (`lowpowermode`). If on battery below threshold or in Low Power Mode, record `deferred_reason` and exit cleanly. Otherwise acquire a lockfile (`~/.stash/backup.lock`) to prevent overlapping runs with `StartOnMount`, run incremental backup (`--vault-wip`), upload to cloud if `cloud.auto_sync` is enabled, and notify only on failure or explicit config.
- **Alternatives considered**: Setting LaunchAgent `StartInterval` directly to 6h/24h — misses backups across laptop sleep cycles and cannot retry soon after a battery deferral.

### 5. macOS Keychain Credential Store (`internal/keychain`) + S3 Presets
- **Decision**:
  - Create `internal/keychain` wrapping macOS `/usr/bin/security` (`add-generic-password -U`, `find-generic-password -w`, `delete-generic-password`) behind a `Store` interface (so unit tests run cross-platform with an in-memory mock).
  - Extend `CloudConfig` in `internal/config/config.go` with `preset` (`aws`, `r2`, `b2`, `spaces`, `custom`), `auto_sync` (`bool`), `keep_count` (`int`), `sync_escrow` (`bool`, default `true`), `machine_prefix` (`bool`, default `true`), and `keychain_account` (metadata only; never secret values!).
  - Update `internal/cloud/s3.go` to accept optional static credentials resolved from Keychain (falling back to AWS default config chain if unset), add `TestConnection(ctx)` (validates `HeadBucket` + `ListObjectsV2` with `MaxKeys=1`), support uploading/downloading `stash-key.age` alongside `.tar.gz.age`, and add `Prune(keepCount int)`.
- **Alternatives considered**: Storing S3 keys in `~/.stash.yaml` — rejected because `~/.stash.yaml` is backed up and readable by any process. Using CGO macOS Security.framework bindings — rejected so `stash` CLI remains `CGO_ENABLED=0`.

### 6. Unified Daemon Controls & Web Dashboard Parity
- **Decision**:
  - Expose `stash drive daemon install|uninstall|status` and `stash schedule install|uninstall|status|run`.
  - Add corresponding JSON endpoints to `internal/dashboard/server.go` & `handlers.go`:
    - `POST /api/drives/daemon` (`{action: "install"|"uninstall"}`)
    - `GET/POST /api/cloud` (non-secret config + preset + `has_credentials` boolean; POST stores secrets directly into Keychain)
    - `POST /api/cloud/test`, `POST /api/cloud/sync`
    - `GET/POST /api/schedule` (status, interval, battery settings, daemon install/uninstall toggle)
  - Update `internal/dashboard/web/` so the `"StartOnMount Daemon: Not Installed"` pill becomes an interactive button and a Cloud & Schedule section appears in `stash start`.

### 7. Unified Apple-Native Web UI + Featherweight Native Cocoa (`NSStatusItem` + `WKWebView`) `Stash.app`
- **Decision**:
  - Replace custom-drawn OpenGL widgets (Fyne) with ONE single Apple-native Web UI (`internal/dashboard/web/`, using system `SF Pro Text`, adaptive light/dark mode, and subtle macOS surfaces) hosted by `internal/dashboard.NewServer` on `127.0.0.1` with a per-session random token.
  - Wrap that embedded server inside `cmd/stash-app` using ~160 lines of native Objective-C/CGO linking only macOS's built-in `-framework Cocoa -framework WebKit`:
    - **`NSStatusItem` menu bar**: Shows a crisp vault status icon and native macOS dropdown menu (live readiness score/headline, Back Up Now, Sync Cloud, Sync External Drives, Open Control Center, Restore This Mac, Quit Stash).
    - **`NSWindow` + `WKWebView`**: Opens the exact embedded dashboard URL (`http://127.0.0.1:<port>/?token=<token>&app=1`) in a real native macOS window with native scrollbars, adaptive light/dark appearance, and hide-on-close (`windowShouldClose` hides instead of quitting so Stash stays in the menu bar).
  - **Zero third-party GUI deps**: Eliminates ~40 Fyne/GLFW/OpenGL packages from `go.mod`, shrinks `Stash.app`, and ensures every UI improvement automatically upgrades both `stash start` and `Stash.app`.
  - **Launch at Login & Embedded CLI**: Pure-Go `internal/appstate` manages `~/Library/LaunchAgents/com.stash.app.plist`, resolves bundled `Stash.app/Contents/Resources/bin/stash`, installs a PATH symlink on request, and computes readiness scores for both the menu bar and the Web UI.
  - **Web UI Screens** (all in `internal/dashboard/web/`):
    1. **First-Run Onboarding Overlay**: Auto-shown when `~/.stash.yaml` or `~/.stash.key` is absent, with a direct **"This Is a New Mac — Restore Instead"** shortcut, minimal dependency bootstrap (`Homebrew`, `mas`, `dockutil`, `terminal-notifier` only — never VS Code), encryption key + passphrase escrow + QR card, and Launch at Login.
    2. **Overview & Pre-Wipe Readiness**: Readiness scorecard, live KPI cards (Backups, Cloud & Schedule, External Drives, Git Repos, Recovery Key), live power/battery state, 1-click actions, and live SSE activity drawer.
    3. **Cloud & Battery-Aware Schedule Studio**: Clickable provider preset cards (R2/B2/S3/Spaces/MinIO), Keychain-secured credential inputs, Test Connection, live Cloud Backups browser with 1-click Pull-to-Mac, and battery/Low Power Mode scheduler controls with 1-click daemon toggle.
    4. **External Drives & StartOnMount**: Auto-discovered `/Volumes/*`, Register/Sync/Unregister, and 1-click `StartOnMount` daemon toggle.
    5. **Backups & New-Mac Phoenix Restore**: Local & Cloud restore with upfront single-prompt admin elevation (`AskpassSession`) and Git auth selector (`ssh` / `gh` / `https-skip-private`), Spotlight bloat pruning, and interactive file/app picker.
    6. **Recovery Key, After Restore Concierge, Settings & Logs**: QR card, passphrase escrow, macOS Settings deep links, Launch at Login toggle, 1-click `stash` CLI PATH symlink, and secret-redacted logs.
- **Alternatives considered**: Fyne (`fyne.io/fyne/v2`) — rejected after live visual testing because custom OpenGL widgets look noticeably worse than the native WebKit/SF Pro Web UI and force duplicating every UI feature twice. Electron — rejected due to ~200MB Chromium bloat.

### 8. Automated Universal `.app` and `.dmg` Release Pipeline
- **Decision**:
  - Add `assets/app/` (app icon PNG/ICNS, monochrome menu bar template icons, `Info.plist.tmpl`).
  - Add `scripts/build-macos-app.sh` to:
    1. Build `stash` CLI (`arm64` + `amd64`) and combine via `lipo`.
    2. Build `cmd/stash-app` (`arm64` + `amd64`, `CGO_ENABLED=1`) and combine via `lipo` (or native arch for fast local dev via `make build-app`).
    3. Assemble `Stash.app` bundle (`Info.plist` with version, icons, bundled `Contents/Resources/bin/stash`).
    4. Code-sign (Developer ID + `notarytool` if `APPLE_DEVELOPER_ID` secrets are set; otherwise ad-hoc `codesign --force --deep --sign -`).
    5. Package `Stash_<version>_darwin_universal.dmg` via `hdiutil create` with an `/Applications` symlink.
  - Extend `.github/workflows/release.yml` with a `release-macos-app` job (`needs: release`, `runs-on: macos-latest`) that builds the universal `.dmg` + `.app.zip`, generates SHA256 checksums, and attaches them to the GitHub Release created by GoReleaser via `gh release upload`.

## Risks / Trade-offs

- **[Fyne CGO build time & cross-arch universal linking on macOS CI]** → Keep `go test ./...` fast by isolating GUI tests behind build tags or testing GUI state/controllers via pure-Go view-model tests; build universal binary only in `scripts/build-macos-app.sh` on `macos-latest` which natively supports both `arm64` and `amd64` SDKs.
- **[Gatekeeper warning on ad-hoc signed `.app` when Developer ID secrets aren't configured]** → Support full Developer ID signing + notarization automatically whenever secrets exist, and document right-click → Open / `xattr -cr /Applications/Stash.app` in release notes when ad-hoc signed.
- **[Concurrent backup collision between `StartOnMount` and `com.stash.auto-backup`]** → Introduce a shared PID/flock lockfile (`~/.stash/backup.lock`) inside the backup runner / scheduler so concurrent triggers wait or skip cleanly without corrupting archives or config.
- **[macOS TCC / Full Disk Access prompts for LaunchAgents backing up `~/.ssh`, browsers, or external volumes]** → Detect permission errors gracefully, surface an in-app "Grant Full Disk Access" deep link (`x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles`) in both Readiness and Onboarding, and never fail the entire backup if one optional directory is TCC-restricted.
- **[Fyne `LSUIElement` vs visible Dock icon when Control Center opens]** → Start with standard app activation (or hide-on-close with tray icon active) and make hide-from-Dock an optional preference so users never lose track of the window on first launch.

## Migration Plan & Agent Handoff Protocol

- **Zero breaking migrations**: Existing `~/.stash.yaml` files load cleanly because all new config structs (`Schedule`, extended `Cloud` fields) are optional pointers/zero-values with safe defaults.
- **Smooth Multi-Agent Handoff**:
  - `tasks.md` is strictly ordered into 4 independent milestones (Phase 1 → Phase 2 → Phase 3 → Phase 4).
  - Any agent picking up mid-flight should:
    1. Run `git status` and `openspec status --change anytime-mac-app-and-auto-sync`.
    2. Inspect `tasks.md` to find the first unchecked `- [ ]` item.
    3. Run `go test ./...` before and after each milestone; verify `CGO_ENABLED=0 go build .` stays green throughout all phases, and `CGO_ENABLED=1 go build ./cmd/stash-app` once Phase 3 starts.
    4. Check off completed tasks in `tasks.md` immediately upon passing their verification tests.
