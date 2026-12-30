package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/keychain"
)

func TestDashboardDriveDaemonCloudAndSchedule(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	memStore := keychain.NewMemoryStore()
	srv, err := NewServer(Options{
		Version:       "test",
		StashBin:      "/opt/homebrew/bin/stash",
		KeychainStore: memStore,
		SkipLaunchctl: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// 1. Install and uninstall StartOnMount daemon
	req := httptest.NewRequest(http.MethodPost, "/api/drives/daemon", bytes.NewBufferString(`{"action":"install"}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("install drive daemon failed: %d %s", rec.Code, rec.Body.String())
	}
	var dResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &dResp)
	if dResp["daemon_installed"] != true {
		t.Fatalf("expected daemon_installed=true, got %+v", dResp)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/drives/daemon", bytes.NewBufferString(`{"action":"uninstall"}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("uninstall drive daemon failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Save cloud settings with credentials stored in keychain (never in YAML)
	cloudBody := `{
		"enabled": true,
		"preset": "r2",
		"bucket": "mac-vault",
		"region": "auto",
		"endpoint": "https://acct.r2.cloudflarestorage.com",
		"auto_sync": true,
		"keep_count": 10,
		"sync_escrow": true,
		"machine_prefix": true,
		"access_key_id": "AKIA_DASH",
		"secret_access_key": "SECRET_DASH_NEVER_IN_YAML"
	}`
	req = httptest.NewRequest(http.MethodPost, "/api/cloud", bytes.NewBufferString(cloudBody))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/cloud failed: %d %s", rec.Code, rec.Body.String())
	}
	if !keychain.HasCloudCredentials(memStore, keychain.DefaultAccount) {
		t.Fatal("expected credentials to be stored in keychain store")
	}
	yamlRaw, err := os.ReadFile(tmpHome + "/.stash.yaml")
	if err != nil {
		t.Fatalf("read saved yaml: %v", err)
	}
	if strings.Contains(string(yamlRaw), "SECRET_DASH_NEVER_IN_YAML") {
		t.Fatal("secret key must NEVER be written to ~/.stash.yaml")
	}

	// 3. Enable and disable battery-aware schedule daemon
	schedBody := `{"enabled":true,"interval":"6h","min_battery_percent":35,"skip_on_low_power":true,"vault_wip":true,"auto_cloud_sync":true}`
	req = httptest.NewRequest(http.MethodPost, "/api/schedule", bytes.NewBufferString(schedBody))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/schedule enable failed: %d %s", rec.Code, rec.Body.String())
	}
	var sResp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &sResp)
	if sResp["daemon_installed"] != true {
		t.Fatalf("expected scheduler daemon installed, got %+v", sResp)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/schedule", bytes.NewBufferString(`{"enabled":false,"interval":"6h"}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/schedule disable failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. System onboarding, login item, and enriched overview
	req = httptest.NewRequest(http.MethodGet, "/api/system", nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/system failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/system/init", nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/system/init failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/system/login-item", bytes.NewBufferString(`{"enabled":true}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/system/login-item failed: %d %s", rec.Code, rec.Body.String())
	}
}
