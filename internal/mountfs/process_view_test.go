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

func TestProcessViewExposesRunningJobFiles(t *testing.T) {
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
  "records": [
    {
      "id": "job-123",
      "agentId": "agent-1",
      "command": "python worker.py --watch",
      "cwd": "/work",
      "desired": "running",
      "status": "running",
      "pids": [4321, 4322],
      "startedAt": "2026-12-08T00:00:00Z",
      "notified": false,
      "lastOutput": "started\nready\n"
    },
    {
      "id": "job-exited",
      "agentId": "agent-1",
      "command": "true",
      "cwd": "/work",
      "desired": "stopped",
      "status": "exited",
      "pids": [9999],
      "startedAt": "2026-12-08T00:00:00Z",
      "lastOutput": "done\n"
    },
    {
      "id": "job-failed",
      "agentId": "agent-1",
      "command": "false",
      "cwd": "/work",
      "desired": "stopped",
      "status": "failed",
      "pids": [9998],
      "startedAt": "2026-12-08T00:00:00Z",
      "lastOutput": "failed\n"
    }
  ]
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
	stream, errno := (&jobsNode{agentPath: "agent-1", control: control}).Readdir(ctx)
	if errno != 0 {
		t.Fatal(errno)
	}
	names := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		names[entry.Name] = struct{}{}
	}
	if _, exists := names["job-123"]; !exists {
		t.Fatalf("running job missing from %v", names)
	}
	for _, name := range []string{"job-exited", "job-failed"} {
		if _, exists := names[name]; exists {
			t.Fatalf("non-running job %q is visible in %v", name, names)
		}
		var entry fuse.EntryOut
		if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: jobEntry.NodeId}, name, &entry); errno != syscall.ENOENT {
			t.Fatalf("lookup %s errno = %v, want ENOENT", name, errno)
		}
	}
	jobEntry = lookupChild(t, fileSystem, ctx, jobEntry.NodeId, "job-123")
	for _, name := range []string{"proc", "4321"} {
		var entry fuse.EntryOut
		if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: jobEntry.NodeId}, name, &entry); errno != syscall.ENOENT {
			t.Fatalf("lookup obsolete path %s errno = %v, want ENOENT", name, errno)
		}
	}
	pidEntry := lookupChild(t, fileSystem, ctx, jobEntry.NodeId, "pid")
	cmdEntry := lookupChild(t, fileSystem, ctx, jobEntry.NodeId, "cmd")
	stdoutEntry := lookupChild(t, fileSystem, ctx, jobEntry.NodeId, "stdout")

	if value := readNodeFile(t, fileSystem, ctx, pidEntry.NodeId); value != "4321\n4322\n" {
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
