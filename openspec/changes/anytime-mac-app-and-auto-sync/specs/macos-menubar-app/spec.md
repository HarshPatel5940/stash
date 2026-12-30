# Spec Delta

## Purpose

Delivers a native macOS desktop and menu bar application (`Stash.app`) so users can set up, monitor, back up, sync, and restore a Mac without ever opening a terminal.

## ADDED Requirements

### Requirement: Persistent macOS menu bar presence and live readiness status
The system SHALL run as a macOS menu bar application that displays live backup readiness status and remains active in the menu bar when the main window is closed.

#### Scenario: Menu bar status reflects readiness state
- **WHEN** the latest verified backup is recent and synced to at least one off-device destination (cloud or external drive)
- **THEN** the menu bar indicator reflects a healthy state and displays the last backup and sync timestamps in its menu

#### Scenario: Closing the main window keeps menu bar active
- **WHEN** the user closes the Control Center window
- **THEN** the application hides the window instead of quitting and continues responding from the menu bar icon

#### Scenario: Quick actions from the menu bar
- **WHEN** the user selects Back Up Now, Sync Cloud Now, Pre-Wipe Readiness Check, or Open Control Center from the menu bar
- **THEN** the application triggers the corresponding action and reports live progress and completion notification

#### Scenario: Launch at Login toggle
- **WHEN** the user enables or disables Launch at Login in the application settings
- **THEN** the application installs or removes its macOS login agent so `Stash.app` starts automatically when the user logs in

### Requirement: Zero-CLI first-run onboarding wizard
The system SHALL detect an uninitialized Mac on first launch and guide the user through complete setup inside `Stash.app` without requiring manual terminal commands.

#### Scenario: Guided setup on a brand-new or unconfigured Mac
- **WHEN** `Stash.app` launches and no `~/.stash.yaml` or `~/.stash.key` exists
- **THEN** the application presents an onboarding flow covering minimal dependency setup (Homebrew and lightweight helpers only, never VS Code), encryption key generation with passphrase escrow and QR recovery export, and optional cloud/drive destination setup

#### Scenario: Optional CLI symlink installation
- **WHEN** the user opts to install the `stash` command-line tool from inside `Stash.app`
- **THEN** the application links or installs the CLI binary into a standard PATH directory and confirms availability

### Requirement: Unified Control Center for destinations, daemons, and readiness
The system SHALL provide a Control Center window in `Stash.app` to manage backups, cloud sync, external rescue drives, background daemons, key escrow, and pre-wipe readiness.

#### Scenario: Configuring cloud auto-backup and interval schedule in the app
- **WHEN** the user selects a cloud provider preset, enters bucket and credentials, tests the connection, and enables scheduled backups
- **THEN** the app stores secrets in the macOS Keychain, persists non-secret config to `~/.stash.yaml`, activates the background scheduler, and reflects live status

#### Scenario: Managing external drives and StartOnMount daemon in the app
- **WHEN** the user opens the Drives view
- **THEN** the app lists connected volumes and registered drives, lets the user register/unregister or sync a drive, and provides a one-click toggle to install or remove the `StartOnMount` daemon

#### Scenario: Pre-wipe readiness checklist
- **WHEN** the user opens the Readiness view
- **THEN** the app reports a live readiness score covering backup freshness, encryption key escrow status, cloud/drive off-device sync, unpushed Git work, and archive integrity verification

### Requirement: Guided New-Mac Phoenix restore wizard
The system SHALL allow a user on a freshly reset or new Mac to launch `Stash.app` and restore their environment end-to-end from Cloud, an External Rescue Drive, or a local archive.

#### Scenario: Restoring a new Mac from cloud storage with passphrase escrow
- **WHEN** the user starts Restore This Mac, enters their cloud destination credentials, selects a backup archive, and provides their recovery passphrase
- **THEN** the app downloads the archive and `stash-key.age`, decrypts the recovery key, collects admin elevation and Git auth preference upfront, and runs the 3-phase Phoenix restore with live phase and item progress

#### Scenario: Reviewing Spotlight bloat pruning and post-restore report card
- **WHEN** the user reaches the GUI app restore step and completes restoration
- **THEN** the app allows unchecking stale or unused apps before installing and concludes with an interactive report card and deep links to macOS privacy settings
