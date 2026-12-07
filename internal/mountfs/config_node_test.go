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

func TestConfigWithoutPhysicalFileShowsDefaultsAndPersistsChanges(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	if err := os.MkdirAll(filepath.Join(agentDir, agent.SubagentsDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), nil, 0o600); err != nil {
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

	var agentsEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: 1}, "agents", &agentsEntry); errno != 0 {
		t.Fatal(errno)
	}
	var agentEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentsEntry.NodeId}, "agent-1", &agentEntry); errno != 0 {
		t.Fatal(errno)
	}
	var configEntry fuse.EntryOut
	if errno := fileSystem.Lookup(
		ctx,
		&fuse.InHeader{NodeId: agentEntry.NodeId},
		agent.ConfigFileName,
		&configEntry,
	); errno != 0 {
		t.Fatal(errno)
	}
	if configEntry.Mode&0o777 != 0o600 {
		t.Fatalf("default config mode = %#o", configEntry.Mode&0o777)
	}

	readConfig := func() string {
		t.Helper()
		var openOut fuse.OpenOut
		if errno := fileSystem.Open(ctx, &fuse.OpenIn{
			InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
			Flags:    uint32(os.O_RDONLY),
		}, &openOut); errno != 0 {
			t.Fatal(errno)
		}
		defer fileSystem.Release(ctx, &fuse.ReleaseIn{
			InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
			Fh:       openOut.Fh,
		})
		buffer := make([]byte, 4096)
		result, errno := fileSystem.Read(ctx, &fuse.ReadIn{
			InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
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

	config, err := agent.ParseConfig([]byte(readConfig()))
	if err != nil {
		t.Fatal(err)
	}
	if config.Version != 1 || config.Mode != agent.ModeOneShot || config.Skills != agent.SkillsAll {
		t.Fatalf("default config = %+v", config)
	}

	replacement := `{"maxTurns":37}`
	var openOut fuse.OpenOut
	if errno := fileSystem.Open(ctx, &fuse.OpenIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Flags:    uint32(os.O_WRONLY | os.O_TRUNC),
	}, &openOut); errno != 0 {
		t.Fatal(errno)
	}
	written, errno := fileSystem.Write(ctx, &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Fh:       openOut.Fh,
	}, []byte(replacement))
	if errno != 0 || written != uint32(len(replacement)) {
		t.Fatalf("config write = %d, %v", written, errno)
	}
	fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Fh:       openOut.Fh,
	})
	if value := readConfig(); value != replacement {
		t.Fatalf("updated config = %q", value)
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, agent.UpperDirName, agent.ConfigFileName)); err != nil ||
		string(data) != replacement {
		t.Fatalf("upper config = %q, %v", data, err)
	}
}
