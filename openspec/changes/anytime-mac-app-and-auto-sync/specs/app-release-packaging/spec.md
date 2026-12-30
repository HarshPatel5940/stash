# Spec Delta

## Purpose

Automates building, bundling, and publishing the native macOS `Stash.app` and `Stash.dmg` release artifacts on every version tag while preserving zero-CGO pure-Go CLI releases and the Homebrew tap.

## ADDED Requirements

### Requirement: Dual-target build preserves pure-Go CLI
The build system SHALL produce the existing `stash` CLI binary without requiring CGO while building the native macOS GUI application (`Stash.app`) as a dedicated desktop target.

#### Scenario: Building CLI binary without desktop toolchain
- **WHEN** a developer or release job builds the `stash` CLI target with CGO disabled
- **THEN** compilation and unit tests succeed without compiling desktop GUI dependencies

#### Scenario: Building macOS desktop application bundle locally
- **WHEN** a developer runs the desktop app build target on macOS
- **THEN** the build produces a valid `Stash.app` bundle containing `Contents/Info.plist`, application icon assets, the GUI executable, and the bundled `stash` CLI binary

### Requirement: Automated GitHub Release publishing of Stash.dmg
The release pipeline SHALL automatically build and attach downloadable macOS `.dmg` (and/or `.app.zip`) release artifacts to every tagged GitHub Release alongside CLI tarballs and Homebrew formula updates.

#### Scenario: Tagging a new release version
- **WHEN** a `v*.*.*` tag is pushed to the repository
- **THEN** the CI release workflow runs tests, publishes the `stash` CLI archives and Homebrew tap update, packages a universal (Apple Silicon + Intel) `Stash.app` and `Stash.dmg` with version metadata embedded, and uploads them with checksums to the GitHub Release

#### Scenario: Optional Developer ID signing and notarization
- **WHEN** Apple signing and notarization secrets are configured in repository CI secrets
- **THEN** the release workflow signs and notarizes `Stash.app` and `Stash.dmg`; otherwise it applies ad-hoc signing and documents the Gatekeeper open step in the release notes
