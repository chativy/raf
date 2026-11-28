// The inquiry node exposes the current agent question as a read-only file.
package mountfs

import (
	"context"
	"os"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type inquiryNode struct {
	fs.Inode
	agentPath string
	agentDir  string
	control   *controller
}

func (n *inquiryNode) visible() bool {
	return n.control.inquiryVisible(n.agentDir)
}

func (n *inquiryNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if !n.visible() {
		return syscall.ENOENT
	}
	if writeAccess(mask) || !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	return 0
}

func (n *inquiryNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.visible() || !n.control.authorized(ctx, n.agentPath, false) {
		return syscall.ENOENT
	}
	info, err := os.Lstat(agent.InquiryDataPath(n.agentDir))
	if err != nil {
		return fs.ToErrno(err)
	}
	setStat(out, info)
	out.Attr.Mode &^= 0o222
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *inquiryNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.visible() {
		return nil, 0, syscall.ENOENT
	}
	if writeOpen(flags) || !n.control.authorized(ctx, n.agentPath, false) {
		return nil, 0, accessDenied()
	}
	file, err := os.Open(agent.InquiryDataPath(n.agentDir))
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return fs.NewLoopbackFileFromOS(file), fuse.FOPEN_DIRECT_IO, 0
}

func (n *inquiryNode) Setattr(context.Context, fs.FileHandle, *fuse.SetAttrIn, *fuse.AttrOut) syscall.Errno {
	if !n.visible() {
		return syscall.ENOENT
	}
	return accessDenied()
}
