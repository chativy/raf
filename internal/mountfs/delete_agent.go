// Agent deletion removes backing files, durable sessions, identities, and runtime caches together.
package mountfs

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
)

const installedExecHelper = "/usr/local/libexec/raf-exec"

func (c *controller) removeAgent(agentPath string, callerUID uint32) error {
	if err := agent.ValidatePath(agentPath); err != nil {
		return syscall.ENOENT
	}
	if !c.identities.CanAccess(agentPath, callerUID, true) {
		return syscall.EACCES
	}
	agentDir := agent.StoragePath(c.agentsRoot, agentPath)
	record, err := status.Read(agentDir)
	if err != nil {
		return err
	}
	switch record.Status {
	case status.Queued, status.Running, status.Waiting:
		return syscall.EBUSY
	}
	agentIdentity, exists := c.identities.Record(agentPath)
	if !exists {
		return syscall.ENOENT
	}
	if err := c.removeAgentFiles(agentPath, agentIdentity); err != nil {
		return err
	}
	if err := c.identities.RemoveTree(agentPath); err != nil {
		return fmt.Errorf("remove agent identities: %w", err)
	}
	c.inputMu.Lock()
	delete(c.inputs, agentPath)
	c.inputMu.Unlock()
	c.configMu.Lock()
	delete(c.overlays, agentPath)
	c.configMu.Unlock()
	return nil
}

func (c *controller) agentHasVisibleEntries(agentPath, agentDir string) bool {
	layers, err := c.layersFor(agentPath, agentDir)
	if err != nil {
		return true
	}
	entries, err := layers.ReadDir(".")
	if err != nil {
		return true
	}
	for _, entry := range entries {
		if !isReservedAgentName(entry.Name) {
			return true
		}
	}
	if _, err := layers.Stat(agent.ConfigFileName); err == nil {
		return true
	}
	for _, name := range []string{agent.TemplateFileName, agent.PromptFileName} {
		if hasNonEmptyFile(filepath.Join(agentDir, name)) {
			return true
		}
	}
	for _, name := range []string{agent.StatusFileName, agent.ResponseFileName, agent.FinalResponseFileName} {
		if _, err := os.Lstat(filepath.Join(agentDir, name)); err == nil {
			return true
		}
	}
	if entries, err := os.ReadDir(filepath.Join(agentDir, agent.SubagentsDirName)); err == nil && len(entries) > 0 {
		return true
	}
	for name, visible := range map[string]bool{
		agent.InputFileName:   c.inputVisible(agentDir),
		agent.CancelFileName:  c.cancelVisible(agentDir),
		agent.InquiryFileName: c.inquiryVisible(agentDir),
		agent.DoneFileName:    c.doneVisible(agentDir),
	} {
		if visible {
			if hasNonEmptyFile(filepath.Join(agentDir, name)) {
				return true
			}
		}
	}
	return false
}

func hasNonEmptyFile(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular() && info.Size() > 0
}

func (c *controller) removeAgentFiles(agentPath string, record identity.Record) error {
	stateRoot := filepath.Dir(c.agentsRoot)
	if c.execHelper != "" && uint32(os.Geteuid()) != record.UID {
		if c.deleteNode == "" || c.deleteWorker == "" {
			return fmt.Errorf("agent deletion helper is not configured")
		}
		mountRoot, err := os.MkdirTemp("/tmp", "raf-delete-")
		if err != nil {
			return fmt.Errorf("create deletion mount root: %w", err)
		}
		defer os.RemoveAll(mountRoot)
		if err := os.Chmod(mountRoot, 0o755); err != nil {
			return fmt.Errorf("make deletion mount root traversable: %w", err)
		}
		workDir := filepath.Join(mountRoot, "agents", agent.StorageRelative(agentPath))
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			return fmt.Errorf("create deletion work directory: %w", err)
		}
		output, err := exec.Command(
			c.execHelper,
			"--state-root",
			stateRoot,
			"--mount-root",
			mountRoot,
			"--agent",
			agentPath,
			"--node",
			c.deleteNode,
			"--worker",
			c.deleteWorker,
		).CombinedOutput()
		if err != nil {
			detail := strings.TrimSpace(string(output))
			if detail == "" {
				detail = err.Error()
			}
			return fmt.Errorf("raf-exec delete: %s", detail)
		}
		if err := removeAgentDirectory(agent.StoragePath(c.agentsRoot, agentPath)); err != nil {
			return fmt.Errorf("remove agent workspace directory: %w", err)
		}
		if err := removeAgentDirectory(filepath.Join(stateRoot, ".raf", "sessions", agent.StorageRelative(agentPath))); err != nil {
			return fmt.Errorf("remove agent session directory: %w", err)
		}
		return nil
	}
	if err := os.RemoveAll(agent.StoragePath(c.agentsRoot, agentPath)); err != nil {
		return fmt.Errorf("delete agent workspace: %w", err)
	}
	if err := os.RemoveAll(filepath.Join(stateRoot, ".raf", "sessions", agent.StorageRelative(agentPath))); err != nil {
		return fmt.Errorf("delete agent session: %w", err)
	}
	return nil
}

func removeAgentDirectory(path string) error {
	if err := os.Remove(path); err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return os.RemoveAll(path)
}

func isOrphanedAgentDirectory(path string) bool {
	entries, err := os.ReadDir(path)
	if err != nil {
		return false
	}
	hasWorkspaceLayer := false
	for _, entry := range entries {
		if !entry.IsDir() {
			return false
		}
		switch entry.Name() {
		case agent.EmptyLowerDirName, agent.UpperDirName:
			hasWorkspaceLayer = true
		case agent.SubagentsDirName, agent.InquiriesDirName, "work":
		default:
			return false
		}
	}
	return hasWorkspaceLayer
}

func (c *controller) agentDeletionAllowed(agentDir string) bool {
	record, err := status.Read(agentDir)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	return record.Status != status.Queued && record.Status != status.Running && record.Status != status.Waiting
}
