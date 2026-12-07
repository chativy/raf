// Static file handles expose generated read-only content through FUSE.
package mountfs

import (
	"context"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fuse"
)

type staticFileHandle struct {
	data []byte
}

func (h *staticFileHandle) Read(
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

func (h *staticFileHandle) Release(context.Context) syscall.Errno {
	return 0
}
