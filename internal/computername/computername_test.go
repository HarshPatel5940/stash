package computername

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/harshpatel5940/stash/internal/execx"
)

func TestCaptureSaveRestore(t *testing.T) {
	f := execx.NewFake()
	f.Outputs["scutil --get ComputerName"] = "Harsh's MacBook Pro\n"
	f.Outputs["scutil --get LocalHostName"] = "Harshs-MacBook-Pro\n"
	f.Errors["scutil --get HostName"] = errors.New("HostName: not set")
	st := Capture(f)
	if len(st) != 2 || st["ComputerName"] != "Harsh's MacBook Pro" {
		t.Fatalf("capture: %v", st)
	}
	p := filepath.Join(t.TempDir(), "cn.json")
	if err := Save(p, st); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(p)
	if err != nil || loaded["LocalHostName"] != "Harshs-MacBook-Pro" {
		t.Fatalf("load: %v %v", loaded, err)
	}

	// Fresh Mac with a default name: only differing names are set, one sudo warm-up.
	r := execx.NewFake()
	r.Outputs["scutil --get ComputerName"] = "MacBook Pro\n"
	r.Outputs["scutil --get LocalHostName"] = "Harshs-MacBook-Pro\n"
	warmed := 0
	res := Restore(r, loaded, false, func() func() { warmed++; return func() {} })
	if warmed != 1 || len(res.Changed) != 1 {
		t.Fatalf("warmed=%d res=%+v", warmed, res)
	}
	if !r.Called("sudo scutil --set ComputerName Harsh's MacBook Pro") {
		t.Errorf("calls: %v", r.Calls)
	}
	if len(r.CallsWithPrefix("sudo scutil --set LocalHostName")) != 0 {
		t.Error("unchanged name must not be set")
	}

	// Same machine name: nothing to do, no sudo.
	same := execx.NewFake()
	same.Outputs["scutil --get ComputerName"] = "Harsh's MacBook Pro"
	same.Outputs["scutil --get LocalHostName"] = "Harshs-MacBook-Pro"
	res = Restore(same, loaded, false, func() func() { t.Fatal("sudo warmed for no change"); return func() {} })
	if !res.Same || len(same.CallsWithPrefix("sudo")) != 0 {
		t.Fatalf("expected no-op: %+v %v", res, same.Calls)
	}

	// Dry run plans only.
	dry := execx.NewFake()
	res = Restore(dry, loaded, true, nil)
	if len(res.Planned) != 2 || len(dry.CallsWithPrefix("sudo")) != 0 {
		t.Fatalf("dry run: %+v %v", res, dry.Calls)
	}

	// Values that look like flags are ignored.
	bad := execx.NewFake()
	res = Restore(bad, State{"ComputerName": "--evil"}, false, nil)
	if !res.Same || len(bad.CallsWithPrefix("sudo")) != 0 {
		t.Fatalf("flag-like name accepted: %+v", res)
	}
}
