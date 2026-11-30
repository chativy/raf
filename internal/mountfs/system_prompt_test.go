package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/identity"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestMountSystemPromptPersistsAndRequiresAdminWrite(t *testing.T) {
	root := t.TempDir()
	if err := ensureMountSystemPrompt(root); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	node := &systemPromptNode{path: mountSystemPromptPath(root), control: control}
	adminContext := fuse.NewContext(context.Background(), fuse.Caller{Owner: fuse.Owner{Uid: 501}})
	handle, _, errno := node.Open(adminContext, uint32(os.O_WRONLY|os.O_TRUNC))
	if errno != 0 {
		t.Fatal(errno)
	}
	file, ok := handle.(*fs.LoopbackFile)
	if !ok {
		t.Fatalf("unexpected file handle %T", handle)
	}
	text := "Mount instruction.\n"
	if written, errno := file.Write(adminContext, []byte(text), 0); errno != 0 || written != uint32(len(text)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	if errno := file.Release(adminContext); errno != 0 {
		t.Fatal(errno)
	}
	if data, err := os.ReadFile(mountSystemPromptPath(root)); err != nil || string(data) != text {
		t.Fatalf("persisted prompt = %q, %v", data, err)
	}

	userContext := fuse.NewContext(context.Background(), fuse.Caller{Owner: fuse.Owner{Uid: 502}})
	if _, _, errno := node.Open(userContext, uint32(os.O_WRONLY)); errno != accessDenied() {
		t.Fatalf("non-admin write errno = %v", errno)
	}
}

func TestRootExposesMountSystemPrompt(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	if err := os.MkdirAll(agentsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureMountSystemPrompt(root); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	loopback, err := fs.NewLoopbackRoot(agentsRoot)
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, loopback, control), &fs.Options{})
	var entry fuse.EntryOut
	if errno := fileSystem.Lookup(
		context.Background(),
		&fuse.InHeader{NodeId: 1},
		mountSystemPromptFileName,
		&entry,
	); errno != 0 {
		t.Fatal(errno)
	}
}
