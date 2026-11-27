// Secured nodes enforce job identity access on ordinary backing files.
package mountfs

import (
	"context"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type securedNode struct {
	*fs.LoopbackNode
	jobPath string
	control *controller
}

type inquiryNode struct {
	*securedNode
	jobDir string
}

func (n *inquiryNode) visible() bool {
	return n.control.inquiryVisible(n.jobDir)
}

func (n *inquiryNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if !n.visible() {
		return syscall.ENOENT
	}
	return n.securedNode.Access(ctx, mask)
}

func (n *inquiryNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.visible() {
		return syscall.ENOENT
	}
	return n.securedNode.Getattr(ctx, handle, out)
}

func (n *inquiryNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.visible() {
		return nil, 0, syscall.ENOENT
	}
	return n.securedNode.Open(ctx, flags)
}

func (n *inquiryNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.visible() {
		return syscall.ENOENT
	}
	return n.securedNode.Setattr(ctx, handle, input, out)
}

func (n *securedNode) jobIdentityPath() string {
	return n.jobPath
}

func (n *securedNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.authorized(ctx, n.jobPath, writeAccess(mask)) {
		return 0
	}
	if mask&accessWrite == 0 && n.control.canTraverse(ctx, n.jobPath) {
		return 0
	}
	return accessDenied()
}

func (n *securedNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, false) {
		return accessDenied()
	}
	errno := n.LoopbackNode.Getattr(ctx, handle, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
	}
	return errno
}

func (n *securedNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, false) {
		return nil, accessDenied()
	}
	child, errno := n.LoopbackNode.Lookup(ctx, name, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
	}
	return child, errno
}

func (n *securedNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, false) {
		return nil, accessDenied()
	}
	return n.LoopbackNode.Readdir(ctx)
}

func (n *securedNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, writeOpen(flags)) {
		return nil, 0, accessDenied()
	}
	handle, fuseFlags, errno := n.LoopbackNode.Open(ctx, flags)
	if errno != 0 {
		return nil, 0, errno
	}
	file, ok := handle.(*fs.LoopbackFile)
	if !ok {
		return handle, fuseFlags, 0
	}
	return newAuthorizedFile(file, n.jobPath, n.control, flags), fuseFlags, 0
}

func (n *securedNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return nil, nil, 0, accessDenied()
	}
	child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
	}
	if file, ok := handle.(*fs.LoopbackFile); ok {
		handle = newAuthorizedFile(file, n.jobPath, n.control, flags)
	}
	return child, handle, fuseFlags, errno
}

func (n *securedNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return nil, accessDenied()
	}
	child, errno := n.LoopbackNode.Mkdir(ctx, name, mode, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
	}
	return child, errno
}

func (n *securedNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	return n.LoopbackNode.Unlink(ctx, name)
}

func (n *securedNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	return n.LoopbackNode.Rmdir(ctx, name)
}

func (n *securedNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	destination, ok := destinationJob(newParent)
	if !ok || !sameJob(n.jobPath, destination) {
		return syscall.EXDEV
	}
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	return n.LoopbackNode.Rename(ctx, name, newParent, newName, flags)
}

func (n *securedNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	errno := n.LoopbackNode.Setattr(ctx, handle, withoutOwnerChanges(input), out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
	}
	return errno
}
