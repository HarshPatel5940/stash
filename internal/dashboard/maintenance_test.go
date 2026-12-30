package dashboard

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestConfigScopeRoundTrip(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)

	srv, err := NewServer(Options{Version: "2.2.0", SkipLaunchctl: true})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()

	saveBody := `{
		"keep_count": 8,
		"auto_cleanup": true,
		"macos_defaults": true,
		"dev_configs": true,
		"browsers": true,
		"secret_dirs": [".ssh", ".aws", ".kube"],
		"git_search_dirs": ["~/projects", "~/work"],
		"additional_dotfiles": [".aliases"]
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/config/scope", bytes.NewBufferString(saveBody))
	req.Header.Set("X-Stash-Token", srv.Token())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/config/scope failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/config/scope", nil)
	req.Header.Set("X-Stash-Token", srv.Token())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/config/scope failed: %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if got["keep_count"] != float64(8) || got["browsers"] != true {
		t.Fatalf("unexpected scope response: %+v", got)
	}
}

func TestIsNewerSemver(t *testing.T) {
	if !isNewerSemver("2.3.0", "2.2.0") {
		t.Fatal("2.3.0 should be newer than 2.2.0")
	}
	if !isNewerSemver("v2.2.1", "2.2.0-dirty") {
		t.Fatal("v2.2.1 should be newer than 2.2.0-dirty")
	}
	if isNewerSemver("2.2.0", "2.2.0") || isNewerSemver("2.1.9", "2.2.0") {
		t.Fatal("equal or older version must return false")
	}
}
