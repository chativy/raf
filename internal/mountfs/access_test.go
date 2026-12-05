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

func TestOverlayOperationsEnforceModesWithoutBlockingFSKitAccess(t *testing.T) {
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
	// FSKit uses ACCESS for stat and unlink preflights, so modes are enforced by
	// the operation that actually reads, writes, creates, or removes.
	if errno := fileNode.Access(agentContext, accessRead|accessWrite); errno != 0 {
		t.Fatalf("FSKit access preflight = %v", errno)
	}
	if _, _, errno := fileNode.Open(agentContext, syscall.O_WRONLY|syscall.O_TRUNC); errno != syscall.EACCES {
		t.Fatalf("open read-only file for write = %v, want EACCES", errno)
	}
	directoryNode := &overlayNode{
		relative:  "read-only-dir",
		agentDir:  agentDir,
		agentPath: "agent-1",
		control:   control,
	}
	if _, errno := directoryNode.Readdir(agentContext); errno != 0 {
		t.Fatalf("read-only directory Readdir = %v", errno)
	}
	if _, _, _, errno := directoryNode.Create(
		agentContext,
		"new.txt",
		0,
		0o644,
		&fuse.EntryOut{},
	); errno != syscall.EACCES {
		t.Fatalf("create in read-only directory = %v, want EACCES", errno)
	}

	modeZeroNode := &overlayNode{
		relative:  "mode-zero.txt",
		agentDir:  agentDir,
		agentPath: "agent-1",
		control:   control,
	}
	if errno := modeZeroNode.Access(agentContext, accessRead); errno != 0 {
		t.Fatalf("stat preflight access = %v", errno)
	}
	if _, _, errno := modeZeroNode.Open(agentContext, syscall.O_RDONLY); errno != syscall.EACCES {
		t.Fatalf("open mode-zero file for read = %v, want EACCES", errno)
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

	parentNode := &overlayNode{
		relative:  ".",
		agentDir:  agentDir,
		agentPath: "agent-1",
		control:   control,
	}
	if errno := parentNode.Unlink(agentContext, "read-only.txt"); errno != 0 {
		t.Fatalf("unlink read-only file = %v", errno)
	}
	var deleted fuse.AttrOut
	if errno := fileNode.Getattr(agentContext, nil, &deleted); errno != syscall.ENOENT {
		t.Fatalf("deleted file Getattr = %v, want ENOENT", errno)
	}
	if mode := stableAttr(mustStat(t, modeZeroPath)).Mode; mode != syscall.S_IFREG {
		t.Fatalf("stable mode = %#o, want S_IFREG", mode)
	}
}

func TestAgentsDirectoryOpenPurgesFSKitCache(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	if err := os.MkdirAll(agentsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	adminContext := fuse.NewContext(
		context.Background(),
		fuse.Caller{Owner: fuse.Owner{Uid: 501, Gid: 20}},
	)
	_, flags, errno := (&agentsRootNode{control: control}).OpendirHandle(adminContext, 0)
	if errno != 0 {
		t.Fatalf("agents OpendirHandle = %v", errno)
	}
	if flags != directoryCachePurgeFlags {
		t.Fatalf("directory cache flags = %#x, want %#x", flags, directoryCachePurgeFlags)
	}
}

func TestDiscoveryRemovesIdentitylessAgentDirectories(t *testing.T) {
	root := t.TempDir()
	agentsRoot := filepath.Join(root, "agents")
	orphan := filepath.Join(agentsRoot, "orphan")
	for _, directory := range []string{
		filepath.Join(orphan, agent.EmptyLowerDirName),
		filepath.Join(orphan, agent.UpperDirName),
	} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: agentsRoot}
	if err := control.discoverAgents("", agentsRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphaned agent directory still exists: %v", err)
	}
	if _, exists := identities.Record("orphan"); exists {
		t.Fatal("orphaned agent identity was restored")
	}
}

func mustStat(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}
