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

func TestOverlayAccessHonorsWriteAndExecuteModes(t *testing.T) {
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
	modeZeroPath := filepath.Join(agentDir, agent.UpperDirName, "mode-zero.txt")
	if err := os.MkdirAll(filepath.Dir(modeZeroPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modeZeroPath, []byte("mode zero"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(modeZeroPath, 0); err != nil {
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

	modeZeroNode := &overlayNode{
		relative:  "mode-zero.txt",
		agentDir:  agentDir,
		agentPath: "agent-1",
		control:   control,
	}
	// FSKit probes ACCESS(R_OK) before stat, so read permission is enforced by Open.
	if errno := modeZeroNode.Access(agentContext, accessRead); errno != 0 {
		t.Fatalf("stat preflight access = %v", errno)
	}
	if errno := modeZeroNode.Access(agentContext, accessWrite); errno != syscall.EACCES {
		t.Fatalf("mode-zero write access = %v, want EACCES", errno)
	}
	input := &fuse.SetAttrIn{
		SetAttrInCommon: fuse.SetAttrInCommon{
			Valid: fuse.FATTR_MODE,
			Mode:  0o644,
		},
	}
	var output fuse.AttrOut
	if errno := modeZeroNode.Setattr(agentContext, nil, input, &output); errno != 0 {
		t.Fatalf("chmod mode-zero file = %v", errno)
	}
	if output.Mode&0o777 != 0o644 {
		t.Fatalf("chmod result mode = %#o, want 0644", output.Mode&0o777)
	}
}
