package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureSessionDirectoryMakesAncestorsTraversable(t *testing.T) {
	root := t.TempDir()
	sessions := filepath.Join(root, "sessions")
	if err := os.Mkdir(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	target, err := ensureSessionDirectory(sessions, filepath.Join("parent", "agents", "child"))
	if err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{
		filepath.Join(sessions, "parent"),
		filepath.Join(sessions, "parent", "agents"),
	} {
		info, err := os.Stat(directory)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o711 {
			t.Fatalf("%s mode = %#o, want 0711", directory, info.Mode().Perm())
		}
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("target mode = %#o, want 0700", info.Mode().Perm())
	}
}
