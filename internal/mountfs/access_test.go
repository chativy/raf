package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/identity"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestOverlayAccessHonorsReadOnlyModes(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	lower := filepath.Join(root, "lower")
	for _, directory := range []string{
		filepath.Join(agentDir, agent.SubagentsDirName),
		lower,
		filepath.Join(lower, "read-only-dir"),
	} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(lower, "read-only.txt"), []byte("read"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(lower, "read-only-dir"), 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	record, err := identities.Ensure("agent-1", 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	agentContext := fuse.NewContext(
		context.Background(),
		fuse.Caller{Owner: fuse.Owner{Uid: record.UID, Gid: 20}},
	)
	fileNode := &overlayNode{
		relative:  "read-only.txt",
		agentDir:  agentDir,
		agentPath: "agent-1",
		control:   control,
	}
	if errno := fileNode.Access(agentContext, accessRead); errno != 0 {
		t.Fatalf("read access = %v", errno)
	}
	if errno := fileNode.Access(agentContext, accessWrite); errno != syscall.EACCES {
		t.Fatalf("write access = %v, want EACCES", errno)
	}
	directoryNode := &overlayNode{
		relative:  "read-only-dir",
		agentDir:  agentDir,
		agentPath: "agent-1",
		control:   control,
	}
	if errno := directoryNode.Access(agentContext, accessRead|accessExecute); errno != 0 {
		t.Fatalf("directory access = %v", errno)
	}
	if errno := directoryNode.Access(agentContext, accessWrite); errno != syscall.EACCES {
		t.Fatalf("directory write access = %v, want EACCES", errno)
	}
}
