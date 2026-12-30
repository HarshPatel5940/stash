# Spec Delta

## Purpose

Replaces manual terminal commands and raw YAML editing with safe one-click macOS maintenance actions (Touch ID for sudo and APFS local snapshot thinning) and a visual backup scope editor.

## ADDED Requirements

### Requirement: One-click Touch ID for sudo enablement
The system SHALL allow users on macOS to enable Touch ID for `sudo` directly from the UI using macOS's native administrator authorization prompt without manually copying commands to Terminal.

#### Scenario: Enabling Touch ID for sudo when template exists
- **WHEN** Touch ID for `sudo` is disabled and the user clicks Enable Touch ID for sudo
- **THEN** the system requests administrator approval through macOS, enables `pam_tid.so` in `/etc/pam.d/sudo_local`, and updates the status indicator to Active

### Requirement: One-click APFS local snapshot thinning
The system SHALL allow users to thin macOS APFS local snapshots directly from the Disk Space view via macOS's native administrator prompt and refresh disk metrics afterward.

#### Scenario: Thinning APFS snapshots from Disk Space
- **WHEN** local APFS snapshots are detected and the user clicks Thin Snapshots Now
- **THEN** the system runs `tmutil thinlocalsnapshots` with administrator authorization and refreshes the Disk Space view

### Requirement: Visual backup scope and retention editor
The system SHALL allow users to view and edit backup scope settings (retention count, macOS defaults, dev/AI configs, browser backup, secret directories, and Git search paths) from the Settings UI without manually editing `~/.stash.yaml`.

#### Scenario: Updating backup scope from Settings
- **WHEN** the user toggles a backup category or changes retention count and clicks Save Backup Scope
- **THEN** the system validates the values, persists them to `~/.stash.yaml`, and refreshes overview status
