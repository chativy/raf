package job

import (
	"fmt"
	"path/filepath"
	"strings"
)

const (
	ConfigFileName        = "config.json"
	TemplateFileName      = ".template"
	PromptFileName        = "prompt"
	SteerFileName         = "steer"
	ResponseFileName      = "response.jsonl"
	FinalResponseFileName = "response.md"
	StatusFileName        = "status.json"
	DoneFileName          = "done"
	InquiryFileName       = "inquiry"
	InquiriesDirName      = "inquiries"
	AnswersDirName        = "answers"
	InputsDirName         = "inputs"
	SkillsDirName         = "skills"
	EmptyLowerDirName     = ".lower"
	UpperDirName          = "upper"
	WorkDirName           = "work"
	SubjobsDirName        = "jobs"
)

func ValidateID(id string) error {
	if id == "" {
		return fmt.Errorf("job id is required")
	}
	if id == "." || id == ".." {
		return fmt.Errorf("invalid job id %q", id)
	}
	if strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return fmt.Errorf("job id %q must be a single path component", id)
	}
	if strings.HasPrefix(id, ".") {
		return fmt.Errorf("job id %q must not start with a dot", id)
	}
	return nil
}

func ValidatePath(value string) error {
	if value == "" || value == "." || filepath.IsAbs(value) {
		return fmt.Errorf("invalid job path %q", value)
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

func StoragePath(jobsRoot, value string) string {
	return filepath.Join(jobsRoot, StorageRelative(value))
}

func StorageRelative(value string) string {
	parts := strings.Split(value, string(filepath.Separator))
	path := ""
	for index, part := range parts {
		if index > 0 {
			path = filepath.Join(path, "jobs")
		}
		path = filepath.Join(path, part)
	}
	return path
}
