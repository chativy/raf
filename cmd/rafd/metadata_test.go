package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveDaemonMetadataOnlyWhenOwned(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".raf", "daemon.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"pid\":123}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeDaemonMetadataIfOwned(root, 124)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("metadata removed for another pid: %v", err)
	}
	removeDaemonMetadataIfOwned(root, 123)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("metadata remains: %v", err)
	}
}
