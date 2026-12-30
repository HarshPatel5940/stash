# Spec Delta

## Purpose

Ensures fresh-Mac bootstrap and restore workflows require at most a single upfront authorization step, never hang or collide on interactive prompts during parallel operations, show live progress for long-running repository cloning, and install only minimal required dependencies.

## ADDED Requirements

### Requirement: Upfront Git authorization and non-interactive parallel cloning
The system SHALL resolve Git repository authentication before launching parallel repository clones during restore, and every parallel clone process SHALL run non-interactively so concurrent credential prompts never collide on the terminal.

#### Scenario: User chooses SSH rewrite for HTTPS GitHub remotes
- **WHEN** a restore includes one or more Git repositories with HTTPS remote URLs and the user selects SSH authentication upfront
- **THEN** the system loads restored SSH keys once, rewrites matching GitHub HTTPS remote URLs to SSH equivalents for cloning, and clones repositories without prompting for HTTPS usernames or passwords

#### Scenario: User chooses GitHub CLI authentication
- **WHEN** the user selects GitHub CLI authentication upfront during restore
- **THEN** the system ensures the user is authenticated once and configures Git credential lookup so parallel HTTPS clones complete without per-repo credential prompts

#### Scenario: User skips private HTTPS repositories or runs non-interactively
- **WHEN** a parallel clone encounters an authentication failure under non-interactive execution
- **THEN** the clone fails immediately without waiting for terminal input, records the repository in the failed list with an auth-specific hint, and allows remaining repositories to finish

### Requirement: Live progress reporting during repository re-hydration
The system SHALL display continuous progress while cloning and re-hydrating Git repositories during restore.

#### Scenario: Cloning multiple repositories
- **WHEN** a restore re-hydrates one or more Git repositories
- **THEN** the system updates a live progress indicator showing completed count, total count, active repository name, and final cloned/skipped/failed summary

### Requirement: Single-prompt admin elevation for package installs
The system SHALL prompt the user at most once for macOS administrator credentials during a Homebrew cask restore session, even when multiple installer-based casks require elevated privileges across separate subprocesses.

#### Scenario: Installing multiple privileged casks
- **WHEN** a restore installs multiple Homebrew casks that invoke administrator installation scripts
- **THEN** the user authenticates once upfront and subsequent cask installations reuse that elevation without emitting inline `Password:` prompts behind the progress bar

#### Scenario: Temporary elevation credentials are not persisted
- **WHEN** the package installation phase completes or aborts with an error
- **THEN** any temporary askpass helper or in-memory elevation handle is immediately destroyed and never written permanently to disk or logged

### Requirement: Minimal dependency bootstrapping
The system SHALL install only Homebrew and lightweight macOS automation helpers required for backup and restore (`dockutil`, `mas`, `terminal-notifier`) during initialization, and SHALL NEVER automatically install heavyweight user applications such as Visual Studio Code or language runtimes unless explicitly requested by the user.

#### Scenario: First-time initialization on a clean Mac
- **WHEN** a user runs initialization on a Mac without Homebrew or VS Code installed
- **THEN** the system installs Homebrew and the lightweight helpers without installing Visual Studio Code or Node.js

#### Scenario: Skipping optional extension capture when editor CLI is absent
- **WHEN** a backup or restore runs on a Mac where an optional editor CLI such as `code` is not installed
- **THEN** the system skips editor extension capture or restoration cleanly with an informational notice and continues without error
