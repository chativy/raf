package status

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureJobsRootDoesNotCreateStatusPlaceholders(t *testing.T) {
	root := t.TempDir()
	if err := EnsureJobsRoot(root); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(root, "jobs")); err != nil || !info.IsDir() {
		t.Fatalf("jobs root: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(root, "by-status")); !os.IsNotExist(err) {
		t.Fatalf("by-status placeholder exists: %v", err)
	}
}

func TestWriteAndReadStatus(t *testing.T) {
	jobDir := t.TempDir()
	if err := Write(jobDir, Running, "agent active"); err != nil {
		t.Fatal(err)
	}
	record, err := Read(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != Running || record.Reason != "agent active" {
		t.Fatalf("record = %+v", record)
	}
	if err := Write(jobDir, Waiting, "inquiry"); err != nil {
		t.Fatal(err)
	}
	record, err = Read(jobDir)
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
