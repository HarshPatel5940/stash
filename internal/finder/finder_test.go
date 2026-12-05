package finder

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/harshpatel5940/stash/internal/config"
)

func TestNewDotfilesFinder(t *testing.T) {
	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create dotfiles finder: %v", err)
	}

	if finder == nil {
		t.Fatal("Finder should not be nil")
	}
}

func TestFindDotfiles(t *testing.T) {

	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	os.Setenv("HOME", tempHome)
	defer os.Setenv("HOME", originalHome)

	testDotfiles := []string{
		".bashrc",
		".zshrc",
		".gitconfig",
		".vimrc",
	}

	for _, dotfile := range testDotfiles {
		path := filepath.Join(tempHome, dotfile)
		if err := os.WriteFile(path, []byte("test"), 0644); err != nil {
			t.Fatalf("Failed to create %s: %v", dotfile, err)
		}
	}

	if err := os.WriteFile(filepath.Join(tempHome, "regular.txt"), []byte("test"), 0644); err != nil {
		t.Fatalf("Failed to create regular file: %v", err)
	}

	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create finder: %v", err)
	}

	dotfiles, err := finder.Find(nil)
	if err != nil {
		t.Fatalf("Failed to find dotfiles: %v", err)
	}

	if len(dotfiles) < len(testDotfiles) {
		t.Errorf("Expected at least %d dotfiles, found %d", len(testDotfiles), len(dotfiles))
	}

	foundMap := make(map[string]bool)
	for _, f := range dotfiles {
		foundMap[filepath.Base(f)] = true
	}

	for _, expected := range testDotfiles {
		if !foundMap[expected] {
			t.Errorf("Expected to find %s but didn't", expected)
		}
	}
}

func TestFindAdditionalDotfiles(t *testing.T) {
	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	os.Setenv("HOME", tempHome)
	defer os.Setenv("HOME", originalHome)

	additional := []string{".custom_rc", ".my_config"}
	for _, dotfile := range additional {
		path := filepath.Join(tempHome, dotfile)
		if err := os.WriteFile(path, []byte("test"), 0644); err != nil {
			t.Fatalf("Failed to create %s: %v", dotfile, err)
		}
	}

	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create finder: %v", err)
	}

	dotfiles, err := finder.Find(additional)
	if err != nil {
		t.Fatalf("Failed to find dotfiles: %v", err)
	}

	foundMap := make(map[string]bool)
	for _, f := range dotfiles {
		foundMap[filepath.Base(f)] = true
	}

	for _, expected := range additional {
		if !foundMap[expected] {
			t.Errorf("Expected to find additional dotfile %s", expected)
		}
	}
}

func TestFindConfigDir(t *testing.T) {
	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	os.Setenv("HOME", tempHome)
	defer os.Setenv("HOME", originalHome)

	configDir := filepath.Join(tempHome, ".config")
	if err := os.Mkdir(configDir, 0755); err != nil {
		t.Fatalf("Failed to create .config: %v", err)
	}

	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create finder: %v", err)
	}

	path, found := finder.FindConfigDir()
	if !found {
		t.Error("Should find .config directory")
	}

	if path != configDir {
		t.Errorf("Expected path %s, got %s", configDir, path)
	}
}

func TestFindConfigDirNotExists(t *testing.T) {
	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	os.Setenv("HOME", tempHome)
	defer os.Setenv("HOME", originalHome)

	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create finder: %v", err)
	}

	_, found := finder.FindConfigDir()
	if found {
		t.Error("Should not find .config when it doesn't exist")
	}
}

func TestFindSecretDirs(t *testing.T) {
	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	os.Setenv("HOME", tempHome)
	defer os.Setenv("HOME", originalHome)

	secretDirs := []string{".ssh", ".gnupg", ".aws"}
	for _, dir := range secretDirs {
		path := filepath.Join(tempHome, dir)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatalf("Failed to create %s: %v", dir, err)
		}
	}

	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create finder: %v", err)
	}

	found := finder.FindSecretDirs()

	expectedKeys := []string{"ssh", "gpg", "aws"}
	for _, key := range expectedKeys {
		if _, exists := found[key]; !exists {
			t.Errorf("Expected to find %s directory", key)
		}
	}
}

func TestFindSecretDirsNotExists(t *testing.T) {
	tempHome := t.TempDir()
	originalHome := os.Getenv("HOME")
	os.Setenv("HOME", tempHome)
	defer os.Setenv("HOME", originalHome)

	finder, err := NewDotfilesFinder()
	if err != nil {
		t.Fatalf("Failed to create finder: %v", err)
	}

	found := finder.FindSecretDirs()

	if len(found) != 0 {
		t.Error("Should return empty map when no secret directories exist")
	}
}

func TestEnvFilesFinder(t *testing.T) {
	tempDir := t.TempDir()

	projectDir := filepath.Join(tempDir, "projects", "myapp")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatalf("Failed to create project dir: %v", err)
	}

	envFiles := []string{
		filepath.Join(projectDir, ".env"),
		filepath.Join(projectDir, ".env.local"),
		filepath.Join(projectDir, "subdir", ".env.production"),
	}

	for _, envFile := range envFiles {
		if err := os.MkdirAll(filepath.Dir(envFile), 0755); err != nil {
			t.Fatalf("Failed to create dir: %v", err)
		}
		if err := os.WriteFile(envFile, []byte("KEY=value"), 0644); err != nil {
			t.Fatalf("Failed to create %s: %v", envFile, err)
		}
	}

	searchPaths := []string{tempDir}
	exclude := []string{}

	finder := NewEnvFilesFinder(searchPaths, exclude)
	found, err := finder.FindEnvFiles()
	if err != nil {
		t.Fatalf("Failed to find env files: %v", err)
	}

	if len(found) != len(envFiles) {
		t.Errorf("Expected %d env files, found %d", len(envFiles), len(found))
	}
}

func TestEnvFilesFinderWithExclusions(t *testing.T) {
	tempDir := t.TempDir()

	projectDir := filepath.Join(tempDir, "project")
	nodeModules := filepath.Join(projectDir, "node_modules", "package")

	if err := os.MkdirAll(nodeModules, 0755); err != nil {
		t.Fatalf("Failed to create dirs: %v", err)
	}

	rootEnv := filepath.Join(projectDir, ".env")
	if err := os.WriteFile(rootEnv, []byte("ROOT=1"), 0644); err != nil {
		t.Fatalf("Failed to create root .env: %v", err)
	}

	nmEnv := filepath.Join(nodeModules, ".env")
	if err := os.WriteFile(nmEnv, []byte("NM=1"), 0644); err != nil {
		t.Fatalf("Failed to create node_modules .env: %v", err)
	}

	searchPaths := []string{tempDir}
	exclude := []string{"*/node_modules/*"}

	finder := NewEnvFilesFinder(searchPaths, exclude)
	found, err := finder.FindEnvFiles()
	if err != nil {
		t.Fatalf("Failed to find env files: %v", err)
	}

	if len(found) != 1 {
		t.Errorf("Expected 1 env file (excluding node_modules), found %d", len(found))
	}

	if len(found) > 0 && found[0] != rootEnv {
		t.Error("Should find root .env file")
	}
}

func TestFindPemFiles(t *testing.T) {
	tempDir := t.TempDir()

	pemFiles := []string{
		filepath.Join(tempDir, "cert.pem"),
		filepath.Join(tempDir, "keys", "private.pem"),
		filepath.Join(tempDir, "ssl", "server.pem"),
	}

	for _, pemFile := range pemFiles {
		if err := os.MkdirAll(filepath.Dir(pemFile), 0755); err != nil {
			t.Fatalf("Failed to create dir: %v", err)
		}
		if err := os.WriteFile(pemFile, []byte("-----BEGIN CERTIFICATE-----"), 0644); err != nil {
			t.Fatalf("Failed to create %s: %v", pemFile, err)
		}
	}

	searchPaths := []string{tempDir}
	exclude := []string{}

	finder := NewEnvFilesFinder(searchPaths, exclude)
	found, err := finder.FindPemFiles()
	if err != nil {
		t.Fatalf("Failed to find pem files: %v", err)
	}

	if len(found) != len(pemFiles) {
		t.Errorf("Expected %d pem files, found %d", len(pemFiles), len(found))
	}
}

func TestFindPemFilesWithExclusions(t *testing.T) {
	tempDir := t.TempDir()

	rootPem := filepath.Join(tempDir, "root.pem")
	if err := os.WriteFile(rootPem, []byte("CERT"), 0644); err != nil {
		t.Fatalf("Failed to create root pem: %v", err)
	}

	vendorDir := filepath.Join(tempDir, "vendor", "lib")
	if err := os.MkdirAll(vendorDir, 0755); err != nil {
		t.Fatalf("Failed to create vendor dir: %v", err)
	}

	vendorPem := filepath.Join(vendorDir, "vendor.pem")
	if err := os.WriteFile(vendorPem, []byte("CERT"), 0644); err != nil {
		t.Fatalf("Failed to create vendor pem: %v", err)
	}

	searchPaths := []string{tempDir}
	exclude := []string{"*/vendor/*"}

	finder := NewEnvFilesFinder(searchPaths, exclude)
	found, err := finder.FindPemFiles()
	if err != nil {
		t.Fatalf("Failed to find pem files: %v", err)
	}

	if len(found) != 1 {
		t.Errorf("Expected 1 pem file (excluding vendor), found %d", len(found))
	}

	if len(found) > 0 && found[0] != rootPem {
		t.Error("Should find root pem file only")
	}
}

func TestEmptySearchPaths(t *testing.T) {
	searchPaths := []string{}
	exclude := []string{}

	finder := NewEnvFilesFinder(searchPaths, exclude)
	found, err := finder.FindEnvFiles()
	if err != nil {
		t.Fatalf("Should not error with empty search paths: %v", err)
	}

	if len(found) != 0 {
		t.Error("Should find no files with empty search paths")
	}
}

func TestNonexistentSearchPath(t *testing.T) {
	tempDir := t.TempDir()
	nonexistent := filepath.Join(tempDir, "nonexistent")

	searchPaths := []string{nonexistent}
	exclude := []string{}

	finder := NewEnvFilesFinder(searchPaths, exclude)
	found, err := finder.FindEnvFiles()

	if err == nil && len(found) != 0 {
		t.Error("Should return empty results for nonexistent path")
	}
}

func TestEnvAndPemFinderSkipsNoiseDirs(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) string {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	keepEnv := write("app/.env")
	keepPem := write("app/certs/server.pem")
	write("app/.venv/lib/python3.10/site-packages/certifi/cacert.pem")
	write("app/venv/lib/python3.12/site-packages/pip/cacert.pem")
	write("other/lib/site-packages/x/.env")
	write("web/.next-payu-prod/standalone/.env")
	write("web/.next-inspect/standalone/.env")
	write("web/.next/standalone/.env.production")
	write("web/node_modules/pkg/.env")

	f := NewEnvFilesFinder([]string{root}, nil)

	envs, err := f.FindEnvFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || envs[0] != keepEnv {
		t.Errorf("FindEnvFiles = %v, want only %s", envs, keepEnv)
	}

	pems, err := f.FindPemFiles()
	if err != nil {
		t.Fatal(err)
	}
	if len(pems) != 1 || pems[0] != keepPem {
		t.Errorf("FindPemFiles = %v, want only %s", pems, keepPem)
	}
}

func TestIsNoiseDir(t *testing.T) {
	for _, name := range []string{".venv", "venv", "site-packages", "node_modules", ".next", ".next-prod"} {
		if !isNoiseDir(name) {
			t.Errorf("isNoiseDir(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"app", ".nextjs-notes", "env", "config"} {
		if isNoiseDir(name) {
			t.Errorf("isNoiseDir(%q) = true, want false", name)
		}
	}
}

func TestFindDotfilesSkipsShellHistory(t *testing.T) {
	tempHome := t.TempDir()
	t.Setenv("HOME", tempHome)

	for _, name := range []string{".zshrc", ".zsh_history", ".bash_history", ".custom_rc"} {
		if err := os.WriteFile(filepath.Join(tempHome, name), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	df, err := NewDotfilesFinderWithConfig(config.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	found, err := df.Find(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		base := filepath.Base(f)
		if base == ".zsh_history" || base == ".bash_history" {
			t.Errorf("shell history %s should be left to the shell-history backup", f)
		}
	}
	if len(found) != 2 {
		t.Errorf("expected .zshrc and .custom_rc, got %v", found)
	}
}
