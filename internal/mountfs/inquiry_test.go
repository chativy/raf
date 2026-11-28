package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

func TestInquiryNodeIsReadOnly(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := filepath.Join(root, "agents", agentPath)
	dataPath := agent.InquiryDataPath(agentDir)
	if err := os.MkdirAll(filepath.Dir(dataPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataPath, []byte(`{"type":"inquiry","id":"inquiry-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Waiting, "inquiry inquiry-1"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	node := &inquiryNode{
		agentPath: agentPath,
		agentDir:  agentDir,
		control: &controller{
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
	}
	if errno := node.Access(context.Background(), accessWrite); errno != accessDenied() {
		t.Fatalf("write access = %v", errno)
	}
	var attr fuse.AttrOut
	if errno := node.Getattr(context.Background(), nil, &attr); errno != 0 {
		t.Fatal(errno)
	}
	if attr.Mode&0o222 != 0 {
		t.Fatalf("inquiry mode is writable: %o", attr.Mode)
	}
	if _, _, errno := node.Open(context.Background(), uint32(os.O_WRONLY)); errno != accessDenied() {
		t.Fatalf("write open = %v", errno)
	}
	handle, _, errno := node.Open(context.Background(), uint32(os.O_RDONLY))
	if errno != 0 {
		t.Fatal(errno)
	}
	file, ok := handle.(*fs.LoopbackFile)
	if !ok {
		t.Fatalf("handle type = %T", handle)
	}
	defer file.Release(context.Background())
	buffer := make([]byte, 128)
	result, errno := file.Read(context.Background(), buffer, 0)
	if errno != 0 {
		t.Fatal(errno)
	}
	data, errno := result.Bytes(buffer)
	if errno != 0 || string(data) != `{"type":"inquiry","id":"inquiry-1"}` {
		t.Fatalf("read = %q, %v", data, errno)
	}
}
