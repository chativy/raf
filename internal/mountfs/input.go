// Write-close input controls accept messages while exposing no readable contents.
package mountfs

import (
	"context"
	"strings"
	"sync"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type inputNode struct {
	fs.Inode
	agentPath string
	agentDir  string
	kind      controlMessageKind
	control   *controller
}

type controlMessageKind string

func (n *inputNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.allowed(ctx) {
		return 0
	}
	return accessDenied()
}

func (n *inputNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.allowed(ctx) {
		return accessDenied()
	}
	out.Attr.Mode = fuse.S_IFREG | 0o600
	out.Attr.Size = 0
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *inputNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.allowed(ctx) {
		return nil, 0, accessDenied()
	}
	access := flags & syscall.O_ACCMODE
	return &inputHandle{
		node:      n,
		agentPath: n.agentPath,
		agentDir:  n.agentDir,
		kind:      n.kind,
		control:   n.control,
		callerUID: n.control.callerUID(ctx),
		writable:  access == syscall.O_WRONLY || access == syscall.O_RDWR,
	}, fuse.FOPEN_DIRECT_IO | fuse.FOPEN_PURGE_ATTR | fuse.FOPEN_PURGE_UBC, 0
}

func (n *inputNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	return n.Getattr(ctx, handle, out)
}

type inputHandle struct {
	mu        sync.Mutex
	node      *inputNode
	agentPath string
	agentDir  string
	kind      controlMessageKind
	control   *controller
	callerUID uint32
	writable  bool
	buffer    []byte
	committed bool
	commitErr error
}

func (h *inputHandle) Read(ctx context.Context, destination []byte, offset int64) (fuse.ReadResult, syscall.Errno) {
	return fuse.ReadResultData(nil), 0
}

func (h *inputHandle) Write(ctx context.Context, data []byte, offset int64) (uint32, syscall.Errno) {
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

func (h *inputHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.committed {
		return fs.ToErrno(h.commitErr)
	}
	h.committed = true
	if !h.writable {
		return 0
	}
	if !h.control.identities.CanAccess(h.agentPath, h.callerUID, true) {
		h.commitErr = accessDenied()
		h.buffer = nil
		return fs.ToErrno(h.commitErr)
	}
	text := strings.TrimSpace(string(h.buffer))
	h.buffer = nil
	if h.kind == "cancel" {
		h.commitErr = h.control.commitCancel(h.agentPath, h.agentDir, text, h.callerUID)
	} else if text != "" {
		h.commitErr = h.control.commitInput(h.agentPath, h.agentDir, text, h.callerUID)
	}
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

func (n *inputNode) allowed(ctx context.Context) bool {
	if n.kind == "cancel" {
		return n.control.canCancel(ctx, n.agentPath)
	}
	return n.control.canInput(ctx, n.agentPath, n.agentDir)
}

func (h *inputHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	return 0
}

func (h *inputHandle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	out.Attr.Mode = fuse.S_IFREG | 0o600
	out.Attr.Size = 0
	applyOwner(&out.Attr, h.control.owner(h.agentPath))
	return 0
}

func (h *inputHandle) Release(ctx context.Context) syscall.Errno {
	return h.Flush(ctx)
}
