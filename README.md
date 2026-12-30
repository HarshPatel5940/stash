# 📦 Stash

[![Test](https://github.com/harshpatel5940/stash/actions/workflows/test.yml/badge.svg)](https://github.com/harshpatel5940/stash/actions/workflows/test.yml)
[![Go](https://img.shields.io/badge/Go-1.21+-00ADD8?logo=go)](https://go.dev/)
[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Encrypted backup for macOS dotfiles, secrets, and configs.

---

## why?

No unified tool. Pieces exist (Homebrew recovery, dotfile repos, secret managers) but nothing automates everything together.

## How?

**Stash** encrypts & backs up your entire macOS setup (dotfiles, secrets, packages, system prefs, git repos). Restore selectively, if needed. Encryption with `age`, split key storage for security.

## What's Covered

- **Dotfiles**: `.zshrc`, git configs, shell aliases
- **Secrets**: SSH keys, GPG keys, AWS credentials
- **Dev Secrets**: `.env`, `.pem` files from projects
- **Configs**: `~/.config` (smart exclusions: `node_modules`, `.git`, `vendor`)
- **Packages**: Homebrew, npm, VS Code extensions, Mac App Store
- **Browser Data**: Bookmarks, extensions, settings (optional, disabled by default)
- **Git Repos**: All repos tracked for easy re-cloning
- **System**: macOS defaults, fonts, shell history

---

## Install

**macOS Menu Bar App (`Stash.dmg` — zero terminal required):**
Download `Stash_<version>_darwin_universal.dmg` from [GitHub Releases](https://github.com/harshpatel5940/stash/releases/latest), drag **Stash.app** to **Applications**, and launch it.
- Lives in your macOS menu bar with live backup readiness status & Launch at Login.
- Built-in First-Run Onboarding (installs Homebrew + minimal helpers only — never VS Code), Keychain-secured Cloud Auto-Backup (Cloudflare R2, Backblaze B2, AWS S3, Spaces, MinIO), battery-aware scheduled backups, 1-click `StartOnMount` drive daemon, and a guided **Restore This Mac** wizard.
- *(If ad-hoc signed, right-click → **Open** on first launch or run `xattr -cr /Applications/Stash.app`.)*

**Curl (no Homebrew required):**
```bash
curl -fsSL https://raw.githubusercontent.com/harshpatel5940/stash/main/install.sh | bash
```
Defaults to `/opt/homebrew/bin` on Apple Silicon (if present), otherwise `/usr/local/bin`.
Set `STASH_INSTALL_DIR` to override.

**Homebrew:**
```bash
brew install harshpatel5940/tap/stash
```

**Go:**
```bash
go install github.com/harshpatel5940/stash@latest
```

---

## ⚠️ Critical Warning

**Need BOTH to restore:**
- 🔑 `~/.stash.key` → Store in password manager or secure location
- 📦 `.tar.gz.age` → Store in cloud or external drive

**Store separately. Lose either one = lose everything.** Key without backup is useless. Backup without key is inaccessible.

---

## Usage

```bash
# Launch the local Web Dashboard Control Center (localhost-only)
stash start

# Setup
stash init

# Pre-nuke readiness scorecard, storage bloat & archive verification
stash preflight
stash bloat
stash verify

# Backup (with Git WIP vaulting + modern AI/dev configs + Spotlight usage)
stash backup --vault-wip

# Passphrase key escrow & QR recovery card
stash key escrow
stash key qr

# External SSD auto-sync (macOS StartOnMount) + self-bootstrapping Rescue Kit
stash drive register /Volumes/MySSD
stash drive sync --verify

# Restore (interactive TUI, 3-phase Phoenix mode, or selective JSON plan)
stash restore 1
stash phoenix 1
stash finish

# Secret-redacted debug logs (pass --debug on any command)
stash backup --debug
stash logs latest
```

---

## Flags

**Backup:**
- `--skip-browsers` - Skip browser data for this run
- `--keep <n>` - Keep only last N backups (default: 5)
- `-m, --message` - Add note/message to backup
- `--dry-run` - Preview what will be backed up
- `--verbose` - Detailed output
- `--no-encrypt` - Skip encryption (not recommended)

**Restore:**
- `--dry-run` - Preview
- `--editor` - Pick/drop files and packages in editor (git-rebase style)
- `--no-tui` - Use Y/n prompts instead of interactive TUI
- `--no-decrypt` - Unencrypted backup

**Info:**
- `stash info <id|name>` - Show backup metadata and note
- `stash info <id|name> -m "..."` - Update note for a backup

**Init:**
- `stash init --skip-deps` - Skip auto-installing Homebrew and helper CLIs

**Config:**
- `stash config edit` - Interactive TUI editor for common settings
- `stash config edit --raw` - Open raw YAML in VISUAL/EDITOR/vim

---

## Config

Edit `~/.stash.yaml`:

```yaml
search_paths:
  - ~/projects
  - ~/work

exclude:
  - "*/node_modules/*"
  - "*/vendor/*"
  - "*/.git/*"

additional_dotfiles:
  - .custom_aliases

backup_dir: ~/stash-backups
encryption_key: ~/.stash.key

browsers:
  enabled: true
```

---

## Reset Recovery Coverage

**Covered by stash:**
- Homebrew restore is resilient (per-package retries + progress).
- Finder defaults (hidden files, file extensions) and menu bar clock.
- Dock layout (position, autohide, pinned apps with `dockutil`).
- Desktop wallpaper restore.
- Application Firewall rules.
- Login shell (e.g. fish from Homebrew), switched with `chsh` after Homebrew installs it.
- Computer name (ComputerName, LocalHostName, HostName), set with one sudo prompt only when it differs. Use `--keep-computer-name` to keep the new Mac's name.
- VS Code, VS Code Insiders, VSCodium and Cursor settings, keybindings and snippets.
- Language runtimes: nvm, fnm, pyenv, rbenv and volta versions plus the default, and mise/asdf tool versions. Reinstalled after Homebrew and before npm globals.
- rustup toolchains and uv tools are reinstalled. Ollama models are listed as `ollama pull` suggestions.
- Your crontab is installed only when the new Mac has none. `/etc/hosts` is never changed: restore shows a diff and the `sudo` command.
- User LaunchAgents are copied to `~/Library/LaunchAgents` and loaded. Agents whose program is not installed yet are skipped and reported.
- Each restore ends with a report card (pass/fail per area) and a list of manual steps.

**Requires dependencies (auto-installed by `stash init` when missing):**
- Homebrew, `mas`, `dockutil`, and `terminal-notifier` only.
  - Heavyweight apps and runtimes (VS Code, Node.js) are never auto-installed. Extension and npm global backup/restore automatically run when `code` / `npm` are already present and skip cleanly otherwise.

**Common reset gaps (manual today):**
- Keychain passwords/certificates.
- Login Items (System Settings > General > Login Items).
- TCC privacy permissions (Full Disk Access, Accessibility, etc.).
- Wi‑Fi/VPN/Proxy profiles.
- Printers and drivers.
- Apple ID/iCloud sign-in + service re‑enable.

---

## After Restore

```bash
# Install Homebrew
/bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"

# Restore packages
brew bundle --file=packages/Brewfile
cat packages/vscode-extensions.txt | xargs -L 1 code --install-extension

# Restart terminal
# Test SSH, AWS, etc.
```

---

## Development

```bash
make build
make test
```

See [CONTRIBUTING.md](CONTRIBUTING.md) for details.

---

**License:** MIT ([LICENSE](LICENSE)) | **Security:** [SECURITY.md](SECURITY.md) | **[Issues](https://github.com/harshpatel5940/stash/issues)**
