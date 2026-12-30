package cloud

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFolderProviderRoundTripPruneAndMachines(t *testing.T) {
	root := t.TempDir()
	srcDir := t.TempDir()

	p, err := NewProvider(Config{
		Provider: "folder",
		Preset:   "icloud",
		Bucket:   root,
		Prefix:   "work-macbook",
	})
	if err != nil {
		t.Fatalf("NewProvider folder failed: %v", err)
	}
	if p.GetName() != "iCloud Drive" {
		t.Fatalf("GetName = %q, want iCloud Drive", p.GetName())
	}
	if err := p.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection failed: %v", err)
	}

	// Upload 3 backups + escrow
	for i, name := range []string{"b1.tar.gz.age", "b2.tar.gz.age", "b3.tar.gz.age"} {
		f := filepath.Join(srcDir, name)
		_ = os.WriteFile(f, []byte("payload-"+name), 0600)
		if err := p.Upload(f, name); err != nil {
			t.Fatalf("Upload %s: %v", name, err)
		}
		// Ensure distinct mod times for prune ordering
		mt := time.Now().Add(time.Duration(i) * time.Minute)
		_ = os.Chtimes(filepath.Join(root, "work-macbook", name), mt, mt)
	}
	escrowSrc := filepath.Join(srcDir, "stash-key.age")
	_ = os.WriteFile(escrowSrc, []byte("escrow"), 0600)
	if err := p.Upload(escrowSrc, "stash-key.age"); err != nil {
		t.Fatalf("Upload escrow: %v", err)
	}

	// Prune to keep 2 — must delete b1 and preserve stash-key.age
	deleted, err := p.Prune(2)
	if err != nil || len(deleted) != 1 || deleted[0] != "b1.tar.gz.age" {
		t.Fatalf("Prune got deleted=%v err=%v", deleted, err)
	}
	if ok, _ := p.Exists("stash-key.age"); !ok {
		t.Fatal("Prune must never delete stash-key.age")
	}

	// Create a second machine folder and verify ListMachines discovers both
	_ = os.MkdirAll(filepath.Join(root, "personal-mac-mini"), 0755)
	ml, ok := p.(MachineLister)
	if !ok {
		t.Fatal("FolderProvider must implement MachineLister")
	}
	machines, err := ml.ListMachines(context.Background())
	if err != nil || len(machines) != 2 {
		t.Fatalf("ListMachines got %v err=%v", machines, err)
	}

	// Download works
	dl := filepath.Join(srcDir, "downloaded.tar.gz.age")
	if err := p.Download("b3.tar.gz.age", dl); err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	got, _ := os.ReadFile(dl)
	if string(got) != "payload-b3.tar.gz.age" {
		t.Fatalf("downloaded content = %q", string(got))
	}
}
