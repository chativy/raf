// Mount skills expose a creator-writable, agent-readable skill tree backed by .raf/skills.
package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

const mountSkillsDirName = "skills"

type mountSkillsNode struct {
	*fs.LoopbackNode
	control *controller
}

func mountSkillsPath(stateRoot string) string {
	return filepath.Join(stateRoot, ".raf", mountSkillsDirName)
}

func ensureMountSkills(stateRoot string) error {
	return os.MkdirAll(mountSkillsPath(stateRoot), 0o755)
}

func (n *mountSkillsNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if writeAccess(mask) && !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	return 0
}

func (n *mountSkillsNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if writeOpen(flags) && !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return nil, 0, accessDenied()
	}
	return n.LoopbackNode.Open(ctx, flags)
}

func (n *mountSkillsNode) Setattr(
	ctx context.Context,
	handle fs.FileHandle,
	input *fuse.SetAttrIn,
	out *fuse.AttrOut,
) syscall.Errno {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	return n.LoopbackNode.Setattr(ctx, handle, input, out)
}

func (n *mountSkillsNode) Mkdir(
	ctx context.Context,
	name string,
	mode uint32,
	out *fuse.EntryOut,
) (*fs.Inode, syscall.Errno) {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return nil, accessDenied()
	}
	return n.LoopbackNode.Mkdir(ctx, name, mode, out)
}

func (n *mountSkillsNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	return n.LoopbackNode.Rmdir(ctx, name)
}

func (n *mountSkillsNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	return n.LoopbackNode.Unlink(ctx, name)
}

func (n *mountSkillsNode) Rename(
	ctx context.Context,
	name string,
	newParent fs.InodeEmbedder,
	newName string,
	flags uint32,
) syscall.Errno {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return accessDenied()
	}
	return n.LoopbackNode.Rename(ctx, name, newParent, newName, flags)
}

func (n *mountSkillsNode) Create(
	ctx context.Context,
	name string,
	flags uint32,
	mode uint32,
	out *fuse.EntryOut,
) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return nil, nil, 0, accessDenied()
	}
	return n.LoopbackNode.Create(ctx, name, flags, mode, out)
}

func (n *mountSkillsNode) Symlink(
	ctx context.Context,
	target string,
	name string,
	out *fuse.EntryOut,
) (*fs.Inode, syscall.Errno) {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return nil, accessDenied()
	}
	return n.LoopbackNode.Symlink(ctx, target, name, out)
}

func (n *mountSkillsNode) Link(
	ctx context.Context,
	target fs.InodeEmbedder,
	name string,
	out *fuse.EntryOut,
) (*fs.Inode, syscall.Errno) {
	if !n.control.identities.IsAdmin(n.control.callerUID(ctx)) {
		return nil, accessDenied()
	}
	return n.LoopbackNode.Link(ctx, target, name, out)
}
