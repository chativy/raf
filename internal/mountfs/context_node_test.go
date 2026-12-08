package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/chativy/raf/internal/identity"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestContextNodeReadsProviderSnapshot(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "raf-context-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.RemoveAll(root)
	})
	agentsRoot := filepath.Join(root, "agents")
	agentDir := filepath.Join(agentsRoot, "agent-1")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".raf", "contexts"), 0o700); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	expected := "[\n  {\"role\":\"system\",\"content\":\"instructions\"},\n  {\"role\":\"toolResult\",\"toolName\":\"bash\",\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}\n]\n"
	node := &contextNode{
		agentPath: "agent-1",
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: agentsRoot,
		},
	}
	if err := os.WriteFile(contextSnapshotPath(node.control, node.agentPath), []byte(expected), 0o600); err != nil {
		t.Fatal(err)
	}
	var attributes fuse.AttrOut
	if errno := node.Getattr(context.Background(), nil, &attributes); errno != 0 {
		t.Fatal(errno)
	}
	if attributes.Attr.Size != uint64(len(expected)) {
		t.Fatalf("context size = %d, want %d", attributes.Attr.Size, len(expected))
	}
	handle, flags, errno := node.Open(context.Background(), uint32(os.O_RDONLY))
	if errno != 0 {
		t.Fatal(errno)
	}
	if flags&fuse.FOPEN_DIRECT_IO == 0 {
		t.Fatalf("open flags = %#x, want direct IO", flags)
	}
	file, ok := handle.(*staticFileHandle)
	if !ok {
		t.Fatalf("open handle has type %T", handle)
	}
	defer file.Release(context.Background())
	buffer := make([]byte, 4096)
	result, errno := file.Read(context.Background(), buffer, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	data, errno := result.Bytes(buffer)
	if errno != 0 {
		t.Fatal(errno)
	}
	if string(data) != expected {
		t.Fatalf("context = %q, want %q", data, expected)
	}
	if errno := node.Getattr(context.Background(), nil, &attributes); errno != 0 {
		t.Fatal(errno)
	}
	if attributes.Attr.Size != uint64(len(expected)) {
		t.Fatalf("context size = %d, want %d", attributes.Attr.Size, len(expected))
	}
}

func TestContextNodeRejectsWrites(t *testing.T) {
	identities, err := identity.Open(t.TempDir(), 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	node := &contextNode{
		agentPath: "agent-1",
		control:   &controller{identities: identities, adminUID: 501},
	}
	if errno := node.Access(context.Background(), accessWrite); errno != syscall.EROFS {
		t.Fatalf("write access errno = %v, want EROFS", errno)
	}
	if _, _, errno := node.Open(context.Background(), uint32(os.O_WRONLY)); errno != syscall.EROFS {
		t.Fatalf("write open errno = %v, want EROFS", errno)
	}
}
