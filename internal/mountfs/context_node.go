// The context node exposes the committed provider messages as a read-only JSON file.
package mountfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

const minimumContextSizeHint uint64 = 1 << 20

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
	out.Attr.Mode = fuse.S_IFREG | 0o444
	size, err := n.control.contextSize(n.agentPath)
	if err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.Size = size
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
	data, err := os.ReadFile(contextSnapshotPath(n.control, n.agentPath))
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return &staticFileHandle{data: data}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *contextNode) Setattr(context.Context, fs.FileHandle, *fuse.SetAttrIn, *fuse.AttrOut) syscall.Errno {
	return syscall.EROFS
}

func (c *controller) contextSize(agentPath string) (uint64, error) {
	info, err := os.Stat(contextSnapshotPath(c, agentPath))
	if err == nil {
		return uint64(info.Size()), nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	return c.contextSizeHint(agentPath), nil
}

func (c *controller) contextSizeHint(agentPath string) uint64 {
	sessionRoot := filepath.Join(
		filepath.Dir(c.agentsRoot),
		".raf",
		"sessions",
		agent.StorageRelative(agentPath),
	)
	var size uint64
	_ = filepath.WalkDir(sessionRoot, func(path string, entry os.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err == nil {
			size += uint64(info.Size())
		}
		return nil
	})
	if size < minimumContextSizeHint {
		return minimumContextSizeHint
	}
	return size
}

func contextSnapshotPath(control *controller, agentPath string) string {
	return filepath.Join(
		filepath.Dir(control.agentsRoot),
		".raf",
		"contexts",
		agent.StorageRelative(agentPath)+".json",
	)
}
