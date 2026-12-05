package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestAgentReaddirReturnsUniqueNames(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	lower := filepath.Join(root, "lower")
	for _, directory := range []string{agentDir, filepath.Join(agentDir, "agents"), lower} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(lower, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, agent.ConfigFileName), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	node := &agentNode{
		agentPath: "agent-1",
		agentDir:  agentDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
	}
	if err := node.control.ensurePhysicalControls("agent-1"); err != nil {
		t.Fatal(err)
	}
	stream, errno := node.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	seen := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		if _, exists := seen[entry.Name]; exists {
			t.Fatalf("duplicate directory entry %q", entry.Name)
		}
		seen[entry.Name] = struct{}{}
	}
	for _, name := range []string{
		agent.ConfigFileName,
		agent.SubagentsDirName,
		agent.PromptFileName,
		agent.CronFileName,
		"input.txt",
	} {
		if _, exists := seen[name]; !exists {
			t.Fatalf("missing entry %q in %v", name, seen)
		}
	}
	if _, exists := seen[agent.InputFileName]; exists {
		t.Fatalf("input is visible while setup in %v", seen)
	}
	if _, exists := seen[agent.InquiryFileName]; exists {
		t.Fatalf("inquiry is visible outside inquiry state in %v", seen)
	}
}

func TestAgentReaddirIncludesTemplateBootstrapAndConfig(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, filepath.Join(agentDir, "agents"), templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(templateDir, agent.ConfigFileName), []byte(`{"maxTurns":19}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	node := &agentNode{
		agentPath: "agent-1",
		agentDir:  agentDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
	}
	stream, errno := node.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	seen := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		seen[entry.Name] = struct{}{}
	}
	for _, name := range []string{agent.ConfigFileName, agent.TemplateFileName, "input.txt"} {
		if _, exists := seen[name]; !exists {
			t.Fatalf("missing entry %q in %v", name, seen)
		}
	}
}

func TestPopulateNewAgentStartsUnconfigured(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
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
		agentsRoot: agentsRoot,
	}
	if err := control.populateNewAgent(agentDir, "agent-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, agent.ConfigFileName)); !os.IsNotExist(err) {
		t.Fatalf("physical agent config exists: %v", err)
	}
	if info, err := os.Stat(filepath.Join(agentDir, agent.TemplateFileName)); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("template bootstrap: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, agent.CronFileName)); !os.IsNotExist(err) {
		t.Fatalf("physical crontab shadows the overlay: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "templates", "repository")); !os.IsNotExist(err) {
		t.Fatalf("default template was created: %v", err)
	}
}

func TestAgentConfigUsesTemplateOverlay(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, filepath.Join(agentDir, "agents"), templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	original := `{"maxTurns":13}`
	if err := os.WriteFile(filepath.Join(templateDir, agent.ConfigFileName), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.ConfigFileName), []byte(`{"maxTurns":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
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
		agentsRoot: agentsRoot,
	}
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
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentEntry.NodeId}, agent.ConfigFileName, &configEntry); errno != 0 {
		t.Fatal(errno)
	}
	read := func() string {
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
	if value := read(); value != original {
		t.Fatalf("initial config = %q", value)
	}

	replacement := `{"maxTurns":31}`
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
		t.Fatalf("write = %d, %v", written, errno)
	}
	fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: configEntry.NodeId},
		Fh:       openOut.Fh,
	})
	if value := read(); value != replacement {
		t.Fatalf("updated config = %q", value)
	}
	if data, err := os.ReadFile(filepath.Join(templateDir, agent.ConfigFileName)); err != nil || string(data) != original {
		t.Fatalf("template config changed: %q, %v", data, err)
	}

	atomic := `{"maxTurns":47}`
	var createOut fuse.CreateOut
	if errno := fileSystem.Create(ctx, &fuse.CreateIn{
		InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
		Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
		Mode:     0o644,
	}, "config.json.123.tmp", &createOut); errno != 0 {
		t.Fatal(errno)
	}
	written, errno = fileSystem.Write(ctx, &fuse.WriteIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	}, []byte(atomic))
	if errno != 0 || written != uint32(len(atomic)) {
		t.Fatalf("atomic write = %d, %v", written, errno)
	}
	fileSystem.Release(ctx, &fuse.ReleaseIn{
		InHeader: fuse.InHeader{NodeId: createOut.NodeId},
		Fh:       createOut.Fh,
	})
	if errno := fileSystem.Rename(ctx, &fuse.RenameIn{
		InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
		Newdir:   agentEntry.NodeId,
	}, "config.json.123.tmp", agent.ConfigFileName); errno != 0 {
		t.Fatal(errno)
	}
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentEntry.NodeId}, agent.ConfigFileName, &configEntry); errno != 0 {
		t.Fatal(errno)
	}
	if value := read(); value != atomic {
		t.Fatalf("atomic config = %q", value)
	}
}

func TestEmptyTemplateAllowsLocalConfigAndFiles(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	for _, directory := range []string{agentDir, filepath.Join(agentDir, "agents")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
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
		agentsRoot: agentsRoot,
	}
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
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: 1}, "agents", &agentsEntry); errno != 0 {
		t.Fatal(errno)
	}
	var agentEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentsEntry.NodeId}, "agent-1", &agentEntry); errno != 0 {
		t.Fatal(errno)
	}
	create := func(name, content string) {
		t.Helper()
		var out fuse.CreateOut
		if errno := fileSystem.Create(ctx, &fuse.CreateIn{
			InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
			Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
			Mode:     0o644,
		}, name, &out); errno != 0 {
			t.Fatal(errno)
		}
		written, errno := fileSystem.Write(ctx, &fuse.WriteIn{
			InHeader: fuse.InHeader{NodeId: out.NodeId},
			Fh:       out.Fh,
		}, []byte(content))
		if errno != 0 || written != uint32(len(content)) {
			t.Fatalf("write %s = %d, %v", name, written, errno)
		}
		fileSystem.Release(ctx, &fuse.ReleaseIn{
			InHeader: fuse.InHeader{NodeId: out.NodeId},
			Fh:       out.Fh,
		})
	}
	create(agent.ConfigFileName, `{"maxTurns":37}`)
	create("note.txt", "local working set")
	config, prepared, err := control.loadWorkspace(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 37 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
	expectedLower, err := filepath.EvalSymlinks(filepath.Join(prepared.View, agent.EmptyLowerDirName))
	if err != nil {
		t.Fatal(err)
	}
	if prepared.Lower != expectedLower {
		t.Fatalf("lower = %q, want %q", prepared.Lower, expectedLower)
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, agent.UpperDirName, "note.txt")); err != nil || string(data) != "local working set" {
		t.Fatalf("local file = %q, %v", data, err)
	}
}

func TestTemplatePromptRunsAfterBootstrapClose(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, filepath.Join(agentDir, "agents"), templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(templateDir, agent.PromptFileName), []byte("Summarize @./input.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "input.txt"), []byte("input"), 0o644); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	control := &controller{
		journal:    journal,
		identities: identities,
		adminUID:   501,
		agentsRoot: agentsRoot,
	}
	if err := control.ensurePhysicalControls("agent-1"); err != nil {
		t.Fatal(err)
	}
	node := &templateNode{
		agentPath: "agent-1",
		agentDir:  agentDir,
		path:      filepath.Join(agentDir, agent.TemplateFileName),
		control:   control,
	}
	handle, _, errno := node.Open(context.Background(), uint32(os.O_WRONLY|os.O_TRUNC))
	if errno != 0 {
		t.Fatal(errno)
	}
	templateHandle, ok := handle.(*templateHandle)
	if !ok {
		t.Fatalf("handle type = %T", handle)
	}
	content := templateDir + "\n"
	written, errno := templateHandle.Write(context.Background(), []byte(content), 0)
	if errno != 0 || written != uint32(len(content)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	if errno := templateHandle.Release(context.Background()); errno != 0 {
		t.Fatal(errno)
	}
	record, err := status.Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Queued {
		t.Fatalf("status = %s", record.Status)
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, agent.PromptFileName)); err != nil || string(data) != "Summarize @./input.txt" {
		t.Fatalf("agent prompt = %q, %v", data, err)
	}
}

func TestCancelControlMovesAgentToCanceled(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := filepath.Join(root, "agents", agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Running, "working"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	control := &controller{
		journal:    journal,
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	node := &cancelNode{
		agentPath: agentPath,
		agentDir:  agentDir,
		control:   control,
	}
	handle, _, errno := node.Open(context.Background(), uint32(os.O_WRONLY))
	if errno != 0 {
		t.Fatal(errno)
	}
	cancelHandle, ok := handle.(*cancelHandle)
	if !ok {
		t.Fatalf("handle type = %T", handle)
	}
	reason := "stop requested"
	if written, errno := cancelHandle.Write(context.Background(), []byte(reason), 0); errno != 0 || written != uint32(len(reason)) {
		t.Fatalf("write = %d, %v", written, errno)
	}
	cancelHandle.node = nil
	if errno := cancelHandle.Release(context.Background()); errno != 0 {
		t.Fatal(errno)
	}
	record, err := status.Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Canceled || record.Reason != reason {
		t.Fatalf("status = %+v", record)
	}
}

func TestResponseControlCannotBeRenamedOrOverwritten(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := filepath.Join(root, "agents", agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	response := filepath.Join(agentDir, agent.ResponseFileName)
	if err := os.WriteFile(response, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	temporary := filepath.Join(agentDir, "response.jsonl.123.tmp")
	if err := os.WriteFile(temporary, []byte("replacement\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	node := &agentNode{
		agentPath: agentPath,
		agentDir:  agentDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
	}
	if errno := node.Rename(context.Background(), agent.ResponseFileName, node, "response.backup", 0); errno != accessDenied() {
		t.Fatalf("rename response = %v", errno)
	}
	if errno := node.Rename(context.Background(), filepath.Base(temporary), node, agent.ResponseFileName, 0); errno != accessDenied() {
		t.Fatalf("overwrite response = %v", errno)
	}
	if data, err := os.ReadFile(response); err != nil || string(data) != "original\n" {
		t.Fatalf("response = %q, %v", data, err)
	}
}

func TestOutputControlReplacementRequiresMatchingTemporaryName(t *testing.T) {
	for _, destination := range []string{
		agent.StatusFileName,
		agent.DoneFileName,
		agent.FinalResponseFileName,
	} {
		if !isOutputControlReplacement(destination+".123.tmp", destination) {
			t.Fatalf("matching replacement for %s was rejected", destination)
		}
	}
	if isOutputControlReplacement("status-copy.json.123.tmp", agent.StatusFileName) {
		t.Fatal("unrelated temporary name was accepted")
	}
	if isOutputControlReplacement("response.md.123.tmp", agent.ResponseFileName) {
		t.Fatal("temporary name for another control was accepted")
	}
	if isOutputControlReplacement("response.jsonl.123.tmp", agent.ResponseFileName) {
		t.Fatal("append-only response history was accepted as a replacement")
	}
}

func TestAgentAcceptsAtomicOutputControlReplacement(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentPath := "agent-1"
	agentDir := filepath.Join(agentsRoot, agentPath)
	for _, directory := range []string{agentDir, filepath.Join(agentDir, agent.SubagentsDirName)} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: agentsRoot,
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
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentsEntry.NodeId}, agentPath, &agentEntry); errno != 0 {
		t.Fatal(errno)
	}

	for _, destination := range []string{
		agent.StatusFileName,
		agent.DoneFileName,
		agent.FinalResponseFileName,
	} {
		source := destination + ".123.tmp"
		content := "replacement for " + destination
		var createOut fuse.CreateOut
		if errno := fileSystem.Create(ctx, &fuse.CreateIn{
			InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
			Flags:    uint32(os.O_WRONLY | os.O_CREATE | os.O_TRUNC),
			Mode:     0o600,
		}, source, &createOut); errno != 0 {
			t.Fatal(errno)
		}
		if written, errno := fileSystem.Write(ctx, &fuse.WriteIn{
			InHeader: fuse.InHeader{NodeId: createOut.NodeId},
			Fh:       createOut.Fh,
		}, []byte(content)); errno != 0 || written != uint32(len(content)) {
			t.Fatalf("write %s = %d, %v", source, written, errno)
		}
		fileSystem.Release(ctx, &fuse.ReleaseIn{
			InHeader: fuse.InHeader{NodeId: createOut.NodeId},
			Fh:       createOut.Fh,
		})
		if errno := fileSystem.Rename(ctx, &fuse.RenameIn{
			InHeader: fuse.InHeader{NodeId: agentEntry.NodeId},
			Newdir:   agentEntry.NodeId,
		}, source, destination); errno != 0 {
			t.Fatalf("rename %s to %s: %v", source, destination, errno)
		}
		data, err := os.ReadFile(filepath.Join(agentDir, destination))
		if err != nil || string(data) != content {
			t.Fatalf("%s = %q, %v", destination, data, err)
		}
	}
}

func TestAgentRmdirDeletesWorkspaceSessionAndIdentity(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentPath := "agent-1"
	agentDir := filepath.Join(agentsRoot, agentPath)
	sessionDir := filepath.Join(root, ".raf", "sessions", agentPath)
	for _, directory := range []string{agentDir, filepath.Join(agentDir, agent.SubagentsDirName), sessionDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sessionDir, "main.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		agent.TemplateFileName,
		agent.PromptFileName,
		agent.InputFileName,
		agent.CronFileName,
	} {
		if err := os.WriteFile(filepath.Join(agentDir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := status.Write(agentDir, status.Done, "finished"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: agentsRoot,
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
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: agentsEntry.NodeId}, agentPath, &agentEntry); errno != 0 {
		t.Fatal(errno)
	}
	for _, name := range []string{
		agent.TemplateFileName,
		agent.PromptFileName,
		agent.InputFileName,
		agent.CronFileName,
		agent.StatusFileName,
	} {
		if errno := fileSystem.Unlink(ctx, &fuse.InHeader{NodeId: agentEntry.NodeId}, name); errno != 0 {
			t.Fatalf("unlink %s: %v", name, errno)
		}
	}
	if _, err := os.Stat(agentDir); err == nil {
		if errno := fileSystem.Rmdir(ctx, &fuse.InHeader{NodeId: agentEntry.NodeId}, agent.SubagentsDirName); errno != 0 && errno != syscall.ENOENT {
			t.Fatalf("remove subagent directory: %v", errno)
		}
	}
	for _, path := range []string{agentDir, sessionDir} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s remains after deletion: %v", path, err)
		}
	}
	if _, exists := identities.Record(agentPath); exists {
		t.Fatal("identity remains after deletion")
	}
}

func TestAgentUidCanCreateDirectSubagent(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	parentDir := filepath.Join(agentsRoot, "parent")
	for _, directory := range []string{parentDir, filepath.Join(parentDir, agent.SubagentsDirName)} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(parentDir, agent.SubagentsDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := identities.Ensure("parent", 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	loopback, err := fs.NewLoopbackRoot(agentsRoot)
	if err != nil {
		t.Fatal(err)
	}
	fileSystem := fs.NewNodeFS(newRoot(root, loopback, control), &fs.Options{})
	ctx := context.Background()
	var rootAgents fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: 1}, agent.SubagentsDirName, &rootAgents); errno != 0 {
		t.Fatal(errno)
	}
	var parentEntry fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: rootAgents.NodeId}, "parent", &parentEntry); errno != 0 {
		t.Fatal(errno)
	}
	var childAgents fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, &fuse.InHeader{NodeId: parentEntry.NodeId}, agent.SubagentsDirName, &childAgents); errno != 0 {
		t.Fatal(errno)
	}
	childCtx := &fuse.InHeader{
		NodeId: childAgents.NodeId,
		Caller: fuse.Caller{Owner: fuse.Owner{Uid: parent.UID, Gid: 20}},
	}
	var absent fuse.EntryOut
	if errno := fileSystem.Lookup(ctx, childCtx, "child", &absent); errno != syscall.ENOENT {
		t.Fatalf("lookup missing child errno = %v, want ENOENT", errno)
	}
	var child fuse.EntryOut
	if errno := fileSystem.Mkdir(ctx, &fuse.MkdirIn{
		InHeader: fuse.InHeader{
			NodeId: childAgents.NodeId,
			Caller: fuse.Caller{Owner: fuse.Owner{Uid: parent.UID, Gid: 20}},
		},
		Mode: 0o755,
	}, "child", &child); errno != 0 {
		t.Fatalf("mkdir child: %v", errno)
	}
	if _, exists := identities.Record("parent/child"); !exists {
		t.Fatal("child identity was not allocated")
	}
}

func TestRemoveAgentDeletesNestedWorkspaceSessionAndIdentity(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	parentPath := "parent"
	childPath := "parent/child"
	parentDir := filepath.Join(agentsRoot, parentPath)
	childDir := filepath.Join(parentDir, agent.SubagentsDirName, "child")
	parentSession := filepath.Join(root, ".raf", "sessions", parentPath)
	childSession := filepath.Join(parentSession, agent.SubagentsDirName, "child")
	for _, directory := range []string{parentDir, childDir, parentSession, childSession} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := status.Write(parentDir, status.Done, "finished"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(parentPath, 501); err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(childPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: agentsRoot,
	}

	if err := control.removeAgent(parentPath, 501); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{parentDir, childDir, parentSession, childSession} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("%s remains after deletion: %v", path, err)
		}
	}
	for _, agentPath := range []string{parentPath, childPath} {
		if _, exists := identities.Record(agentPath); exists {
			t.Fatalf("identity %q remains after deletion", agentPath)
		}
	}
}

func TestAgentRmdirRejectsActiveAgent(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	agentPath := "agent-1"
	agentDir := filepath.Join(agentsRoot, agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Running, "working"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: agentsRoot,
	}
	if errno := control.removeAgent(agentPath, 501); errno != syscall.EBUSY {
		t.Fatalf("active agent deletion = %v", errno)
	}
	if _, err := os.Stat(agentDir); err != nil {
		t.Fatalf("active agent was removed: %v", err)
	}
}

func TestDoneVisibleOnlyAfterCompletion(t *testing.T) {
	agentDir := t.TempDir()
	control := &controller{}
	if err := os.WriteFile(filepath.Join(agentDir, agent.DoneFileName), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Running, "input event"); err != nil {
		t.Fatal(err)
	}
	if control.doneVisible(agentDir) {
		t.Fatal("done is visible while running")
	}
	if err := status.Write(agentDir, status.Done, "finished"); err != nil {
		t.Fatal(err)
	}
	if !control.doneVisible(agentDir) {
		t.Fatal("done is hidden after completion")
	}
}

func TestInvalidTemplateStillListsRecoveryControls(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	for _, directory := range []string{agentDir, filepath.Join(agentDir, "agents")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte("missing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	node := &agentNode{
		agentPath: "agent-1",
		agentDir:  agentDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
	}
	stream, errno := node.Readdir(context.Background())
	if errno != 0 {
		t.Fatal(errno)
	}
	seen := make(map[string]struct{})
	for stream.HasNext() {
		entry, errno := stream.Next()
		if errno != 0 {
			t.Fatal(errno)
		}
		seen[entry.Name] = struct{}{}
	}
	for _, name := range []string{agent.TemplateFileName, agent.PromptFileName} {
		if _, exists := seen[name]; !exists {
			t.Fatalf("missing recovery control %q in %v", name, seen)
		}
	}
	if _, exists := seen[agent.ConfigFileName]; exists {
		t.Fatalf("invalid template exposed fallback config in %v", seen)
	}
}

func TestControlTemporaryNames(t *testing.T) {
	for _, name := range []string{
		"status.json.123.tmp",
		"config.json.tmp",
		".template.tmp",
		"response.md.123.tmp",
		"inquiry.123.tmp",
		"input.123.tmp",
		"crontab.123.tmp",
		"done~",
	} {
		if !isControlTemporaryName(name) {
			t.Fatalf("%q was not recognized", name)
		}
	}
	for _, name := range []string{"notes.txt.tmp", "statuses.json.123.tmp", "normal.txt"} {
		if isControlTemporaryName(name) {
			t.Fatalf("%q was recognized", name)
		}
	}
}
