package cmd

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/harshpatel5940/stash/internal/debuglog"
	"github.com/harshpatel5940/stash/internal/phoenix"
	"github.com/harshpatel5940/stash/internal/ui"
	"github.com/spf13/cobra"
)

var (
	finishListOnly bool
)

var finishCmd = &cobra.Command{
	Use:   "finish",
	Short: "Interactive macOS post-reset privacy permission & setup concierge",
	Long: `Walks you through the final macOS settings that SIP/TCC prevents any
CLI from toggling automatically (Full Disk Access, Accessibility, Screen
Recording, Input Monitoring, Login Items, Touch ID for sudo, SSH keys, and
editor CLIs).

In interactive mode, Stash opens the exact macOS System Settings deep-link
for each step and highlights which of your installed apps need toggles.`,
	RunE: runFinish,
}

func init() {
	rootCmd.AddCommand(finishCmd)
	finishCmd.Flags().BoolVar(&finishListOnly, "list", false, "Print status checklist without interactive prompts")
}

type conciergeStep struct {
	Title       string
	Description string
	DeepLink    string
	Apps        []string
	Done        bool
	ActionHint  string
}

func runFinish(cmd *cobra.Command, args []string) error {
	debuglog.Infof("finish", "running post-reset concierge list_only=%v", finishListOnly)

	installed := detectInstalledAppNames()
	steps := buildConciergeSteps(installed)

	ui.PrintHeader("Stash Post-Reset Concierge (stash finish)")
	ui.PrintDivider()

	if finishListOnly {
		for i, s := range steps {
			icon := "[ ]"
			if s.Done {
				icon = ui.Success("[✓]")
			}
			fmt.Printf("  %s %d. %s\n", icon, i+1, ui.Bold(s.Title))
			fmt.Printf("        %s\n", s.Description)
			if len(s.Apps) > 0 {
				fmt.Printf("        Detected apps: %s\n", strings.Join(s.Apps, ", "))
			}
			if s.ActionHint != "" && !s.Done {
				ui.PrintDim("        Fix: %s", s.ActionHint)
			}
		}
		fmt.Println()
		ui.PrintDim("Run 'stash finish' interactively to jump directly into each macOS System Settings pane.")
		return nil
	}

	reader := bufio.NewReader(os.Stdin)
	completed := 0
	for i, s := range steps {
		if s.Done {
			ui.PrintSuccess("%d/%d %s (already configured)", i+1, len(steps), s.Title)
			completed++
			continue
		}

		fmt.Printf("\n%s %d/%d %s\n", ui.IconInfo, i+1, len(steps), ui.Bold(s.Title))
		fmt.Printf("  %s\n", s.Description)
		if len(s.Apps) > 0 {
			fmt.Printf("  Toggle ON for: %s\n", ui.Info(strings.Join(s.Apps, ", ")))
		}
		if s.ActionHint != "" {
			fmt.Printf("  Command: %s\n", s.ActionHint)
		}

		if s.DeepLink != "" && runtime.GOOS == "darwin" {
			fmt.Print("  [o] Open System Settings pane  |  [Enter] Mark done/next  |  [q] Quit: ")
		} else {
			fmt.Print("  [Enter] Mark done/next  |  [q] Quit: ")
		}

		input, _ := reader.ReadString('\n')
		choice := strings.ToLower(strings.TrimSpace(input))
		if choice == "q" {
			break
		}
		if choice == "o" && s.DeepLink != "" && runtime.GOOS == "darwin" {
			if err := exec.Command("open", s.DeepLink).Run(); err != nil {
				ui.PrintWarning("Could not open Settings deep-link: %v", err)
			} else {
				ui.PrintDim("  Opened System Settings — toggle the apps above, then press Enter to continue...")
				_, _ = reader.ReadString('\n')
			}
		}
		completed++
	}

	fmt.Println()
	ui.PrintDivider()
	ui.PrintSuccess("Concierge progress: %d/%d post-reset checks reviewed. Welcome back to a fresh Mac!", completed, len(steps))
	return nil
}

func buildConciergeSteps(installed map[string]string) []conciergeStep {
	matchApps := func(candidates ...string) []string {
		var found []string
		for _, c := range candidates {
			if actual, ok := installed[strings.ToLower(c)]; ok {
				found = append(found, actual)
			}
		}
		return found
	}

	tidEnabled, _ := phoenix.TouchIDSudoStatus()
	gitName, _ := exec.Command("git", "config", "--global", "user.name").Output()
	gitEmail, _ := exec.Command("git", "config", "--global", "user.email").Output()
	gitConfigured := strings.TrimSpace(string(gitName)) != "" && strings.TrimSpace(string(gitEmail)) != ""

	sshLoaded := false
	if out, err := exec.Command("ssh-add", "-l").Output(); err == nil && len(strings.TrimSpace(string(out))) > 0 {
		sshLoaded = true
	}

	editorCLIs := []string{}
	for _, bin := range []string{"code", "cursor", "zed"} {
		if commandExists(bin) {
			editorCLIs = append(editorCLIs, bin)
		}
	}

	steps := []conciergeStep{
		{
			Title:       "Full Disk Access (Privacy & Security)",
			Description: "Required for terminals, launchers, and Stash to back up ~/Library & Safari data.",
			DeepLink:    "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles",
			Apps:        matchApps("Ghostty", "iTerm", "Warp", "Raycast", "Alfred 5", "Alacritty", "Kitty", "WezTerm"),
		},
		{
			Title:       "Accessibility Permissions",
			Description: "Required for window managers, launchers, and keyboard remappers.",
			DeepLink:    "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
			Apps:        matchApps("Raycast", "AeroSpace", "Rectangle", "BetterTouchTool", "Magnet", "AltTab", "Ice", "Karabiner-Elements"),
		},
		{
			Title:       "Screen & System Audio Recording",
			Description: "Required for screen-sharing, screenshots, and menu bar managers.",
			DeepLink:    "x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
			Apps:        matchApps("Slack", "zoom.us", "Discord", "Loom", "OBS", "CleanShot X", "Shottr", "Ice", "Raycast"),
		},
		{
			Title:       "Input Monitoring",
			Description: "Required for global hotkeys and keyboard/mouse tools.",
			DeepLink:    "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
			Apps:        matchApps("Karabiner-Elements", "BetterTouchTool", "LinearMouse", "Raycast"),
		},
		{
			Title:       "Login Items & Background Extensions",
			Description: "Re-enable apps you want launching automatically at boot.",
			DeepLink:    "x-apple.systempreferences:com.apple.LoginItems-Settings.extension",
			Apps:        matchApps("Raycast", "AeroSpace", "Rectangle", "OrbStack", "Docker", "1Password", "Tailscale", "Ice"),
		},
		{
			Title:       "Touch ID for sudo",
			Description: "Allows using your fingerprint for sudo in Terminal (persists across macOS updates).",
			Done:        tidEnabled,
			ActionHint:  "sudo sh -c 'sed \"s/^#auth/auth/\" /etc/pam.d/sudo_local.template > /etc/pam.d/sudo_local'",
		},
		{
			Title:       "SSH Keys Loaded into Apple Keychain",
			Description: "Verifies your restored SSH keys are active in ssh-agent for GitHub/servers.",
			Done:        sshLoaded,
			ActionHint:  "ssh-add --apple-use-keychain ~/.ssh/id_ed25519",
		},
		{
			Title:       "Git Global Identity",
			Description: fmt.Sprintf("user.name=%q user.email=%q", strings.TrimSpace(string(gitName)), strings.TrimSpace(string(gitEmail))),
			Done:        gitConfigured,
			ActionHint:  "git config --global user.name 'Your Name' && git config --global user.email 'you@example.com'",
		},
		{
			Title:       "Editor Shell CLIs (code / cursor / zed)",
			Description: fmt.Sprintf("Detected in PATH: %s", formatListOrNone(editorCLIs)),
			Done:        len(editorCLIs) > 0,
			ActionHint:  "In VS Code / Cursor press Cmd+Shift+P -> 'Shell Command: Install code/cursor command in PATH'",
		},
	}
	return steps
}

func detectInstalledAppNames() map[string]string {
	apps := map[string]string{}
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	for _, d := range dirs {
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".app") {
				name := strings.TrimSuffix(e.Name(), ".app")
				apps[strings.ToLower(name)] = name
			}
		}
	}
	return apps
}

func formatListOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
