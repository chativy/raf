package workspace

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/overlay"
)

type Result struct {
	Lower  string
	Upper  string
	View   string
	Layers overlay.Layers
}

// Load reads the template bootstrap and its effective job config.
func Load(jobDir string) (job.Config, Result, error) {
	template, err := ReadTemplate(jobDir)
	if err != nil {
		return job.Config{}, Result{}, err
	}
	var result Result
	if template == "" {
		result, err = PrepareEmpty(jobDir)
	} else {
		result, err = Prepare(jobDir, template)
	}
	if err != nil {
		return job.Config{}, Result{}, err
	}
	configPath := filepath.Join(result.Lower, job.ConfigFileName)
	upperConfig := filepath.Join(result.Upper, job.ConfigFileName)
	if _, err := os.Stat(upperConfig); err == nil {
		configPath = upperConfig
	} else if !errors.Is(err, os.ErrNotExist) {
		return job.Config{}, Result{}, fmt.Errorf("stat config override: %w", err)
	}
	var config job.Config
	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		config, err = job.ParseConfig([]byte(`{}`))
	} else if err != nil {
		return job.Config{}, Result{}, fmt.Errorf("stat config: %w", err)
	} else {
		config, err = job.LoadConfig(configPath)
	}
	if err != nil {
		return job.Config{}, Result{}, err
	}
	return config, result, nil
}

// ReadTemplate returns the trimmed contents of the job bootstrap.
func ReadTemplate(jobDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(jobDir, job.TemplateFileName))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", job.TemplateFileName, err)
	}
	value := strings.TrimSpace(string(data))
	if strings.IndexByte(value, 0) >= 0 {
		return "", fmt.Errorf("%s contains a NUL byte", job.TemplateFileName)
	}
	return value, nil
}

// Prepare builds an overlay whose lower tree is selected by the job template.
func Prepare(jobDir, template string) (Result, error) {
	if jobDir == "" {
		return Result{}, fmt.Errorf("job directory is required")
	}
	if template == "" {
		return Result{}, fmt.Errorf("template is required")
	}
	absoluteJobDir, err := filepath.Abs(jobDir)
	if err != nil {
		return Result{}, fmt.Errorf("resolve job directory: %w", err)
	}
	lower, err := ResolveDirectory(jobDir, template)
	if err != nil {
		return Result{}, err
	}
	upper := filepath.Join(absoluteJobDir, job.UpperDirName)
	layers, err := overlay.New(lower, upper)
	if err != nil {
		return Result{}, err
	}
	return Result{
		Lower:  lower,
		Upper:  upper,
		View:   absoluteJobDir,
		Layers: layers,
	}, nil
}

// PrepareEmpty builds a job-local workspace without a template lower.
func PrepareEmpty(jobDir string) (Result, error) {
	absoluteJobDir, err := filepath.Abs(jobDir)
	if err != nil {
		return Result{}, fmt.Errorf("resolve job directory: %w", err)
	}
	lower := filepath.Join(absoluteJobDir, job.EmptyLowerDirName)
	if err := os.MkdirAll(lower, 0o700); err != nil {
		return Result{}, fmt.Errorf("create empty lower: %w", err)
	}
	return Prepare(jobDir, lower)
}

// ResolveDirectory resolves and validates a template path.
func ResolveDirectory(jobDir, value string) (string, error) {
	absoluteJobDir, err := filepath.Abs(jobDir)
	if err != nil {
		return "", fmt.Errorf("resolve job directory: %w", err)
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
		directory = filepath.Join(absoluteJobDir, directory)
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
