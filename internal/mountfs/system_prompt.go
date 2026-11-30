// The mount system prompt is a persistent regular file backed by .raf/system.md.
package mountfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

const mountSystemPromptFileName = "system.md"

type systemPromptNode struct {
	fs.Inode
	path    string
	control *controller
}

func mountSystemPromptPath(stateRoot string) string {
	return filepath.Join(stateRoot, ".raf", mountSystemPromptFileName)
}

func ensureMountSystemPrompt(stateRoot string) error {
	path := mountSystemPromptPath(stateRoot)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := ensureEmptyFile(path, 0o644); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}

func (n *systemPromptNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if mask&accessExecute != 0 {
		return accessDenied()
	}
	if writeAccess(mask) && !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	return 0
}

func (n *systemPromptNode) Getattr(_ context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	out.Attr.Mode = fuse.S_IFREG | 0o644
	out.Attr.Nlink = 1
	out.Attr.Uid = n.control.adminUID
	out.Attr.Gid = n.control.adminUID
	info, err := os.Stat(n.path)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		return fs.ToErrno(err)
	}
	out.Attr.Size = uint64(info.Size())
	out.Attr.Mtime = uint64(info.ModTime().Unix())
	return 0
}

func (n *systemPromptNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if writeOpen(flags) && !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return nil, 0, accessDenied()
	}
	if err := os.MkdirAll(filepath.Dir(n.path), 0o700); err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	file, err := os.OpenFile(n.path, int(flags), 0o644)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	return fs.NewLoopbackFileFromOS(file), fuse.FOPEN_DIRECT_IO | fuse.FOPEN_PURGE_ATTR, 0
}

func (n *systemPromptNode) Setattr(
	ctx context.Context,
	handle fs.FileHandle,
	input *fuse.SetAttrIn,
	out *fuse.AttrOut,
) syscall.Errno {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	file, err := os.OpenFile(n.path, os.O_CREATE|os.O_WRONLY, 0o644)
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
	return n.Getattr(ctx, handle, out)
}
