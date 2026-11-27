package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/chativy/raf/internal/identity"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type overlayTestRoot struct {
	fs.Inode
	work fs.InodeEmbedder
}

func (r *overlayTestRoot) OnAdd(ctx context.Context) {
	inode := r.NewPersistentInode(ctx, r.work, fs.StableAttr{Mode: syscall.S_IFDIR})
	r.AddChild("work", inode, true)
}

func newOverlayTestFileSystem(t *testing.T, files map[string]string) (string, string, fuse.RawFileSystem, uint64) {
	t.Helper()
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	lower := filepath.Join(root, "lower")
	for _, directory := range []string{agentDir, lower} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(agentDir, ".template"), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(lower, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	fileSystem := fs.NewNodeFS(&overlayTestRoot{
		work: newOverlayNode(agentDir, "agent-1", control),
	}, &fs.Options{})
	var workEntry fuse.EntryOut
	if errno := fileSystem.Lookup(context.Background(), &fuse.InHeader{NodeId: 1}, "work", &workEntry); errno != 0 {
		t.Fatal(errno)
	}
	return agentDir, lower, fileSystem, workEntry.NodeId
}

func TestOverlayLookupKeepsStableIdentityAndUnlinks(t *testing.T) {
	fileName := "remove-me.txt"
	agentDir, lower, fileSystem, workNodeID := newOverlayTestFileSystem(t, map[string]string{
		fileName: "lower",
	})
	ctx := context.Background()

	var first fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: workNodeID}, fileName, &first); errno != 0 {
		t.Fatal(errno)
	}
	var second fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: workNodeID}, fileName, &second); errno != 0 {
		t.Fatal(errno)
	}
	if first.NodeId != second.NodeId {
		t.Fatalf("repeated lookup allocated different nodes: %d != %d", first.NodeId, second.NodeId)
	}

	if errno := fileSystem.Unlink(ctx, &fuse.InHeader{NodeId: workNodeID}, fileName); errno != 0 {
		t.Fatal(errno)
	}
	if _, err := os.Stat(filepath.Join(lower, fileName)); err != nil {
		t.Fatalf("lower file was modified: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, "upper", ".wh."+fileName)); err != nil {
		t.Fatalf("whiteout was not created: %v", err)
	}
}

func TestOverlayRenameKeepsNodeOnDestination(t *testing.T) {
	agentDir, _, fileSystem, workNodeID := newOverlayTestFileSystem(t, map[string]string{
		"source.txt": "source",
	})
	ctx := context.Background()
	var source fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: workNodeID}, "source.txt", &source); errno != 0 {
		t.Fatal(errno)
	}
	rename := fuse.RenameIn{
		InHeader: fuse.InHeader{NodeId: workNodeID},
		Newdir:   workNodeID,
	}
	if errno := fileSystem.Rename(ctx, &rename, "source.txt", "backup.txt"); errno != 0 {
		t.Fatal(errno)
	}
	var attributes fuse.AttrOut
	getAttr := fuse.GetAttrIn{InHeader: fuse.InHeader{NodeId: source.NodeId}}
	if errno := fileSystem.GetAttr(ctx, &getAttr, &attributes); errno != 0 {
		t.Fatal(errno)
	}
	if attributes.Mode&syscall.S_IFMT != syscall.S_IFREG {
		t.Fatalf("renamed node mode = %#o", attributes.Mode)
	}
	data, err := os.ReadFile(filepath.Join(agentDir, "upper", "backup.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "source" {
		t.Fatalf("backup contains %q", data)
	}
}
