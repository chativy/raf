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

	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/overlay"
	"github.com/chativy/raf/internal/status"
	"github.com/chativy/raf/internal/workspace"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type controller struct {
	mu         sync.Mutex
	journal    *event.Journal
	identities *identity.Store
	adminUID   uint32
	jobsRoot   string
	mountRoot  string
	configMu   sync.RWMutex
	overlays   map[string]cachedOverlay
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

func (c *controller) commitPrompt(jobPath, jobDir, text string, callerUID uint32) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.identities.CanAccess(jobPath, callerUID, true) {
		return fmt.Errorf("identity %d cannot write job %q", callerUID, jobPath)
	}
	if strings.TrimSpace(text) == "" {
		return c.writeStatus(jobPath, jobDir, status.Setup, "prompt is empty")
	}
	_, prepared, err := c.loadWorkspace(jobDir)
	if err != nil {
		return c.failPrompt(jobPath, jobDir, err)
	}
	references, err := job.ParseReferences(text)
	if err != nil {
		return c.failPrompt(jobPath, jobDir, err)
	}
	for _, reference := range references {
		info, err := prepared.Layers.Stat(reference.Path)
		if err != nil {
			return c.failPrompt(jobPath, jobDir, fmt.Errorf("attachment %q: %w", reference.Path, err))
		}
		if !info.Mode().IsRegular() {
			return c.failPrompt(jobPath, jobDir, fmt.Errorf("attachment %q is not a regular file", reference.Path))
		}
	}
	if err := resetReservedFiles(jobDir); err != nil {
		return c.failPrompt(jobPath, jobDir, err)
	}
	if err := c.writeStatus(jobPath, jobDir, status.Queued, "prompt committed"); err != nil {
		return err
	}
	if err := c.identities.Activate(jobPath, callerUID); err != nil {
		return c.failPrompt(jobPath, jobDir, err)
	}
	if err := c.identities.Adopt(jobPath, jobDir); err != nil {
		return c.failPrompt(jobPath, jobDir, err)
	}
	record, exists := c.identities.Record(jobPath)
	if !exists {
		return c.failPrompt(jobPath, jobDir, fmt.Errorf("identity for job %q is missing", jobPath))
	}
	if err := c.journal.Append(event.Prompt, jobPath, text, record.CreatorUID, record.UID, record.GID); err != nil {
		return c.failPrompt(jobPath, jobDir, err)
	}
	return nil
}

func (c *controller) commitTemplate(jobPath, jobDir, text string, callerUID uint32) error {
	if !c.identities.CanAccess(jobPath, callerUID, true) {
		return fmt.Errorf("identity %d cannot write job %q", callerUID, jobPath)
	}
	record, err := status.Read(jobDir)
	if err != nil {
		return err
	}
	if record.Status != status.Setup {
		return fmt.Errorf("template cannot change after job %q starts", jobPath)
	}
	templateValue := strings.TrimSpace(text)
	if templateValue == "" {
		return nil
	}
	templateDirectory, err := workspace.ResolveDirectory(jobDir, templateValue)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", job.TemplateFileName, err)
	}
	promptPath := filepath.Join(templateDirectory, job.PromptFileName)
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
	path := filepath.Join(jobDir, job.PromptFileName)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write job prompt: %w", err)
	}
	return c.commitPrompt(jobPath, jobDir, string(data), callerUID)
}

func resetReservedFiles(jobDir string) error {
	if err := os.Remove(filepath.Join(jobDir, job.DoneFileName)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("reset done file: %w", err)
	}
	for _, name := range []string{job.SteerFileName} {
		if err := os.Truncate(filepath.Join(jobDir, name), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("reset %s file: %w", name, err)
		}
	}
	return nil
}

func (c *controller) commitSteer(jobPath, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if strings.TrimSpace(text) == "" {
		return nil
	}
	jobStatus, err := status.Read(job.StoragePath(c.jobsRoot, jobPath))
	if err != nil {
		return err
	}
	if jobStatus.Status == status.Setup {
		return fmt.Errorf("job %q is not active", jobPath)
	}
	record, exists := c.identities.Record(jobPath)
	if !exists {
		return fmt.Errorf("identity for job %q is missing", jobPath)
	}
	return c.journal.Append(event.Steer, jobPath, text, record.CreatorUID, record.UID, record.GID)
}

func (c *controller) callerUID(ctx context.Context) uint32 {
	caller, ok := fuse.FromContext(ctx)
	if !ok {
		return c.adminUID
	}
	return caller.Uid
}

func (c *controller) authorize(ctx context.Context, jobPath string, write bool) error {
	callerUID := c.callerUID(ctx)
	if !c.identities.CanAccess(jobPath, callerUID, write) {
		return fmt.Errorf("identity %d cannot %s job %q", callerUID, accessVerb(write), jobPath)
	}
	return nil
}

func accessVerb(write bool) string {
	if write {
		return "write"
	}
	return "read"
}

func (c *controller) ensureJobDirectory(jobPath string) error {
	directory := c.jobDirectory(jobPath, job.SubjobsDirName)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("create subjob directory: %w", err)
	}
	return nil
}

func (c *controller) jobDirectory(jobPath, name string) string {
	return filepath.Join(job.StoragePath(c.jobsRoot, jobPath), name)
}

func (c *controller) layersFor(jobPath, jobDir string) (overlay.Layers, error) {
	for {
		source, err := c.workspaceSourceFor(jobDir)
		if err != nil {
			return overlay.Layers{}, err
		}
		c.configMu.RLock()
		cached, exists := c.overlays[jobPath]
		c.configMu.RUnlock()
		if exists && cached.source == source {
			return cached.layers, nil
		}
		prepared, err := c.prepareLayers(jobDir, source)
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
		after, err := c.workspaceSourceFor(jobDir)
		if err != nil || after != source {
			c.configMu.Unlock()
			continue
		}
		c.overlays[jobPath] = cachedOverlay{
			source: source,
			layers: prepared.Layers,
		}
		c.configMu.Unlock()
		return prepared.Layers, nil
	}
}

func (c *controller) prepareLayers(jobDir string, source workspaceSource) (workspace.Result, error) {
	if source.templateValue == "" {
		return workspace.PrepareEmpty(jobDir)
	}
	return workspace.Prepare(jobDir, source.templateValue)
}

func (c *controller) loadWorkspace(jobDir string) (job.Config, workspace.Result, error) {
	source, err := c.workspaceSourceFor(jobDir)
	if err != nil {
		return job.Config{}, workspace.Result{}, err
	}
	return c.loadWorkspaceSource(jobDir, source)
}

func (c *controller) loadWorkspaceSource(
	jobDir string,
	source workspaceSource,
) (job.Config, workspace.Result, error) {
	var config job.Config
	var err error
	if source.configPath == "" {
		config, err = job.ParseConfig([]byte(`{}`))
	} else {
		config, err = job.LoadConfig(source.configPath)
	}
	if err != nil {
		return job.Config{}, workspace.Result{}, err
	}
	var prepared workspace.Result
	if source.templateValue == "" {
		prepared, err = workspace.PrepareEmpty(jobDir)
	} else {
		prepared, err = workspace.Prepare(jobDir, source.templateValue)
	}
	return config, prepared, err
}

func (c *controller) workspaceSourceFor(jobDir string) (workspaceSource, error) {
	templateValue, templateSize, templateModTime, err := readTemplateBootstrap(jobDir)
	if err != nil {
		return workspaceSource{}, err
	}
	upperConfig := filepath.Join(jobDir, job.UpperDirName, job.ConfigFileName)
	configPath, configSize, configModTime, err := optionalFile(upperConfig)
	if err != nil {
		return workspaceSource{}, fmt.Errorf("stat config: %w", err)
	}
	if templateValue != "" && configPath == "" {
		templateDirectory, err := workspace.ResolveDirectory(jobDir, templateValue)
		if err != nil {
			return workspaceSource{}, fmt.Errorf("resolve %s: %w", job.TemplateFileName, err)
		}
		configPath, configSize, configModTime, err = optionalFile(filepath.Join(templateDirectory, job.ConfigFileName))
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

func readTemplateBootstrap(jobDir string) (string, int64, int64, error) {
	path := filepath.Join(jobDir, job.TemplateFileName)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", 0, 0, nil
	}
	if err != nil {
		return "", 0, 0, fmt.Errorf("read %s: %w", job.TemplateFileName, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", 0, 0, fmt.Errorf("stat %s: %w", job.TemplateFileName, err)
	}
	value := strings.TrimSpace(string(data))
	if strings.IndexByte(value, 0) >= 0 {
		return "", 0, 0, fmt.Errorf("%s contains a NUL byte", job.TemplateFileName)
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
	stateRoot, err := filepath.Abs(filepath.Dir(c.jobsRoot))
	if err != nil {
		return nil, err
	}
	templatesRoot := filepath.Join(stateRoot, "templates")
	if pathContains(stateRoot, lower) && !pathContains(templatesRoot, lower) {
		return nil, fmt.Errorf("template %s is inside ReactiveFuse runtime path %s", lower, stateRoot)
	}
	if c.mountRoot != "" {
		absoluteMount, err := filepath.Abs(c.mountRoot)
		if err != nil {
			return nil, err
		}
		if pathContains(absoluteMount, lower) {
			return nil, fmt.Errorf("template %s is inside ReactiveFuse runtime path %s", lower, absoluteMount)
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

func (c *controller) ensurePhysicalControls(jobPath string) error {
	jobDir := job.StoragePath(c.jobsRoot, jobPath)
	for _, file := range []struct {
		name string
		mode os.FileMode
	}{
		{job.TemplateFileName, 0o600},
		{job.SteerFileName, 0o600},
	} {
		if err := ensureEmptyFile(filepath.Join(jobDir, file.name), file.mode); err != nil {
			return fmt.Errorf("create %s file: %w", file.name, err)
		}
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

func (c *controller) populateNewJob(directory, jobPath string) error {
	for _, name := range []string{job.TemplateFileName, job.SteerFileName} {
		if err := ensureEmptyFile(filepath.Join(directory, name), 0o600); err != nil {
			return fmt.Errorf("create %s file: %w", name, err)
		}
	}
	if err := os.Mkdir(filepath.Join(directory, job.SubjobsDirName), 0o700); err != nil {
		return fmt.Errorf("create subjobs directory: %w", err)
	}
	record, exists := c.identities.Record(jobPath)
	if !exists {
		return fmt.Errorf("identity for job %q is missing", jobPath)
	}
	return status.WriteWithIdentity(directory, status.Setup, "job created", record.UID, record.GID, record.CreatorUID)
}

func (c *controller) discoverJobs(parentPath, directory string) error {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return fmt.Errorf("scan jobs: %w", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || job.ValidateID(entry.Name()) != nil {
			continue
		}
		jobPath := entry.Name()
		if parentPath != "" {
			jobPath = filepath.Join(parentPath, entry.Name())
		}
		if _, err := c.identities.Ensure(jobPath, c.adminUID); err != nil {
			return err
		}
		if err := c.ensureJobDirectory(jobPath); err != nil {
			return err
		}
		if err := c.ensurePhysicalControls(jobPath); err != nil {
			return err
		}
		jobDir := job.StoragePath(c.jobsRoot, jobPath)
		if _, err := os.Stat(filepath.Join(jobDir, job.StatusFileName)); errors.Is(err, os.ErrNotExist) {
			if err := c.writeStatus(jobPath, jobDir, status.Setup, "job discovered"); err != nil {
				return err
			}
		}
		if err := c.discoverJobs(jobPath, c.jobDirectory(jobPath, job.SubjobsDirName)); err != nil {
			return err
		}
	}
	return nil
}

func (c *controller) failPrompt(jobPath, jobDir string, cause error) error {
	reason := cause.Error()
	if err := c.writeStatus(jobPath, jobDir, status.Failed, reason); err != nil {
		return fmt.Errorf("%v; update status: %w", cause, err)
	}
	return cause
}

func (c *controller) writeStatus(jobPath, jobDir string, value status.Status, reason string) error {
	previous := status.Status("")
	if _, err := os.Stat(filepath.Join(jobDir, job.StatusFileName)); err == nil {
		if record, readErr := status.Read(jobDir); readErr == nil {
			previous = record.Status
		}
	}
	record, exists := c.identities.Record(jobPath)
	var err error
	if !exists {
		err = status.Write(jobDir, value, reason)
	} else {
		err = status.WriteWithIdentity(jobDir, value, reason, record.UID, record.GID, record.CreatorUID)
	}
	if err != nil {
		return err
	}
	if previous != value {
		c.runStateCommand(jobPath, jobDir, previous, value, reason)
	}
	return nil
}
