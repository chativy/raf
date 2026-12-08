// The context node exposes the committed provider messages as a read-only JSON file.
package mountfs

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type contextNode struct {
	fs.Inode
	agentPath string
	control   *controller
}

func (n *contextNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if writeAccess(mask) {
		return syscall.EROFS
	}
	if n.control.authorized(ctx, n.agentPath, false) {
		return 0
	}
	return accessDenied()
}

func (n *contextNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	data, err := n.control.readContext(n.agentPath)
	if err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.Mode = fuse.S_IFREG | 0o444
	out.Attr.Size = uint64(len(data))
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *contextNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if writeOpen(flags) {
		return nil, 0, syscall.EROFS
	}
	if !n.control.authorized(ctx, n.agentPath, false) {
		return nil, 0, accessDenied()
	}
	data, err := n.control.readContext(n.agentPath)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return &staticFileHandle{data: data}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *contextNode) Setattr(context.Context, fs.FileHandle, *fuse.SetAttrIn, *fuse.AttrOut) syscall.Errno {
	return syscall.EROFS
}

func (c *controller) readContext(agentPath string) ([]byte, error) {
	socketPath := filepath.Join(filepath.Dir(c.agentsRoot), ".raf", "bridge.sock")
	connection, err := net.DialTimeout("unix", socketPath, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("connect to bridge: %w", err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return nil, fmt.Errorf("set bridge deadline: %w", err)
	}
	if err := json.NewEncoder(connection).Encode(map[string]string{
		"action":  "context",
		"agentId": agentPath,
	}); err != nil {
		return nil, fmt.Errorf("request agent context: %w", err)
	}
	var response struct {
		Context string `json:"context"`
		Error   string `json:"error"`
	}
	if err := json.NewDecoder(bufio.NewReader(connection)).Decode(&response); err != nil {
		return nil, fmt.Errorf("decode agent context: %w", err)
	}
	if response.Error != "" {
		return nil, fmt.Errorf("read agent context: %s", response.Error)
	}
	return []byte(response.Context), nil
}
