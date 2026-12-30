# Spec Delta

## Purpose

Provides reliable, hands-free scheduled local and cloud backups with macOS battery awareness, secure Keychain-backed S3-compatible storage configuration, and one-click daemon management for both scheduled cloud backups and external-drive auto-sync.

## ADDED Requirements

### Requirement: Battery-aware scheduled background backups
The system SHALL support installing, configuring, and toggling a macOS background scheduler that runs incremental backups on a configurable interval while respecting macOS power state.

#### Scenario: Scheduled run executes on AC power or sufficient battery
- **WHEN** the scheduled interval fires while the Mac is plugged in or above the configured minimum battery percentage and not in Low Power Mode
- **THEN** the system creates a backup, rotates local retention, and uploads the backup to cloud storage if cloud auto-sync is enabled

#### Scenario: Scheduled run defers on low battery or Low Power Mode
- **WHEN** the scheduled interval fires while the Mac is in Low Power Mode or below the configured battery threshold on battery power
- **THEN** the system skips the heavy backup run, records a deferred status with reason, and retries automatically on the next eligible wake or interval

#### Scenario: Missed run catch-up after sleep
- **WHEN** the Mac wakes from sleep and the elapsed time since the last successful backup exceeds the configured schedule interval
- **THEN** the system runs a catch-up backup once power and network conditions are met

### Requirement: Secure S3-compatible cloud storage configuration and presets
The system SHALL allow users to configure S3-compatible cloud destinations (AWS S3, Cloudflare R2, Backblaze B2, DigitalOcean Spaces, and custom endpoints) with credentials stored in the macOS Keychain rather than plaintext configuration files.

#### Scenario: Saving cloud credentials securely
- **WHEN** a user configures cloud backup credentials via CLI or UI
- **THEN** access key secrets are stored in the macOS Keychain and never written to `~/.stash.yaml` or debug logs

#### Scenario: Testing cloud connectivity before enabling auto-sync
- **WHEN** a user triggers a cloud connection test
- **THEN** the system verifies bucket reachability and write/list permissions and reports a clear success or actionable error message

#### Scenario: Automatic post-backup cloud upload and escrow sync
- **WHEN** a backup succeeds and cloud auto-sync is enabled
- **THEN** the system uploads the new encrypted backup archive and any passphrase escrow file (`stash-key.age`) under the configured machine prefix and prunes remote backups exceeding the retention limit

### Requirement: One-click daemon lifecycle management
The system SHALL expose inspect, install, and uninstall controls for both the `StartOnMount` external-drive daemon and the scheduled backup daemon across the CLI, local dashboard API/UI, and native desktop app.

#### Scenario: Installing StartOnMount daemon from UI when not installed
- **WHEN** a user views drive status showing the `StartOnMount` daemon is not installed and activates the install action
- **THEN** the system installs and loads the macOS `StartOnMount` agent immediately and updates the status to Active without requiring manual terminal commands

#### Scenario: Toggling scheduled backup daemon from CLI or UI
- **WHEN** a user enables or disables the scheduled backup daemon and chooses an interval
- **THEN** the system installs, updates, or unloads the background agent accordingly and persists the configuration
