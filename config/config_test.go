package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRefresh(t *testing.T) {
	home := t.TempDir()
	f := &files[0]
	path := filepath.Join(home, f.path)
	os.MkdirAll(filepath.Dir(path), 0o755)
	old := f.old
	defer func() { f.old = old }()
	f.old = append(f.old, "2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae") // "foo"

	os.WriteFile(path, []byte("foo"), 0o644)
	if edited, err := Refresh(home); err != nil || len(edited) != 0 {
		t.Fatal(edited, err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(f.now) {
		t.Fatal("the shipped file wasn't replaced")
	}
	os.WriteFile(path, []byte("mine"), 0o644)
	if edited, err := Refresh(home); err != nil || len(edited) != 1 {
		t.Fatal(edited, err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Fatal("a hand edit was replaced")
	}
	if _, err := os.Stat(filepath.Join(home, files[1].path)); err == nil {
		t.Fatal("made a file that wasn't installed")
	}
}
