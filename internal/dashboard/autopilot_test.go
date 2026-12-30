package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDriftEndpoint(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	_ = os.MkdirAll(filepath.Join(tmpHome, "stash-backups"), 0755)
	_ = os.WriteFile(filepath.Join(tmpHome, "stash-backups", "backup-2026-12-30.tar.gz.age"), []byte("x"), 0600)

	srv, err := NewServer(Options{Version: "2.2.0", SkipLaunchctl: true})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/drift", nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/drift failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["has_backup"] != true {
		t.Fatalf("expected has_backup=true, got %+v", resp)
	}
}
