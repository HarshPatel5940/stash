# Tasks

## 1. Phase 1 — Zero-Config iCloud Drive & Multi-Mac Cloud Sync

- [x] 1.1 Implement `FolderProvider` in `internal/cloud/folder.go` (atomic upload/download, list, exists, test writability, prune preserving `stash-key.age`, `ListMachines`, plus `DefaultICloudDir()` & `IsICloudAvailable()`), register `"icloud"` / `"folder"` preset in `internal/cloud/presets.go` & `internal/cloud/cloud.go`, and add `ListMachines` to `S3Provider`; verify `go test ./internal/cloud/...`.
- [x] 1.2 Wire `"folder"` / `"icloud"` provider support into `cmd/sync.go` and `internal/dashboard/cloud_schedule.go` (`GET /api/cloud/machines`, optional `?machine=` filter on `GET /api/cloud/backups` & `POST /api/cloud/pull`), and add unit tests in `internal/dashboard/cloud_schedule_test.go` (`go test ./internal/dashboard/... ./cmd/...`).

## 2. Phase 2 — 1-Click Wipe-Safe Autopilot & Live Drift View

- [x] 2.1 Implement `POST /api/autopilot/run` (streaming SSE job chaining Git push-all → `stash backup --vault-wip` → `stash verify 1` → Cloud & mounted Drive sync) and `GET /api/drift` (elapsed time, dirty/unpushed Git counts, current Brew/Cask counts) in `internal/dashboard/autopilot.go` + register routes in `server.go`; add tests in `internal/dashboard/autopilot_test.go` (`go test ./internal/dashboard/...`).

## 3. Phase 3 — 1-Click Touch ID, APFS Thinning & Visual Scope Editor

- [x] 3.1 Implement `POST /api/system/touchid-sudo`, `POST /api/bloat/thin-apfs`, `GET/POST /api/config/scope`, and `GET /api/system/update-check` (6h cached GitHub Releases semver check) in `internal/dashboard/maintenance.go` + register routes in `server.go`; add unit tests in `internal/dashboard/maintenance_test.go` covering scope persistence and semver comparison (`go test ./internal/dashboard/...`).

## 4. Phase 4 — Menu Bar NSPopover, `⌘K` Command Palette & UI Integration

- [x] 4.1 Upgrade `internal/dashboard/web/` (`index.html`, `style.css`, `app.js`) with: iCloud Drive preset card + Multi-Mac Machine Switcher in Cloud Backups, Overview Wipe-Safe Autopilot button + Live Drift strip, 1-click Thin APFS Snapshots & Enable Touch ID for sudo buttons, Visual Backup Scope editor in Settings, Update Available pill, global `⌘K` Command Palette, and compact `?popover=1` mini-dashboard view; verify Hallmark token compliance and `go test ./internal/dashboard/...`.
- [x] 4.2 Upgrade `cmd/stash-app/darwin_app.h`, `darwin_app.m`, and `main.go` to open a translucent native macOS `NSPopover` (`WKWebView` at `/?token=...&popover=1`) on left-click of the menu bar icon with native JS bridge (`openWindow`, `quickAction`, `quitApp`) and right-click quick menu; verify `CGO_ENABLED=0 go build .`, `CGO_ENABLED=1 go build ./cmd/stash-app`, `make build-app`, `codesign --verify`, and smoke launch.
- [x] 4.3 Run full verification (`gofmt -s -l .`, `go vet ./...`, `go test ./...`, `make build`, `make build-app`, smoke launch) and confirm all OpenSpec tasks pass.
