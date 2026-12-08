package mountfs

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/chativy/raf/internal/identity"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestContextNodeReadsBridgeProviderMessages(t *testing.T) {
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
	if err := os.MkdirAll(filepath.Join(root, ".raf"), 0o700); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", filepath.Join(root, ".raf", "bridge.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	expected := "[\n  {\"role\":\"system\",\"content\":\"instructions\"},\n  {\"role\":\"toolResult\",\"toolName\":\"bash\",\"content\":[{\"type\":\"text\",\"text\":\"ok\"}]}\n]\n"
	request := make(chan map[string]string, 2)
	go func() {
		for range 2 {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			var value map[string]string
			if err := json.NewDecoder(connection).Decode(&value); err != nil {
				connection.Close()
				return
			}
			request <- value
			json.NewEncoder(connection).Encode(map[string]string{"context": expected})
			connection.Close()
		}
	}()

	node := &contextNode{
		agentPath: "agent-1",
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: agentsRoot,
		},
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
	for range 2 {
		value := <-request
		if value["action"] != "context" || value["agentId"] != "agent-1" {
			t.Fatalf("bridge request = %v", value)
		}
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
