// Link nodes expose virtual symlinks backed by no writable filesystem entry.
package mountfs

import (
	"context"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type linkNode struct {
	fs.Inode
	target string
}

func (n *linkNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Attr.Mode = fuse.S_IFLNK | 0o777
	out.Attr.Size = uint64(len(n.target))
	return 0
}

func (n *linkNode) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	return []byte(n.target), 0
}
