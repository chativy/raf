// The status view groups canonical agents into read-only nested status trees.
package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type statusViewNode struct {
	fs.Inode
	control *controller
}

func (n *statusViewNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	value, err := status.Parse(name)
	if err != nil {
		return nil, syscall.ENOENT
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	child := &statusDirectoryNode{control: n.control, value: value}
	return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *statusViewNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries := make([]fuse.DirEntry, 0, len(status.All))
	for _, value := range status.All {
		entries = append(entries, fuse.DirEntry{Name: string(value), Mode: fuse.S_IFDIR | 0o555})
	}
	return fs.NewListDirStream(entries), 0
}

func (n *statusViewNode) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EROFS
}

func (n *statusViewNode) Mkdir(context.Context, string, uint32, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, syscall.EROFS
}

func (n *statusViewNode) Unlink(context.Context, string) syscall.Errno {
	return syscall.EROFS
}

func (n *statusViewNode) Rmdir(context.Context, string) syscall.Errno {
	return syscall.EROFS
}

func (n *statusViewNode) Rename(context.Context, string, fs.InodeEmbedder, string, uint32) syscall.Errno {
	return syscall.EROFS
}

type statusDirectoryNode struct {
	fs.Inode
	control *controller
	value   status.Status
	prefix  string
}

func (n *statusDirectoryNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if name == ".agent" {
		if n.prefix == "" || !n.visible(ctx, n.prefix) {
			return nil, syscall.ENOENT
		}
		target := n.linkTarget(n.prefix)
		out.Attr.Mode = fuse.S_IFLNK | 0o777
		out.Attr.Size = uint64(len(target))
		return n.NewInode(ctx, &linkNode{target: target}, fs.StableAttr{Mode: fuse.S_IFLNK}), 0
	}
	if err := agent.ValidateID(name); err != nil {
		return nil, syscall.ENOENT
	}
	prefix := name
	if n.prefix != "" {
		prefix = filepath.Join(n.prefix, name)
	}
	if !n.hasVisibleDescendant(ctx, prefix) {
		return nil, syscall.ENOENT
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	child := &statusDirectoryNode{control: n.control, value: n.value, prefix: prefix}
	return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *statusDirectoryNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	names := make(map[string]struct{})
	if n.prefix != "" && n.visible(ctx, n.prefix) {
		names[".agent"] = struct{}{}
	}
	for _, record := range n.visibleAgents(ctx) {
		if n.prefix != "" && !strings.HasPrefix(record.Path, n.prefix+string(filepath.Separator)) {
			continue
		}
		relative := record.Path
		if n.prefix != "" {
			relative = strings.TrimPrefix(record.Path, n.prefix+string(filepath.Separator))
		}
		name := strings.Split(relative, string(filepath.Separator))[0]
		names[name] = struct{}{}
	}
	result := make([]fuse.DirEntry, 0, len(names))
	for name := range names {
		mode := uint32(fuse.S_IFDIR | 0o555)
		if name == ".agent" {
			mode = fuse.S_IFLNK | 0o777
		}
		result = append(result, fuse.DirEntry{Name: name, Mode: mode})
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return fs.NewListDirStream(result), 0
}

func (n *statusDirectoryNode) visible(ctx context.Context, agentPath string) bool {
	agentDir := agent.StoragePath(n.control.agentsRoot, agentPath)
	if info, err := os.Stat(agentDir); err != nil || !info.IsDir() {
		return false
	}
	record, err := status.Read(agentDir)
	return err == nil && record.Status == n.value && n.control.authorized(ctx, agentPath, false)
}

func (n *statusDirectoryNode) hasVisibleDescendant(ctx context.Context, prefix string) bool {
	for _, record := range n.visibleAgents(ctx) {
		if record.Path == prefix || strings.HasPrefix(record.Path, prefix+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (n *statusDirectoryNode) visibleAgents(ctx context.Context) []identity.Record {
	records := n.control.identities.Records()
	result := make([]identity.Record, 0, len(records))
	for _, record := range records {
		if n.visible(ctx, record.Path) {
			result = append(result, record)
		}
	}
	return result
}

func (n *statusDirectoryNode) linkTarget(agentPath string) string {
	depth := 2
	if n.prefix != "" {
		depth += len(strings.Split(n.prefix, string(filepath.Separator)))
	}
	return strings.Repeat("../", depth) + filepath.Join("agents", agent.StorageRelative(agentPath))
}

func (n *statusDirectoryNode) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EROFS
}

func (n *statusDirectoryNode) Mkdir(context.Context, string, uint32, *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return nil, syscall.EROFS
}

func (n *statusDirectoryNode) Unlink(context.Context, string) syscall.Errno {
	return syscall.EROFS
}

func (n *statusDirectoryNode) Rmdir(context.Context, string) syscall.Errno {
	return syscall.EROFS
}

func (n *statusDirectoryNode) Rename(context.Context, string, fs.InodeEmbedder, string, uint32) syscall.Errno {
	return syscall.EROFS
}
