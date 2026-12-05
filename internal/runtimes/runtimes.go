// Package runtimes records which language runtime versions a version manager
// (nvm, fnm, pyenv, rbenv, volta, plus mise/asdf configs) had installed, and
// reinstalls them on restore. Only version lists are stored; the runtimes
// themselves are rebuilt by the managers.
package runtimes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/harshpatel5940/stash/internal/execx"
)

// ManifestRelPath is where the manifest lives inside a backup.
const ManifestRelPath = "dev-configs/runtimes/runtimes.json"

// Manager is one version manager and its installed versions.
type Manager struct {
	Name     string   `json:"name"`
	Versions []string `json:"versions"`
	Default  string   `json:"default,omitempty"`
}

// Manifest is the backed-up runtime state.
type Manifest struct {
	Managers []Manager `json:"managers"`
}

const queryTimeout = 10 * time.Second

// Collect detects version managers under home using r.
func Collect(home string, r execx.Runner) Manifest {
	var m Manifest
	add := func(mg Manager) {
		if len(mg.Versions) > 0 {
			sort.Strings(mg.Versions)
			m.Managers = append(m.Managers, mg)
		}
	}

	// nvm is a shell function; read its install tree directly.
	if entries, err := os.ReadDir(filepath.Join(home, ".nvm", "versions", "node")); err == nil {
		mg := Manager{Name: "nvm"}
		for _, e := range entries {
			if e.IsDir() && validVersion(e.Name()) {
				mg.Versions = append(mg.Versions, e.Name())
			}
		}
		if b, err := os.ReadFile(filepath.Join(home, ".nvm", "alias", "default")); err == nil {
			if d := strings.TrimSpace(string(b)); validVersion(d) {
				mg.Default = d
			}
		}
		add(mg)
	}
	if r.Has("fnm") {
		out, _ := r.Output(queryTimeout, "fnm", "list")
		v, d := ParseFnmList(out)
		add(Manager{Name: "fnm", Versions: v, Default: d})
	}
	if r.Has("pyenv") {
		out, _ := r.Output(queryTimeout, "pyenv", "versions", "--bare")
		g, _ := r.Output(queryTimeout, "pyenv", "global")
		add(Manager{Name: "pyenv", Versions: ParseBareVersions(out), Default: firstVersion(g)})
	}
	if r.Has("rbenv") {
		out, _ := r.Output(queryTimeout, "rbenv", "versions", "--bare")
		g, _ := r.Output(queryTimeout, "rbenv", "global")
		add(Manager{Name: "rbenv", Versions: ParseBareVersions(out), Default: firstVersion(g)})
	}
	if r.Has("volta") {
		out, _ := r.Output(queryTimeout, "volta", "list", "--format", "plain")
		v, d := ParseVoltaList(out)
		add(Manager{Name: "volta", Versions: v, Default: d})
	}
	// mise / asdf: their config files (~/.tool-versions, mise config.toml)
	// are captured as dev-configs; record presence so restore runs install.
	if r.Has("mise") {
		m.Managers = append(m.Managers, Manager{Name: "mise", Versions: []string{"(from config)"}})
	}
	if r.Has("asdf") {
		m.Managers = append(m.Managers, Manager{Name: "asdf", Versions: []string{"(from ~/.tool-versions)"}})
	}
	return m
}

// Save writes m as JSON.
func Save(path string, m Manifest) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0644)
}

// Load reads a manifest.
func Load(path string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(path)
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return m, err
}

var versionRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+@/:*-]*$`)

// validVersion guards against values that a shell or the tool would parse
// as options or code.
func validVersion(v string) bool {
	return v != "" && len(v) <= 64 && versionRe.MatchString(v)
}

func firstVersion(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if v := strings.TrimSpace(line); v != "" && v != "system" && validVersion(v) {
			return v
		}
	}
	return ""
}

// ParseBareVersions parses `pyenv versions --bare` / `rbenv versions --bare`.
func ParseBareVersions(out string) []string {
	var vs []string
	for _, line := range strings.Split(out, "\n") {
		v := strings.TrimSpace(line)
		if v == "" || v == "system" || strings.Contains(v, "/envs/") || !validVersion(v) {
			continue
		}
		vs = append(vs, v)
	}
	return vs
}

// ParseFnmList parses `fnm list` output, where each line looks like
// "* v18.17.0 default", "* v20.5.1" or "* system".
func ParseFnmList(out string) (versions []string, def string) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "v") || !validVersion(fields[0]) {
			continue
		}
		versions = append(versions, fields[0])
		for _, f := range fields[1:] {
			if strings.Trim(f, ",") == "default" {
				def = fields[0]
			}
		}
	}
	return versions, def
}

// ParseVoltaList parses `volta list --format plain` runtime lines, e.g.
//
//	runtime node@20.11.0 (default)
//	runtime node@18.19.0
//	package-manager yarn@1.22.19 (default)
func ParseVoltaList(out string) (versions []string, def string) {
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "runtime" || !strings.HasPrefix(fields[1], "node@") {
			continue
		}
		v := strings.TrimPrefix(fields[1], "node@")
		if !validVersion(v) {
			continue
		}
		versions = append(versions, v)
		if strings.Contains(line, "(default)") {
			def = v
		}
	}
	return versions, def
}

// Result summarises a restore.
type Result struct {
	Installed       []string // "pyenv 3.12.1"
	Failed          []string // "pyenv 3.9.0: <error>"
	MissingManagers []string // managers in the backup that are not installed
	Planned         []string // dry-run: commands that would run
}

// Options configures Restore.
type Options struct {
	Home       string
	DryRun     bool
	PerVersion time.Duration // cap for a single install (default 20m)
	Progress   func(string)  // progress line printer (optional)
}

// Restore reinstalls versions recorded in m with whichever managers exist.
// Node managers run first so a following npm-globals step has a Node.
func Restore(m Manifest, r execx.Runner, opt Options) Result {
	if opt.PerVersion <= 0 {
		opt.PerVersion = 20 * time.Minute
	}
	progress := opt.Progress
	if progress == nil {
		progress = func(string) {}
	}
	var res Result

	order := map[string]int{"nvm": 0, "fnm": 1, "volta": 2, "mise": 3, "asdf": 4, "pyenv": 5, "rbenv": 6}
	managers := append([]Manager(nil), m.Managers...)
	sort.SliceStable(managers, func(i, j int) bool { return order[managers[i].Name] < order[managers[j].Name] })

	for _, mg := range managers {
		installCmd, defaultCmd, ok := commandsFor(mg.Name, opt.Home, r)
		if !ok {
			res.MissingManagers = append(res.MissingManagers, mg.Name)
			continue
		}
		if mg.Name == "mise" || mg.Name == "asdf" {
			cmd := installCmd("")
			if opt.DryRun {
				res.Planned = append(res.Planned, strings.Join(cmd, " "))
				continue
			}
			progress(fmt.Sprintf("%s: installing tools from config...", mg.Name))
			if out, err := r.Output(opt.PerVersion*3, cmd[0], cmd[1:]...); err != nil {
				res.Failed = append(res.Failed, fmt.Sprintf("%s install: %v %s", mg.Name, err, lastLine(out)))
			} else {
				res.Installed = append(res.Installed, mg.Name+" tools")
			}
			continue
		}
		for _, v := range mg.Versions {
			if !validVersion(v) {
				continue
			}
			cmd := installCmd(v)
			if opt.DryRun {
				res.Planned = append(res.Planned, strings.Join(displayCmd(mg.Name, v, cmd), " "))
				continue
			}
			progress(fmt.Sprintf("%s: installing %s (can take several minutes)...", mg.Name, v))
			if out, err := r.Output(opt.PerVersion, cmd[0], cmd[1:]...); err != nil {
				res.Failed = append(res.Failed, fmt.Sprintf("%s %s: %v %s", mg.Name, v, err, lastLine(out)))
				continue
			}
			res.Installed = append(res.Installed, mg.Name+" "+v)
		}
		if mg.Default != "" && validVersion(mg.Default) && defaultCmd != nil {
			cmd := defaultCmd(mg.Default)
			if opt.DryRun {
				res.Planned = append(res.Planned, strings.Join(displayCmd(mg.Name, mg.Default, cmd), " "))
				continue
			}
			if out, err := r.Output(time.Minute, cmd[0], cmd[1:]...); err != nil {
				res.Failed = append(res.Failed, fmt.Sprintf("%s default %s: %v %s", mg.Name, mg.Default, err, lastLine(out)))
			}
		}
	}
	return res
}

// nvmScript runs nvm (a shell function) with its arguments passed as "$@", so
// the version string is never interpolated into shell code.
const nvmScript = `export NVM_DIR="$HOME/.nvm"; . "$NVM_DIR/nvm.sh" && nvm "$@"`

func commandsFor(name, home string, r execx.Runner) (install, setDefault func(string) []string, ok bool) {
	switch name {
	case "nvm":
		if _, err := os.Stat(filepath.Join(home, ".nvm", "nvm.sh")); err != nil {
			return nil, nil, false
		}
		return func(v string) []string { return []string{"bash", "-c", nvmScript, "nvm", "install", v} },
			func(v string) []string { return []string{"bash", "-c", nvmScript, "nvm", "alias", "default", v} }, true
	case "fnm":
		if !r.Has("fnm") {
			return nil, nil, false
		}
		return func(v string) []string { return []string{"fnm", "install", v} },
			func(v string) []string { return []string{"fnm", "default", v} }, true
	case "pyenv":
		if !r.Has("pyenv") {
			return nil, nil, false
		}
		return func(v string) []string { return []string{"pyenv", "install", "--skip-existing", v} },
			func(v string) []string { return []string{"pyenv", "global", v} }, true
	case "rbenv":
		if !r.Has("rbenv") {
			return nil, nil, false
		}
		return func(v string) []string { return []string{"rbenv", "install", "--skip-existing", v} },
			func(v string) []string { return []string{"rbenv", "global", v} }, true
	case "volta":
		if !r.Has("volta") {
			return nil, nil, false
		}
		// The last "volta install" wins as default, so re-install the default.
		return func(v string) []string { return []string{"volta", "fetch", "node@" + v} },
			func(v string) []string { return []string{"volta", "install", "node@" + v} }, true
	case "mise":
		if !r.Has("mise") {
			return nil, nil, false
		}
		return func(string) []string { return []string{"mise", "install", "--yes"} }, nil, true
	case "asdf":
		if !r.Has("asdf") {
			return nil, nil, false
		}
		return func(string) []string { return []string{"sh", "-c", `cd "$HOME" && asdf install`} }, nil, true
	}
	return nil, nil, false
}

func displayCmd(manager, version string, cmd []string) []string {
	if manager == "nvm" && len(cmd) > 4 {
		return cmd[3:]
	}
	return cmd
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
