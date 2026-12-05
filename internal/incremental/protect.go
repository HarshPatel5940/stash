package incremental

import "strings"

// BackupStem strips the archive extension from a backup file name:
// backup-2026-01-02-150405.tar.gz.age -> backup-2026-01-02-150405.
func BackupStem(name string) string {
	name = strings.TrimSuffix(name, ".age")
	return strings.TrimSuffix(name, ".tar.gz")
}

// LoadBaseIndex maps backup name to its base backup name for every
// incremental backup in the local registry. It is a variable so tests can
// avoid reading the real ~/.stash-registry.json.
var LoadBaseIndex = func() map[string]string {
	reg, err := LoadRegistry()
	if err != nil || reg == nil {
		return nil
	}
	bases := make(map[string]string, len(reg.Backups))
	for name, e := range reg.Backups {
		if e != nil && e.BaseBackup != "" {
			bases[name] = e.BaseBackup
		}
	}
	return bases
}

// ProtectedBases returns the stems of every backup that one of the kept
// backups (file names or stems) depends on, following base chains
// transitively. Deleting any of them would make a kept incremental
// unrestorable.
func ProtectedBases(kept []string, bases map[string]string) map[string]bool {
	protected := map[string]bool{}
	if len(bases) == 0 {
		return protected
	}
	for _, n := range kept {
		seen := map[string]bool{}
		for base := bases[BackupStem(n)]; base != "" && !seen[base]; base = bases[base] {
			seen[base] = true
			protected[BackupStem(base)] = true
		}
	}
	return protected
}

// FilterProtected removes from planned (file names) every backup that a kept
// backup depends on, and returns the names that are safe to delete.
func FilterProtected(planned, kept []string) []string {
	if len(planned) == 0 {
		return nil
	}
	protected := ProtectedBases(kept, LoadBaseIndex())
	var out []string
	for _, n := range planned {
		if !protected[BackupStem(n)] {
			out = append(out, n)
		}
	}
	return out
}
