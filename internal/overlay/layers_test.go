package overlay

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestOverlayMergesAndCopiesUpOnWrite(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	if err := os.WriteFile(filepath.Join(lower, "shared.txt"), []byte("lower"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "lower-only.txt"), []byte("lower only"), 0o644); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}

	entries, err := layers.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %+v", entries)
	}

	file, err := layers.Open("shared.txt", os.O_WRONLY|os.O_APPEND)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(" + upper"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	lowerData, err := os.ReadFile(filepath.Join(lower, "shared.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(lowerData) != "lower" {
		t.Fatalf("lower changed to %q", lowerData)
	}
	upperData, err := os.ReadFile(filepath.Join(upper, "shared.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(upperData) != "lower + upper" {
		t.Fatalf("upper contains %q", upperData)
	}
}

func TestOverlayWhiteoutHidesLowerEntry(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	if err := os.WriteFile(filepath.Join(lower, "delete-me.txt"), []byte("lower"), 0o644); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	if err := layers.RemoveFile("delete-me.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := layers.Stat("delete-me.txt"); err == nil {
		t.Fatal("deleted lower entry is still visible")
	}
	if _, err := os.Stat(filepath.Join(lower, "delete-me.txt")); err != nil {
		t.Fatalf("lower entry changed: %v", err)
	}
}

func TestOverlayCreateStaysInUpper(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	file, err := layers.Create(".", "new.txt", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("agent output"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(lower, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("lower was modified: %v", err)
	}
}

func TestOverlayRemoveUpperOnlyFileSucceeds(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	if err := os.WriteFile(filepath.Join(upper, "new.txt"), []byte("upper"), 0o644); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	if err := layers.RemoveFile("new.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(upper, "new.txt")); !os.IsNotExist(err) {
		t.Fatalf("upper entry remains: %v", err)
	}
}

func TestOverlayRenameReplacesLowerDestination(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	if err := os.WriteFile(filepath.Join(lower, "source.txt"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "destination.txt"), []byte("destination"), 0o644); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	if err := layers.Rename("source.txt", ".", "destination.txt", 0); err != nil {
		t.Fatal(err)
	}
	file, err := layers.Open("destination.txt", os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	data := make([]byte, 32)
	count, err := file.Read(data)
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(data[:count]) != "source" {
		t.Fatalf("destination contains %q", data[:count])
	}
	if _, err := layers.Stat("source.txt"); !os.IsNotExist(err) {
		t.Fatalf("source remains visible: %v", err)
	}
}

func TestOverlayRejectsIndirectSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	lower := filepath.Join(root, "lower")
	upper := filepath.Join(root, "upper")
	outside := filepath.Join(root, "outside")
	nested := filepath.Join(lower, "nested")
	for _, directory := range []string{nested, upper, outside} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(nested, "bridge")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("nested", "bridge"), filepath.Join(lower, "escape")); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := layers.Stat("escape"); err == nil {
		t.Fatal("indirect symlink escape was accepted")
	}
}

func TestOverlayExcludesRuntimePaths(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	for _, name := range []string{"state", "mount", "src"} {
		if err := os.Mkdir(filepath.Join(lower, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	layers.Excluded = []string{"state", "mount"}
	if _, err := layers.Stat("state"); !os.IsNotExist(err) {
		t.Fatalf("state should be hidden: %v", err)
	}
	entries, err := layers.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "src" {
		t.Fatalf("entries = %+v", entries)
	}
	if err := layers.Mkdir(".", "state", 0o755); err != syscall.EPERM {
		t.Fatalf("mkdir excluded path = %v", err)
	}
}

func TestOverlayRenameExclusiveRejectsExistingDestination(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	for name, content := range map[string]string{"source": "source", "destination": "destination"} {
		if err := os.WriteFile(filepath.Join(lower, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	if err := layers.Rename("source", ".", "destination", unix.RENAME_EXCL); !os.IsExist(err) {
		t.Fatalf("rename exclusive = %v", err)
	}
}

func TestOverlayRenameSwap(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	if err := os.WriteFile(filepath.Join(lower, "source"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "destination"), []byte("destination"), 0o644); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	if err := layers.Rename("source", ".", "destination", unix.RENAME_SWAP); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(upper, "source")); err != nil || string(data) != "destination" {
		t.Fatalf("source = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(upper, "destination")); err != nil || string(data) != "source" {
		t.Fatalf("destination = %q, %v", data, err)
	}
}

func TestConcurrentCopyUpIsIdempotent(t *testing.T) {
	lower := t.TempDir()
	upper := t.TempDir()
	if err := os.Mkdir(filepath.Join(lower, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "nested", "shared.txt"), []byte("lower"), 0o644); err != nil {
		t.Fatal(err)
	}
	layers, err := New(lower, upper)
	if err != nil {
		t.Fatal(err)
	}
	const copies = 64
	errs := make(chan error, copies)
	var group sync.WaitGroup
	for index := 0; index < copies; index++ {
		group.Add(1)
		go func(truncate bool) {
			defer group.Done()
			errs <- layers.CopyUp("nested/shared.txt", truncate)
		}(index%2 == 0)
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(filepath.Join(lower, "nested", "shared.txt")); err != nil || string(data) != "lower" {
		t.Fatalf("lower = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(upper, "nested", "shared.txt")); err != nil {
		t.Fatal(err)
	}
}
