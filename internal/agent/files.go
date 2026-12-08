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
	ContextFileName       = "context.json"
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
	JobsDirName           = "jobs"
	EmptyLowerDirName     = ".lower"
	UpperDirName          = "upper"
	SubagentsDirName      = AgentsDirName
)

const DefaultCrontab = `# RAF agent crontab (comments only until you add an entry)
#
# Fields: minute hour day-of-month month day-of-week command
# minute: 0-59, hour: 0-23, day-of-month: 1-31
# month: 1-12 or JAN-DEC, day-of-week: 0-7 or SUN-SAT (0 or 7 is Sunday)
# Lists: 1,3,5  Ranges: 1-5  Steps: */15 or 1-5/2
# Aliases: @reboot @hourly @daily @midnight @weekly @monthly @yearly @annually
# Commands run in work/ under the agent execution identity.
#
# Examples:
# */5 * * * * ./scripts/every-five-minutes.sh
# 0 9 * * MON-FRI ./scripts/weekday-report.sh
# @daily ./scripts/daily-maintenance.sh
#
# Environment assignments apply to later entries:
# PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin
#
# Blank lines and lines beginning with # are ignored.
`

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
