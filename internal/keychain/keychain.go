// Package keychain provides secure credential storage backed by the macOS
// Keychain (/usr/bin/security) with a mockable Store interface for testing.
package keychain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"sync"
)

const (
	// CloudService is the macOS Keychain service name for Stash cloud credentials.
	CloudService = "com.stash.cloud"
	// DefaultAccount is used when no custom keychain account label is configured.
	DefaultAccount = "default"
)

// ErrNotFound is returned when a requested credential does not exist.
var ErrNotFound = errors.New("keychain item not found")

// CloudCredentials holds S3-compatible access credentials stored in the Keychain.
type CloudCredentials struct {
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
}

// Store abstracts secret persistence so tests can swap an in-memory implementation.
type Store interface {
	Set(service, account, secret string) error
	Get(service, account string) (string, error)
	Delete(service, account string) error
}

// DefaultStore returns the macOS Keychain Store.
func DefaultStore() Store {
	return &MacOSStore{}
}

// MacOSStore stores secrets in the macOS login Keychain via /usr/bin/security.
type MacOSStore struct{}

// Set stores or updates a generic password via `security -i` (stdin) so the
// secret never appears in process command-line arguments.
func (m *MacOSStore) Set(service, account, secret string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("macOS Keychain is only available on darwin")
	}
	if strings.TrimSpace(service) == "" || strings.TrimSpace(account) == "" {
		return errors.New("service and account are required")
	}
	line := fmt.Sprintf("add-generic-password -U -s %s -a %s -w %s\n",
		quoteSecurityArg(service), quoteSecurityArg(account), quoteSecurityArg(secret))

	cmd := exec.Command("/usr/bin/security", "-i")
	cmd.Stdin = strings.NewReader(line)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("keychain set failed: %w (%s)", err, strings.TrimSpace(out.String()))
	}
	return nil
}

// Get retrieves a generic password from the macOS login Keychain.
func (m *MacOSStore) Get(service, account string) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", ErrNotFound
	}
	cmd := exec.Command("/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w")
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "could not be found") || strings.Contains(msg, "errsecitemnotfound") {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("keychain get failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

// Delete removes a generic password from the macOS login Keychain.
func (m *MacOSStore) Delete(service, account string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	cmd := exec.Command("/usr/bin/security", "delete-generic-password", "-s", service, "-a", account)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "could not be found") || strings.Contains(msg, "errsecitemnotfound") {
			return nil
		}
		return fmt.Errorf("keychain delete failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func quoteSecurityArg(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

// SaveCloudCredentials stores S3 credentials as JSON in the given Store.
func SaveCloudCredentials(store Store, account string, creds CloudCredentials) error {
	if store == nil {
		store = DefaultStore()
	}
	if strings.TrimSpace(account) == "" {
		account = DefaultAccount
	}
	if strings.TrimSpace(creds.AccessKeyID) == "" || strings.TrimSpace(creds.SecretAccessKey) == "" {
		return errors.New("access_key_id and secret_access_key are required")
	}
	raw, err := json.Marshal(creds)
	if err != nil {
		return err
	}
	return store.Set(CloudService, account, string(raw))
}

// LoadCloudCredentials loads S3 credentials from the given Store.
func LoadCloudCredentials(store Store, account string) (*CloudCredentials, error) {
	if store == nil {
		store = DefaultStore()
	}
	if strings.TrimSpace(account) == "" {
		account = DefaultAccount
	}
	raw, err := store.Get(CloudService, account)
	if err != nil {
		return nil, err
	}
	var creds CloudCredentials
	if err := json.Unmarshal([]byte(raw), &creds); err != nil {
		return nil, fmt.Errorf("corrupt cloud credentials in keychain: %w", err)
	}
	return &creds, nil
}

// DeleteCloudCredentials removes stored S3 credentials for account.
func DeleteCloudCredentials(store Store, account string) error {
	if store == nil {
		store = DefaultStore()
	}
	if strings.TrimSpace(account) == "" {
		account = DefaultAccount
	}
	return store.Delete(CloudService, account)
}

// HasCloudCredentials reports whether credentials exist in store for account.
func HasCloudCredentials(store Store, account string) bool {
	creds, err := LoadCloudCredentials(store, account)
	return err == nil && creds != nil && creds.AccessKeyID != "" && creds.SecretAccessKey != ""
}

// MemoryStore is an in-memory Store for unit tests.
type MemoryStore struct {
	mu    sync.RWMutex
	items map[string]string
}

// NewMemoryStore creates an empty in-memory Store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{items: map[string]string{}}
}

func (m *MemoryStore) key(service, account string) string {
	return service + "\x00" + account
}

func (m *MemoryStore) Set(service, account, secret string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.items[m.key(service, account)] = secret
	return nil
}

func (m *MemoryStore) Get(service, account string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.items[m.key(service, account)]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (m *MemoryStore) Delete(service, account string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.items, m.key(service, account))
	return nil
}
