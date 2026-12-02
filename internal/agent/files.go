package agent

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	ConfigFileName        = "config.json"
	TemplateFileName      = ".template"
	PromptFileName        = "prompt"
	InputFileName         = "input"
	CancelFileName        = "cancel"
	ResponseFileName      = "response.jsonl"
	FinalResponseFileName = "response.md"
	CronFileName          = "crontab"
	CronLogFileName       = "cron.jsonl"
	StatusFileName        = "status.json"
	DoneFileName          = "done"
	InquiryFileName       = "inquiry"
	InquiryDataFileName   = "current.json"
	InquiriesDirName      = "inquiries"
	SkillsDirName         = "skills"
	AgentsDirName         = "agents"
	EmptyLowerDirName     = ".lower"
	UpperDirName          = "upper"
	SubagentsDirName      = AgentsDirName
)

func InquiryDataPath(agentDir string) string {
	return filepath.Join(agentDir, InquiriesDirName, InquiryDataFileName)
}

func ValidateID(id string) error {
	if id == "" {
		return fmt.Errorf("agent id is required")
	}
	if id == "." || id == ".." {
		return fmt.Errorf("invalid agent id %q", id)
	}
	if strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return fmt.Errorf("agent id %q must be a single path component", id)
	}
	if strings.HasPrefix(id, ".") {
		return fmt.Errorf("agent id %q must not start with a dot", id)
	}
	return nil
}

func ValidatePath(value string) error {
	if value == "" || value == "." || filepath.IsAbs(value) {
		return fmt.Errorf("invalid agent path %q", value)
	}
	for _, component := range strings.Split(value, string(filepath.Separator)) {
		if err := ValidateID(component); err != nil {
			return err
		}
	}
	return nil
}

func ParentPath(value string) string {
	parent := filepath.Dir(value)
	if parent == "." {
		return ""
	}
	return parent
}

func StoragePath(agentsRoot, value string) string {
	return filepath.Join(agentsRoot, StorageRelative(value))
}

func StorageRelative(value string) string {
	parts := strings.Split(value, string(filepath.Separator))
	path := ""
	for index, part := range parts {
		if index > 0 {
			path = filepath.Join(path, AgentsDirName)
		}
		path = filepath.Join(path, part)
	}
	return path
}
