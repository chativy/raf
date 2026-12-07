package mountfs

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/overlay"
	"github.com/chativy/raf/internal/status"
)

func TestPromptPreparationWaitsForFirstInput(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	lower := filepath.Join(root, "lower")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "spec.md"), []byte("spec"), 0o644); err != nil {
		t.Fatal(err)
	}

	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{journal: journal, identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	if err := control.commitPrompt("agent-1", agentDir, "read @./spec.md", 501); err != nil {
		t.Fatal(err)
	}
	record, err := status.Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Setup || record.Reason != "prompt prepared" {
		t.Fatalf("got %+v", record)
	}
	if count := countJournalEvents(t, root); count != 0 {
		t.Fatalf("prompt wrote %d events", count)
	}

	if err := control.commitInput("agent-1", agentDir, "start @./spec.md", 501); err != nil {
		t.Fatal(err)
	}
	record, err = status.Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Queued || record.Reason != "input committed" {
		t.Fatalf("input status = %+v", record)
	}

	file, err := os.Open(filepath.Join(root, ".raf", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var decoded event.Event
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != event.Input || decoded.Text != "start @./spec.md" {
		t.Fatalf("got %+v", decoded)
	}
	if decoded.CreatorUID != 501 || decoded.PrincipalUID == 0 || decoded.PrincipalUID != decoded.PrincipalGID {
		t.Fatalf("unexpected event identities: %+v", decoded)
	}
}

func TestCommitPromptRejectsMissingReference(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	lower := filepath.Join(root, "lower")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure("agent-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{journal: journal, identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	if err := control.commitPrompt("agent-1", agentDir, "read @./missing.md", 501); err == nil {
		t.Fatal("missing attachment was accepted")
	}
	record, err := status.Read(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Setup {
		t.Fatalf("got %+v", record)
	}
}

func TestDiscoverAgentsAllocatesNestedIdentitiesAndStatus(t *testing.T) {
	root := t.TempDir()
	childDir := filepath.Join(root, "agents", "actual", "agents", "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	if err := control.discoverAgents("", control.agentsRoot); err != nil {
		t.Fatal(err)
	}
	parent, exists := identities.Record("actual")
	if !exists {
		t.Fatal("parent identity was not allocated")
	}
	child, exists := identities.Record("actual/child")
	if !exists {
		t.Fatal("child identity was not allocated")
	}
	if child.CreatorUID != 501 || child.UID == parent.UID {
		t.Fatalf("unexpected identities: parent=%+v child=%+v", parent, child)
	}
	record, err := status.Read(childDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Setup || record.OwnerUID != child.UID || record.CreatorUID != 501 {
		t.Fatalf("unexpected status: %+v", record)
	}
}

func TestEnsurePhysicalControlsCreatesEmptyBootstrap(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		journal:    nil,
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	if err := control.ensurePhysicalControls(agentPath); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(agentDir, agent.TemplateFileName)); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("template placeholder: info=%v err=%v", info, err)
	}
	if info, err := os.Stat(filepath.Join(agentDir, agent.InputFileName)); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("input placeholder: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, agent.CronFileName)); !os.IsNotExist(err) {
		t.Fatalf("physical crontab shadows the overlay: %v", err)
	}
	custom := "*/5 * * * * echo custom\n"
	if err := os.WriteFile(filepath.Join(agentDir, agent.CronFileName), []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := control.ensurePhysicalControls(agentPath); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, agent.CronFileName)); err != nil || string(data) != custom {
		t.Fatalf("custom crontab was overwritten: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, "templates", "repository", agent.ConfigFileName)); !os.IsNotExist(err) {
		t.Fatalf("default template was created: %v", err)
	}
}

func TestInquiryVisibleOnlyWhileWaiting(t *testing.T) {
	agentDir := t.TempDir()
	control := &controller{}
	if err := status.Write(agentDir, status.Running, "running"); err != nil {
		t.Fatal(err)
	}
	if control.inquiryVisible(agentDir) {
		t.Fatal("inquiry is visible while running")
	}
	if err := status.Write(agentDir, status.Waiting, "tool waiting"); err != nil {
		t.Fatal(err)
	}
	if control.inquiryVisible(agentDir) {
		t.Fatal("inquiry is visible for non-inquiry waiting")
	}
	if err := status.Write(agentDir, status.Waiting, "inquiry inquiry-1"); err != nil {
		t.Fatal(err)
	}
	if !control.inquiryVisible(agentDir) {
		t.Fatal("inquiry is hidden during inquiry waiting")
	}
	if err := status.Write(agentDir, status.Done, "done"); err != nil {
		t.Fatal(err)
	}
	if control.inquiryVisible(agentDir) {
		t.Fatal("inquiry is visible after done")
	}
}

func TestInputAnswerTargetsPendingInquiry(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := filepath.Join(root, "agents", agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Waiting, "inquiry inquiry-42"); err != nil {
		t.Fatal(err)
	}
	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		journal:    journal,
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	if err := control.commitInput(agentPath, agentDir, `{"selected":"b"}`, 501); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(filepath.Join(root, ".raf", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var decoded event.Event
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != event.Answer || decoded.InquiryID != "inquiry-42" {
		t.Fatalf("got %+v", decoded)
	}
}

func TestCancelVisibleOnlyWhileActive(t *testing.T) {
	agentDir := t.TempDir()
	control := &controller{}
	for _, value := range []status.Status{status.Setup, status.Done, status.Failed, status.Canceled} {
		if err := status.Write(agentDir, value, "test"); err != nil {
			t.Fatal(err)
		}
		if control.cancelVisible(agentDir) {
			t.Fatalf("cancel is visible for %s", value)
		}
	}
	for _, value := range []status.Status{status.Queued, status.Running, status.Waiting} {
		if err := status.Write(agentDir, value, "test"); err != nil {
			t.Fatal(err)
		}
		if !control.cancelVisible(agentDir) {
			t.Fatalf("cancel is hidden for %s", value)
		}
	}
}

func TestConfigChangeRefreshesCachedOverlay(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	for _, directory := range []string{agentDir, first, second} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(first, "first.txt"), []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second, "second.txt"), []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTemplate := func(directory string) {
		if err := os.WriteFile(filepath.Join(directory, agent.ConfigFileName), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(directory+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeTemplate(first)
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	layers, err := control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := layers.ReadDir("."); err != nil || !hasEntry(entries, "first.txt") || hasEntry(entries, "second.txt") {
		t.Fatalf("first overlay: %+v %v", entries, err)
	}

	writeTemplate(second)
	layers, err = control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := layers.ReadDir("."); err != nil || !hasEntry(entries, "second.txt") || hasEntry(entries, "first.txt") {
		t.Fatalf("second overlay: %+v %v", entries, err)
	}
}

func hasEntry(entries []overlay.Entry, name string) bool {
	for _, entry := range entries {
		if entry.Name == name {
			return true
		}
	}
	return false
}

func TestTemplateBootstrapSelectsLowerAndConfig(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	templateConfig := `{"maxTurns":17}`
	if err := os.WriteFile(filepath.Join(templateDir, agent.ConfigFileName), []byte(templateConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "input.txt"), []byte("template"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.ConfigFileName), []byte(`{"maxTurns":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	layers, err := control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(templateDir); err != nil || layers.Lower != resolved {
		t.Fatalf("lower=%q want=%q err=%v", layers.Lower, resolved, err)
	}
	if data, err := os.ReadFile(filepath.Join(templateDir, "input.txt")); err != nil || string(data) != "template" {
		t.Fatalf("template input = %q, %v", data, err)
	}
	config, _, err := control.loadWorkspace(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 17 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestTemplateConfigCopiesUpToAgentUpper(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	original := `{"maxTurns":11}`
	if err := os.WriteFile(filepath.Join(templateDir, agent.ConfigFileName), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	layers, err := control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	file, err := layers.Open(agent.ConfigFileName, os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	replacement := `{"maxTurns":29}`
	if _, err := file.WriteString(replacement); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(templateDir, agent.ConfigFileName)); err != nil || string(data) != original {
		t.Fatalf("template config changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(agentDir, agent.UpperDirName, agent.ConfigFileName)); err != nil || string(data) != replacement {
		t.Fatalf("upper config = %q, %v", data, err)
	}
	config, _, err := control.loadWorkspace(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 29 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestTemplateWithoutConfigAllowsUpperConfig(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	layers, err := control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	expectedLower, err := filepath.EvalSymlinks(templateDir)
	if err != nil {
		t.Fatal(err)
	}
	if layers.Lower != expectedLower {
		t.Fatalf("lower = %q, want %q", layers.Lower, expectedLower)
	}
	config, _, err := control.loadWorkspace(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.Version != 1 {
		t.Fatalf("default config version = %d", config.Version)
	}
	if err := os.MkdirAll(filepath.Join(agentDir, agent.UpperDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.UpperDirName, agent.ConfigFileName), []byte(`{"maxTurns":23}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config, _, err = control.loadWorkspace(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 23 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestEmptyTemplateUsesAgentLocalWorkspace(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	layers, err := control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	expectedLower, err := filepath.EvalSymlinks(filepath.Join(agentDir, agent.EmptyLowerDirName))
	if err != nil {
		t.Fatal(err)
	}
	if layers.Lower != expectedLower {
		t.Fatalf("lower = %q, want %q", layers.Lower, expectedLower)
	}
	if config, _, err := control.loadWorkspace(agentDir); err != nil || config.Version != 1 {
		t.Fatalf("loadWorkspace config=%+v err=%v", config, err)
	}
}

func TestInvalidTemplateConfigRemainsEditable(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	invalid := `{"maxTurns":`
	if err := os.WriteFile(filepath.Join(templateDir, agent.ConfigFileName), []byte(invalid), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	layers, err := control.layersFor(agentPath, agentDir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(layers.Lower, agent.ConfigFileName))
	if err != nil || string(data) != invalid {
		t.Fatalf("config = %q, %v", data, err)
	}
	if _, _, err := control.loadWorkspace(agentDir); err == nil {
		t.Fatal("invalid config passed workspace validation")
	}
}

func TestStateCommandRunsInAgentDirectory(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	lower := filepath.Join(root, "lower")
	for _, directory := range []string{agentDir, lower} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(agentDir, "done-hook.sh")
	content := `#!/bin/sh
printf '%s\n' "$PWD|$RAF_AGENT|$RAF_STATE|$RAF_PREVIOUS_STATE|$RAF_REASON|$*" > hook-result
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	config := `{"stateCommands":{"done":["./done-hook.sh","--custom"]}}`
	if err := os.WriteFile(filepath.Join(lower, agent.ConfigFileName), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Running, "working"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, agentsRoot: filepath.Join(root, "agents")}
	if err := control.writeStatus(agentPath, agentDir, status.Done, "finished"); err != nil {
		t.Fatal(err)
	}
	result, err := os.ReadFile(filepath.Join(agentDir, "hook-result"))
	if err != nil {
		t.Fatal(err)
	}
	realAgentDir, err := filepath.EvalSymlinks(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	expected := realAgentDir + "|agent-1|done|running|finished|--custom --agent agent-1 --state done --previous-state running --reason finished --agent-dir " + agentDir + "\n"
	if string(result) != expected {
		t.Fatalf("hook result = %q, want %q", result, expected)
	}
}

func TestRuntimeExclusionsHideStateAndMount(t *testing.T) {
	root := t.TempDir()
	lower := filepath.Join(root, "project")
	stateRoot := filepath.Join(root, "project", ".rafstate")
	mountRoot := filepath.Join(root, "project", "mount")
	for _, directory := range []string{lower, stateRoot, mountRoot} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	control := &controller{
		agentsRoot: filepath.Join(stateRoot, "agents"),
		mountRoot:  mountRoot,
	}
	excluded, err := control.runtimeExclusions(lower)
	if err != nil {
		t.Fatal(err)
	}
	if len(excluded) != 2 || excluded[0] != ".rafstate" || excluded[1] != "mount" {
		t.Fatalf("excluded = %v", excluded)
	}
	if _, err := control.runtimeExclusions(filepath.Join(stateRoot, "nested")); err == nil {
		t.Fatal("template inside state was accepted")
	}
}

func TestRuntimeExclusionsAllowStateTemplates(t *testing.T) {
	root := t.TempDir()
	stateRoot := filepath.Join(root, ".rafstate")
	templates := filepath.Join(stateRoot, "templates", "repository")
	if err := os.MkdirAll(templates, 0o755); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		agentsRoot: filepath.Join(stateRoot, "agents"),
		mountRoot:  filepath.Join(root, "mount"),
	}
	excluded, err := control.runtimeExclusions(templates)
	if err != nil {
		t.Fatal(err)
	}
	if len(excluded) != 0 {
		t.Fatalf("excluded = %v", excluded)
	}
}
