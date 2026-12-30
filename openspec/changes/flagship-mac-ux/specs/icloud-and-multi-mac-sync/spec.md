# Spec Delta

## Purpose

Enables zero-configuration off-device backup replication via iCloud Drive (or any local synced folder) and allows users with multiple Macs sharing one cloud destination to browse and pull backups from any machine.

## ADDED Requirements

### Requirement: Zero-config iCloud Drive and synced-folder cloud destination
The system SHALL support a folder-based cloud provider (with an iCloud Drive preset) that uploads, downloads, lists, checks existence, tests writability, syncs `stash-key.age`, and prunes old backups without requiring S3 buckets or API credentials.

#### Scenario: Configuring iCloud Drive in one click
- **WHEN** the user selects the iCloud Drive preset and saves cloud settings
- **THEN** the system stores the iCloud Drive backup directory configuration, verifies directory writability on connection test, and uploads encrypted backups and `stash-key.age` without prompting for API keys

#### Scenario: Pruning old backups in a synced folder
- **WHEN** backup count in the synced folder exceeds the configured retention limit
- **THEN** the system deletes only the oldest backup archives and preserves `stash-key.age`

### Requirement: Multi-Mac cloud backup switcher
The system SHALL discover per-machine backup folders/prefixes in a cloud destination and allow the user to select which Mac's backups to list and pull.

#### Scenario: Pulling a backup from another Mac
- **WHEN** backups from two different Mac hostnames exist in the configured cloud destination and the user selects the other Mac in the Machine Switcher
- **THEN** the system lists that Mac's encrypted backups and downloads the chosen archive and its escrow key when pulled
