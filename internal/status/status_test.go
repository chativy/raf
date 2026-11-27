package status

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAndReconcile(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Write(jobDir, Running, "agent active"); err != nil {
		t.Fatal(err)
	}
	if err := Reconcile(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "by-status", "running", "job-1")); err != nil {
		t.Fatal(err)
	}

	if err := Write(jobDir, Waiting, "inquiry"); err != nil {
		t.Fatal(err)
	}
	if err := Reconcile(root); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root, "by-status", "running", "job-1")); !os.IsNotExist(err) {
		t.Fatalf("stale running alias remains: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "by-status", "waiting", "job-1")); err != nil {
		t.Fatal(err)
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
