package job

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type Mode string

const (
	ModeOneShot     Mode = "one-shot"
	ModeInteractive Mode = "interactive"
)

type SkillsMode string

const (
	SkillsAll        SkillsMode = "all"
	SkillsJobOnly    SkillsMode = "job-only"
	SkillsSystemOnly SkillsMode = "system-only"
)

type ModelConfig struct {
	Provider      string `json:"provider"`
	ModelID       string `json:"modelId"`
	ThinkingLevel string `json:"thinkingLevel,omitempty"`
	BaseURL       string `json:"baseUrl,omitempty"`
	APIKey        string `json:"apiKey,omitempty"`
	AuthToken     string `json:"authToken,omitempty"`
}

type Config struct {
	Version       int                 `json:"version"`
	Mode          Mode                `json:"mode"`
	Model         *ModelConfig        `json:"model,omitempty"`
	StateCommands map[string][]string `json:"stateCommands,omitempty"`
	Tools         []string            `json:"tools"`
	Skills        SkillsMode          `json:"skills"`
	Overlay       bool                `json:"overlay"`
	MaxTurns      int                 `json:"maxTurns"`
}

func ParseConfig(data []byte) (Config, error) {
	config := Config{
		Version: 1,
		Mode:    ModeOneShot,
		Tools:   []string{"shell", "read", "image", "write"},
		Skills:  SkillsAll,
		Overlay: true,
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("config contains trailing data")
	}
	if err := config.Validate(); err != nil {
		return Config{}, err
	}
	return config, nil
}

func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	return ParseConfig(data)
}

func (c Config) Validate() error {
	if c.Version != 1 {
		return fmt.Errorf("config version must be 1")
	}
	if c.Mode != ModeOneShot && c.Mode != ModeInteractive {
		return fmt.Errorf("unsupported mode %q", c.Mode)
	}
	switch c.Skills {
	case SkillsAll, SkillsJobOnly, SkillsSystemOnly:
	default:
		return fmt.Errorf("skills must be %q, %q, or %q", SkillsAll, SkillsJobOnly, SkillsSystemOnly)
	}
	if c.MaxTurns < 0 {
		return fmt.Errorf("maxTurns must be non-negative")
	}
	if c.Model != nil {
		if c.Model.Provider == "" {
			return fmt.Errorf("model.provider is required")
		}
		if c.Model.ModelID == "" {
			return fmt.Errorf("model.modelId is required")
		}
	}
	seenTools := make(map[string]struct{}, len(c.Tools))
	for _, tool := range c.Tools {
		if tool == "" {
			return fmt.Errorf("tool name must not be empty")
		}
		if _, exists := seenTools[tool]; exists {
			return fmt.Errorf("duplicate tool %q", tool)
		}
		seenTools[tool] = struct{}{}
	}
	for target, command := range c.StateCommands {
		switch target {
		case "setup", "queued", "running", "waiting", "done", "failed", "canceled":
		default:
			return fmt.Errorf("unsupported stateCommands key %q", target)
		}
		if len(command) == 0 || command[0] == "" {
			return fmt.Errorf("stateCommands.%s requires an executable", target)
		}
		for _, argument := range command {
			if strings.IndexByte(argument, 0) >= 0 {
				return fmt.Errorf("stateCommands.%s contains a NUL byte", target)
			}
		}
	}
	return nil
}
