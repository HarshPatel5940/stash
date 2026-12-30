package packager

import (
	"os"
	"strings"
	"testing"
)

func TestAskpassSessionRoundTripAndCleanup(t *testing.T) {
	pw := []byte("super-secret-admin-pass")
	sess, err := NewAskpassSession(pw, "/usr/local/bin/stash")
	if err != nil {
		t.Fatalf("NewAskpassSession failed: %v", err)
	}

	// Verify helper script exists with 0700 perms and never contains the password.
	info, err := os.Stat(sess.HelperPath())
	if err != nil {
		t.Fatalf("stat helper failed: %v", err)
	}
	if info.Mode().Perm() != 0700 {
		t.Fatalf("helper perms = %o, want 0700", info.Mode().Perm())
	}
	scriptBytes, err := os.ReadFile(sess.HelperPath())
	if err != nil {
		t.Fatalf("read helper failed: %v", err)
	}
	if strings.Contains(string(scriptBytes), "super-secret-admin-pass") {
		t.Fatal("helper script must never contain the plaintext password")
	}
	if !strings.Contains(string(scriptBytes), "__askpass") {
		t.Fatalf("helper script missing __askpass invocation: %s", string(scriptBytes))
	}

	// Valid nonce returns password.
	got, err := ReadAskpassSocket(sess.SocketPath(), sess.Nonce())
	if err != nil {
		t.Fatalf("ReadAskpassSocket valid nonce failed: %v", err)
	}
	if got != "super-secret-admin-pass" {
		t.Fatalf("ReadAskpassSocket got %q, want %q", got, "super-secret-admin-pass")
	}

	// Invalid nonce is rejected (connection closes without data).
	if bad, err := ReadAskpassSocket(sess.SocketPath(), "wrong-nonce"); err == nil || bad != "" {
		t.Fatalf("expected error for wrong nonce, got pw=%q err=%v", bad, err)
	}

	// Env exposes SUDO_ASKPASS pointing to helper script.
	env := sess.Env()
	if len(env) != 1 || env[0] != "SUDO_ASKPASS="+sess.HelperPath() {
		t.Fatalf("unexpected Env(): %v", env)
	}

	tempDir := sess.tempDir
	if err := sess.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	// Idempotent close
	if err := sess.Close(); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}

	// Verify tempDir and socket removed and password zeroed/cleared.
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("expected tempDir %s to be removed after Close, err=%v", tempDir, err)
	}
	if sess.password != nil {
		t.Fatal("expected password buffer to be cleared after Close")
	}
}

func TestAskpassSessionRejectsEmptyPassword(t *testing.T) {
	if _, err := NewAskpassSession(nil, "/bin/stash"); err == nil {
		t.Fatal("expected error for empty password")
	}
}

func TestBuildBrewEnvIncludesAskpass(t *testing.T) {
	sess, err := NewAskpassSession([]byte("pw"), "/usr/local/bin/stash")
	if err != nil {
		t.Fatalf("NewAskpassSession: %v", err)
	}
	defer sess.Close()

	env := buildBrewEnv([]string{"PATH=/usr/bin"}, sess)
	foundAskpass := false
	foundNoUpdate := false
	for _, kv := range env {
		if kv == "SUDO_ASKPASS="+sess.HelperPath() {
			foundAskpass = true
		}
		if kv == "HOMEBREW_NO_AUTO_UPDATE=1" {
			foundNoUpdate = true
		}
	}
	if !foundAskpass || !foundNoUpdate {
		t.Fatalf("expected SUDO_ASKPASS and HOMEBREW_NO_AUTO_UPDATE in env, got %v", env)
	}
}
