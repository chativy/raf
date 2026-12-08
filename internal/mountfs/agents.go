// Agent nodes expose control files and the per-agent overlay namespace.
package mountfs

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/overlay"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type agentNode struct {
	*fs.LoopbackNode
	agentPath string
	agentDir  string
	control   *controller
}

type agentsRootNode struct {
	*fs.LoopbackNode
	control *controller
}

type subagentsNode struct {
	*fs.LoopbackNode
	parentPath string
	control    *controller
}

func isReservedAgentName(name string) bool {
	switch name {
	case agent.ConfigFileName, agent.TemplateFileName, agent.PromptFileName, agent.InputFileName, agent.CancelFileName, agent.ContextFileName, agent.InquiryFileName,
		agent.CronFileName, agent.StatusFileName, agent.DoneFileName, agent.ResponseFileName,
		agent.FinalResponseFileName, agent.CronLogFileName,
		agent.SubagentsDirName, agent.JobsDirName, agent.EmptyLowerDirName,
		agent.UpperDirName, agent.InquiriesDirName:
		return true
	default:
		return false
	}
}

func isMovableControlName(name string) bool {
	switch name {
	case agent.ConfigFileName, agent.TemplateFileName, agent.PromptFileName:
		return true
	default:
		return false
	}
}

func isControlTemporaryName(name string) bool {
	if !strings.HasSuffix(name, ".tmp") && !strings.HasSuffix(name, "~") {
		return false
	}
	for _, prefix := range []string{
		agent.ConfigFileName,
		agent.TemplateFileName,
		agent.PromptFileName,
		agent.InputFileName,
		agent.CancelFileName,
		agent.InquiryFileName,
		agent.StatusFileName,
		agent.DoneFileName,
		agent.ResponseFileName,
		agent.FinalResponseFileName,
		agent.CronFileName,
		agent.CronLogFileName,
	} {
		if name == prefix+"~" || strings.HasPrefix(name, prefix+".") {
			return true
		}
	}
	return false
}

func isConfigTemporaryName(name string) bool {
	return name == agent.ConfigFileName+"~" || strings.HasPrefix(name, agent.ConfigFileName+".")
}

func isCrontabTemporaryName(name string) bool {
	if !strings.HasSuffix(name, ".tmp") && !strings.HasSuffix(name, "~") {
		return false
	}
	return name == agent.CronFileName+"~" || strings.HasPrefix(name, agent.CronFileName+".")
}

func (n *agentsRootNode) createAgent(ctx context.Context, parentPath, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return createAgentAt(ctx, &n.Inode, n.RootData, n.control, parentPath, name, mode, out)
}

func (n *subagentsNode) createAgent(ctx context.Context, parentPath, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return createAgentAt(ctx, &n.Inode, n.RootData, n.control, parentPath, name, mode, out)
}

func createAgentAt(
	ctx context.Context,
	parent *fs.Inode,
	rootData *fs.LoopbackRoot,
	control *controller,
	parentPath string,
	name string,
	mode uint32,
	out *fuse.EntryOut,
) (*fs.Inode, syscall.Errno) {
	agentPath := name
	if parentPath != "" {
		agentPath = filepath.Join(parentPath, name)
	}
	callerUID := control.callerUID(ctx)
	if _, err := control.identities.Ensure(agentPath, callerUID); err != nil {
		return nil, fs.ToErrno(err)
	}
	finalDir := agent.StoragePath(control.agentsRoot, agentPath)
	temporary, err := os.MkdirTemp(filepath.Dir(finalDir), ".agent-*")
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	complete := false
	defer func() {
		if !complete {
			os.RemoveAll(temporary)
		}
	}()
	if err := os.Chmod(temporary, os.FileMode(mode).Perm()); err != nil {
		return nil, fs.ToErrno(err)
	}
	if err := control.populateNewAgent(temporary, agentPath); err != nil {
		return nil, fs.ToErrno(err)
	}
	if err := os.Rename(temporary, finalDir); err != nil {
		return nil, fs.ToErrno(err)
	}
	complete = true
	info, err := os.Lstat(finalDir)
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	setEntry(out, info)
	applyOwner(&out.Attr, control.owner(agentPath))
	child := &agentNode{
		LoopbackNode: &fs.LoopbackNode{RootData: rootData},
		agentPath:    agentPath,
		agentDir:     finalDir,
		control:      control,
	}
	inode := parent.NewInode(ctx, child, fs.StableAttr{Mode: posixMode(info.Mode())})
	return inode, 0
}

func (n *agentsRootNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.identities.CanCreate("", n.control.callerUID(ctx)) {
		return 0
	}
	if mask&accessRead == 0 && n.control.identities.RecordForUIDExists(n.control.callerUID(ctx)) {
		return 0
	}
	return accessDenied()
}

func (n *agentsRootNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if err := agent.ValidateID(name); err != nil {
		return nil, syscall.ENOENT
	}
	if !n.control.authorized(ctx, name, false) && !n.control.canTraverse(ctx, name) {
		return nil, accessDenied()
	}
	child, errno := n.LoopbackNode.Lookup(ctx, name, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(name))
	}
	return child, errno
}

func (n *agentsRootNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := os.ReadDir(agent.StoragePath(n.control.agentsRoot, ""))
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	result := make([]fuse.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || agent.ValidateID(entry.Name()) != nil {
			continue
		}
		if !n.control.authorized(ctx, entry.Name(), false) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		result = append(result, fuse.DirEntry{Name: entry.Name(), Mode: posixMode(info.Mode())})
	}
	return fs.NewListDirStream(result), 0
}

func (n *agentsRootNode) OpendirHandle(
	ctx context.Context,
	flags uint32,
) (fs.FileHandle, uint32, syscall.Errno) {
	stream, errno := n.Readdir(ctx)
	if errno != 0 {
		return nil, 0, errno
	}
	return stream, directoryCachePurgeFlags, 0
}

func (n *agentsRootNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	callerUID := n.control.callerUID(ctx)
	if !n.control.identities.CanCreate("", callerUID) {
		return nil, accessDenied()
	}
	return n.createAgent(ctx, "", name, mode, out)
}

func (n *agentsRootNode) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EACCES
}

func (n *agentsRootNode) Unlink(context.Context, string) syscall.Errno {
	return accessDenied()
}

func (n *agentsRootNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if err := agent.ValidateID(name); err != nil {
		return syscall.ENOENT
	}
	return fs.ToErrno(n.control.removeAgent(name, n.control.callerUID(ctx)))
}

func (n *agentsRootNode) Rename(context.Context, string, fs.InodeEmbedder, string, uint32) syscall.Errno {
	return accessDenied()
}

func (n *subagentsNode) agentIdentityPath() string {
	return n.parentPath
}

func (n *subagentsNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if writeAccess(mask) {
		if n.control.authorized(ctx, n.parentPath, true) {
			return 0
		}
		return accessDenied()
	}
	if n.control.authorized(ctx, n.parentPath, false) || n.control.canTraverse(ctx, n.parentPath) {
		return 0
	}
	return accessDenied()
}

func (n *subagentsNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.parentPath, false) && !n.control.canTraverse(ctx, n.parentPath) {
		return accessDenied()
	}
	errno := n.LoopbackNode.Getattr(ctx, handle, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.parentPath))
	}
	return errno
}

func (n *subagentsNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if err := agent.ValidateID(name); err != nil {
		return nil, syscall.ENOENT
	}
	childPath := filepath.Join(n.parentPath, name)
	if _, exists := n.control.identities.Record(childPath); !exists {
		if !n.control.identities.CanCreate(n.parentPath, n.control.callerUID(ctx)) {
			return nil, accessDenied()
		}
		return nil, syscall.ENOENT
	}
	if !n.control.authorized(ctx, childPath, false) {
		return nil, accessDenied()
	}
	child, errno := n.LoopbackNode.Lookup(ctx, name, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(childPath))
	}
	return child, errno
}

func (n *subagentsNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := os.ReadDir(n.control.agentDirectory(n.parentPath, agent.SubagentsDirName))
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	result := make([]fuse.DirEntry, 0, len(entries))
	for _, entry := range entries {
		childPath := filepath.Join(n.parentPath, entry.Name())
		if !entry.IsDir() || agent.ValidateID(entry.Name()) != nil || !n.control.authorized(ctx, childPath, false) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		result = append(result, fuse.DirEntry{Name: entry.Name(), Mode: posixMode(info.Mode())})
	}
	return fs.NewListDirStream(result), 0
}

func (n *subagentsNode) OpendirHandle(
	ctx context.Context,
	flags uint32,
) (fs.FileHandle, uint32, syscall.Errno) {
	stream, errno := n.Readdir(ctx)
	if errno != 0 {
		return nil, 0, errno
	}
	return stream, directoryCachePurgeFlags, 0
}

func (n *subagentsNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	callerUID := n.control.callerUID(ctx)
	if !n.control.identities.CanCreate(n.parentPath, callerUID) {
		log.Printf("subagent mkdir denied: parent=%q name=%q caller=%d", n.parentPath, name, callerUID)
		return nil, accessDenied()
	}
	inode, errno := n.createAgent(ctx, n.parentPath, name, mode, out)
	if errno != 0 {
		log.Printf("subagent mkdir failed: parent=%q name=%q caller=%d error=%v", n.parentPath, name, callerUID, errno)
	}
	return inode, errno
}

func (n *subagentsNode) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EACCES
}

func (n *subagentsNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.parentPath, true) {
		return accessDenied()
	}
	return n.LoopbackNode.Unlink(ctx, name)
}

func (n *subagentsNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if err := agent.ValidateID(name); err != nil {
		return syscall.ENOENT
	}
	callerUID := n.control.callerUID(ctx)
	err := n.control.removeAgent(filepath.Join(n.parentPath, name), callerUID)
	if err != nil {
		log.Printf("subagent rmdir failed: parent=%q name=%q caller=%d error=%v", n.parentPath, name, callerUID, err)
	}
	return fs.ToErrno(err)
}

func (n *subagentsNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	return syscall.EPERM
}

func (n *agentNode) agentIdentityPath() string {
	return n.agentPath
}

func (n *agentNode) exists() bool {
	_, exists := n.control.identities.Record(n.agentPath)
	return exists
}

func (n *agentNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if !n.exists() {
		return syscall.ENOENT
	}
	if n.control.authorized(ctx, n.agentPath, writeAccess(mask)) {
		return 0
	}
	if mask&(accessRead|accessWrite) == 0 && n.control.canTraverse(ctx, n.agentPath) {
		return 0
	}
	return accessDenied()
}

func (n *agentNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.exists() {
		return syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, false) && !n.control.canTraverse(ctx, n.agentPath) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		errno := n.LoopbackNode.Getattr(ctx, handle, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return errno
	}
	info, err := layers.Stat(".")
	if err != nil {
		return fs.ToErrno(err)
	}
	setStat(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	return 0
}

func (n *agentNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.exists() {
		return syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	errno := n.LoopbackNode.Setattr(ctx, handle, withoutOwnerChanges(input), out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
	}
	return errno
}

func (n *agentNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.exists() {
		return nil, syscall.ENOENT
	}
	authorized := n.control.authorized(ctx, n.agentPath, false)
	traversable := n.control.canTraverse(ctx, n.agentPath)
	if !authorized && !traversable {
		return nil, accessDenied()
	}
	if !n.control.agentRootModeAllowed(ctx, n.agentPath, n.agentDir, accessExecute) {
		return nil, accessDenied()
	}
	if isCrontabTemporaryName(name) {
		if !authorized {
			return nil, accessDenied()
		}
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			agentDir:    n.agentDir,
			agentPath:   n.agentPath,
			control:     n.control,
		}
		return n.NewInode(ctx, child, stableAttr(info)), 0
	}
	if isControlTemporaryName(name) && !isConfigTemporaryName(name) {
		child, errno := n.LoopbackNode.Lookup(ctx, name, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, errno
	}
	switch name {
	case agent.EmptyLowerDirName, agent.UpperDirName, agent.InquiriesDirName:
		return nil, syscall.ENOENT
	case agent.PromptFileName:
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, n.promptNode(), fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case agent.InputFileName:
		if !n.control.inputVisible(n.agentDir) {
			return nil, syscall.ENOENT
		}
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		child, errno := n.LoopbackNode.Lookup(ctx, name, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, errno
	case agent.ContextFileName:
		if !authorized {
			return nil, accessDenied()
		}
		data, err := n.control.readContext(n.agentPath)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFREG | 0o444
		out.Attr.Size = uint64(len(data))
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, &contextNode{
			agentPath: n.agentPath,
			control:   n.control,
		}, fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case agent.CronFileName:
		if !authorized {
			return nil, accessDenied()
		}
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := crontabInfo(layers, n.agentDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		if info == nil {
			out.Attr.Mode = fuse.S_IFREG | 0o600
			out.Attr.Size = uint64(len(agent.DefaultCrontab))
		} else {
			setEntry(out, info)
		}
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, &crontabNode{
			agentDir:  n.agentDir,
			agentPath: n.agentPath,
			control:   n.control,
		}, fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case agent.CancelFileName:
		if !n.control.cancelVisible(n.agentDir) {
			return nil, syscall.ENOENT
		}
		if !n.control.canCancel(ctx, n.agentPath) {
			return nil, accessDenied()
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		out.Attr.Size = 0
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, &cancelNode{
			agentPath: n.agentPath,
			agentDir:  n.agentDir,
			control:   n.control,
		}, fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case agent.InquiryFileName:
		if !n.control.inquiryVisible(n.agentDir) {
			return nil, syscall.ENOENT
		}
		info, err := os.Lstat(agent.InquiryDataPath(n.agentDir))
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		out.Attr.Mode &^= 0o222
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		attr := stableAttr(info)
		attr.Mode = fuse.S_IFREG | 0o444
		return n.NewInode(ctx, &inquiryNode{
			agentPath: n.agentPath,
			agentDir:  n.agentDir,
			control:   n.control,
		}, attr), 0
	case agent.JobsDirName:
		if !authorized {
			return nil, accessDenied()
		}
		out.Attr.Mode = fuse.S_IFDIR | 0o555
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, &jobsNode{
			agentPath: n.agentPath,
			control:   n.control,
		}, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
	case agent.ConfigFileName:
		if !authorized {
			return nil, accessDenied()
		}
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err == nil {
			setEntry(out, info)
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
			return n.NewInode(ctx, &configNode{
				agentPath: n.agentPath,
				agentDir:  n.agentDir,
				control:   n.control,
			}, stableAttr(info)), 0
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fs.ToErrno(err)
		}
		data, err := defaultConfigData()
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		out.Attr.Size = uint64(len(data))
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, &configNode{
			agentDir:  n.agentDir,
			agentPath: n.agentPath,
			control:   n.control,
		}, fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case agent.TemplateFileName:
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := os.Lstat(filepath.Join(n.agentDir, name))
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, &templateNode{
			agentPath: n.agentPath,
			agentDir:  n.agentDir,
			path:      filepath.Join(n.agentDir, name),
			control:   n.control,
		}, stableAttr(info)), 0
	case agent.DoneFileName:
		if !n.control.doneVisible(n.agentDir) {
			return nil, syscall.ENOENT
		}
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		child, errno := n.LoopbackNode.Lookup(ctx, name, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, errno
	case agent.StatusFileName, agent.ResponseFileName, agent.FinalResponseFileName, agent.CronLogFileName:
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		child, errno := n.LoopbackNode.Lookup(ctx, name, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, errno
	case agent.SubagentsDirName:
		if authorized {
			if err := n.ensureControlFiles(); err != nil {
				return nil, fs.ToErrno(err)
			}
		} else if _, err := os.Stat(filepath.Join(n.agentDir, agent.SubagentsDirName)); err != nil {
			return nil, fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFDIR | 0o700
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		child := &subagentsNode{
			LoopbackNode: &fs.LoopbackNode{RootData: n.RootData},
			parentPath:   n.agentPath,
			control:      n.control,
		}
		return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
	default:
		if !authorized {
			return nil, accessDenied()
		}
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			agentDir:    n.agentDir,
			agentPath:   n.agentPath,
			control:     n.control,
		}
		return n.NewInode(ctx, child, stableAttr(info)), 0
	}
}

func (n *agentNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.exists() {
		return nil, syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, false) {
		return fs.NewListDirStream(nil), 0
	}
	if !n.control.agentRootModeAllowed(
		ctx,
		n.agentPath,
		n.agentDir,
		accessRead|accessExecute,
	) {
		return nil, accessDenied()
	}
	if err := n.ensureControlFiles(); err != nil {
		return nil, fs.ToErrno(err)
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	layersReady := err == nil
	var entries []overlay.Entry
	if layersReady {
		entries, err = layers.ReadDir(".")
		if err != nil {
			return nil, fs.ToErrno(err)
		}
	}
	resultByName := make(map[string]fuse.DirEntry, len(entries)+9)
	for _, entry := range entries {
		resultByName[entry.Name] = fuse.DirEntry{Name: entry.Name, Mode: posixMode(entry.Mode)}
	}
	for _, name := range []string{
		agent.ConfigFileName,
		agent.TemplateFileName,
		agent.PromptFileName,
		agent.InputFileName,
		agent.CancelFileName,
		agent.ContextFileName,
		agent.InquiryFileName,
		agent.StatusFileName,
		agent.DoneFileName,
		agent.ResponseFileName,
		agent.FinalResponseFileName,
		agent.CronFileName,
		agent.CronLogFileName,
		agent.SubagentsDirName,
		agent.JobsDirName,
		agent.EmptyLowerDirName,
		agent.UpperDirName,
		agent.InquiriesDirName,
	} {
		delete(resultByName, name)
	}
	for name := range resultByName {
		if isControlTemporaryName(name) {
			delete(resultByName, name)
		}
	}
	for _, name := range []string{
		agent.ConfigFileName,
		agent.TemplateFileName,
		agent.PromptFileName,
		agent.InputFileName,
		agent.ContextFileName,
		agent.InquiryFileName,
		agent.StatusFileName,
		agent.DoneFileName,
		agent.ResponseFileName,
		agent.FinalResponseFileName,
		agent.CronFileName,
		agent.CronLogFileName,
	} {
		if name == agent.PromptFileName {
			mode := uint32(fuse.S_IFREG | 0o600)
			resultByName[name] = fuse.DirEntry{Name: name, Mode: mode}
			continue
		}
		if name == agent.CronFileName {
			mode := uint32(fuse.S_IFREG | 0o600)
			resultByName[name] = fuse.DirEntry{Name: name, Mode: mode}
			continue
		}
		if name == agent.InputFileName && !n.control.inputVisible(n.agentDir) {
			continue
		}
		if name == agent.InputFileName {
			mode := uint32(fuse.S_IFREG | 0o600)
			resultByName[name] = fuse.DirEntry{Name: name, Mode: mode}
			continue
		}
		if name == agent.ContextFileName {
			resultByName[name] = fuse.DirEntry{Name: name, Mode: fuse.S_IFREG | 0o444}
			continue
		}
		if name == agent.ConfigFileName {
			continue
		}
		if name == agent.InquiryFileName && !n.control.inquiryVisible(n.agentDir) {
			continue
		}
		if name == agent.CancelFileName && !n.control.cancelVisible(n.agentDir) {
			continue
		}
		if name == agent.DoneFileName && !n.control.doneVisible(n.agentDir) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(n.agentDir, name)); err == nil {
			mode := info.Mode()
			if name == agent.InquiryFileName {
				mode &^= 0o222
			}
			resultByName[name] = fuse.DirEntry{Name: name, Mode: posixMode(mode)}
		}
	}
	resultByName[agent.JobsDirName] = fuse.DirEntry{Name: agent.JobsDirName, Mode: fuse.S_IFDIR | 0o555}
	if layersReady {
		info, err := layers.Stat(agent.ConfigFileName)
		if err == nil {
			resultByName[agent.ConfigFileName] = fuse.DirEntry{
				Name: agent.ConfigFileName,
				Mode: posixMode(info.Mode()),
			}
		} else if errors.Is(err, os.ErrNotExist) {
			resultByName[agent.ConfigFileName] = fuse.DirEntry{
				Name: agent.ConfigFileName,
				Mode: fuse.S_IFREG | 0o600,
			}
		} else if !os.IsNotExist(err) {
			return nil, fs.ToErrno(err)
		}
	}
	resultByName[agent.SubagentsDirName] = fuse.DirEntry{Name: agent.SubagentsDirName, Mode: fuse.S_IFDIR | 0o700}
	result := make([]fuse.DirEntry, 0, len(resultByName))
	for _, entry := range resultByName {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return fs.NewListDirStream(result), 0
}

func (n *agentNode) OpendirHandle(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	stream, errno := n.Readdir(ctx)
	if errno != 0 {
		return nil, 0, errno
	}
	return stream, directoryCachePurgeFlags, 0
}

func (n *agentNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if !n.exists() {
		return nil, nil, 0, syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, true) {
		return nil, nil, 0, accessDenied()
	}
	if !n.control.agentRootModeAllowed(ctx, n.agentPath, n.agentDir, accessWrite|accessExecute) {
		return nil, nil, 0, accessDenied()
	}
	if isCrontabTemporaryName(name) {
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		file, err := layers.Create(".", name, int(flags), mode)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			file.Close()
			return nil, nil, 0, fs.ToErrno(err)
		}
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			agentDir:    n.agentDir,
			agentPath:   n.agentPath,
			control:     n.control,
		}
		inode := n.NewInode(ctx, child, stableAttr(info))
		return inode,
			newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags),
			fuse.FOPEN_DIRECT_IO,
			0
	}
	if isControlTemporaryName(name) && !isConfigTemporaryName(name) {
		child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, handle, fuseFlags, errno
	}
	switch name {
	case agent.PromptFileName:
		prompt := n.promptNode()
		handle, fuseFlags, errno := prompt.Open(ctx, flags)
		if errno != 0 {
			return nil, nil, 0, errno
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, prompt, fs.StableAttr{Mode: fuse.S_IFREG}), handle, fuseFlags, 0
	case agent.InputFileName:
		if !n.control.inputVisible(n.agentDir) {
			return nil, nil, 0, syscall.ENOENT
		}
		child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, handle, fuseFlags, errno
	case agent.CronFileName:
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		file, err := layers.Create(".", name, int(flags), mode)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			file.Close()
			return nil, nil, 0, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		child := &crontabNode{
			agentDir:  n.agentDir,
			agentPath: n.agentPath,
			control:   n.control,
		}
		inode := n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFREG})
		return inode,
			newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags),
			fuse.FOPEN_DIRECT_IO,
			0
	case agent.CancelFileName:
		if !n.control.cancelVisible(n.agentDir) {
			return nil, nil, 0, syscall.ENOENT
		}
		cancel := &cancelNode{agentPath: n.agentPath, agentDir: n.agentDir, control: n.control}
		handle, fuseFlags, errno := cancel.Open(ctx, flags)
		if errno != 0 {
			return nil, nil, 0, errno
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, cancel, fs.StableAttr{Mode: fuse.S_IFREG}), handle, fuseFlags, 0
	case agent.InquiryFileName:
		return nil, nil, 0, accessDenied()
	case agent.ContextFileName:
		return nil, nil, 0, accessDenied()
	case agent.ConfigFileName:
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		file, err := layers.Create(".", name, int(flags), mode)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			file.Close()
			return nil, nil, 0, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			agentDir:    n.agentDir,
			agentPath:   n.agentPath,
			control:     n.control,
		}
		inode := n.NewInode(ctx, child, stableAttr(info))
		return inode,
			newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags),
			fuse.FOPEN_DIRECT_IO,
			0
	case agent.TemplateFileName:
		template := &templateNode{
			agentPath: n.agentPath,
			agentDir:  n.agentDir,
			path:      filepath.Join(n.agentDir, name),
			control:   n.control,
		}
		handle, fuseFlags, errno := template.Open(ctx, flags)
		if errno != 0 {
			return nil, nil, 0, errno
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		return n.NewInode(ctx, template, fs.StableAttr{Mode: fuse.S_IFREG}), handle, fuseFlags, 0
	case agent.StatusFileName, agent.DoneFileName,
		agent.ResponseFileName, agent.FinalResponseFileName, agent.CronLogFileName:
		child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.agentPath))
		}
		return child, handle, fuseFlags, errno
	default:
		if isReservedAgentName(name) {
			return nil, nil, 0, accessDenied()
		}
		layers, err := n.control.layersFor(n.agentPath, n.agentDir)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		file, err := layers.Create(".", name, int(flags), mode)
		if err != nil {
			return nil, nil, 0, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			file.Close()
			return nil, nil, 0, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.agentPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			agentDir:    n.agentDir,
			agentPath:   n.agentPath,
			control:     n.control,
		}
		inode := n.NewInode(ctx, child, stableAttr(info))
		return inode, newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.agentPath, n.control, flags), fuse.FOPEN_DIRECT_IO, 0
	}
}

func (n *agentNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.exists() {
		return syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	if !n.control.agentRootModeAllowed(ctx, n.agentPath, n.agentDir, accessWrite|accessExecute) {
		return accessDenied()
	}
	if !n.control.agentDeletionAllowed(n.agentDir) {
		return syscall.EBUSY
	}
	if isReservedAgentName(name) {
		if name == agent.ContextFileName {
			return syscall.EROFS
		}
		if name == agent.CronFileName {
			layers, err := n.control.layersFor(n.agentPath, n.agentDir)
			if err == nil {
				err = layers.RemoveFile(name)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fs.ToErrno(err)
			}
			if err := os.Remove(filepath.Join(n.agentDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fs.ToErrno(err)
			}
			return n.removeAgentIfEmpty(ctx)
		}
		if name == agent.ConfigFileName {
			layers, err := n.control.layersFor(n.agentPath, n.agentDir)
			if err == nil {
				err = layers.RemoveFile(name)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return fs.ToErrno(err)
			}
			return n.removeAgentIfEmpty(ctx)
		}
		if err := os.Remove(filepath.Join(n.agentDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fs.ToErrno(err)
		}
		return n.removeAgentIfEmpty(ctx)
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := layers.RemoveFile(name); err != nil {
		return fs.ToErrno(err)
	}
	return n.removeAgentIfEmpty(ctx)
}

func (n *agentNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if !n.exists() {
		return syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	if !n.control.agentRootModeAllowed(ctx, n.agentPath, n.agentDir, accessWrite|accessExecute) {
		return accessDenied()
	}
	if !n.control.agentDeletionAllowed(n.agentDir) {
		return syscall.EBUSY
	}
	if isReservedAgentName(name) {
		if name == agent.SubagentsDirName {
			if err := os.Remove(filepath.Join(n.agentDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fs.ToErrno(err)
			}
			return n.removeAgentIfEmpty(ctx)
		}
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := layers.RemoveDir(name); err != nil {
		return fs.ToErrno(err)
	}
	return n.removeAgentIfEmpty(ctx)
}

func (n *agentNode) removeAgentIfEmpty(ctx context.Context) syscall.Errno {
	if n.control.agentHasVisibleEntries(n.agentPath, n.agentDir) {
		return 0
	}
	return fs.ToErrno(n.control.removeAgent(n.agentPath, n.control.callerUID(ctx)))
}

func (n *agentNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.exists() {
		return nil, syscall.ENOENT
	}
	if !n.control.authorized(ctx, n.agentPath, true) {
		return nil, accessDenied()
	}
	if !n.control.agentRootModeAllowed(ctx, n.agentPath, n.agentDir, accessWrite|accessExecute) {
		return nil, accessDenied()
	}
	if isReservedAgentName(name) {
		return nil, accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	if err := layers.Mkdir(".", name, mode); err != nil {
		return nil, fs.ToErrno(err)
	}
	info, err := layers.Stat(name)
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	setEntry(out, info)
	applyOwner(&out.Attr, n.control.owner(n.agentPath))
	child := &overlayNode{
		relative:    name,
		overlayRoot: &n.Inode,
		agentDir:    n.agentDir,
		agentPath:   n.agentPath,
		control:     n.control,
	}
	return n.NewInode(ctx, child, stableAttr(info)), 0
}

func (n *agentNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if !n.exists() {
		return syscall.ENOENT
	}
	if isReservedAgentName(name) && !isReservedAgentName(newName) {
		if !n.control.authorized(ctx, n.agentPath, true) {
			return accessDenied()
		}
		if !isMovableControlName(name) {
			return accessDenied()
		}
		return n.copyControlToOverlay(name, newName)
	}
	if isReservedAgentName(name) {
		return accessDenied()
	}
	if !n.control.authorized(ctx, n.agentPath, true) {
		return accessDenied()
	}
	if !n.control.agentRootModeAllowed(ctx, n.agentPath, n.agentDir, accessWrite|accessExecute) {
		return accessDenied()
	}
	destination, ok := newParent.(*overlayNode)
	newParentPath := "."
	if !ok {
		root, isRoot := newParent.(*agentNode)
		if !isRoot || !sameAgent(n.agentPath, root.agentPath) {
			return syscall.EXDEV
		}
	} else {
		if !sameAgent(n.agentPath, destination.agentPath) {
			return syscall.EXDEV
		}
		newParentPath = destination.relativePath()
	}
	if isReservedAgentName(newName) {
		if newParentPath != "." || flags != 0 {
			return accessDenied()
		}
		if newName == agent.CronFileName && isCrontabTemporaryName(name) {
			layers, err := n.control.layersFor(n.agentPath, n.agentDir)
			if err != nil {
				return fs.ToErrno(err)
			}
			return fs.ToErrno(layers.Rename(name, ".", newName, flags))
		}
		if isOutputControlReplacement(name, newName) {
			return n.LoopbackNode.Rename(ctx, name, newParent, newName, flags)
		}
		if !isWritableControlName(newName) {
			return accessDenied()
		}
		if newName == agent.CancelFileName || newName == agent.InputFileName {
			data, err := os.ReadFile(filepath.Join(n.agentDir, name))
			if err != nil {
				return fs.ToErrno(err)
			}
			if err := os.Remove(filepath.Join(n.agentDir, name)); err != nil {
				return fs.ToErrno(err)
			}
			if newName == agent.CancelFileName {
				return fs.ToErrno(n.control.commitCancel(
					n.agentPath,
					n.agentDir,
					string(data),
					n.control.callerUID(ctx),
				))
			}
			return fs.ToErrno(n.control.commitInput(
				n.agentPath,
				n.agentDir,
				string(data),
				n.control.callerUID(ctx),
			))
		}
		if newName == agent.ConfigFileName {
			layers, err := n.control.layersFor(n.agentPath, n.agentDir)
			if err != nil {
				return fs.ToErrno(err)
			}
			return fs.ToErrno(layers.Rename(name, ".", newName, flags))
		}
		errno := n.LoopbackNode.Rename(ctx, name, newParent, newName, flags)
		if errno != 0 || newName != agent.TemplateFileName {
			return errno
		}
		data, err := os.ReadFile(filepath.Join(n.agentDir, agent.TemplateFileName))
		if err != nil {
			return fs.ToErrno(err)
		}
		return fs.ToErrno(n.control.commitTemplate(
			n.agentPath,
			n.agentDir,
			string(data),
			n.control.callerUID(ctx),
		))
	}
	if isControlTemporaryName(name) {
		return accessDenied()
	}
	if !n.control.pathModeAllowed(
		ctx,
		n.agentPath,
		n.agentDir,
		newParentPath,
		accessWrite|accessExecute,
	) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := layers.Rename(name, newParentPath, newName, flags); err != nil {
		return fs.ToErrno(err)
	}
	return 0
}

func (n *agentNode) copyControlToOverlay(name, newName string) syscall.Errno {
	layers, err := n.control.layersFor(n.agentPath, n.agentDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	source := filepath.Join(n.agentDir, name)
	if name == agent.ConfigFileName {
		if err := layers.CopyUp(name, false); err != nil {
			return fs.ToErrno(err)
		}
		source = filepath.Join(layers.Upper, name)
	}
	destination := filepath.Join(layers.Upper, newName)
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return fs.ToErrno(err)
	}
	if err := os.Rename(source, destination); err != nil {
		return fs.ToErrno(err)
	}
	return 0
}

func isWritableControlName(name string) bool {
	switch name {
	case agent.ConfigFileName, agent.TemplateFileName, agent.PromptFileName, agent.CancelFileName:
		return true
	default:
		return false
	}
}

func isOutputControlReplacement(source, destination string) bool {
	switch destination {
	case agent.StatusFileName, agent.DoneFileName, agent.FinalResponseFileName:
		return strings.HasPrefix(source, destination+".") && strings.HasSuffix(source, ".tmp")
	default:
		return false
	}
}

func (n *agentNode) promptNode() *promptNode {
	return &promptNode{
		agentPath: n.agentPath,
		agentDir:  n.agentDir,
		path:      promptPath(n.agentDir),
		control:   n.control,
	}
}

func (n *agentNode) ensureControlFiles() error {
	for _, name := range []string{
		agent.TemplateFileName,
		agent.PromptFileName,
		agent.InputFileName,
	} {
		if err := ensureEmptyFile(filepath.Join(n.agentDir, name), 0o600); err != nil {
			return err
		}
	}
	return nil
}
