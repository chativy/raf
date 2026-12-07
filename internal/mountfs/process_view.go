// Process view exposes bridge process records as proc-like read-only files.
package mountfs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type processRecord struct {
	ID         string `json:"id"`
	AgentID    string `json:"agentId"`
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	Status     string `json:"status"`
	Pids       []int  `json:"pids"`
	StartedAt  string `json:"startedAt"`
	LastOutput string `json:"lastOutput"`
	Desired    string `json:"desired"`
}

type processState struct {
	Records []processRecord `json:"records"`
}

type jobsNode struct {
	fs.Inode
	agentPath string
	control   *controller
}

type jobNode struct {
	fs.Inode
	record  processRecord
	control *controller
}

type procDirNode struct {
	fs.Inode
	record  processRecord
	control *controller
}

type processNode struct {
	fs.Inode
	record  processRecord
	pid     int
	control *controller
}

type processFileNode struct {
	fs.Inode
	name    string
	record  processRecord
	pid     int
	control *controller
}

func (n *jobsNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if mask&accessWrite != 0 {
		return syscall.EROFS
	}
	if n.control.authorized(ctx, n.agentPath, false) {
		return 0
	}
	return accessDenied()
}

func (n *jobsNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return accessDenied()
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *jobsNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return nil, accessDenied()
	}
	records, err := n.control.processRecords(n.agentPath)
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	entries := make([]fuse.DirEntry, 0, len(records))
	for _, record := range records {
		entries = append(entries, fuse.DirEntry{Name: record.ID, Mode: fuse.S_IFDIR | 0o555})
	}
	return fs.NewListDirStream(entries), 0
}

func (n *jobsNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.agentPath, false) {
		return nil, accessDenied()
	}
	record, err := n.control.processRecord(n.agentPath, name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, syscall.ENOENT
	}
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return n.NewInode(ctx, &jobNode{record: record, control: n.control},
		fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *jobNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if mask&accessWrite != 0 {
		return syscall.EROFS
	}
	if n.control.authorized(ctx, n.record.AgentID, false) {
		return 0
	}
	return accessDenied()
}

func (n *jobNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return accessDenied()
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return 0
}

func (n *jobNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, accessDenied()
	}
	return fs.NewListDirStream([]fuse.DirEntry{
		{Name: "proc", Mode: fuse.S_IFDIR | 0o555},
	}), 0
}

func (n *jobNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, accessDenied()
	}
	if name != "proc" {
		return nil, syscall.ENOENT
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return n.NewInode(ctx, &procDirNode{record: n.record, control: n.control},
		fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *procDirNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if mask&accessWrite != 0 {
		return syscall.EROFS
	}
	if n.control.authorized(ctx, n.record.AgentID, false) {
		return 0
	}
	return accessDenied()
}

func (n *procDirNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return accessDenied()
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return 0
}

func (n *procDirNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, accessDenied()
	}
	entries := make([]fuse.DirEntry, 0, len(n.record.Pids))
	for _, pid := range n.record.Pids {
		entries = append(entries, fuse.DirEntry{
			Name: strconv.Itoa(pid),
			Mode: fuse.S_IFDIR | 0o555,
		})
	}
	return fs.NewListDirStream(entries), 0
}

func (n *procDirNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, accessDenied()
	}
	pid, err := strconv.Atoi(name)
	if err != nil || pid <= 0 {
		return nil, syscall.ENOENT
	}
	found := false
	for _, value := range n.record.Pids {
		if value == pid {
			found = true
			break
		}
	}
	if !found {
		return nil, syscall.ENOENT
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return n.NewInode(ctx, &processNode{record: n.record, pid: pid, control: n.control},
		fs.StableAttr{Mode: fuse.S_IFDIR}), 0
}

func (n *processNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if mask&accessWrite != 0 {
		return syscall.EROFS
	}
	if n.control.authorized(ctx, n.record.AgentID, false) {
		return 0
	}
	return accessDenied()
}

func (n *processNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return accessDenied()
	}
	out.Attr.Mode = fuse.S_IFDIR | 0o555
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return 0
}

func (n *processNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, accessDenied()
	}
	return fs.NewListDirStream([]fuse.DirEntry{
		{Name: "pid", Mode: fuse.S_IFREG | 0o444},
		{Name: "cmd", Mode: fuse.S_IFREG | 0o444},
		{Name: "stdout", Mode: fuse.S_IFREG | 0o444},
	}), 0
}

func (n *processNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, accessDenied()
	}
	if name != "pid" && name != "cmd" && name != "stdout" {
		return nil, syscall.ENOENT
	}
	data := processFileData(name, n.record, n.pid)
	out.Attr.Mode = fuse.S_IFREG | 0o444
	out.Attr.Size = uint64(len(data))
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return n.NewInode(ctx, &processFileNode{
		name:    name,
		record:  n.record,
		pid:     n.pid,
		control: n.control,
	}, fs.StableAttr{Mode: fuse.S_IFREG}), 0
}

func (n *processFileNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if mask&accessWrite != 0 {
		return syscall.EROFS
	}
	if n.control.authorized(ctx, n.record.AgentID, false) {
		return 0
	}
	return accessDenied()
}

func (n *processFileNode) Getattr(ctx context.Context, _ fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return accessDenied()
	}
	data := processFileData(n.name, n.record, n.pid)
	out.Attr.Mode = fuse.S_IFREG | 0o444
	out.Attr.Size = uint64(len(data))
	applyOwner(&out.Attr, n.control.owner(n.record.AgentID))
	return 0
}

func (n *processFileNode) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if writeOpen(flags) {
		return nil, 0, syscall.EROFS
	}
	if !n.control.authorized(ctx, n.record.AgentID, false) {
		return nil, 0, accessDenied()
	}
	return &staticFileHandle{data: processFileData(n.name, n.record, n.pid)},
		fuse.FOPEN_DIRECT_IO, 0
}

func processFileData(name string, record processRecord, pid int) []byte {
	switch name {
	case "pid":
		return []byte(fmt.Sprintf("%d\n", pid))
	case "cmd":
		return []byte(record.Command)
	case "stdout":
		return []byte(record.LastOutput)
	default:
		return nil
	}
}

func (c *controller) processRecords(agentPath string) ([]processRecord, error) {
	state, err := c.readProcessState()
	if err != nil {
		return nil, err
	}
	records := make([]processRecord, 0)
	for _, record := range state.Records {
		if record.AgentID == agentPath {
			records = append(records, record)
		}
	}
	return records, nil
}

func (c *controller) processRecord(agentPath, id string) (processRecord, error) {
	records, err := c.processRecords(agentPath)
	if err != nil {
		return processRecord{}, err
	}
	for _, record := range records {
		if record.ID == id {
			return record, nil
		}
	}
	return processRecord{}, os.ErrNotExist
}

func (c *controller) readProcessState() (processState, error) {
	path := filepath.Join(filepath.Dir(c.agentsRoot), ".raf", "processes.json")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return processState{}, nil
	}
	if err != nil {
		return processState{}, fmt.Errorf("read process state: %w", err)
	}
	var state processState
	if err := json.Unmarshal(data, &state); err != nil {
		return processState{}, fmt.Errorf("decode process state: %w", err)
	}
	return state, nil
}
