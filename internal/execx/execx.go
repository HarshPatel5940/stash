// Package execx is a small command-runner seam so restore steps that shell
// out (rustup, launchctl, scutil, crontab, ...) can be unit tested with a
// fake instead of touching the real system.
package execx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"
)

// Runner executes external commands.
type Runner interface {
	// Output runs name with args and returns combined stdout+stderr. A
	// timeout <= 0 means no timeout.
	Output(timeout time.Duration, name string, args ...string) (string, error)
	// Interactive runs a command attached to the terminal (sudo prompts,
	// long installs with their own progress output).
	Interactive(timeout time.Duration, name string, args ...string) error
	// Has reports whether name is on PATH (or is an existing absolute path).
	Has(name string) bool
}

// OS runs real commands.
type OS struct{}

func (OS) Output(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := withTimeout(timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("%s timed out after %s", name, timeout)
	}
	return string(out), err
}

func (OS) Interactive(timeout time.Duration, name string, args ...string) error {
	ctx, cancel := withTimeout(timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("%s timed out after %s", name, timeout)
	}
	return err
}

func (OS) Has(name string) bool {
	if strings.HasPrefix(name, "/") {
		fi, err := os.Stat(name)
		return err == nil && !fi.IsDir()
	}
	_, err := exec.LookPath(name)
	return err == nil
}

func withTimeout(d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return context.WithCancel(context.Background())
	}
	return context.WithTimeout(context.Background(), d)
}

// Fake records calls and returns canned results. Keys are the full command
// line joined by spaces, e.g. "rustup toolchain list".
type Fake struct {
	mu       sync.Mutex
	Calls    []string
	Outputs  map[string]string
	Errors   map[string]error
	Commands map[string]bool // names reported by Has
}

// NewFake returns a Fake where the given command names exist.
func NewFake(commands ...string) *Fake {
	f := &Fake{Outputs: map[string]string{}, Errors: map[string]error{}, Commands: map[string]bool{}}
	for _, c := range commands {
		f.Commands[c] = true
	}
	return f
}

func (f *Fake) record(name string, args []string) string {
	key := strings.TrimSpace(name + " " + strings.Join(args, " "))
	f.mu.Lock()
	f.Calls = append(f.Calls, key)
	f.mu.Unlock()
	return key
}

func (f *Fake) Output(_ time.Duration, name string, args ...string) (string, error) {
	key := f.record(name, args)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Outputs[key], f.Errors[key]
}

func (f *Fake) Interactive(_ time.Duration, name string, args ...string) error {
	key := f.record(name, args)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Errors[key]
}

func (f *Fake) Has(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Commands[name]
}

// Called reports whether the exact command line was run.
func (f *Fake) Called(cmdline string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.Calls {
		if c == cmdline {
			return true
		}
	}
	return false
}

// CallsWithPrefix returns recorded calls starting with prefix, sorted.
func (f *Fake) CallsWithPrefix(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.Calls {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}
