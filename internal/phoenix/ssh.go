package phoenix

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// EnsureSSHKeysLoaded makes sure ssh-agent holds the user's default SSH keys
// before parallel git clones start. Without it, every clone spawns its own
// ssh process and asks for the key passphrase again. Passphrase-protected
// keys are added once via `ssh-add --apple-use-keychain` (interactive, so
// the user types the passphrase a single time and the keychain remembers it).
func EnsureSSHKeysLoaded(homeDir string) {
	if _, err := exec.LookPath("ssh-add"); err != nil {
		return
	}
	// Pull anything the keychain already knows about first.
	_ = exec.Command("ssh-add", "--apple-load-keychain").Run()
	if out, err := exec.Command("ssh-add", "-l").Output(); err == nil && strings.TrimSpace(string(out)) != "" &&
		!strings.Contains(string(out), "no identities") {
		return
	}

	for _, name := range []string{"id_ed25519", "id_ecdsa", "id_rsa"} {
		key := filepath.Join(homeDir, ".ssh", name)
		if _, err := os.Stat(key); err != nil {
			continue
		}
		// Empty passphrase works => key is unprotected, ssh needs no agent.
		if exec.Command("ssh-keygen", "-y", "-P", "", "-f", key).Run() == nil {
			continue
		}
		fmt.Printf("  SSH key %s is passphrase-protected; adding to ssh-agent + keychain once so git clones don't ask repeatedly...\n", key)
		cmd := exec.Command("ssh-add", "--apple-use-keychain", key)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Printf("  ⚠️  ssh-add failed (%v). Run manually: ssh-add --apple-use-keychain %s\n", err, key)
		}
	}
}
