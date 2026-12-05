package security

import "testing"

func TestRestoreGuardResolve(t *testing.T) {
	g := NewRestoreGuard("/Users/dev", "/Volumes/Work/projects", "", "relative", "/")

	ok := map[string]string{
		"~/.zshrc":                        "/Users/dev/.zshrc",
		"/Users/dev/projects/app/.env":    "/Users/dev/projects/app/.env",
		"~/Library/Application Support/x": "/Users/dev/Library/Application Support/x",
		"/Volumes/Work/projects/api/.env": "/Volumes/Work/projects/api/.env",
	}
	for in, want := range ok {
		got, err := g.Resolve(in)
		if err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v; want %q", in, got, err, want)
		}
	}

	bad := []string{
		"",
		"~",
		"/Users/dev",
		"~/../other/.zshrc",
		"/Users/dev/../root/.ssh/authorized_keys",
		"/etc/hosts",
		"/Users/devil/.zshrc",
		"Desktop wallpaper",
		"com.apple.dock (portable)",
		"relative/file",
		"/Volumes/Work/other/.env",
	}
	for _, in := range bad {
		if got, err := g.Resolve(in); err == nil {
			t.Errorf("Resolve(%q) = %q, want error", in, got)
		}
	}
}
