// Authorized files re-check agent access for operations that outlive initial open.
package mountfs

import (
	"context"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type authorizedFile struct {
	file      *fs.LoopbackFile
	agentPath string
	control   *controller
	readable  bool
	writable  bool
}

func (f *authorizedFile) Read(ctx context.Context, destination []byte, offset int64) (fuse.ReadResult, syscall.Errno) {
	if !f.readable || !f.control.authorized(ctx, f.agentPath, false) {
		return nil, accessDenied()
	}
	return f.file.Read(ctx, destination, offset)
}

func (f *authorizedFile) Write(ctx context.Context, data []byte, offset int64) (uint32, syscall.Errno) {
	if !f.writable || !f.control.authorized(ctx, f.agentPath, true) {
		return 0, accessDenied()
	}
	return f.file.Write(ctx, data, offset)
}

func (f *authorizedFile) Writev(ctx context.Context, data [][]byte, offset int64) (uint32, syscall.Errno) {
	var written uint32
	for _, chunk := range data {
		count, errno := f.Write(ctx, chunk, offset+int64(written))
		written += count
		if errno != 0 {
			return written, errno
		}
	}
	return written, 0
}

func (f *authorizedFile) Flush(ctx context.Context) syscall.Errno {
	if f.writable && !f.control.authorized(ctx, f.agentPath, true) {
		return accessDenied()
	}
	return f.file.Flush(ctx)
}

func (f *authorizedFile) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	if f.writable && !f.control.authorized(ctx, f.agentPath, true) {
		return accessDenied()
	}
	return f.file.Fsync(ctx, flags)
}

func (f *authorizedFile) Release(ctx context.Context) syscall.Errno {
	return f.file.Release(ctx)
}

func (f *authorizedFile) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	if !f.control.authorized(ctx, f.agentPath, false) {
		return accessDenied()
	}
	errno := f.file.Getattr(ctx, out)
	if errno == 0 {
		applyOwner(&out.Attr, f.control.owner(f.agentPath))
	}
	return errno
}

func (f *authorizedFile) Setattr(ctx context.Context, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !f.control.authorized(ctx, f.agentPath, true) {
		return accessDenied()
	}
	errno := f.file.Setattr(ctx, withoutOwnerChanges(input), out)
	if errno == 0 {
		applyOwner(&out.Attr, f.control.owner(f.agentPath))
	}
	return errno
}

func (f *authorizedFile) Lseek(ctx context.Context, offset uint64, whence uint32) (uint64, syscall.Errno) {
	return f.file.Lseek(ctx, offset, whence)
}

func newAuthorizedFile(file *fs.LoopbackFile, agentPath string, control *controller, flags uint32) *authorizedFile {
	access := flags & syscall.O_ACCMODE
	return &authorizedFile{
		file:      file,
		agentPath: agentPath,
		control:   control,
		readable:  access == syscall.O_RDONLY || access == syscall.O_RDWR,
		writable:  access == syscall.O_WRONLY || access == syscall.O_RDWR,
	}
}
