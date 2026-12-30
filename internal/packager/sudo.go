package packager

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"
)

// PasswordPromptFunc collects the macOS admin password interactively (from TTY or GUI).
type PasswordPromptFunc func(reason string) ([]byte, error)

// AskpassSession holds an ephemeral, in-memory SUDO_ASKPASS Unix socket server
// so Homebrew cask subprocesses can elevate privileges without repeatedly
// prompting on /dev/tty and without writing the password to disk.
type AskpassSession struct {
	mu         sync.Mutex
	closed     bool
	password   []byte
	nonce      string
	tempDir    string
	sockPath   string
	helperPath string
	listener   net.Listener
	stopTicker chan struct{}
	stopSig    chan os.Signal
}

// NewAskpassSession starts a Unix socket askpass server backed by an in-memory
// password buffer and writes a 0700 helper script invoking `<stashBin> __askpass`.
// The password is never written to disk and is zeroed when Close is called.
func NewAskpassSession(password []byte, stashBin string) (*AskpassSession, error) {
	if len(password) == 0 {
		return nil, errors.New("empty password")
	}
	if strings.TrimSpace(stashBin) == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable: %w", err)
		}
		stashBin = exe
	}

	nonceBytes := make([]byte, 24)
	if _, err := rand.Read(nonceBytes); err != nil {
		return nil, fmt.Errorf("generate askpass nonce: %w", err)
	}
	nonce := hex.EncodeToString(nonceBytes)

	tempDir, err := os.MkdirTemp("", "stash-askpass-*")
	if err != nil {
		return nil, fmt.Errorf("create askpass dir: %w", err)
	}
	if err := os.Chmod(tempDir, 0700); err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, fmt.Errorf("chmod askpass dir: %w", err)
	}

	sockPath := filepath.Join(tempDir, "askpass.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		_ = os.RemoveAll(tempDir)
		return nil, fmt.Errorf("listen unix socket: %w", err)
	}
	if err := os.Chmod(sockPath, 0600); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(tempDir)
		return nil, fmt.Errorf("chmod askpass socket: %w", err)
	}

	helperPath := filepath.Join(tempDir, "askpass.sh")
	script := fmt.Sprintf("#!/bin/sh\nexec %s __askpass %s %s\n",
		shellQuote(stashBin), shellQuote(sockPath), shellQuote(nonce))
	if err := os.WriteFile(helperPath, []byte(script), 0700); err != nil {
		_ = ln.Close()
		_ = os.RemoveAll(tempDir)
		return nil, fmt.Errorf("write askpass helper: %w", err)
	}

	pwCopy := make([]byte, len(password))
	copy(pwCopy, password)

	s := &AskpassSession{
		password:   pwCopy,
		nonce:      nonce,
		tempDir:    tempDir,
		sockPath:   sockPath,
		helperPath: helperPath,
		listener:   ln,
		stopTicker: make(chan struct{}),
		stopSig:    make(chan os.Signal, 1),
	}

	go s.serve()
	go s.keepAlive()
	signal.Notify(s.stopSig, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-s.stopSig:
			_ = s.Close()
		case <-s.stopTicker:
		}
	}()

	return s, nil
}

func (s *AskpassSession) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *AskpassSession) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return
	}
	gotNonce := strings.TrimSpace(line)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if subtle.ConstantTimeCompare([]byte(gotNonce), []byte(s.nonce)) != 1 {
		return
	}
	_, _ = conn.Write(s.password)
	_, _ = conn.Write([]byte("\n"))
}

func (s *AskpassSession) keepAlive() {
	t := time.NewTicker(45 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-s.stopTicker:
			return
		case <-t.C:
			if commandExists("sudo") {
				cmd := exec.Command("sudo", "-A", "-v")
				cmd.Env = append(os.Environ(), s.Env()...)
				_ = cmd.Run()
			}
		}
	}
}

// HelperPath returns the executable SUDO_ASKPASS script path.
func (s *AskpassSession) HelperPath() string {
	if s == nil {
		return ""
	}
	return s.helperPath
}

// SocketPath returns the Unix domain socket path for testing or diagnostics.
func (s *AskpassSession) SocketPath() string {
	if s == nil {
		return ""
	}
	return s.sockPath
}

// Nonce returns the per-session token (used in unit tests).
func (s *AskpassSession) Nonce() string {
	if s == nil {
		return ""
	}
	return s.nonce
}

// Env returns environment variables that configure sudo and Homebrew to use
// this askpass session non-interactively.
func (s *AskpassSession) Env() []string {
	if s == nil || s.helperPath == "" {
		return nil
	}
	return []string{
		"SUDO_ASKPASS=" + s.helperPath,
	}
}

// Close stops the Unix socket server, zeroes the in-memory password, and
// removes the temporary askpass directory. Safe to call multiple times.
func (s *AskpassSession) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for i := range s.password {
		s.password[i] = 0
	}
	s.password = nil
	s.nonce = ""
	ln := s.listener
	tempDir := s.tempDir
	stopTicker := s.stopTicker
	stopSig := s.stopSig
	s.mu.Unlock()

	if stopSig != nil {
		signal.Stop(stopSig)
	}
	if stopTicker != nil {
		close(stopTicker)
	}
	if ln != nil {
		_ = ln.Close()
	}
	if tempDir != "" {
		return os.RemoveAll(tempDir)
	}
	return nil
}

// ReadAskpassSocket connects to an active AskpassSession socket, authenticates
// with nonce, and returns the password line. Used by the hidden `stash __askpass` command.
func ReadAskpassSocket(sockPath, nonce string) (string, error) {
	conn, err := net.DialTimeout("unix", sockPath, 2*time.Second)
	if err != nil {
		return "", fmt.Errorf("connect askpass socket: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

	if _, err := fmt.Fprintf(conn, "%s\n", nonce); err != nil {
		return "", fmt.Errorf("write askpass nonce: %w", err)
	}
	reader := bufio.NewReader(conn)
	pw, err := reader.ReadString('\n')
	if err != nil {
		return "", fmt.Errorf("read askpass response: %w", err)
	}
	return strings.TrimRight(pw, "\r\n"), nil
}

// StartAskpassSession checks if passwordless sudo is already active; if not,
// prompts once via promptFn (defaulting to TTY term.ReadPassword), validates
// the password against `sudo -S -v`, and returns an active AskpassSession.
// Returns (nil, nil) when sudo is missing, already passwordless, or stdin is non-interactive.
func StartAskpassSession(reason string, promptFn PasswordPromptFunc) (*AskpassSession, error) {
	if !commandExists("sudo") {
		return nil, nil
	}
	if exec.Command("sudo", "-n", "true").Run() == nil {
		return nil, nil
	}
	if promptFn == nil {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			return nil, nil
		}
		promptFn = defaultTTYPasswordPrompt
	}

	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		pw, err := promptFn(reason)
		if err != nil {
			return nil, err
		}
		if len(pw) == 0 {
			return nil, errors.New("admin password cancelled")
		}
		if validateSudoPassword(pw) {
			sess, err := NewAskpassSession(pw, "")
			zeroBytes(pw)
			return sess, err
		}
		zeroBytes(pw)
		if attempt < maxAttempts {
			fmt.Println("  Incorrect password, please try again.")
		}
	}
	return nil, errors.New("sudo authentication failed after 3 attempts")
}

func defaultTTYPasswordPrompt(reason string) ([]byte, error) {
	if reason != "" {
		fmt.Printf("  %s\n", reason)
	}
	fmt.Print("  Password: ")
	pw, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	return pw, err
}

func validateSudoPassword(pw []byte) bool {
	cmd := exec.Command("sudo", "-S", "-v")
	cmd.Stdin = strings.NewReader(string(pw) + "\n")
	cmd.Stdout = nil
	cmd.Stderr = nil
	return cmd.Run() == nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// WarmSudo asks for the sudo password once and keeps the credential cache
// alive until the returned stop function is called. Preserved for legacy callers
// that run direct TTY commands; prefer StartAskpassSession for subprocesses.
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
