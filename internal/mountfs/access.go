// Access helpers bind virtual ownership to agent execution identities.
package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

const (
	accessExecute = 0x1
	accessWrite   = 0x2
	accessRead    = 0x4

	directoryCachePurgeFlags = fuse.FOPEN_PURGE_ATTR | fuse.FOPEN_PURGE_UBC
)

type agentPathNode interface {
	agentIdentityPath() string
}

func (c *controller) authorized(ctx context.Context, agentPath string, write bool) bool {
	return c.identities.CanAccess(agentPath, c.callerUID(ctx), write)
}

func (c *controller) callerGID(ctx context.Context) uint32 {
	caller, ok := fuse.FromContext(ctx)
	if !ok {
		return c.adminUID
	}
	return caller.Gid
}

func (c *controller) modeAccessAllowed(
	ctx context.Context,
	agentPath string,
	info os.FileInfo,
	mask uint32,
) bool {
	callerUID := c.callerUID(ctx)
	if c.identities.IsAdmin(callerUID) || mask == 0 {
		return true
	}
	owner := c.owner(agentPath)
	permissions := uint32(info.Mode().Perm())
	var bits uint32
	switch {
	case callerUID == owner.UID:
		bits = permissions >> 6
	case c.callerGID(ctx) == owner.GID:
		bits = permissions >> 3
	default:
		bits = permissions
	}
	if mask&accessRead != 0 && bits&0o4 == 0 {
		return false
	}
	if mask&accessWrite != 0 && bits&0o2 == 0 {
		return false
	}
	if mask&accessExecute != 0 && bits&0o1 == 0 {
		return false
	}
	return true
}

func (c *controller) pathModeAllowed(
	ctx context.Context,
	agentPath string,
	agentDir string,
	relative string,
	mask uint32,
) bool {
	layers, err := c.layersFor(agentPath, agentDir)
	var info os.FileInfo
	if err == nil {
		info, err = layers.Stat(relative)
	}
	if err != nil && relative == "." {
		info, err = os.Stat(agentDir)
	}
	return err == nil && c.modeAccessAllowed(ctx, agentPath, info, mask)
}

func (c *controller) agentRootModeAllowed(
	ctx context.Context,
	agentPath string,
	agentDir string,
	mask uint32,
) bool {
	return c.pathModeAllowed(ctx, agentPath, agentDir, ".", mask)
}

func (c *controller) canTraverse(ctx context.Context, agentPath string) bool {
	return c.identities.CanTraverse(agentPath, c.callerUID(ctx))
}

func (c *controller) canCancel(ctx context.Context, agentPath string) bool {
	return c.canControl(ctx, agentPath)
}

func (c *controller) canControl(ctx context.Context, agentPath string) bool {
	callerUID := c.callerUID(ctx)
	if c.identities.IsAdmin(callerUID) {
		return true
	}
	record, exists := c.identities.Record(agentPath)
	return exists && record.UID == callerUID
}

func (c *controller) owner(agentPath string) identity.Record {
	record, exists := c.identities.Record(agentPath)
	if exists {
		return record
	}
	return identity.Record{UID: c.adminUID, GID: c.adminUID}
}

func applyOwner(out *fuse.Attr, record identity.Record) {
	out.Uid = record.UID
	out.Gid = record.GID
}

func accessDenied() syscall.Errno {
	return syscall.EACCES
}

func writeAccess(mask uint32) bool {
	return mask&accessWrite != 0
}

func writeOpen(flags uint32) bool {
	return flags&fuse.O_ANYWRITE != 0
}

func (c *controller) inquiryVisible(agentDir string) bool {
	_, visible := c.inquiryID(agentDir)
	return visible
}

func (c *controller) inquiryID(agentDir string) (string, bool) {
	record, err := status.Read(agentDir)
	if err != nil || record.Status != status.Waiting || !strings.HasPrefix(record.Reason, "inquiry ") {
		return "", false
	}
	id := strings.TrimSpace(strings.TrimPrefix(record.Reason, "inquiry "))
	return id, id != ""
}

func (c *controller) inputVisible(agentDir string) bool {
	record, err := status.Read(agentDir)
	if err != nil {
		return false
	}
	switch record.Status {
	case status.Setup, status.Queued, status.Running, status.Waiting, status.Done:
		return true
	default:
		return false
	}
}

func (c *controller) cancelVisible(agentDir string) bool {
	record, err := status.Read(agentDir)
	if err != nil {
		return false
	}
	return record.Status == status.Queued || record.Status == status.Running || record.Status == status.Waiting
}

func (c *controller) doneVisible(agentDir string) bool {
	record, err := status.Read(agentDir)
	return err == nil && record.Status == status.Done
}

func withoutOwnerChanges(input *fuse.SetAttrIn) *fuse.SetAttrIn {
	copy := *input
	copy.Valid &^= fuse.FATTR_UID | fuse.FATTR_GID
	return &copy
}

func destinationAgent(newParent fs.InodeEmbedder) (string, bool) {
	node, ok := newParent.(agentPathNode)
	if !ok {
		return "", false
	}
	return node.agentIdentityPath(), true
}

func sameAgent(source, destination string) bool {
	return filepath.Clean(source) == filepath.Clean(destination)
}
