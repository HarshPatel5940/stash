# Spec Delta

## Purpose

Elevates day-to-day ergonomics with an interactive native macOS menu bar popover widget, a global keyboard command palette (`⌘K`), and non-blocking GitHub release update notifications.

## ADDED Requirements

### Requirement: Interactive macOS menu bar popover mini-dashboard
The system SHALL open a compact native macOS popover when the user clicks the `Stash.app` menu bar icon, showing live readiness score, status summary, and one-click actions without requiring the full window to open.

#### Scenario: Clicking the menu bar icon
- **WHEN** the user left-clicks the Stash menu bar icon
- **THEN** a native macOS popover appears displaying the readiness ring, latest backup age, and one-click buttons for Back Up Now, Wipe-Safe Autopilot, Sync Cloud, Clean Safe Caches, and Open Control Center

#### Scenario: Right-clicking or quitting from the menu bar
- **WHEN** the user right-clicks the menu bar icon or selects Quit inside the popover
- **THEN** the application offers quick exit and terminates cleanly

### Requirement: Global keyboard command palette
The system SHALL open a searchable command palette when the user presses `⌘K` (or `Ctrl+K`) anywhere in the Control Center, allowing instant keyboard navigation, theme switching, and execution of common actions.

#### Scenario: Running an action via Command Palette
- **WHEN** the user presses `⌘K`, types a query such as "npm" or "dusk", and presses Enter
- **THEN** the palette executes the selected action or switches to the matching view and closes cleanly

### Requirement: Non-blocking GitHub release update check
The system SHALL check the latest published GitHub Release in the background (cached, failing silently when offline) and display an unobtrusive update banner with a direct download link when a newer version is available.

#### Scenario: Newer release available
- **WHEN** a published release tag is newer than the running Stash version
- **THEN** the UI shows an update pill indicating the newer version and opens the release page on click
