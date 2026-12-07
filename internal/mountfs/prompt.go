// The prompt node persists preparation text without starting a model run.
package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type promptNode struct {
	fs.Inode
	agentPath string
	agentDir  string
	path      string
	control   *controller
}

func (n *promptNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.authorized(ctx, n.agentPath, writeAccess(mask)) {
		return 0
	}
	return accessDenied()
}

func (n *promptNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	info, err := os.Lstat(n.path)
	if err == nil {
		setStat(out, info)
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return 0
	}
	if !os.IsNotExist(err) {
		return fs.ToErrno(err)
	}
	out.Attr.Mode = fuse.S_IFREG | 0o600
	out.Attr.Size = 0
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *promptNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, writeOpen(flags)) {
		return nil, 0, accessDenied()
	}
	if info, err := os.Lstat(n.path); err == nil && info.IsDir() {
		return nil, 0, syscall.EISDIR
	}
	file, err := os.OpenFile(n.path, int(flags), 0o600)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return &promptHandle{
		file:       file,
		path:       n.path,
		agentPath:  n.agentPath,
		agentDir:   n.agentDir,
		controller: n.control,
		callerUID:  n.control.callerUID(ctx),
	}, fuse.FOPEN_DIRECT_IO, 0
}

func (n *promptNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	file, err := os.OpenFile(n.path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := file.Close(); err != nil {
		return fs.ToErrno(err)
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
	atime, changesAtime := input.GetATime()
	mtime, changesMtime := input.GetMTime()
	if changesAtime || changesMtime {
		info, err := os.Stat(n.path)
		if err != nil {
			return fs.ToErrno(err)
		}
		if !changesAtime {
			atime = info.ModTime()
		}
		if !changesMtime {
			mtime = info.ModTime()
		}
		if err := os.Chtimes(n.path, atime, mtime); err != nil {
			return fs.ToErrno(err)
		}
	}
	return n.Getattr(ctx, nil, out)
}

type promptHandle struct {
	mu         sync.Mutex
	file       *os.File
	path       string
	agentPath  string
	agentDir   string
	controller *controller
	callerUID  uint32
	dirty      bool
	committed  bool
	commitErr  error
}

func (h *promptHandle) Read(ctx context.Context, destination []byte, offset int64) (fuse.ReadResult, syscall.Errno) {
	count, err := h.file.ReadAt(destination, offset)
	if err != nil && count == 0 {
		return nil, fs.ToErrno(err)
	}
	data := append([]byte(nil), destination[:count]...)
	return fuse.ReadResultData(data), 0
}

func (h *promptHandle) Write(ctx context.Context, data []byte, offset int64) (uint32, syscall.Errno) {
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

func (h *promptHandle) Flush(ctx context.Context) syscall.Errno {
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
	text, err := os.ReadFile(h.path)
	if err == nil {
		err = h.controller.commitPrompt(h.agentPath, h.agentDir, string(text), h.callerUID)
	}
	h.commitErr = err
	return fs.ToErrno(err)
}

func (h *promptHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	if !h.controller.identities.CanAccess(h.agentPath, h.callerUID, true) {
		return accessDenied()
	}
	return fs.ToErrno(h.file.Sync())
}

func (h *promptHandle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	info, err := h.file.Stat()
	if err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.FromStat(info.Sys().(*syscall.Stat_t))
	applyOwner(&out.Attr, h.controller.owner(h.agentPath))
	return 0
}

func (h *promptHandle) Release(ctx context.Context) syscall.Errno {
	errno := h.Flush(ctx)
	closeErr := h.file.Close()
	if errno != 0 {
		return errno
	}
	return fs.ToErrno(closeErr)
}

func promptPath(agentDir string) string {
	return filepath.Join(agentDir, "prompt")
}
