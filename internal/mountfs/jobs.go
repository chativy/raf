// Job nodes expose control files and the per-job overlay namespace.
package mountfs

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/overlay"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type jobNode struct {
	*fs.LoopbackNode
	jobPath string
	jobDir  string
	control *controller
}

type jobsRootNode struct {
	*fs.LoopbackNode
	control *controller
}

type subjobsNode struct {
	*fs.LoopbackNode
	parentPath string
	control    *controller
}

func isReservedJobName(name string) bool {
	switch name {
	case job.ConfigFileName, job.TemplateFileName, job.PromptFileName, job.SteerFileName, job.InquiryFileName,
		job.StatusFileName, job.DoneFileName, job.ResponseFileName, job.FinalResponseFileName,
		job.SubjobsDirName, job.EmptyLowerDirName, job.UpperDirName, job.WorkDirName, job.InquiriesDirName, job.AnswersDirName:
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
		job.ConfigFileName,
		job.TemplateFileName,
		job.PromptFileName,
		job.SteerFileName,
		job.InquiryFileName,
		job.StatusFileName,
		job.DoneFileName,
		job.ResponseFileName,
		job.FinalResponseFileName,
	} {
		if name == prefix+"~" || strings.HasPrefix(name, prefix+".") {
			return true
		}
	}
	return false
}

func isConfigTemporaryName(name string) bool {
	return name == job.ConfigFileName+"~" || strings.HasPrefix(name, job.ConfigFileName+".")
}

func (n *jobsRootNode) createJob(ctx context.Context, parentPath, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return createJobAt(ctx, &n.Inode, n.RootData, n.control, parentPath, name, mode, out)
}

func (n *subjobsNode) createJob(ctx context.Context, parentPath, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	return createJobAt(ctx, &n.Inode, n.RootData, n.control, parentPath, name, mode, out)
}

func createJobAt(
	ctx context.Context,
	parent *fs.Inode,
	rootData *fs.LoopbackRoot,
	control *controller,
	parentPath string,
	name string,
	mode uint32,
	out *fuse.EntryOut,
) (*fs.Inode, syscall.Errno) {
	jobPath := name
	if parentPath != "" {
		jobPath = filepath.Join(parentPath, name)
	}
	callerUID := control.callerUID(ctx)
	if _, err := control.identities.Ensure(jobPath, callerUID); err != nil {
		return nil, fs.ToErrno(err)
	}
	finalDir := job.StoragePath(control.jobsRoot, jobPath)
	temporary, err := os.MkdirTemp(filepath.Dir(finalDir), ".job-*")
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
	if err := control.populateNewJob(temporary, jobPath); err != nil {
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
	applyOwner(&out.Attr, control.owner(jobPath))
	child := &jobNode{
		LoopbackNode: &fs.LoopbackNode{RootData: rootData},
		jobPath:      jobPath,
		jobDir:       finalDir,
		control:      control,
	}
	inode := parent.NewInode(ctx, child, fs.StableAttr{Mode: posixMode(info.Mode())})
	return inode, 0
}

func (n *jobsRootNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.identities.CanCreate("", n.control.callerUID(ctx)) {
		return 0
	}
	if mask&accessRead == 0 && n.control.identities.RecordForUIDExists(n.control.callerUID(ctx)) {
		return 0
	}
	return accessDenied()
}

func (n *jobsRootNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if err := job.ValidateID(name); err != nil {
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

func (n *jobsRootNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := os.ReadDir(job.StoragePath(n.control.jobsRoot, ""))
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	result := make([]fuse.DirEntry, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || job.ValidateID(entry.Name()) != nil {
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

func (n *jobsRootNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	callerUID := n.control.callerUID(ctx)
	if !n.control.identities.CanCreate("", callerUID) {
		return nil, accessDenied()
	}
	return n.createJob(ctx, "", name, mode, out)
}

func (n *jobsRootNode) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EACCES
}

func (n *jobsRootNode) Unlink(context.Context, string) syscall.Errno {
	return accessDenied()
}

func (n *jobsRootNode) Rmdir(context.Context, string) syscall.Errno {
	return accessDenied()
}

func (n *jobsRootNode) Rename(context.Context, string, fs.InodeEmbedder, string, uint32) syscall.Errno {
	return accessDenied()
}

func (n *subjobsNode) jobIdentityPath() string {
	return n.parentPath
}

func (n *subjobsNode) Access(ctx context.Context, mask uint32) syscall.Errno {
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

func (n *subjobsNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.parentPath, false) && !n.control.canTraverse(ctx, n.parentPath) {
		return accessDenied()
	}
	errno := n.LoopbackNode.Getattr(ctx, handle, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.parentPath))
	}
	return errno
}

func (n *subjobsNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if err := job.ValidateID(name); err != nil {
		return nil, syscall.ENOENT
	}
	childPath := filepath.Join(n.parentPath, name)
	if !n.control.authorized(ctx, childPath, false) {
		return nil, accessDenied()
	}
	child, errno := n.LoopbackNode.Lookup(ctx, name, out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(childPath))
	}
	return child, errno
}

func (n *subjobsNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	entries, err := os.ReadDir(n.control.jobDirectory(n.parentPath, job.SubjobsDirName))
	if err != nil {
		return nil, fs.ToErrno(err)
	}
	result := make([]fuse.DirEntry, 0, len(entries))
	for _, entry := range entries {
		childPath := filepath.Join(n.parentPath, entry.Name())
		if !entry.IsDir() || job.ValidateID(entry.Name()) != nil || !n.control.authorized(ctx, childPath, false) {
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

func (n *subjobsNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	callerUID := n.control.callerUID(ctx)
	if !n.control.identities.CanCreate(n.parentPath, callerUID) {
		return nil, accessDenied()
	}
	return n.createJob(ctx, n.parentPath, name, mode, out)
}

func (n *subjobsNode) Create(context.Context, string, uint32, uint32, *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	return nil, nil, 0, syscall.EACCES
}

func (n *subjobsNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.parentPath, true) {
		return accessDenied()
	}
	return n.LoopbackNode.Unlink(ctx, name)
}

func (n *subjobsNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	return syscall.EPERM
}

func (n *subjobsNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	return syscall.EPERM
}

func (n *jobNode) jobIdentityPath() string {
	return n.jobPath
}

func (n *jobNode) Access(ctx context.Context, mask uint32) syscall.Errno {
	if n.control.authorized(ctx, n.jobPath, writeAccess(mask)) {
		return 0
	}
	if mask&(accessRead|accessWrite) == 0 && n.control.canTraverse(ctx, n.jobPath) {
		return 0
	}
	return accessDenied()
}

func (n *jobNode) Getattr(ctx context.Context, handle fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, false) && !n.control.canTraverse(ctx, n.jobPath) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
	if err != nil {
		errno := n.LoopbackNode.Getattr(ctx, handle, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.jobPath))
		}
		return errno
	}
	info, err := layers.Stat(".")
	if err != nil {
		return fs.ToErrno(err)
	}
	setStat(out, info)
	applyOwner(&out.Attr, n.control.owner(n.jobPath))
	return 0
}

func (n *jobNode) Setattr(ctx context.Context, handle fs.FileHandle, input *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	errno := n.LoopbackNode.Setattr(ctx, handle, withoutOwnerChanges(input), out)
	if errno == 0 {
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
	}
	return errno
}

func (n *jobNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	authorized := n.control.authorized(ctx, n.jobPath, false)
	traversable := n.control.canTraverse(ctx, n.jobPath)
	if !authorized && !traversable {
		return nil, accessDenied()
	}
	if isControlTemporaryName(name) && !isConfigTemporaryName(name) {
		child, errno := n.LoopbackNode.Lookup(ctx, name, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.jobPath))
		}
		return child, errno
	}
	switch name {
	case job.WorkDirName:
		return nil, syscall.ENOENT
	case job.EmptyLowerDirName, job.UpperDirName, job.InquiriesDirName, job.AnswersDirName:
		return nil, syscall.ENOENT
	case job.PromptFileName:
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, n.promptNode(), fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case job.SteerFileName:
		if !n.control.canSteer(ctx, n.jobPath) {
			return nil, accessDenied()
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		out.Attr.Size = 0
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, &steerNode{
			jobPath: n.jobPath,
			control: n.control,
		}, fs.StableAttr{Mode: fuse.S_IFREG}), 0
	case job.InquiryFileName:
		if !n.control.inquiryVisible(n.jobDir) {
			return nil, syscall.ENOENT
		}
		info, err := os.Lstat(filepath.Join(n.jobDir, name))
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, &inquiryNode{
			securedNode: &securedNode{
				LoopbackNode: &fs.LoopbackNode{RootData: n.RootData},
				jobPath:      n.jobPath,
				control:      n.control,
			},
			jobDir: n.jobDir,
		}, stableAttr(info)), 0
	case job.ConfigFileName:
		if !authorized {
			return nil, accessDenied()
		}
		layers, err := n.control.layersFor(n.jobPath, n.jobDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			jobDir:      n.jobDir,
			jobPath:     n.jobPath,
			control:     n.control,
		}
		return n.NewInode(ctx, child, stableAttr(info)), 0
	case job.TemplateFileName:
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := os.Lstat(filepath.Join(n.jobDir, name))
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, &templateNode{
			jobPath: n.jobPath,
			jobDir:  n.jobDir,
			path:    filepath.Join(n.jobDir, name),
			control: n.control,
		}, stableAttr(info)), 0
	case job.StatusFileName, job.DoneFileName,
		job.ResponseFileName, job.FinalResponseFileName:
		if !authorized {
			return nil, accessDenied()
		}
		if err := n.ensureControlFiles(); err != nil {
			return nil, fs.ToErrno(err)
		}
		child, errno := n.LoopbackNode.Lookup(ctx, name, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.jobPath))
		}
		return child, errno
	case job.SubjobsDirName:
		if authorized {
			if err := n.ensureControlFiles(); err != nil {
				return nil, fs.ToErrno(err)
			}
		} else if _, err := os.Stat(filepath.Join(n.jobDir, job.SubjobsDirName)); err != nil {
			return nil, fs.ToErrno(err)
		}
		out.Attr.Mode = fuse.S_IFDIR | 0o700
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		child := &subjobsNode{
			LoopbackNode: &fs.LoopbackNode{RootData: n.RootData},
			parentPath:   n.jobPath,
			control:      n.control,
		}
		return n.NewInode(ctx, child, fs.StableAttr{Mode: fuse.S_IFDIR}), 0
	default:
		if !authorized {
			return nil, accessDenied()
		}
		layers, err := n.control.layersFor(n.jobPath, n.jobDir)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		info, err := layers.Stat(name)
		if err != nil {
			return nil, fs.ToErrno(err)
		}
		setEntry(out, info)
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			jobDir:      n.jobDir,
			jobPath:     n.jobPath,
			control:     n.control,
		}
		return n.NewInode(ctx, child, stableAttr(info)), 0
	}
}

func (n *jobNode) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, false) {
		return fs.NewListDirStream(nil), 0
	}
	if err := n.ensureControlFiles(); err != nil {
		return nil, fs.ToErrno(err)
	}
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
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
		job.ConfigFileName,
		job.TemplateFileName,
		job.PromptFileName,
		job.SteerFileName,
		job.InquiryFileName,
		job.StatusFileName,
		job.DoneFileName,
		job.ResponseFileName,
		job.FinalResponseFileName,
		job.SubjobsDirName,
		job.EmptyLowerDirName,
		job.WorkDirName,
		job.UpperDirName,
		job.InquiriesDirName,
		job.AnswersDirName,
	} {
		delete(resultByName, name)
	}
	for name := range resultByName {
		if isControlTemporaryName(name) {
			delete(resultByName, name)
		}
	}
	for _, name := range []string{
		job.ConfigFileName,
		job.TemplateFileName,
		job.PromptFileName,
		job.SteerFileName,
		job.InquiryFileName,
		job.StatusFileName,
		job.DoneFileName,
		job.ResponseFileName,
		job.FinalResponseFileName,
	} {
		if name == job.PromptFileName || name == job.SteerFileName {
			mode := uint32(fuse.S_IFREG | 0o600)
			resultByName[name] = fuse.DirEntry{Name: name, Mode: mode}
			continue
		}
		if name == job.ConfigFileName {
			continue
		}
		if name == job.InquiryFileName && !n.control.inquiryVisible(n.jobDir) {
			continue
		}
		if info, err := os.Lstat(filepath.Join(n.jobDir, name)); err == nil {
			resultByName[name] = fuse.DirEntry{Name: name, Mode: posixMode(info.Mode())}
		}
	}
	if layersReady {
		info, err := layers.Stat(job.ConfigFileName)
		if err == nil {
			resultByName[job.ConfigFileName] = fuse.DirEntry{
				Name: job.ConfigFileName,
				Mode: posixMode(info.Mode()),
			}
		} else if !os.IsNotExist(err) {
			return nil, fs.ToErrno(err)
		}
	}
	resultByName[job.SubjobsDirName] = fuse.DirEntry{Name: job.SubjobsDirName, Mode: fuse.S_IFDIR | 0o700}
	result := make([]fuse.DirEntry, 0, len(resultByName))
	for _, entry := range resultByName {
		result = append(result, entry)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return fs.NewListDirStream(result), 0
}

func (n *jobNode) OpendirHandle(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	stream, errno := n.Readdir(ctx)
	if errno != 0 {
		return nil, 0, errno
	}
	return stream, 0, 0
}

func (n *jobNode) Create(ctx context.Context, name string, flags uint32, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return nil, nil, 0, accessDenied()
	}
	if isControlTemporaryName(name) && !isConfigTemporaryName(name) {
		child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.jobPath))
		}
		return child, handle, fuseFlags, errno
	}
	switch name {
	case job.PromptFileName:
		prompt := n.promptNode()
		handle, fuseFlags, errno := prompt.Open(ctx, flags)
		if errno != 0 {
			return nil, nil, 0, errno
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, prompt, fs.StableAttr{Mode: fuse.S_IFREG}), handle, fuseFlags, 0
	case job.SteerFileName:
		steer := &steerNode{jobPath: n.jobPath, control: n.control}
		handle, fuseFlags, errno := steer.Open(ctx, flags)
		if errno != 0 {
			return nil, nil, 0, errno
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, steer, fs.StableAttr{Mode: fuse.S_IFREG}), handle, fuseFlags, 0
	case job.InquiryFileName:
		if !n.control.inquiryVisible(n.jobDir) {
			return nil, nil, 0, syscall.ENOENT
		}
		child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.jobPath))
		}
		return child, handle, fuseFlags, errno
	case job.ConfigFileName:
		layers, err := n.control.layersFor(n.jobPath, n.jobDir)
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
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			jobDir:      n.jobDir,
			jobPath:     n.jobPath,
			control:     n.control,
		}
		inode := n.NewInode(ctx, child, stableAttr(info))
		return inode,
			newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.jobPath, n.control, flags),
			fuse.FOPEN_DIRECT_IO,
			0
	case job.TemplateFileName:
		template := &templateNode{
			jobPath: n.jobPath,
			jobDir:  n.jobDir,
			path:    filepath.Join(n.jobDir, name),
			control: n.control,
		}
		handle, fuseFlags, errno := template.Open(ctx, flags)
		if errno != 0 {
			return nil, nil, 0, errno
		}
		out.Attr.Mode = fuse.S_IFREG | 0o600
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		return n.NewInode(ctx, template, fs.StableAttr{Mode: fuse.S_IFREG}), handle, fuseFlags, 0
	case job.StatusFileName, job.DoneFileName,
		job.ResponseFileName, job.FinalResponseFileName:
		child, handle, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
		if errno == 0 {
			applyOwner(&out.Attr, n.control.owner(n.jobPath))
		}
		return child, handle, fuseFlags, errno
	default:
		if isReservedJobName(name) {
			return nil, nil, 0, accessDenied()
		}
		layers, err := n.control.layersFor(n.jobPath, n.jobDir)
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
		applyOwner(&out.Attr, n.control.owner(n.jobPath))
		child := &overlayNode{
			relative:    name,
			overlayRoot: &n.Inode,
			jobDir:      n.jobDir,
			jobPath:     n.jobPath,
			control:     n.control,
		}
		inode := n.NewInode(ctx, child, stableAttr(info))
		return inode, newAuthorizedFile(fs.NewLoopbackFileFromOS(file), n.jobPath, n.control, flags), fuse.FOPEN_DIRECT_IO, 0
	}
}

func (n *jobNode) Unlink(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	if isReservedJobName(name) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	return fs.ToErrno(layers.RemoveFile(name))
}

func (n *jobNode) Rmdir(ctx context.Context, name string) syscall.Errno {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	if isReservedJobName(name) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	return fs.ToErrno(layers.RemoveDir(name))
}

func (n *jobNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if !n.control.authorized(ctx, n.jobPath, true) {
		return nil, accessDenied()
	}
	if isReservedJobName(name) {
		return nil, accessDenied()
	}
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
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
	applyOwner(&out.Attr, n.control.owner(n.jobPath))
	child := &overlayNode{
		relative:    name,
		overlayRoot: &n.Inode,
		jobDir:      n.jobDir,
		jobPath:     n.jobPath,
		control:     n.control,
	}
	return n.NewInode(ctx, child, stableAttr(info)), 0
}

func (n *jobNode) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if isReservedJobName(name) && !isReservedJobName(newName) {
		if !n.control.authorized(ctx, n.jobPath, true) {
			return accessDenied()
		}
		return n.copyControlToOverlay(name, newName)
	}
	if isReservedJobName(name) {
		return accessDenied()
	}
	if !n.control.authorized(ctx, n.jobPath, true) {
		return accessDenied()
	}
	destination, ok := newParent.(*overlayNode)
	newParentPath := "."
	if !ok {
		root, isRoot := newParent.(*jobNode)
		if !isRoot || !sameJob(n.jobPath, root.jobPath) {
			return syscall.EXDEV
		}
	} else {
		if !sameJob(n.jobPath, destination.jobPath) {
			return syscall.EXDEV
		}
		newParentPath = destination.relativePath()
	}
	if isReservedJobName(newName) {
		if newParentPath != "." || flags != 0 || !isWritableControlName(newName) {
			return accessDenied()
		}
		if newName == job.ConfigFileName {
			layers, err := n.control.layersFor(n.jobPath, n.jobDir)
			if err != nil {
				return fs.ToErrno(err)
			}
			return fs.ToErrno(layers.Rename(name, ".", newName, flags))
		}
		errno := n.LoopbackNode.Rename(ctx, name, newParent, newName, flags)
		if errno != 0 || newName != job.TemplateFileName {
			return errno
		}
		data, err := os.ReadFile(filepath.Join(n.jobDir, job.TemplateFileName))
		if err != nil {
			return fs.ToErrno(err)
		}
		return fs.ToErrno(n.control.commitTemplate(
			n.jobPath,
			n.jobDir,
			string(data),
			n.control.callerUID(ctx),
		))
	}
	if isControlTemporaryName(name) {
		return accessDenied()
	}
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	if err := layers.Rename(name, newParentPath, newName, flags); err != nil {
		return fs.ToErrno(err)
	}
	return 0
}

func (n *jobNode) copyControlToOverlay(name, newName string) syscall.Errno {
	layers, err := n.control.layersFor(n.jobPath, n.jobDir)
	if err != nil {
		return fs.ToErrno(err)
	}
	source := filepath.Join(n.jobDir, name)
	if name == job.ConfigFileName {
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
	case job.ConfigFileName, job.TemplateFileName, job.PromptFileName, job.InquiryFileName, job.StatusFileName,
		job.DoneFileName, job.ResponseFileName, job.FinalResponseFileName:
		return true
	default:
		return false
	}
}

func (n *jobNode) promptNode() *promptNode {
	return &promptNode{
		jobPath: n.jobPath,
		jobDir:  n.jobDir,
		path:    promptPath(n.jobDir),
		control: n.control,
	}
}

func (n *jobNode) ensureControlFiles() error {
	for _, name := range []string{job.TemplateFileName, job.PromptFileName, job.SteerFileName} {
		if err := ensureEmptyFile(filepath.Join(n.jobDir, name), 0o600); err != nil {
			return err
		}
	}
	return nil
}
