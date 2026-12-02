// The crontab is an overlay file with a comments-only fallback when no physical file exists.
package mountfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/overlay"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type crontabNode struct {
	fs.Inode
	agentDir  string
	agentPath string
	control   *controller
}

func (n *crontabNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.authorized(ctx, n.agentPath, writeAccess(mask)) {
		return 0
	}
	return accessDenied()
}

func (n *crontabNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	info, err := crontabInfo(layers, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	if info == nil {
		out.Attr.Mode = fuse.S_IFREG | 0o600
		out.Attr.Size = uint64(len(agent.DefaultCrontab))
	} else {
		setStat(out, info)
	}
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *crontabNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, writeOpen(flags)) {
		return nil, 0, accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if _, err := layers.Stat(agent.CronFileName); errors.Is(err, os.ErrNotExist) {
		if !writeOpen(flags) {
			legacy, legacyErr := os.Open(filepath.Join(n.agentDir, agent.CronFileName))
			if legacyErr == nil {
				return fs.NewLoopbackFileFromOS(legacy), fuse.FOPEN_DIRECT_IO, 0
			}
			if !errors.Is(legacyErr, os.ErrNotExist) {
				return nil, 0, fs.ToErrno(legacyErr)
			}
			return &defaultCrontabHandle{data: []byte(agent.DefaultCrontab)}, fuse.FOPEN_DIRECT_IO, 0
		}
		if err := n.materialize(layers, flags&uint32(os.O_TRUNC) == 0); err != nil {
			return nil, 0, fs.ToErrno(err)
		}
	} else if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	file, err := layers.Open(agent.CronFileName, int(flags))
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if writeOpen(flags) {
		if err := n.control.identities.Adopt(
			n.agentPath,
			filepath.Join(layers.Upper, agent.CronFileName),
		); err != nil {
			file.Close()
			return nil, 0, fs.ToErrno(err)
		}
	}
	return newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags),
		fuse.FOPEN_DIRECT_IO, 0
}

func (n *crontabNode) Setattr(
	ctx context.Context,
	handle fs.FileHandle,
	input *fuse.SetAttrIn,
	out *fuse.AttrOut,
) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	if _, err := layers.Stat(agent.CronFileName); errors.Is(err, os.ErrNotExist) {
		if err := n.materialize(layers, true); err != nil {
			return fs.ToErrno(err)
		}
	} else if err != nil {
		return fs.ToErrno(err)
	}
	path := filepath.Join(layers.Upper, agent.CronFileName)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := file.Close(); err != nil {
		return fs.ToErrno(err)
	}
	if size, changesSize := input.GetSize(); changesSize {
		if err := os.Truncate(path, int64(size)); err != nil {
			return fs.ToErrno(err)
		}
	}
	return n.Getattr(ctx, handle, out)
}

func (n *crontabNode) materialize(layers overlay.Layers, includeFallback bool) error {
	content := []byte(nil)
	if includeFallback {
		content = []byte(agent.DefaultCrontab)
		if data, err := os.ReadFile(filepath.Join(n.agentDir, agent.CronFileName)); err == nil {
			content = data
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	file, err := layers.Create(
		".",
		agent.CronFileName,
		os.O_CREATE|os.O_EXCL|os.O_WRONLY,
		0o600,
	)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if len(content) > 0 {
		if _, err := file.Write(content); err != nil {
			file.Close()
			return err
		}
	}
	if err := file.Close(); err != nil {
		return err
	}
	return n.control.identities.Adopt(
		n.agentPath,
		filepath.Join(layers.Upper, agent.CronFileName),
	)
}

type defaultCrontabHandle struct {
	data []byte
}

func (h *defaultCrontabHandle) Read(
	_ context.Context,
	destination []byte,
	offset int64,
) (fuse.ReadResult, syscall.Errno) {
	if offset < 0 {
		return nil, syscall.EINVAL
	}
	start := min(int(offset), len(h.data))
	end := min(start+len(destination), len(h.data))
	return fuse.ReadResultData(h.data[start:end]), 0
}

func (h *defaultCrontabHandle) Release(context.Context) syscall.Errno {
	return 0
}

func crontabInfo(layers overlay.Layers, agentDir string) (os.FileInfo, error) {
	info, err := layers.Stat(agent.CronFileName)
	if err == nil {
		return info, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	info, err = os.Lstat(filepath.Join(agentDir, agent.CronFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return info, err
}
