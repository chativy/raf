package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/overlay"
)

type Result struct {
	Lower  string
	Upper  string
	View   string
	Layers overlay.Layers
}

// Load reads the template bootstrap and its effective agent config.
func Load(agentDir string) (agent.Config, Result, error) {
	template, err := ReadTemplate(agentDir)
	if err != nil {
		return agent.Config{}, Result{}, err
	}
	var result Result
	if template == "" {
		result, err = PrepareEmpty(agentDir)
	} else {
		result, err = Prepare(agentDir, template)
	}
	if err != nil {
		return agent.Config{}, Result{}, err
	}
	configPath := filepath.Join(result.Lower, agent.ConfigFileName)
	upperConfig := filepath.Join(result.Upper, agent.ConfigFileName)
	if _, err := os.Stat(upperConfig); err == nil {
		configPath = upperConfig
	} else if !errors.Is(err, os.ErrNotExist) {
		return agent.Config{}, Result{}, fmt.Errorf("stat config override: %w", err)
	}
	var config agent.Config
	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		config, err = agent.ParseConfig([]byte(`{}`))
	} else if err != nil {
		return agent.Config{}, Result{}, fmt.Errorf("stat config: %w", err)
	} else {
		config, err = agent.LoadConfig(configPath)
	}
	if err != nil {
		return agent.Config{}, Result{}, err
	}
	return config, result, nil
}

// ReadTemplate returns the trimmed contents of the agent bootstrap.
func ReadTemplate(agentDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(agentDir, agent.TemplateFileName))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", agent.TemplateFileName, err)
	}
	value := strings.TrimSpace(string(data))
	if strings.IndexByte(value, 0) >= 0 {
		return "", fmt.Errorf("%s contains a NUL byte", agent.TemplateFileName)
	}
	return value, nil
}

// Prepare builds an overlay whose lower tree is selected by the agent template.
func Prepare(agentDir, template string) (Result, error) {
	if agentDir == "" {
		return Result{}, fmt.Errorf("agent directory is required")
	}
	if template == "" {
		return Result{}, fmt.Errorf("template is required")
	}
	absoluteAgentDir, err := filepath.Abs(agentDir)
	if err != nil {
		return Result{}, fmt.Errorf("resolve agent directory: %w", err)
	}
	lower, err := ResolveDirectory(agentDir, template)
	if err != nil {
		return Result{}, err
	}
	upper := filepath.Join(absoluteAgentDir, agent.UpperDirName)
	layers, err := overlay.New(lower, upper)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Lower:  lower,
		Upper:  upper,
		View:   absoluteAgentDir,
		Layers: layers,
	}, nil
}

// PrepareEmpty builds an agent-local workspace without a template lower.
func PrepareEmpty(agentDir string) (Result, error) {
	absoluteAgentDir, err := filepath.Abs(agentDir)
	if err != nil {
		return Result{}, fmt.Errorf("resolve agent directory: %w", err)
	}
	lower := filepath.Join(absoluteAgentDir, agent.EmptyLowerDirName)
	if err := os.MkdirAll(lower, 0o700); err != nil {
		return Result{}, fmt.Errorf("create empty lower: %w", err)
	}
	return Prepare(agentDir, lower)
}

// ResolveDirectory resolves and validates a template path.
func ResolveDirectory(agentDir, value string) (string, error) {
	absoluteAgentDir, err := filepath.Abs(agentDir)
	if err != nil {
		return "", fmt.Errorf("resolve agent directory: %w", err)
	}
	directory := value
	if directory == "~" || strings.HasPrefix(directory, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w", err)
		}
		suffix := strings.TrimPrefix(strings.TrimPrefix(directory, "~"), "/")
		directory = filepath.Join(home, suffix)
	}
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(absoluteAgentDir, directory)
	}
	directory, err = filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("resolve directory: %w", err)
	}
	info, err := os.Stat(directory)
	if err != nil {
		return "", fmt.Errorf("stat directory: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("path is not a directory")
	}
	return directory, nil
}
