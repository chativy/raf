// Root exposes agents, mount skills, the mount prompt, and the read-only status view.
package mountfs

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/hanwen/go-fuse/v3/fs"
)

type rootNode struct {
	fs.Inode
	agentsOps  fs.InodeEmbedder
	agentsRoot *fs.Inode
	skillsOps  fs.InodeEmbedder
	control    *controller
}

func (n *rootNode) OnAdd(ctx context.Context) {
	agentsInode := n.NewPersistentInode(ctx, n.agentsOps, fs.StableAttr{Mode: syscall.S_IFDIR})
	n.agentsRoot = agentsInode
	n.AddChild("agents", agentsInode, true)

	if n.skillsOps != nil {
		skillsInode := n.NewPersistentInode(
			ctx,
			n.skillsOps,
			fs.StableAttr{Mode: syscall.S_IFDIR},
		)
		n.AddChild(mountSkillsDirName, skillsInode, true)
	}

	systemPrompt := &systemPromptNode{
		path:    mountSystemPromptPath(filepath.Dir(n.control.agentsRoot)),
		control: n.control,
	}
	systemPromptInode := n.NewPersistentInode(
		ctx,
		systemPrompt,
		fs.StableAttr{Mode: syscall.S_IFREG},
	)
	n.AddChild(mountSystemPromptFileName, systemPromptInode, true)

	statusNode := &statusViewNode{control: n.control}
	statusInode := n.NewPersistentInode(ctx, statusNode, fs.StableAttr{Mode: syscall.S_IFDIR})
	n.AddChild("by-status", statusInode, true)
}

func newRoot(
	stateRoot string,
	agents fs.InodeEmbedder,
	control *controller,
	mountSkills ...fs.InodeEmbedder,
) *rootNode {
	root := &rootNode{
		control: control,
	}
	agentsNode := &agentsRootNode{
		LoopbackNode: agents.(*fs.LoopbackNode),
		control:      control,
	}
	root.agentsOps = agentsNode
	if len(mountSkills) > 0 {
		skillsNode := &mountSkillsNode{
			LoopbackNode: mountSkills[0].(*fs.LoopbackNode),
			control:      control,
		}
		skillsNode.RootData.NewNode = func(
			rootData *fs.LoopbackRoot,
			_ *fs.Inode,
			_ string,
			_ *syscall.Stat_t,
		) fs.InodeEmbedder {
			return &mountSkillsNode{
				LoopbackNode: &fs.LoopbackNode{RootData: rootData},
				control:      control,
			}
		}
		root.skillsOps = skillsNode
	}
	loopback := agentsNode.RootData
	loopback.NewNode = func(rootData *fs.LoopbackRoot, parent *fs.Inode, name string, stat *syscall.Stat_t) fs.InodeEmbedder {
		relative := ""
		if parent != nil && root.agentsRoot != nil {
			relative = parent.Path(root.agentsRoot)
		}
		path := name
		if relative != "" {
			path = filepath.Join(relative, name)
		}
		agentPath, isAgent := agentPathForStoragePath(path)
		if isAgent && stat.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			return &agentNode{
				LoopbackNode: &fs.LoopbackNode{RootData: rootData},
				agentPath:    agentPath,
				agentDir:     agent.StoragePath(filepath.Join(stateRoot, "agents"), agentPath),
				control:      control,
			}
		}
		if childAgentPath, name, ok := directAgentChild(path); ok {
			agentDir := agent.StoragePath(filepath.Join(stateRoot, "agents"), childAgentPath)
			switch name {
			case agent.CancelFileName:
				return &cancelNode{
					agentPath: childAgentPath,
					agentDir:  agentDir,
					control:   control,
				}
			case agent.PromptFileName:
				return &promptNode{
					agentPath: childAgentPath,
					agentDir:  agentDir,
					path:      promptPath(agentDir),
					control:   control,
				}
			case agent.SubagentsDirName:
				return &subagentsNode{
					LoopbackNode: &fs.LoopbackNode{RootData: rootData},
					parentPath:   childAgentPath,
					control:      control,
				}
			case agent.InquiryFileName:
				return &inquiryNode{
					agentPath: childAgentPath,
					agentDir:  agentDir,
					control:   control,
				}
			case agent.TemplateFileName:
				return &templateNode{
					agentPath: childAgentPath,
					agentDir:  agentDir,
					path:      filepath.Join(agentDir, agent.TemplateFileName),
					control:   control,
				}
			case agent.ConfigFileName, agent.InputFileName, agent.CronFileName,
				agent.StatusFileName, agent.DoneFileName, agent.ResponseFileName,
				agent.FinalResponseFileName, agent.CronLogFileName:
				return &securedNode{
					LoopbackNode: &fs.LoopbackNode{RootData: rootData},
					agentPath:    childAgentPath,
					control:      control,
				}
			case agent.EmptyLowerDirName, agent.UpperDirName, agent.InquiriesDirName:
				return &securedNode{
					LoopbackNode: &fs.LoopbackNode{RootData: rootData},
					agentPath:    agentPathForRelative(path),
					control:      control,
				}
			default:
				if isControlTemporaryName(name) {
					return &securedNode{
						LoopbackNode: &fs.LoopbackNode{RootData: rootData},
						agentPath:    childAgentPath,
						control:      control,
					}
				}
				return &overlayNode{
					relative:    name,
					overlayRoot: parent,
					agentDir:    agentDir,
					agentPath:   childAgentPath,
					control:     control,
				}
			}
		}
		return &securedNode{
			LoopbackNode: &fs.LoopbackNode{RootData: rootData},
			agentPath:    agentPathForRelative(path),
			control:      control,
		}
	}
	return root
}

func directAgentChild(path string) (string, string, bool) {
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) < 2 {
		return "", "", false
	}
	name := parts[len(parts)-1]
	parent := strings.Join(parts[:len(parts)-1], string(filepath.Separator))
	agentPath, isAgent := agentPathForStoragePath(parent)
	return agentPath, name, isAgent
}

func agentPathForStoragePath(path string) (string, bool) {
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) == 0 || len(parts)%2 == 0 {
		return "", false
	}
	agentParts := make([]string, 0, (len(parts)+1)/2)
	for index, part := range parts {
		if index%2 == 1 {
			if part != agent.SubagentsDirName {
				return "", false
			}
			continue
		}
		if agent.ValidateID(part) != nil {
			return "", false
		}
		agentParts = append(agentParts, part)
	}
	return filepath.Join(agentParts...), true
}

func agentPathForRelative(path string) string {
	parts := strings.Split(path, string(filepath.Separator))
	if len(parts) == 0 {
		return ""
	}
	agentPath := parts[0]
	for index := 1; index+1 < len(parts); {
		if parts[index] != agent.SubagentsDirName {
			break
		}
		agentPath = filepath.Join(agentPath, parts[index+1])
		index += 2
	}
	return agentPath
}
