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

func TestAgentCrontabUsesDefaultWhenNoLayerHasOne(t *testing.T) {
	fileSystem, agentDir, _, agentNode := newCrontabTestFS(t, nil)
	crontab := lookupCrontab(t, fileSystem, agentNode)
	if value := readNode(t, fileSystem, crontab.NodeId); value != agent.DefaultCrontab {
		t.Fatalf("crontab = %q", value)
	}
	for _, path := range []string{
		filepath.Join(agentDir, agent.CronFileName),
		filepath.Join(agentDir, agent.UpperDirName, agent.CronFileName),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("reading the default created %s: %v", path, err)
		}
	}
}

func TestAgentCrontabUsesLowerAndCopiesUpOnWrite(t *testing.T) {
	lowerText := "0 9 * * MON-FRI ./lower-job\n"
	fileSystem, agentDir, lowerDir, agentNode := newCrontabTestFS(t, []byte(lowerText))
	crontab := lookupCrontab(t, fileSystem, agentNode)
	if value := readNode(t, fileSystem, crontab.NodeId); value != lowerText {
		t.Fatalf("lower crontab = %q", value)
	}

	upperText := "*/5 * * * * ./upper-job\n"
	writeNode(t, fileSystem, crontab.NodeId, upperText, uint32(os.O_WRONLY|os.O_TRUNC))
	if value := readNode(t, fileSystem, crontab.NodeId); value != upperText {
		t.Fatalf("upper crontab = %q", value)
	}
	if value, err := os.ReadFile(filepath.Join(lowerDir, agent.CronFileName)); err != nil || string(value) != lowerText {
		t.Fatalf("lower changed to %q: %v", value, err)
	}
	if value, err := os.ReadFile(filepath.Join(agentDir, agent.UpperDirName, agent.CronFileName)); err != nil || string(value) != upperText {
		t.Fatalf("upper file = %q: %v", value, err)
	}
}

func TestAgentCrontabSupportsAtomicReplacement(t *testing.T) {
	fileSystem, agentDir, lowerDir, agentNode := newCrontabTestFS(t, []byte("lower\n"))
	text := "*/5 * * * * echo updated\n"
	var createOut fuse.CreateOut
	if errno := fileSystem.Create(context.Background(), &fuse.CreateIn{
		InHeader: fuse.InHeader{NodeId: agentNode},
		Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
		Mode:     0o600,
	}, "crontab.123.tmp", &createOut); errno != 0 {
		t.Fatal(errno)
	}
	if written, errno := fileSystem.Write(context.Background(), &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	}, []byte(text)); errno != 0 || written != uint32(len(text)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	fileSystem.Release(context.Background(), &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	})
	if errno := fileSystem.Rename(context.Background(), &fuse.RenameIn{
		InHeader: fuse.InHeader{NodeId: agentNode},
		Newdir:   agentNode,
	}, "crontab.123.tmp", agent.CronFileName); errno != 0 {
		t.Fatal(errno)
	}
	if value, err := os.ReadFile(filepath.Join(agentDir, agent.UpperDirName, agent.CronFileName)); err != nil || string(value) != text {
		t.Fatalf("upper crontab = %q, %v", value, err)
	}
	if value, err := os.ReadFile(filepath.Join(lowerDir, agent.CronFileName)); err != nil || string(value) != "lower\n" {
		t.Fatalf("lower changed to %q: %v", value, err)
	}
}

func newCrontabTestFS(
	t *testing.T,
	lowerCrontab []byte,
) (fuse.RawFileSystem, string, string, uint64) {
	t.Helper()
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	if err := os.MkdirAll(filepath.Join(agentDir, agent.SubagentsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	lowerDir := ""
	if lowerCrontab != nil {
		lowerDir = filepath.Join(root, "template")
		if err := os.MkdirAll(lowerDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(lowerDir, agent.CronFileName), lowerCrontab, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(lowerDir+"\n"), 0o600); err != nil {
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
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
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
	return fileSystem, agentDir, lowerDir, agentEntry.NodeId
}

func lookupCrontab(t *testing.T, fileSystem fuse.RawFileSystem, agentNode uint64) fuse.EntryOut {
	t.Helper()
	var entry fuse.EntryOut
	if errno := fileSystem.Lookup(
		context.Background(),
		&fuse.InHeader{NodeId: agentNode},
		agent.CronFileName,
		&entry,
	); errno != 0 {
		t.Fatal(errno)
	}
	return entry
}

func readNode(t *testing.T, fileSystem fuse.RawFileSystem, nodeID uint64) string {
	t.Helper()
	var openOut fuse.OpenOut
	if errno := fileSystem.Open(context.Background(), &fuse.OpenIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Flags:    uint32(os.O_RDONLY),
	}, &openOut); errno != 0 {
		t.Fatal(errno)
	}
	defer fileSystem.Release(context.Background(), &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Fh:       openOut.Fh,
	})
	buffer := make([]byte, 64*1024)
	result, errno := fileSystem.Read(context.Background(), &fuse.ReadIn{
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

func writeNode(
	t *testing.T,
	fileSystem fuse.RawFileSystem,
	nodeID uint64,
	value string,
	flags uint32,
) {
	t.Helper()
	var openOut fuse.OpenOut
	if errno := fileSystem.Open(context.Background(), &fuse.OpenIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Flags:    flags,
	}, &openOut); errno != 0 {
		t.Fatal(errno)
	}
	if written, errno := fileSystem.Write(context.Background(), &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Fh:       openOut.Fh,
	}, []byte(value)); errno != 0 || written != uint32(len(value)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	fileSystem.Release(context.Background(), &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: nodeID},
		Fh:       openOut.Fh,
	})
}
