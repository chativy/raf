// Cancel controls accept one write-close reason without retaining readable content.
package mountfs

import (
	"context"
	"strings"
	"sync"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type cancelNode struct {
	fs.Inode
	agentPath string
	agentDir  string
	control   *controller
}

func (n *cancelNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.canCancel(ctx, n.agentPath) {
		return 0
	}
	return accessDenied()
}

func (n *cancelNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.canCancel(ctx, n.agentPath) {
		return accessDenied()
	}
	out.Attr.Mode = fuse.S_IFREG | 0o600
	out.Attr.Size = 0
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *cancelNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.canCancel(ctx, n.agentPath) {
		return nil, 0, accessDenied()
	}
	access := flags & syscall.O_ACCMODE
	return &cancelHandle{
		node:      n,
		agentPath: n.agentPath,
		agentDir:  n.agentDir,
		control:   n.control,
		callerUID: n.control.callerUID(ctx),
		writable:  access == syscall.O_WRONLY || access == syscall.O_RDWR,
	}, fuse.FOPEN_DIRECT_IO | fuse.FOPEN_PURGE_ATTR | fuse.FOPEN_PURGE_UBC, 0
}

func (n *cancelNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	return n.Getattr(ctx, handle, out)
}

type cancelHandle struct {
	mu        sync.Mutex
	node      *cancelNode
	agentPath string
	agentDir  string
	control   *controller
	callerUID uint32
	writable  bool
	buffer    []byte
	committed bool
	commitErr error
}

func (h *cancelHandle) Read(context.Context, []byte, int64) (fuse.ReadResult, syscall.Errno) {
	return fuse.ReadResultData(nil), 0
}

func (h *cancelHandle) Write(ctx context.Context, data []byte, offset int64) (uint32, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.writable || !h.control.identities.CanAccess(h.agentPath, h.callerUID, true) {
		return 0, accessDenied()
	}
	if offset < 0 || int64(len(data)) > int64(^uint(0)>>1)-offset {
		return 0, syscall.EINVAL
	}
	end := int(offset) + len(data)
	if end > len(h.buffer) {
		h.buffer = append(h.buffer, make([]byte, end-len(h.buffer))...)
	}
	copy(h.buffer[int(offset):], data)
	return uint32(len(data)), 0
}

func (h *cancelHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.committed {
		return fs.ToErrno(h.commitErr)
	}
	h.committed = true
	if !h.writable || !h.control.identities.CanAccess(h.agentPath, h.callerUID, true) {
		return 0
	}
	reason := strings.TrimSpace(string(h.buffer))
	h.buffer = nil
	h.commitErr = h.control.commitCancel(h.agentPath, h.agentDir, reason, h.callerUID)
	if h.node != nil {
		if errno := h.node.NotifyContent(0, 0); errno != 0 && h.commitErr == nil {
			h.commitErr = errno
		}
		if name, parent := h.node.Parent(); parent != nil {
			if errno := parent.NotifyEntry(name); errno != 0 && h.commitErr == nil {
				h.commitErr = errno
			}
		}
	}
	return fs.ToErrno(h.commitErr)
}

func (h *cancelHandle) Fsync(context.Context, uint32) syscall.Errno {
	return 0
}

func (h *cancelHandle) Getattr(context.Context, *fuse.AttrOut) syscall.Errno {
	return accessDenied()
}

func (h *cancelHandle) Release(ctx context.Context) syscall.Errno {
	return h.Flush(ctx)
}
