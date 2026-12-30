# Spec Delta

## Purpose

Provides a one-click autopilot that takes a Mac to a verified, off-device-synced wipe-safe state and surfaces live drift showing what changed since the latest backup.

## ADDED Requirements

### Requirement: One-click Wipe-Safe Autopilot
The system SHALL provide a single action that sequentially pushes clean unpushed Git repositories, creates an encrypted backup with Git WIP vaulting, verifies the resulting archive, and replicates it to configured cloud storage and mounted external drives while streaming live step progress.

#### Scenario: Running Wipe-Safe Autopilot end-to-end
- **WHEN** the user triggers Make Mac Wipe-Safe
- **THEN** the system streams progress for each stage, tolerates non-fatal optional destination skips (e.g., when no external drive is mounted), refreshes dashboard caches upon completion, and reports a clear final summary

### Requirement: Live drift summary since latest backup
The system SHALL compute and display a concise summary of changes since the latest local backup, including backup age, dirty/unpushed Git counts, and Homebrew formula/cask count delta when available.

#### Scenario: Viewing drift on Overview
- **WHEN** the user opens Overview and at least one backup exists
- **THEN** the system displays elapsed time since the latest backup alongside actionable counts of unsynced Git repos and package drift
