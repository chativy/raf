// Config nodes expose defaults and an upper-layer override as one writable file.
package mountfs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/overlay"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type configNode struct {
	fs.Inode
	agentPath string
	agentDir  string
	control   *controller
}

func (n *configNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.authorized(ctx, n.agentPath, writeAccess(mask)) {
		return 0
	}
	return accessDenied()
}

func (n *configNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	info, err := layers.Stat(agent.ConfigFileName)
	if errors.Is(err, os.ErrNotExist) {
		data, err := defaultConfigData()
		if err != nil {
			return fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		out.Attr.Size = uint64(len(data))
	} else if err != nil {
		return fs.ToErrno(err)
	} else {
		setStat(out, info)
	}
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *configNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, writeOpen(flags)) {
		return nil, 0, accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if _, err := layers.Stat(agent.ConfigFileName); errors.Is(err, os.ErrNotExist) {
		if !writeOpen(flags) {
			data, err := defaultConfigData()
			if err != nil {
				return nil, 0, fs.ToErrno(err)
			}
			return &staticFileHandle{data: data}, fuse.FOPEN_DIRECT_IO, 0
		}
		if err := n.materialize(layers, flags&uint32(os.O_TRUNC) == 0); err != nil {
			return nil, 0, fs.ToErrno(err)
		}
	} else if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	file, err := layers.Open(agent.ConfigFileName, int(flags))
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if writeOpen(flags) {
		if err := n.control.identities.Adopt(
			n.agentPath,
			filepath.Join(layers.Upper, agent.ConfigFileName),
		); err != nil {
			file.Close()
			return nil, 0, fs.ToErrno(err)
		}
	}
	return newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags),
		fuse.FOPEN_DIRECT_IO, 0
}

func (n *configNode) Setattr(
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
	if _, err := layers.Stat(agent.ConfigFileName); errors.Is(err, os.ErrNotExist) {
		if err := n.materialize(layers, true); err != nil {
			return fs.ToErrno(err)
		}
	} else if err != nil {
		return fs.ToErrno(err)
	}
	if err := layers.CopyUp(agent.ConfigFileName, false); err != nil {
		return fs.ToErrno(err)
	}
	path := filepath.Join(layers.Upper, agent.ConfigFileName)
	if size, changesSize := input.GetSize(); changesSize {
		if err := os.Truncate(path, int64(size)); err != nil {
			return fs.ToErrno(err)
		}
	}
	if mode, changesMode := input.GetMode(); changesMode {
		if err := os.Chmod(path, os.FileMode(mode).Perm()); err != nil {
			return fs.ToErrno(err)
		}
	}
	return n.Getattr(ctx, handle, out)
}

func (n *configNode) materialize(layers overlay.Layers, includeDefaults bool) error {
	content := []byte(nil)
	if includeDefaults {
		data, err := defaultConfigData()
		if err != nil {
			return err
		}
		content = data
	}
	file, err := layers.Create(
		".",
		agent.ConfigFileName,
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
		filepath.Join(layers.Upper, agent.ConfigFileName),
	)
}

func defaultConfigData() ([]byte, error) {
	data, err := json.MarshalIndent(agent.DefaultConfig(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
