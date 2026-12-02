// Controller validates committed control-file writes before journaling them.
package mountfs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/overlay"
	"github.com/chativy/raf/internal/status"
	"github.com/chativy/raf/internal/workspace"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type controller struct {
	mu           sync.Mutex
	journal      *event.Journal
	identities   *identity.Store
	adminUID     uint32
	agentsRoot   string
	mountRoot    string
	execHelper   string
	deleteNode   string
	deleteWorker string
	notifyEvent  func()
	inputMu      sync.Mutex
	inputs       map[string]*inputStream
	configMu     sync.RWMutex
	overlays     map[string]cachedOverlay
}

type cachedOverlay struct {
	source workspaceSource
	layers overlay.Layers
}

type workspaceSource struct {
	templateValue   string
	templateSize    int64
	templateModTime int64
	configPath      string
	configSize      int64
	configModTime   int64
}

func (c *controller) commitPrompt(agentPath, agentDir, text string, callerUID uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.identities.CanAccess(agentPath, callerUID, true) {
		return fmt.Errorf("identity %d cannot write agent %q", callerUID, agentPath)
	}
	if strings.TrimSpace(text) == "" {
		return c.writeStatus(agentPath, agentDir, status.Setup, "prompt is empty")
	}
	_, prepared, err := c.loadWorkspace(agentDir)
	if err != nil {
		return c.failPrompt(agentPath, agentDir, err)
	}
	references, err := agent.ParseReferences(text)
	if err != nil {
		return c.failPrompt(agentPath, agentDir, err)
	}
	for _, reference := range references {
		info, err := prepared.Layers.Stat(reference.Path)
		if err != nil {
			return c.failPrompt(agentPath, agentDir, fmt.Errorf("attachment %q: %w", reference.Path, err))
		}
		if !info.Mode().IsRegular() {
			return c.failPrompt(agentPath, agentDir, fmt.Errorf("attachment %q is not a regular file", reference.Path))
		}
	}
	if err := resetReservedFiles(agentDir); err != nil {
		return c.failPrompt(agentPath, agentDir, err)
	}
	if err := c.resetInputStream(agentPath); err != nil {
		return c.failPrompt(agentPath, agentDir, fmt.Errorf("reset input stream: %w", err))
	}
	if err := c.writeStatus(agentPath, agentDir, status.Queued, "prompt committed"); err != nil {
		return err
	}
	if err := c.identities.Activate(agentPath, callerUID); err != nil {
		return c.failPrompt(agentPath, agentDir, err)
	}
	if err := c.identities.Adopt(agentPath, agentDir); err != nil {
		return c.failPrompt(agentPath, agentDir, err)
	}
	record, exists := c.identities.Record(agentPath)
	if !exists {
		return c.failPrompt(agentPath, agentDir, fmt.Errorf("identity for agent %q is missing", agentPath))
	}
	if err := c.appendEvent(event.Prompt, agentPath, text, record.CreatorUID, record.UID, record.GID); err != nil {
		return c.failPrompt(agentPath, agentDir, err)
	}
	return nil
}

func (c *controller) commitTemplate(agentPath, agentDir, text string, callerUID uint32) error {
	if !c.identities.CanAccess(agentPath, callerUID, true) {
		return fmt.Errorf("identity %d cannot write agent %q", callerUID, agentPath)
	}
	record, err := status.Read(agentDir)
	if err != nil {
		return err
	}
	if record.Status != status.Setup {
		return fmt.Errorf("template cannot change after agent %q starts", agentPath)
	}
	templateValue := strings.TrimSpace(text)
	if templateValue == "" {
		return nil
	}
	templateDirectory, err := workspace.ResolveDirectory(agentDir, templateValue)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", agent.TemplateFileName, err)
	}
	promptPath := filepath.Join(templateDirectory, agent.PromptFileName)
	data, err := os.ReadFile(promptPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read template prompt: %w", err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}
	path := filepath.Join(agentDir, agent.PromptFileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write agent prompt: %w", err)
	}
	return c.commitPrompt(agentPath, agentDir, string(data), callerUID)
}

func resetReservedFiles(agentDir string) error {
	if err := os.Remove(filepath.Join(agentDir, agent.DoneFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reset done file: %w", err)
	}
	return nil
}

func (c *controller) commitInput(agentPath, agentDir, text string, callerUID uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if !c.identities.CanAccess(agentPath, callerUID, true) {
		return fmt.Errorf("identity %d cannot write agent %q", callerUID, agentPath)
	}
	agentStatus, err := status.Read(agentDir)
	if err != nil {
		return err
	}
	if agentStatus.Status == status.Setup {
		return fmt.Errorf("agent %q is not active", agentPath)
	}
	if agentStatus.Status == status.Failed || agentStatus.Status == status.Canceled {
		return fmt.Errorf("agent %q is not accepting input", agentPath)
	}
	record, exists := c.identities.Record(agentPath)
	if !exists {
		return fmt.Errorf("identity for agent %q is missing", agentPath)
	}
	if inquiryID, waiting := c.inquiryID(agentDir); waiting {
		return c.appendAnswer(
			agentPath,
			text,
			inquiryID,
			record.CreatorUID,
			record.UID,
			record.GID,
		)
	}
	return c.appendEvent(event.Input, agentPath, text, record.CreatorUID, record.UID, record.GID)
}

func (c *controller) commitCancel(agentPath, agentDir, reason string, callerUID uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, exists := c.identities.Record(agentPath)
	if !exists || (!c.identities.IsAdmin(callerUID) && record.UID != callerUID) {
		return fmt.Errorf("identity %d cannot cancel agent %q", callerUID, agentPath)
	}
	current, err := status.Read(agentDir)
	if err != nil {
		return err
	}
	switch current.Status {
	case status.Canceled:
		return nil
	case status.Done, status.Failed:
		return fmt.Errorf("agent %q is already terminal", agentPath)
	}
	value := strings.TrimSpace(reason)
	if value == "" {
		value = "user canceled"
	}
	if err := os.Remove(filepath.Join(agentDir, agent.DoneFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove done file: %w", err)
	}
	if err := c.writeStatus(agentPath, agentDir, status.Canceled, value); err != nil {
		return err
	}
	return c.appendEvent(event.Cancel, agentPath, value, record.CreatorUID, record.UID, record.GID)
}

func (c *controller) appendEvent(
	kind event.Kind,
	agentPath string,
	text string,
	creatorUID uint32,
	principalUID uint32,
	principalGID uint32,
) error {
	if err := c.journal.Append(kind, agentPath, text, creatorUID, principalUID, principalGID); err != nil {
		return err
	}
	c.eventCommitted()
	return nil
}

func (c *controller) appendAnswer(
	agentPath string,
	text string,
	inquiryID string,
	creatorUID uint32,
	principalUID uint32,
	principalGID uint32,
) error {
	if err := c.journal.AppendAnswer(agentPath, text, inquiryID, creatorUID, principalUID, principalGID); err != nil {
		return err
	}
	c.eventCommitted()
	return nil
}

func (c *controller) eventCommitted() {
	if c.notifyEvent != nil {
		c.notifyEvent()
	}
}

func (c *controller) callerUID(ctx context.Context) uint32 {
	caller, ok := fuse.FromContext(ctx)
	if !ok {
		return c.adminUID
	}
	return caller.Uid
}

func (c *controller) authorize(ctx context.Context, agentPath string, write bool) error {
	callerUID := c.callerUID(ctx)
	if !c.identities.CanAccess(agentPath, callerUID, write) {
		return fmt.Errorf("identity %d cannot %s agent %q", callerUID, accessVerb(write), agentPath)
	}
	return nil
}

func accessVerb(write bool) string {
	if write {
		return "write"
	}
	return "read"
}

func (c *controller) ensureAgentDirectory(agentPath string) error {
	directory := c.agentDirectory(agentPath, agent.SubagentsDirName)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create subagent directory: %w", err)
	}
	return nil
}

func (c *controller) agentDirectory(agentPath, name string) string {
	return filepath.Join(agent.StoragePath(c.agentsRoot, agentPath), name)
}

func (c *controller) layersFor(agentPath, agentDir string) (overlay.Layers, error) {
	for {
		source, err := c.workspaceSourceFor(agentDir)
		if err != nil {
			return overlay.Layers{}, err
		}
		c.configMu.RLock()
		cached, exists := c.overlays[agentPath]
		c.configMu.RUnlock()
		if exists && cached.source == source {
			return cached.layers, nil
		}
		prepared, err := c.prepareLayers(agentDir, source)
		if err != nil {
			return overlay.Layers{}, err
		}
		if source.templateValue != "" {
			excluded, err := c.runtimeExclusions(prepared.Lower)
			if err != nil {
				return overlay.Layers{}, err
			}
			prepared.Layers.Excluded = excluded
		}
		c.configMu.Lock()
		if c.overlays == nil {
			c.overlays = make(map[string]cachedOverlay)
		}
		after, err := c.workspaceSourceFor(agentDir)
		if err != nil || after != source {
			c.configMu.Unlock()
			continue
		}
		c.overlays[agentPath] = cachedOverlay{
			source: source,
			layers: prepared.Layers,
		}
		c.configMu.Unlock()
		return prepared.Layers, nil
	}
}

func (c *controller) prepareLayers(agentDir string, source workspaceSource) (workspace.Result, error) {
	if source.templateValue == "" {
		return workspace.PrepareEmpty(agentDir)
	}
	return workspace.Prepare(agentDir, source.templateValue)
}

func (c *controller) loadWorkspace(agentDir string) (agent.Config, workspace.Result, error) {
	source, err := c.workspaceSourceFor(agentDir)
	if err != nil {
		return agent.Config{}, workspace.Result{}, err
	}
	return c.loadWorkspaceSource(agentDir, source)
}

func (c *controller) loadWorkspaceSource(
	agentDir string,
	source workspaceSource,
) (agent.Config, workspace.Result, error) {
	var config agent.Config
	var err error
	if source.configPath == "" {
		config, err = agent.ParseConfig([]byte(`{}`))
	} else {
		config, err = agent.LoadConfig(source.configPath)
	}
	if err != nil {
		return agent.Config{}, workspace.Result{}, err
	}
	var prepared workspace.Result
	if source.templateValue == "" {
		prepared, err = workspace.PrepareEmpty(agentDir)
	} else {
		prepared, err = workspace.Prepare(agentDir, source.templateValue)
	}
	return config, prepared, err
}

func (c *controller) workspaceSourceFor(agentDir string) (workspaceSource, error) {
	templateValue, templateSize, templateModTime, err := readTemplateBootstrap(agentDir)
	if err != nil {
		return workspaceSource{}, err
	}
	upperConfig := filepath.Join(agentDir, agent.UpperDirName, agent.ConfigFileName)
	configPath, configSize, configModTime, err := optionalFile(upperConfig)
	if err != nil {
		return workspaceSource{}, fmt.Errorf("stat config: %w", err)
	}
	if templateValue != "" && configPath == "" {
		templateDirectory, err := workspace.ResolveDirectory(agentDir, templateValue)
		if err != nil {
			return workspaceSource{}, fmt.Errorf("resolve %s: %w", agent.TemplateFileName, err)
		}
		configPath, configSize, configModTime, err = optionalFile(filepath.Join(templateDirectory, agent.ConfigFileName))
		if err != nil {
			return workspaceSource{}, fmt.Errorf("stat config: %w", err)
		}
	}
	return workspaceSource{
		templateValue:   templateValue,
		templateSize:    templateSize,
		templateModTime: templateModTime,
		configPath:      configPath,
		configSize:      configSize,
		configModTime:   configModTime,
	}, nil
}

func optionalFile(path string) (string, int64, int64, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, 0, nil
	}
	if err != nil {
		return "", 0, 0, err
	}
	return path, info.Size(), info.ModTime().UnixNano(), nil
}

func readTemplateBootstrap(agentDir string) (string, int64, int64, error) {
	path := filepath.Join(agentDir, agent.TemplateFileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, 0, nil
	}
	if err != nil {
		return "", 0, 0, fmt.Errorf("read %s: %w", agent.TemplateFileName, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", 0, 0, fmt.Errorf("stat %s: %w", agent.TemplateFileName, err)
	}
	value := strings.TrimSpace(string(data))
	if strings.IndexByte(value, 0) >= 0 {
		return "", 0, 0, fmt.Errorf("%s contains a NUL byte", agent.TemplateFileName)
	}
	if value == "" {
		return "", info.Size(), info.ModTime().UnixNano(), nil
	}
	return value, info.Size(), info.ModTime().UnixNano(), nil
}

func pathContains(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && (relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))))
}

func (c *controller) runtimeExclusions(lower string) ([]string, error) {
	stateRoot, err := filepath.Abs(filepath.Dir(c.agentsRoot))
	if err != nil {
		return nil, err
	}
	templatesRoot := filepath.Join(stateRoot, "templates")
	if pathContains(stateRoot, lower) && !pathContains(templatesRoot, lower) {
		return nil, fmt.Errorf("template %s is inside RAF runtime path %s", lower, stateRoot)
	}
	if c.mountRoot != "" {
		absoluteMount, err := filepath.Abs(c.mountRoot)
		if err != nil {
			return nil, err
		}
		if pathContains(absoluteMount, lower) {
			return nil, fmt.Errorf("template %s is inside RAF runtime path %s", lower, absoluteMount)
		}
	}
	roots := []string{stateRoot}
	if c.mountRoot != "" {
		roots = append(roots, c.mountRoot)
	}
	var excluded []string
	for _, root := range roots {
		root, err = filepath.Abs(root)
		if err != nil {
			return nil, err
		}
		if pathContains(lower, root) {
			relative, err := filepath.Rel(lower, root)
			if err != nil {
				return nil, err
			}
			excluded = append(excluded, relative)
		}
	}
	return excluded, nil
}

func (c *controller) ensurePhysicalControls(agentPath string) error {
	agentDir := agent.StoragePath(c.agentsRoot, agentPath)
	for _, file := range []struct {
		name string
		mode os.FileMode
	}{
		{agent.TemplateFileName, 0o600},
		{agent.InputFileName, 0o600},
	} {
		if err := ensureEmptyFile(filepath.Join(agentDir, file.name), file.mode); err != nil {
			return fmt.Errorf("create %s file: %w", file.name, err)
		}
	}
	if err := ensureDefaultCrontab(filepath.Join(agentDir, agent.CronFileName), 0o600); err != nil {
		return fmt.Errorf("create %s file: %w", agent.CronFileName, err)
	}
	return nil
}

func ensureEmptyFile(path string, mode os.FileMode) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode().IsRegular() {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	return file.Close()
}

func ensureDefaultCrontab(path string, mode os.FileMode) error {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode().IsRegular() {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	if _, err := file.WriteString(agent.DefaultCrontab); err != nil {
		file.Close()
		os.Remove(path)
		return err
	}
	if err := file.Close(); err != nil {
		os.Remove(path)
		return err
	}
	return nil
}

func (c *controller) populateNewAgent(directory, agentPath string) error {
	for _, name := range []string{agent.TemplateFileName, agent.InputFileName} {
		if err := ensureEmptyFile(filepath.Join(directory, name), 0o600); err != nil {
			return fmt.Errorf("create %s file: %w", name, err)
		}
	}
	if err := ensureDefaultCrontab(filepath.Join(directory, agent.CronFileName), 0o600); err != nil {
		return fmt.Errorf("create %s file: %w", agent.CronFileName, err)
	}
	if err := os.Mkdir(filepath.Join(directory, agent.SubagentsDirName), 0o700); err != nil {
		return fmt.Errorf("create subagents directory: %w", err)
	}
	record, exists := c.identities.Record(agentPath)
	if !exists {
		return fmt.Errorf("identity for agent %q is missing", agentPath)
	}
	return status.WriteWithIdentity(directory, status.Setup, "agent created", record.UID, record.GID, record.CreatorUID)
}

func (c *controller) discoverAgents(parentPath, directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("scan agents: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || agent.ValidateID(entry.Name()) != nil {
			continue
		}
		agentPath := entry.Name()
		if parentPath != "" {
			agentPath = filepath.Join(parentPath, entry.Name())
		}
		if _, err := c.identities.Ensure(agentPath, c.adminUID); err != nil {
			return err
		}
		if err := c.ensureAgentDirectory(agentPath); err != nil {
			return err
		}
		if err := c.ensurePhysicalControls(agentPath); err != nil {
			return err
		}
		agentDir := agent.StoragePath(c.agentsRoot, agentPath)
		if _, err := os.Stat(filepath.Join(agentDir, agent.StatusFileName)); errors.Is(err, os.ErrNotExist) {
			if err := c.writeStatus(agentPath, agentDir, status.Setup, "agent discovered"); err != nil {
				return err
			}
		}
		if err := c.discoverAgents(agentPath, c.agentDirectory(agentPath, agent.SubagentsDirName)); err != nil {
			return err
		}
	}
	return nil
}

func (c *controller) failPrompt(agentPath, agentDir string, cause error) error {
	reason := cause.Error()
	if err := c.writeStatus(agentPath, agentDir, status.Failed, reason); err != nil {
		return fmt.Errorf("%v; update status: %w", cause, err)
	}
	return cause
}

func (c *controller) writeStatus(agentPath, agentDir string, value status.Status, reason string) error {
	previous := status.Status("")
	if _, err := os.Stat(filepath.Join(agentDir, agent.StatusFileName)); err == nil {
		if record, readErr := status.Read(agentDir); readErr == nil {
			previous = record.Status
		}
	}
	record, exists := c.identities.Record(agentPath)
	var err error
	if !exists {
		err = status.Write(agentDir, value, reason)
	} else {
		err = status.WriteWithIdentity(agentDir, value, reason, record.UID, record.GID, record.CreatorUID)
	}
	if err != nil {
		return err
	}
	if previous != value {
		c.runStateCommand(agentPath, agentDir, previous, value, reason)
	}
	return nil
}
