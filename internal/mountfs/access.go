// Access helpers bind virtual ownership to job execution identities.
package mountfs

import (
	"context"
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
)

type jobPathNode interface {
	jobIdentityPath() string
}

func (c *controller) authorized(ctx context.Context, jobPath string, write bool) bool {
	return c.identities.CanAccess(jobPath, c.callerUID(ctx), write)
}

func (c *controller) canTraverse(ctx context.Context, jobPath string) bool {
	return c.identities.CanTraverse(jobPath, c.callerUID(ctx))
}

func (c *controller) canSteer(ctx context.Context, jobPath string) bool {
	callerUID := c.callerUID(ctx)
	if c.identities.IsAdmin(callerUID) {
		return true
	}
	record, exists := c.identities.Record(jobPath)
	return exists && record.UID == callerUID
}

func (c *controller) owner(jobPath string) identity.Record {
	record, exists := c.identities.Record(jobPath)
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

func (c *controller) inquiryVisible(jobDir string) bool {
	record, err := status.Read(jobDir)
	return err == nil && record.Status == status.Waiting && strings.HasPrefix(record.Reason, "inquiry ")
}

func withoutOwnerChanges(input *fuse.SetAttrIn) *fuse.SetAttrIn {
	copy := *input
	copy.Valid &^= fuse.FATTR_UID | fuse.FATTR_GID
	return &copy
}

func destinationJob(newParent fs.InodeEmbedder) (string, bool) {
	node, ok := newParent.(jobPathNode)
	if !ok {
		return "", false
	}
	return node.jobIdentityPath(), true
}

func sameJob(source, destination string) bool {
	return filepath.Clean(source) == filepath.Clean(destination)
}
