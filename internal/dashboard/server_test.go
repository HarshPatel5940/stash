package dashboard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/harshpatel5940/stash/internal/archiver"
	"github.com/harshpatel5940/stash/internal/crypto"
	"github.com/harshpatel5940/stash/internal/metadata"
)

func TestDashboardAuthAndStaticAssets(t *testing.T) {
	srv, err := NewServer(Options{Version: "2.0.0"})
	if err != nil {
		t.Fatalf("NewServer failed: %v", err)
	}
	h := srv.Handler()

	// Embedded index.html must load without token
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Stash") {
		t.Fatalf("expected embedded index.html, got code=%d", rec.Code)
	}

	// API must reject missing/wrong token
	req = httptest.NewRequest(http.MethodGet, "/api/overview", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// Reject arbitrary shell / unsupported action
	body := bytes.NewBufferString(`{"action":"rm-rf"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/run", body)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported action, got %d", rec.Code)
	}

	// Reject non-systempreferences deep links
	body = bytes.NewBufferString(`{"deep_link":"file:///etc/passwd"}`)
	req = httptest.NewRequest(http.MethodPost, "/api/finish/open", body)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for disallowed deep-link, got %d", rec.Code)
	}
}

func TestDashboardKeyQRAndEscrowEndpoints(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	keyPath := filepath.Join(tmpHome, ".stash.key")
	enc := crypto.NewEncryptor(keyPath)
	if err := enc.GenerateKey(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(tmpHome, "stash-backups"), 0755); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Options{Version: "2.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	// Create escrow via API
	req := httptest.NewRequest(http.MethodPost, "/api/key/escrow", bytes.NewBufferString(`{"passphrase":"my-dashboard-pass"}`))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("escrow endpoint failed: %d %s", rec.Code, rec.Body.String())
	}

	// Fetch SVG QR
	req = httptest.NewRequest(http.MethodGet, "/api/key/qr?secret=0", nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("qr endpoint failed: %d %s", rec.Code, rec.Body.String())
	}
	var qrResp struct {
		SVG      string `json:"svg"`
		IsSecret bool   `json:"is_secret"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &qrResp); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(qrResp.SVG, "<svg") || qrResp.IsSecret {
		t.Fatalf("unexpected QR response: %+v", qrResp)
	}
}

func TestStateCacheAndBackupInspectEndpoint(t *testing.T) {
	// 1. Verify singleflight + stale-while-revalidate stateCache behavior
	c := newStateCache()
	var calls int32
	compute := func() (any, error) {
		n := atomic.AddInt32(&calls, 1)
		return map[string]int32{"call": n}, nil
	}

	val1, _, _, err := c.GetOrCompute("k1", 10*time.Second, false, compute)
	if err != nil || val1.(map[string]int32)["call"] != 1 {
		t.Fatalf("unexpected first compute: %+v %v", val1, err)
	}
	// Second hit within TTL must NOT invoke compute
	val2, _, _, err := c.GetOrCompute("k1", 10*time.Second, false, compute)
	if err != nil || atomic.LoadInt32(&calls) != 1 || val2.(map[string]int32)["call"] != 1 {
		t.Fatalf("expected cached hit with 1 call, got calls=%d val=%+v", atomic.LoadInt32(&calls), val2)
	}
	// Force refresh must recompute synchronously
	val3, _, _, err := c.GetOrCompute("k1", 10*time.Second, true, compute)
	if err != nil || atomic.LoadInt32(&calls) != 2 || val3.(map[string]int32)["call"] != 2 {
		t.Fatalf("expected force refresh call=2, got %+v", val3)
	}

	// 2. Verify /api/backups/inspect returns files + Brewfile items for Interactive Restore Studio
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	keyPath := filepath.Join(tmpHome, ".stash.key")
	enc := crypto.NewEncryptor(keyPath)
	if err := enc.GenerateKey(); err != nil {
		t.Fatal(err)
	}

	backupDir := filepath.Join(tmpHome, "stash-backups")
	stageDir := filepath.Join(tmpHome, "stage")
	_ = os.MkdirAll(filepath.Join(stageDir, "dotfiles"), 0755)
	_ = os.MkdirAll(filepath.Join(stageDir, "packages"), 0755)
	_ = os.MkdirAll(backupDir, 0755)

	srcZsh := filepath.Join(tmpHome, ".zshrc")
	_ = os.WriteFile(srcZsh, []byte("alias ll='ls -la'\n"), 0644)
	_ = os.WriteFile(filepath.Join(stageDir, "dotfiles", ".zshrc"), []byte("alias ll='ls -la'\n"), 0644)
	_ = os.WriteFile(filepath.Join(stageDir, "packages", "Brewfile"), []byte("brew \"ripgrep\"\ncask \"ghostty\"\n"), 0644)

	meta := metadata.New()
	_ = meta.AddFile(srcZsh, "dotfiles/.zshrc")
	_ = meta.Save(filepath.Join(stageDir, "metadata.json"))

	tarPath := filepath.Join(tmpHome, "backup-2026-12-03-220000.tar.gz")
	agePath := filepath.Join(backupDir, "backup-2026-12-03-220000.tar.gz.age")
	if err := archiver.NewArchiver().Create(stageDir, tarPath); err != nil {
		t.Fatal(err)
	}
	if err := enc.Encrypt(tarPath, agePath); err != nil {
		t.Fatal(err)
	}

	srv, err := NewServer(Options{Version: "2.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	req := httptest.NewRequest(http.MethodGet, "/api/backups/inspect?backup=backup-2026-12-03-220000.tar.gz.age", nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Stash-Cached-At") == "" {
		t.Fatal("expected X-Stash-Cached-At header on inspect response")
	}

	var inspectResp struct {
		Files     []inspectFileDTO `json:"files"`
		BrewItems []inspectBrewDTO `json:"brew_items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &inspectResp); err != nil {
		t.Fatal(err)
	}
	if len(inspectResp.Files) != 1 || inspectResp.Files[0].Category != "Dotfiles" {
		t.Fatalf("unexpected inspected files: %+v", inspectResp.Files)
	}
	if len(inspectResp.BrewItems) != 2 {
		t.Fatalf("expected 2 brew items, got %+v", inspectResp.BrewItems)
	}

	// The dashboard sends backup + passphrase in a POST body, not the URL.
	body := bytes.NewBufferString(`{"backup":"backup-2026-12-03-220000.tar.gz.age","passphrase":""}`)
	req = httptest.NewRequest(http.MethodPost, "/api/backups/inspect", body)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST inspect failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestPassphraseCacheTag(t *testing.T) {
	if passphraseCacheTag("") != "nopass" {
		t.Fatal("empty passphrase should map to nopass")
	}
	a, b := passphraseCacheTag("right"), passphraseCacheTag("wrong")
	if a == b || a == "nopass" || strings.Contains(a, "right") {
		t.Fatalf("cache tags must differ and not contain the passphrase: %q %q", a, b)
	}
}

func TestRunJobRejectsFlagLikeBackup(t *testing.T) {
	srv, err := NewServer(Options{Version: "2.0.0", StashBin: "/nonexistent/stash"})
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/run", "/api/restore/interactive"} {
		body := bytes.NewBufferString(`{"action":"verify","backup":"--plan-file=/tmp/x"}`)
		req := httptest.NewRequest(http.MethodPost, path, body)
		req.Header.Set("X-Stash-Token", srv.Token())
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400 for flag-like backup, got %d", path, rec.Code)
		}
	}
}

func TestPruneJobs(t *testing.T) {
	srv, err := NewServer(Options{Version: "2.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	mk := func(id string, finished bool, finishedAgo time.Duration) *Job {
		j := &Job{ID: id, done: make(chan struct{})}
		if finished {
			j.finish(0, "")
			j.finishedAt = now.Add(-finishedAgo)
		}
		srv.jobs[id] = j
		return j
	}
	running := mk("running", false, 0)
	mk("old", true, 2*time.Hour)
	for i := 0; i < maxFinishedJobs+5; i++ {
		mk(fmt.Sprintf("recent-%02d", i), true, time.Duration(i)*time.Second)
	}

	srv.jobsMu.Lock()
	srv.pruneJobsLocked(now)
	srv.jobsMu.Unlock()

	if _, ok := srv.jobs["running"]; !ok {
		t.Fatal("running job must never be pruned")
	}
	if _, ok := srv.jobs["old"]; ok {
		t.Fatal("job finished over an hour ago should be pruned")
	}
	if len(srv.jobs) != maxFinishedJobs+1 {
		t.Fatalf("expected %d jobs, got %d", maxFinishedJobs+1, len(srv.jobs))
	}
	if _, ok := srv.jobs["recent-00"]; !ok {
		t.Fatal("newest finished job should be kept")
	}
	select {
	case <-running.Done():
		t.Fatal("running job reported done")
	default:
	}
}
