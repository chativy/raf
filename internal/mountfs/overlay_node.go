// Overlay nodes expose merged lower and upper entries through go-fuse.
package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"syscall"

	"github.com/chativy/raf/internal/overlay"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type overlayNode struct {
	fs.Inode
	relative    string
	overlayRoot *fs.Inode
	agentDir    string
	agentPath   string
	control     *controller
}

func newOverlayNode(agentDir, agentPath string, control *controller) *overlayNode {
	return &overlayNode{relative: ".", agentDir: agentDir, agentPath: agentPath, control: control}
}

func (n *overlayNode) OnAdd(context.Context) {
	if n.overlayRoot == nil {
		n.overlayRoot = &n.Inode
	}
}

func (n *overlayNode) agentIdentityPath() string {
	return n.agentPath
}

func (n *overlayNode) relativePath() string {
	if n.overlayRoot == nil {
		return n.relative
	}
	relative := n.Path(n.overlayRoot)
	if relative == "" {
		return "."
	}
	return relative
}

func (n *overlayNode) currentLayers() (overlay.Layers, error) {
	return n.control.layersFor(n.agentPath, n.agentDir)
}

func (n *overlayNode) checkPathMode(
	ctx context.Context,
	layers overlay.Layers,
	relative string,
	mask uint32,
) syscall.Errno {
	info, err := layers.Stat(relative)
	if err != nil {
		return fs.ToErrno(err)
	}
	if !n.control.modeAccessAllowed(ctx, n.agentPath, info, mask) {
		return accessDenied()
	}
	return 0
}

func openAccessMask(flags uint32) uint32 {
	var mask uint32
	switch flags & syscall.O_ACCMODE {
	case syscall.O_RDONLY:
		mask = accessRead
	case syscall.O_WRONLY:
		mask = accessWrite
	case syscall.O_RDWR:
		mask = accessRead | accessWrite
	}
	if flags&syscall.O_TRUNC != 0 {
		mask |= accessWrite
	}
	return mask
}

func (n *overlayNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	// FSKit also sends ACCESS before stat and unlink, so operation handlers
	// enforce file and parent modes without blocking those internal probes.
	if !n.control.authorized(ctx, n.agentPath, writeAccess(mask)) {
		return accessDenied()
	}
	return 0
}

func (n *overlayNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	info, err := layers.Stat(n.relativePath())
	if err != nil {
		return fs.ToErrno(err)
	}
	setStat(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *overlayNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return nil, accessDenied()
	}
	relative, err := childPath(n.relativePath(), name)
	if err != nil {
		return nil, syscall.EINVAL
	}
	layers, err := n.currentLayers()
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessExecute); errno != 0 {
		return nil, errno
	}
	info, err := layers.Stat(relative)
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	setEntry(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	child := &overlayNode{
		relative:    relative,
		overlayRoot: n.overlayRoot,
		agentDir:    n.agentDir,
		agentPath:   n.agentPath,
		control:     n.control,
	}
	return n.NewInode(ctx, child, stableAttr(info)), 0
}

func (n *overlayNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return nil, accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessRead|accessExecute); errno != 0 {
		return nil, errno
	}
	entries, err := layers.ReadDir(n.relativePath())
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	result := make([]fuse.DirEntry, 0, len(entries))
	for _, entry := range entries {
		result = append(result, fuse.DirEntry{
			Name: entry.Name,
			Mode: posixMode(entry.Mode),
		})
	}
	return fs.NewListDirStream(result), 0
}

func (n *overlayNode) OpendirHandle(
	ctx context.Context,
	flags uint32,
) (fs.FileHandle, uint32, syscall.Errno) {
	stream, errno := n.Readdir(ctx)
	if errno != 0 {
		return nil, 0, errno
	}
	return stream, directoryCachePurgeFlags, 0
}

func (n *overlayNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, writeOpen(flags)) {
		return nil, 0, accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	relative := n.relativePath()
	info, err := layers.Stat(relative)
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if !n.control.modeAccessAllowed(ctx, n.agentPath, info, openAccessMask(flags)) {
		return nil, 0, accessDenied()
	}
	file, err := layers.Open(relative, int(flags))
	if err != nil {
		return nil, 0, fs.ToErrno(err)
	}
	if writeOpen(flags) {
		if err := n.control.identities.Adopt(n.agentPath, filepath.Join(layers.Upper, relative)); err != nil {
			file.Close()
			return nil, 0, fs.ToErrno(err)
		}
	}
	return newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags), fuse.FOPEN_DIRECT_IO, 0
}

func (n *overlayNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return nil, nil, 0, accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return nil, nil, 0, fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessWrite|accessExecute); errno != 0 {
		return nil, nil, 0, errno
	}
	file, err := layers.Create(n.relativePath(), name, int(flags), mode)
	if err != nil {
		return nil, nil, 0, fs.ToErrno(err)
	}
	relative, err := childPath(n.relativePath(), name)
	if err != nil {
		file.Close()
		return nil, nil, 0, syscall.EINVAL
	}
	info, err := layers.Stat(relative)
	if err != nil {
		file.Close()
		return nil, nil, 0, fs.ToErrno(err)
	}
	setEntry(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	if err := n.control.identities.Adopt(n.agentPath, filepath.Join(layers.Upper, relative)); err != nil {
		file.Close()
		return nil, nil, 0, fs.ToErrno(err)
	}
	child := &overlayNode{
		relative:    relative,
		overlayRoot: n.overlayRoot,
		agentDir:    n.agentDir,
		agentPath:   n.agentPath,
		control:     n.control,
	}
	inode := n.NewInode(ctx, child, stableAttr(info))
	return inode, newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags), fuse.FOPEN_DIRECT_IO, 0
}

func (n *overlayNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return nil, accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessWrite|accessExecute); errno != 0 {
		return nil, errno
	}
	if err := layers.Mkdir(n.relativePath(), name, mode); err != nil {
		return nil, fs.ToErrno(err)
	}
	relative, err := childPath(n.relativePath(), name)
	if err != nil {
		return nil, syscall.EINVAL
	}
	info, err := layers.Stat(relative)
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	setEntry(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	if err := n.control.identities.Adopt(n.agentPath, filepath.Join(layers.Upper, relative)); err != nil {
		return nil, fs.ToErrno(err)
	}
	child := &overlayNode{
		relative:    relative,
		overlayRoot: n.overlayRoot,
		agentDir:    n.agentDir,
		agentPath:   n.agentPath,
		control:     n.control,
	}
	return n.NewInode(ctx, child, stableAttr(info)), 0
}

func (n *overlayNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	relative, err := childPath(n.relativePath(), name)
	if err != nil {
		return syscall.EINVAL
	}
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessWrite|accessExecute); errno != 0 {
		return errno
	}
	return fs.ToErrno(layers.RemoveFile(relative))
}

func (n *overlayNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	relative, err := childPath(n.relativePath(), name)
	if err != nil {
		return syscall.EINVAL
	}
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessWrite|accessExecute); errno != 0 {
		return errno
	}
	return fs.ToErrno(layers.RemoveDir(relative))
}

func (n *overlayNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	parent, ok := newParent.(*overlayNode)
	if !ok || !sameAgent(n.agentPath, parent.agentPath) {
		return syscall.EXDEV
	}
	oldRelative, err := childPath(n.relativePath(), name)
	if err != nil {
		return syscall.EINVAL
	}
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	if errno := n.checkPathMode(ctx, layers, n.relativePath(), accessWrite|accessExecute); errno != 0 {
		return errno
	}
	if errno := n.checkPathMode(ctx, layers, parent.relativePath(), accessWrite|accessExecute); errno != 0 {
		return errno
	}
	return fs.ToErrno(layers.Rename(oldRelative, parent.relativePath(), newName, flags))
}

func (n *overlayNode) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return nil, accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	target, err := layers.LinkTarget(n.relativePath())
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	return []byte(target), 0
}

func (n *overlayNode) Opendir(ctx context.Context) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	return n.checkPathMode(ctx, layers, n.relativePath(), accessRead|accessExecute)
}

func (n *overlayNode) Statfs(ctx context.Context, out *fuse.StatfsOut) syscall.Errno {
	var value syscall.Statfs_t
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := syscall.Statfs(layers.Lower, &value); err != nil {
		return fs.ToErrno(err)
	}
	out.FromStatfsT(&value)
	return 0
}

func (n *overlayNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	layers, err := n.currentLayers()
	if err != nil {
		return fs.ToErrno(err)
	}
	relative := n.relativePath()
	if err := layers.CopyUp(relative, false); err != nil {
		return fs.ToErrno(err)
	}
	path := filepath.Join(layers.Upper, relative)
	size, changesSize := input.GetSize()
	if changesSize {
		if err := os.Truncate(path, int64(size)); err != nil {
			return fs.ToErrno(err)
		}
	}
	if mode, changesMode := input.GetMode(); changesMode {
		if err := os.Chmod(path, os.FileMode(mode).Perm()); err != nil {
			return fs.ToErrno(err)
		}
	}
	atime, changesAtime := input.GetATime()
	mtime, changesMtime := input.GetMTime()
	if changesAtime || changesMtime {
		info, err := os.Lstat(path)
		if err != nil {
			return fs.ToErrno(err)
		}
		if !changesAtime {
			atime = info.ModTime()
		}
		if !changesMtime {
			mtime = info.ModTime()
		}
		if err := os.Chtimes(path, atime, mtime); err != nil {
			return fs.ToErrno(err)
		}
	}
	return n.Getattr(ctx, handle, out)
}

func childPath(parent, name string) (string, error) {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", syscall.EINVAL
	}
	if parent == "." {
		return name, nil
	}
	return filepath.Join(parent, name), nil
}

func setEntry(out *fuse.EntryOut, info os.FileInfo) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		out.Attr.FromStat(stat)
		return
	}
	out.Attr.Mode = posixMode(info.Mode())
	out.Attr.Size = uint64(info.Size())
}

func setStat(out *fuse.AttrOut, info os.FileInfo) {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		out.Attr.FromStat(stat)
		return
	}
	out.Attr.Mode = posixMode(info.Mode())
	out.Attr.Size = uint64(info.Size())
}

func stableAttr(info os.FileInfo) fs.StableAttr {
	result := fs.StableAttr{Mode: posixMode(info.Mode()) & syscall.S_IFMT}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		result.Ino = stat.Ino
	}
	return result
}

func posixMode(mode os.FileMode) uint32 {
	result := uint32(mode.Perm())
	switch {
	case mode.IsDir():
		result |= syscall.S_IFDIR
	case mode&os.ModeSymlink != 0:
		result |= syscall.S_IFLNK
	case mode&os.ModeNamedPipe != 0:
		result |= syscall.S_IFIFO
	case mode&os.ModeSocket != 0:
		result |= syscall.S_IFSOCK
	default:
		result |= syscall.S_IFREG
	}
	return result
}
