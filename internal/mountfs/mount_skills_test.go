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

func TestRootExposesMountSkills(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	if err := os.MkdirAll(agentsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureMountSkills(root); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	agents, err := fs.NewLoopbackRoot(agentsRoot)
	if err != nil {
		t.Fatal(err)
	}
	skills, err := fs.NewLoopbackRoot(mountSkillsPath(root))
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, agents, control, skills), &fs.Options{})
	var entry fuse.EntryOut
	if errno := fileSystem.Lookup(
		context.Background(),
		&fuse.InHeader{NodeId: 1},
		mountSkillsDirName,
		&entry,
	); errno != 0 {
		t.Fatal(errno)
	}
}

func TestMountSkillsRejectNonAdminWrites(t *testing.T) {
	root := t.TempDir()
	if err := ensureMountSkills(root); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	skills, err := fs.NewLoopbackRoot(mountSkillsPath(root))
	if err != nil {
		t.Fatal(err)
	}
	node := &mountSkillsNode{
		LoopbackNode: skills.(*fs.LoopbackNode),
		control:      &controller{identities: identities, adminUID: 501},
	}
	userContext := fuse.NewContext(context.Background(), fuse.Caller{Owner: fuse.Owner{Uid: 502}})
	if errno := node.Access(userContext, accessWrite); errno != accessDenied() {
		t.Fatalf("non-admin write errno = %v", errno)
	}
	adminContext := fuse.NewContext(context.Background(), fuse.Caller{Owner: fuse.Owner{Uid: 501}})
	if errno := node.Access(adminContext, accessWrite); errno != 0 {
		t.Fatalf("admin write errno = %v", errno)
	}
}
