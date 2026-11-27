package status

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureAgentsRootDoesNotCreateStatusPlaceholders(t *testing.T) {
	root := t.TempDir()
	if err := EnsureAgentsRoot(root); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "agents")); err != nil || !info.IsDir() {
		t.Fatalf("agents root: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(root, "by-status")); !os.IsNotExist(err) {
		t.Fatalf("by-status placeholder exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".raf")); err != nil {
		t.Fatal(err)
	}
}

func TestEnsureAgentsRootMigratesLegacyAgentDirectories(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "jobs", "parent", "jobs", "child")
	session := filepath.Join(root, ".raf", "sessions", "parent", "jobs", "child")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(session, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgentsRoot(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "agents", "parent", "agents", "child")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".raf", "sessions", "parent", "agents", "child")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "jobs")); !os.IsNotExist(err) {
		t.Fatalf("legacy root remains: %v", err)
	}
}

func TestEnsureAgentsRootMigratesLegacyRuntimeDirectory(t *testing.T) {
	root := t.TempDir()
	legacy := filepath.Join(root, ".reactivefuse", "sessions", "agent-1")
	if err := os.MkdirAll(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgentsRoot(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".raf", "sessions", "agent-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".reactivefuse")); !os.IsNotExist(err) {
		t.Fatalf("legacy runtime directory remains: %v", err)
	}
}

func TestEnsureAgentsRootSkipsInaccessibleSessionDirectories(t *testing.T) {
	root := t.TempDir()
	inaccessible := filepath.Join(root, ".raf", "sessions", "private")
	if err := os.MkdirAll(inaccessible, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(inaccessible, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(inaccessible, 0o700)
	if err := EnsureAgentsRoot(root); err != nil {
		t.Fatal(err)
	}
}

func TestWriteAndReadStatus(t *testing.T) {
	agentDir := t.TempDir()
	if err := Write(agentDir, Running, "agent active"); err != nil {
		t.Fatal(err)
	}
	record, err := Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != Running || record.Reason != "agent active" {
		t.Fatalf("record = %+v", record)
	}
	if err := Write(agentDir, Waiting, "inquiry"); err != nil {
		t.Fatal(err)
	}
	record, err = Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != Waiting || record.Reason != "inquiry" {
		t.Fatalf("record = %+v", record)
	}
}

func TestWriteWithIdentity(t *testing.T) {
	root := t.TempDir()
	if err := WriteWithIdentity(root, Queued, "prompt committed", 45000, 45000, 501); err != nil {
		t.Fatal(err)
	}
	record, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if record.OwnerUID != 45000 || record.OwnerGID != 45000 || record.CreatorUID != 501 {
		t.Fatalf("got %+v", record)
	}
	if err := Write(root, Running, "agent active"); err != nil {
		t.Fatal(err)
	}
	record, err = Read(root)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != Running || record.OwnerUID != 45000 || record.CreatorUID != 501 {
		t.Fatalf("identity was lost: %+v", record)
	}
}
