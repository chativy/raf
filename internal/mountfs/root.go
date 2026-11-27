// Root exposes the canonical jobs tree and the read-only status view.
package mountfs

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/job"
	"github.com/hanwen/go-fuse/v3/fs"
)

type rootNode struct {
	fs.Inode
	jobsOps  fs.InodeEmbedder
	jobsRoot *fs.Inode
	control  *controller
}

func (n *rootNode) OnAdd(ctx context.Context) {
	jobsInode := n.NewPersistentInode(ctx, n.jobsOps, fs.StableAttr{Mode: syscall.S_IFDIR})
	n.jobsRoot = jobsInode
	n.AddChild("jobs", jobsInode, true)

	statusNode := &statusViewNode{control: n.control}
	statusInode := n.NewPersistentInode(ctx, statusNode, fs.StableAttr{Mode: syscall.S_IFDIR})
	n.AddChild("by-status", statusInode, true)
}

func newRoot(stateRoot string, jobs fs.InodeEmbedder, control *controller) *rootNode {
	root := &rootNode{
		control: control,
	}
	jobsNode := &jobsRootNode{
		LoopbackNode: jobs.(*fs.LoopbackNode),
		control:      control,
	}
	root.jobsOps = jobsNode
	loopback := jobsNode.RootData
	loopback.NewNode = func(rootData *fs.LoopbackRoot, parent *fs.Inode, name string, stat *syscall.Stat_t) fs.InodeEmbedder {
		relative := ""
		if parent != nil && root.jobsRoot != nil {
			relative = parent.Path(root.jobsRoot)
		}
		path := name
		if relative != "" {
			path = filepath.Join(relative, name)
		}
		jobPath, isJob := jobPathForStoragePath(path)
		if isJob && stat.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			return &jobNode{
				LoopbackNode: &fs.LoopbackNode{RootData: rootData},
				jobPath:      jobPath,
				jobDir:       job.StoragePath(filepath.Join(stateRoot, "jobs"), jobPath),
				control:      control,
			}
		}
		if childJobPath, name, ok := directJobChild(path); ok {
			jobDir := job.StoragePath(filepath.Join(stateRoot, "jobs"), childJobPath)
			switch name {
			case job.SteerFileName:
				return &steerNode{jobPath: childJobPath, control: control}
			case job.PromptFileName:
				return &promptNode{
					jobPath: childJobPath,
					jobDir:  jobDir,
					path:    promptPath(jobDir),
					control: control,
				}
			case job.SubjobsDirName:
				return &subjobsNode{
					LoopbackNode: &fs.LoopbackNode{RootData: rootData},
					parentPath:   childJobPath,
					control:      control,
				}
			case job.InquiryFileName:
				return &inquiryNode{
					securedNode: &securedNode{
						LoopbackNode: &fs.LoopbackNode{RootData: rootData},
						jobPath:      childJobPath,
						control:      control,
					},
					jobDir: jobDir,
				}
			case job.TemplateFileName:
				return &templateNode{
					jobPath: childJobPath,
					jobDir:  jobDir,
					path:    filepath.Join(jobDir, job.TemplateFileName),
					control: control,
				}
			case job.ConfigFileName, job.StatusFileName, job.DoneFileName,
				job.ResponseFileName, job.FinalResponseFileName:
				return &securedNode{
					LoopbackNode: &fs.LoopbackNode{RootData: rootData},
					jobPath:      childJobPath,
					control:      control,
				}
			case job.EmptyLowerDirName, job.WorkDirName, job.UpperDirName, job.InquiriesDirName, job.AnswersDirName:
				return &securedNode{
					LoopbackNode: &fs.LoopbackNode{RootData: rootData},
					jobPath:      jobPathForRelative(path),
					control:      control,
				}
			default:
				if isControlTemporaryName(name) {
					return &securedNode{
						LoopbackNode: &fs.LoopbackNode{RootData: rootData},
						jobPath:      childJobPath,
						control:      control,
					}
				}
				return &overlayNode{
					relative:    name,
					overlayRoot: parent,
					jobDir:      jobDir,
					jobPath:     childJobPath,
					control:     control,
				}
			}
		}
		return &securedNode{
			LoopbackNode: &fs.LoopbackNode{RootData: rootData},
			jobPath:      jobPathForRelative(path),
			control:      control,
		}
	}
	return root
}

func directJobChild(path string) (string, string, bool) {
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) < 2 {
		return "", "", false
	}
	name := parts[len(parts)-1]
	parent := strings.Join(parts[:len(parts)-1], string(filepath.Separator))
	jobPath, isJob := jobPathForStoragePath(parent)
	return jobPath, name, isJob
}

func jobPathForStoragePath(path string) (string, bool) {
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) == 0 || len(parts)%2 == 0 {
		return "", false
	}
	jobParts := make([]string, 0, (len(parts)+1)/2)
	for index, part := range parts {
		if index%2 == 1 {
			if part != job.SubjobsDirName {
				return "", false
			}
			continue
		}
		if job.ValidateID(part) != nil {
			return "", false
		}
		jobParts = append(jobParts, part)
	}
	return filepath.Join(jobParts...), true
}

func jobPathForRelative(path string) string {
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) == 0 {
		return ""
	}
	jobPath := parts[0]
	for index := 1; index+1 < len(parts); {
		if parts[index] != job.SubjobsDirName {
			break
		}
		jobPath = filepath.Join(jobPath, parts[index+1])
		index += 2
	}
	return jobPath
}
