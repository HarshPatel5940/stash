package packager

import (
	"fmt"
	"os"
	"os/exec"
	"time"
)

// WarmSudo asks for the sudo password once and keeps the credential cache
// alive until the returned stop function is called. Cask installers (pkg
// based ones such as blackhole, cloudflare-warp, ...) call sudo themselves;
// without a warm cache each one prompts separately, hidden behind the
// progress bar. Returns a no-op stop func when sudo is missing or the user
// cancels the prompt.
func WarmSudo(reason string) func() {
	noop := func() {}
	if !commandExists("sudo") {
		return noop
	}
	if exec.Command("sudo", "-n", "true").Run() != nil {
		fmt.Printf("  %s\n", reason)
		cmd := exec.Command("sudo", "-v")
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return noop
		}
	}

	done := make(chan struct{})
	go func() {
		t := time.NewTicker(45 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				_ = exec.Command("sudo", "-n", "-v").Run()
			}
		}
	}()
	return func() { close(done) }
}
