package runtimes

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/harshpatel5940/stash/internal/execx"
)

func TestParsers(t *testing.T) {
	v, d := ParseFnmList("* v18.17.0 default\n* v20.5.1\n* system\n")
	if !reflect.DeepEqual(v, []string{"v18.17.0", "v20.5.1"}) || d != "v18.17.0" {
		t.Errorf("fnm: %v %q", v, d)
	}
	if got := ParseBareVersions("system\n3.11.7\n3.12.1\n3.12.1/envs/tools\n--evil\n"); !reflect.DeepEqual(got, []string{"3.11.7", "3.12.1"}) {
		t.Errorf("bare: %v", got)
	}
	v, d = ParseVoltaList("runtime node@20.11.0 (default)\nruntime node@18.19.0\npackage-manager yarn@1.22.19 (default)\n")
	if !reflect.DeepEqual(v, []string{"20.11.0", "18.19.0"}) || d != "20.11.0" {
		t.Errorf("volta: %v %q", v, d)
	}
	tc, def := ParseRustupToolchains("stable-aarch64-apple-darwin (default)\nnightly-2024-05-01-aarch64-apple-darwin (active)\n")
	if len(tc) != 2 || def != "stable-aarch64-apple-darwin" {
		t.Errorf("rustup: %v %q", tc, def)
	}
	if tc, _ := ParseRustupToolchains("no installed toolchains\n"); len(tc) != 0 {
		t.Errorf("rustup empty: %v", tc)
	}
	if got := ParseUVTools("ruff v0.4.1\n- ruff\nhttpie v3.2.2\n- http\n- https\n"); !reflect.DeepEqual(got, []string{"ruff", "httpie"}) {
		t.Errorf("uv: %v", got)
	}
	if got := ParseOllamaModels("NAME            ID              SIZE      MODIFIED\nllama3:latest   365c0bd3c000    4.7 GB    2 weeks ago\nqwen2.5:7b  abc 4 GB 1 day ago\n"); !reflect.DeepEqual(got, []string{"llama3:latest", "qwen2.5:7b"}) {
		t.Errorf("ollama: %v", got)
	}
}

func TestCollectAndRestoreRuntimes(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".nvm", "versions", "node", "v20.11.0"), 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(home, ".nvm", "alias"), 0755)
	_ = os.WriteFile(filepath.Join(home, ".nvm", "alias", "default"), []byte("v20.11.0\n"), 0644)

	f := execx.NewFake("pyenv")
	f.Outputs["pyenv versions --bare"] = "3.12.1\n"
	f.Outputs["pyenv global"] = "3.12.1\n"
	m := Collect(home, f)
	if len(m.Managers) != 2 {
		t.Fatalf("expected nvm + pyenv, got %+v", m)
	}

	path := filepath.Join(t.TempDir(), "runtimes.json")
	if err := Save(path, m); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil || !reflect.DeepEqual(loaded, m) {
		t.Fatalf("round trip: %v %+v", err, loaded)
	}

	// Restore on a machine where nvm is not installed yet but pyenv is.
	restoreHome := t.TempDir()
	r := execx.NewFake("pyenv")
	r.Errors["pyenv install --skip-existing 3.12.1"] = nil
	res := Restore(m, r, Options{Home: restoreHome})
	if !reflect.DeepEqual(res.MissingManagers, []string{"nvm"}) {
		t.Errorf("missing managers: %v", res.MissingManagers)
	}
	if !r.Called("pyenv install --skip-existing 3.12.1") || !r.Called("pyenv global 3.12.1") {
		t.Errorf("pyenv commands not run: %v", r.Calls)
	}

	// With nvm present the version goes through "$@", never into the script.
	_ = os.WriteFile(filepath.Join(restoreHome, ".nvm", "nvm.sh"), nil, 0644)
	_ = os.MkdirAll(filepath.Join(restoreHome, ".nvm"), 0755)
	_ = os.WriteFile(filepath.Join(restoreHome, ".nvm", "nvm.sh"), nil, 0644)
	r2 := execx.NewFake()
	res = Restore(Manifest{Managers: []Manager{{Name: "nvm", Versions: []string{"v20.11.0", "$(rm -rf ~)"}, Default: "v20.11.0"}}}, r2, Options{Home: restoreHome})
	if len(r2.Calls) != 2 || !strings.HasSuffix(r2.Calls[0], "nvm install v20.11.0") || !strings.HasSuffix(r2.Calls[1], "nvm alias default v20.11.0") {
		t.Errorf("nvm calls: %v", r2.Calls)
	}
	if len(res.Installed) != 1 {
		t.Errorf("installed: %v", res.Installed)
	}

	// Failures are reported, not fatal; dry-run plans without running.
	r3 := execx.NewFake("pyenv")
	r3.Errors["pyenv install --skip-existing 3.12.1"] = errors.New("boom")
	res = Restore(m, r3, Options{Home: restoreHome})
	if len(res.Failed) != 1 {
		t.Errorf("failed: %v", res.Failed)
	}
	r4 := execx.NewFake("pyenv")
	res = Restore(m, r4, Options{Home: restoreHome, DryRun: true})
	if len(r4.Calls) != 0 || len(res.Planned) == 0 {
		t.Errorf("dry run ran commands %v / planned %v", r4.Calls, res.Planned)
	}
}

func TestRestoreToolchains(t *testing.T) {
	extract := t.TempDir()
	home := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(extract, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0755)
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write(RustupManifest, "stable-aarch64-apple-darwin (default)\n")
	write(UVManifest, "ruff v0.4.1\n- ruff\n")
	write(OllamaManifest, "NAME ID SIZE MODIFIED\nllama3:latest abc 4.7 GB now\n")
	write(CrontabManifest, "0 * * * * echo hi\n")
	write(HostsManifest, "127.0.0.1 localhost\n10.0.0.5 nas.local\n")
	hosts := filepath.Join(t.TempDir(), "hosts")
	_ = os.WriteFile(hosts, []byte("127.0.0.1 localhost\n"), 0644)

	f := execx.NewFake("rustup", "uv")
	f.Errors["crontab -l"] = errors.New("exit 1")
	f.Outputs["crontab -l"] = "crontab: no crontab for dev\n"
	res := RestoreToolchains(f, ToolchainOptions{ExtractDir: extract, Home: home, HostsPath: hosts})

	for _, want := range []string{
		"rustup toolchain install stable-aarch64-apple-darwin",
		"rustup default stable-aarch64-apple-darwin",
		"uv tool install ruff",
		"crontab " + filepath.Join(extract, CrontabManifest),
	} {
		if !f.Called(want) {
			t.Errorf("expected %q, calls: %v", want, f.Calls)
		}
	}
	if len(f.CallsWithPrefix("ollama")) != 0 {
		t.Error("ollama models must never be pulled automatically")
	}
	joined := strings.Join(res.Notes, "\n")
	for _, want := range []string{"ollama pull llama3:latest", "+ 10.0.0.5 nas.local", "sudo cp"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes missing %q:\n%s", want, joined)
		}
	}
	if b, _ := os.ReadFile(hosts); string(b) != "127.0.0.1 localhost\n" {
		t.Error("/etc/hosts must not be modified")
	}

	// Existing crontab is left alone.
	f2 := execx.NewFake()
	f2.Outputs["crontab -l"] = "5 * * * * other\n"
	res = RestoreToolchains(f2, ToolchainOptions{ExtractDir: extract, Home: home, HostsPath: hosts})
	if len(f2.CallsWithPrefix("crontab "+extract)) != 0 || res.CrontabDone {
		t.Errorf("existing crontab overwritten: %v", f2.Calls)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), "rustup not installed") {
		t.Errorf("missing rustup note: %v", res.Notes)
	}
}
