package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/identity"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestAgentCrontabSupportsAtomicReplacement(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	if err := os.MkdirAll(filepath.Join(agentDir, agent.SubagentsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	if err := control.ensurePhysicalControls("agent-1"); err != nil {
		t.Fatal(err)
	}
	loopback, err := fs.NewLoopbackRoot(agentsRoot)
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, loopback, control), &fs.Options{})
	ctx := context.Background()
	var agentsEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: 1}, agent.SubagentsDirName, &agentsEntry); errno != 0 {
		t.Fatal(errno)
	}
	var agentEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentsEntry.NodeId}, "agent-1", &agentEntry); errno != 0 {
		t.Fatal(errno)
	}

	text := "*/5 * * * * echo updated\n"
	var createOut fuse.CreateOut
	if errno := fileSystem.Create(ctx, &fuse.CreateIn{
		InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
		Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
		Mode:     0o600,
	}, "crontab.123.tmp", &createOut); errno != 0 {
		t.Fatal(errno)
	}
	if written, errno := fileSystem.Write(ctx, &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	}, []byte(text)); errno != 0 || written != uint32(len(text)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	})
	if errno := fileSystem.Rename(ctx, &fuse.RenameIn{
		InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
		Newdir:   agentEntry.NodeId,
	}, "crontab.123.tmp", agent.CronFileName); errno != 0 {
		t.Fatal(errno)
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, agent.CronFileName)); err != nil || string(data) != text {
		t.Fatalf("crontab = %q, %v", data, err)
	}
}
