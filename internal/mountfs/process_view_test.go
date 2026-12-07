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

func TestProcessViewExposesCommandAndStdout(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".raf"), 0o700); err != nil {
		t.Fatal(err)
	}
	processes := `{
  "records": [{
    "id": "job-123",
    "agentId": "agent-1",
    "command": "python worker.py --watch",
    "cwd": "/work",
    "desired": "running",
    "status": "running",
    "pids": [4321],
    "startedAt": "2026-12-08T00:00:00Z",
    "notified": false,
    "lastOutput": "started\nready\n"
  }]
}`
	if err := os.WriteFile(filepath.Join(root, ".raf", "processes.json"), []byte(processes), 0o600); err != nil {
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
	loopback, err := fs.NewLoopbackRoot(agentsRoot)
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, loopback, control), &fs.Options{})
	ctx := context.Background()

	agentEntry := lookupPath(t, fileSystem, ctx, "agents", "agent-1")
	jobEntry := lookupChild(t, fileSystem, ctx, agentEntry.NodeId, "jobs")
	jobEntry = lookupChild(t, fileSystem, ctx, jobEntry.NodeId, "job-123")
	procEntry := lookupChild(t, fileSystem, ctx, jobEntry.NodeId, "proc")
	processEntry := lookupChild(t, fileSystem, ctx, procEntry.NodeId, "4321")
	pidEntry := lookupChild(t, fileSystem, ctx, processEntry.NodeId, "pid")
	cmdEntry := lookupChild(t, fileSystem, ctx, processEntry.NodeId, "cmd")
	stdoutEntry := lookupChild(t, fileSystem, ctx, processEntry.NodeId, "stdout")

	if value := readNodeFile(t, fileSystem, ctx, pidEntry.NodeId); value != "4321\n" {
		t.Fatalf("pid = %q", value)
	}
	if value := readNodeFile(t, fileSystem, ctx, cmdEntry.NodeId); value != "python worker.py --watch" {
		t.Fatalf("cmd = %q", value)
	}
	if value := readNodeFile(t, fileSystem, ctx, stdoutEntry.NodeId); value != "started\nready\n" {
		t.Fatalf("stdout = %q", value)
	}
}

func lookupPath(t *testing.T, fileSystem fuse.RawFileSystem, ctx context.Context, names ...string) fuse.EntryOut {
	t.Helper()
	nodeID := uint64(1)
	var entry fuse.EntryOut
	for _, name := range names {
		entry = lookupChild(t, fileSystem, ctx, nodeID, name)
		nodeID = entry.NodeId
	}
	return entry
}

func lookupChild(
	t *testing.T,
	fileSystem fuse.RawFileSystem,
	ctx context.Context,
	parent uint64,
	name string,
) fuse.EntryOut {
	t.Helper()
	var entry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: parent}, name, &entry); errno != 0 {
		t.Fatalf("lookup %s: %v", name, errno)
	}
	return entry
}

func readNodeFile(
	t *testing.T,
	fileSystem fuse.RawFileSystem,
	ctx context.Context,
	nodeID uint64,
) string {
	t.Helper()
	var openOut fuse.OpenOut
	if errno := fileSystem.Open(ctx, &fuse.OpenIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Flags:    uint32(os.O_RDONLY),
	}, &openOut); errno != 0 {
		t.Fatal(errno)
	}
	defer fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Fh:       openOut.Fh,
	})
	buffer := make([]byte, 4096)
	result, errno := fileSystem.Read(ctx, &fuse.ReadIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Fh:       openOut.Fh,
		Size:     uint32(len(buffer)),
	}, buffer)
	if errno != 0 {
		t.Fatal(errno)
	}
	data, errno := result.Bytes(buffer)
	if errno != 0 {
		t.Fatal(errno)
	}
	return string(data)
}
