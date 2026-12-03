package phoenix

import (
	"encoding/json"
	"os"
)

// InteractiveRestorePlan defines an explicit user-picked selection of files,
// Homebrew entries, Git repositories, and system settings to restore.
// Used by both the web dashboard's Interactive Restore Studio and CLI --plan-file.
type InteractiveRestorePlan struct {
	RestoreFiles         bool     `json:"restore_files"`
	SelectedBackupPaths  []string `json:"selected_backup_paths"`
	RestoreMacOSDefaults bool     `json:"restore_macos_defaults"`
	InstallHomebrew      bool     `json:"install_homebrew"`
	SelectedBrewLines    []string `json:"selected_brew_lines"`
	CloneRepos           bool     `json:"clone_repos"`
	SelectedRepoPaths    []string `json:"selected_repo_paths"`
	InstallMAS           bool     `json:"install_mas"`
	InstallVSCode        bool     `json:"install_vscode"`
	InstallNPM           bool     `json:"install_npm"`
}

// SavePlan writes an InteractiveRestorePlan to path with 0600 permissions.
func SavePlan(path string, plan *InteractiveRestorePlan) error {
	data, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// LoadPlan reads an InteractiveRestorePlan from path.
func LoadPlan(path string) (*InteractiveRestorePlan, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var plan InteractiveRestorePlan
	if err := json.Unmarshal(data, &plan); err != nil {
		return nil, err
	}
	return &plan, nil
}
