// Template bootstrap files persist a lower path and import the template prompt after close.
package mountfs

import (
	"context"
	"os"
	"sync"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type templateNode struct {
	fs.Inode
	agentPath string
	agentDir  string
	path      string
	control   *controller
}

func (n *templateNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.authorized(ctx, n.agentPath, writeAccess(mask)) {
		return 0
	}
	return accessDenied()
}

func (n *templateNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	info, err := os.Lstat(n.path)
	if err != nil {
		return fs.ToErrno(err)
	}
	setStat(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *templateNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, writeOpen(flags)) {
		return nil, 0, accessDenied()
	}
	file, err := os.OpenFile(n.path, int(flags), 0o600)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return &templateHandle{
		file:       file,
		agentPath:  n.agentPath,
		agentDir:   n.agentDir,
		controller: n.control,
		callerUID:  n.control.callerUID(ctx),
	}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *templateNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	if size, changesSize := input.GetSize(); changesSize {
		if err := os.Truncate(n.path, int64(size)); err != nil {
			return fs.ToErrno(err)
		}
	}
	if mode, changesMode := input.GetMode(); changesMode {
		if err := os.Chmod(n.path, os.FileMode(mode).Perm()); err != nil {
			return fs.ToErrno(err)
		}
	}
	return n.Getattr(ctx, handle, out)
}

type templateHandle struct {
	mu         sync.Mutex
	file       *os.File
	agentPath  string
	agentDir   string
	controller *controller
	callerUID  uint32
	dirty      bool
	committed  bool
	commitErr  error
}

func (h *templateHandle) Read(ctx context.Context, destination []byte, offset int64) (fuse.ReadResult, syscall.Errno) {
	count, err := h.file.ReadAt(destination, offset)
	if err != nil && count == 0 {
		return nil, fs.ToErrno(err)
	}
	data := append([]byte(nil), destination[:count]...)
	return fuse.ReadResultData(data), 0
}

func (h *templateHandle) Write(ctx context.Context, data []byte, offset int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.controller.identities.CanAccess(h.agentPath, h.callerUID, true) {
		return 0, accessDenied()
	}
	count, err := h.file.WriteAt(data, offset)
	if count > 0 {
		h.dirty = true
	}
	return uint32(count), fs.ToErrno(err)
}

func (h *templateHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.committed {
		return fs.ToErrno(h.commitErr)
	}
	h.committed = true
	if !h.dirty {
		return 0
	}
	if err := h.file.Sync(); err != nil {
		h.commitErr = err
		return fs.ToErrno(err)
	}
	data, err := os.ReadFile(h.file.Name())
	if err == nil {
		h.commitErr = h.controller.commitTemplate(h.agentPath, h.agentDir, string(data), h.callerUID)
	}
	return fs.ToErrno(h.commitErr)
}

func (h *templateHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	if !h.controller.identities.CanAccess(h.agentPath, h.callerUID, true) {
		return accessDenied()
	}
	return fs.ToErrno(h.file.Sync())
}

func (h *templateHandle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	info, err := h.file.Stat()
	if err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.FromStat(info.Sys().(*syscall.Stat_t))
	applyOwner(&out.Attr, h.controller.owner(h.agentPath))
	return 0
}

func (h *templateHandle) Release(ctx context.Context) syscall.Errno {
	errno := h.Flush(ctx)
	closeErr := h.file.Close()
	if errno != 0 {
		return errno
	}
	return fs.ToErrno(closeErr)
}
