package mountfs

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/overlay"
	"github.com/chativy/raf/internal/status"
)

func TestCommitPromptValidatesReferencesAndQueuesJob(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	lower := filepath.Join(root, "lower")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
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
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{journal: journal, identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	if err := control.commitPrompt("job-1", jobDir, "read @./spec.md", 501); err != nil {
		t.Fatal(err)
	}
	record, err := status.Read(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Queued {
		t.Fatalf("got %+v", record)
	}

	file, err := os.Open(filepath.Join(root, ".reactivefuse", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var decoded event.Event
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != event.Prompt || decoded.Text != "read @./spec.md" {
		t.Fatalf("got %+v", decoded)
	}
	if decoded.CreatorUID != 501 || decoded.PrincipalUID == 0 || decoded.PrincipalUID != decoded.PrincipalGID {
		t.Fatalf("unexpected event identities: %+v", decoded)
	}
}

func TestCommitPromptRejectsMissingReference(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	lower := filepath.Join(root, "lower")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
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
	if _, err := identities.Ensure("job-1", 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{journal: journal, identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	if err := control.commitPrompt("job-1", jobDir, "read @./missing.md", 501); err == nil {
		t.Fatal("missing attachment was accepted")
	}
	record, err := status.Read(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if record.Status != status.Failed {
		t.Fatalf("got %+v", record)
	}
}

func TestDiscoverJobsAllocatesNestedIdentitiesAndStatus(t *testing.T) {
	root := t.TempDir()
	childDir := filepath.Join(root, "jobs", "actual", "jobs", "child")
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
		jobsRoot:   filepath.Join(root, "jobs"),
	}
	if err := control.discoverJobs("", control.jobsRoot); err != nil {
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
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(jobPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		journal:    nil,
		identities: identities,
		adminUID:   501,
		jobsRoot:   filepath.Join(root, "jobs"),
	}
	if err := control.ensurePhysicalControls(jobPath); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(jobDir, job.TemplateFileName)); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("template placeholder: info=%v err=%v", info, err)
	}
	if info, err := os.Stat(filepath.Join(jobDir, job.SteerFileName)); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Fatalf("steer placeholder: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(root, "templates", "repository", job.ConfigFileName)); !os.IsNotExist(err) {
		t.Fatalf("default template was created: %v", err)
	}
}

func TestInquiryVisibleOnlyWhileWaiting(t *testing.T) {
	jobDir := t.TempDir()
	control := &controller{}
	if err := status.Write(jobDir, status.Running, "running"); err != nil {
		t.Fatal(err)
	}
	if control.inquiryVisible(jobDir) {
		t.Fatal("inquiry is visible while running")
	}
	if err := status.Write(jobDir, status.Waiting, "tool waiting"); err != nil {
		t.Fatal(err)
	}
	if control.inquiryVisible(jobDir) {
		t.Fatal("inquiry is visible for non-inquiry waiting")
	}
	if err := status.Write(jobDir, status.Waiting, "inquiry inquiry-1"); err != nil {
		t.Fatal(err)
	}
	if !control.inquiryVisible(jobDir) {
		t.Fatal("inquiry is hidden during inquiry waiting")
	}
	if err := status.Write(jobDir, status.Done, "done"); err != nil {
		t.Fatal(err)
	}
	if control.inquiryVisible(jobDir) {
		t.Fatal("inquiry is visible after done")
	}
}

func TestConfigChangeRefreshesCachedOverlay(t *testing.T) {
	root := t.TempDir()
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	for _, directory := range []string{jobDir, first, second} {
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
		if err := os.WriteFile(filepath.Join(directory, job.ConfigFileName), []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(directory+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeTemplate(first)
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	layers, err := control.layersFor(jobPath, jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if entries, err := layers.ReadDir("."); err != nil || !hasEntry(entries, "first.txt") || hasEntry(entries, "second.txt") {
		t.Fatalf("first overlay: %+v %v", entries, err)
	}

	writeTemplate(second)
	layers, err = control.layersFor(jobPath, jobDir)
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
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	templateConfig := `{"maxTurns":17}`
	if err := os.WriteFile(filepath.Join(templateDir, job.ConfigFileName), []byte(templateConfig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, "input.txt"), []byte("template"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.ConfigFileName), []byte(`{"maxTurns":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	layers, err := control.layersFor(jobPath, jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(templateDir); err != nil || layers.Lower != resolved {
		t.Fatalf("lower=%q want=%q err=%v", layers.Lower, resolved, err)
	}
	if data, err := os.ReadFile(filepath.Join(templateDir, "input.txt")); err != nil || string(data) != "template" {
		t.Fatalf("template input = %q, %v", data, err)
	}
	config, _, err := control.loadWorkspace(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 17 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestTemplateConfigCopiesUpToJobUpper(t *testing.T) {
	root := t.TempDir()
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	original := `{"maxTurns":11}`
	if err := os.WriteFile(filepath.Join(templateDir, job.ConfigFileName), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	layers, err := control.layersFor(jobPath, jobDir)
	if err != nil {
		t.Fatal(err)
	}
	file, err := layers.Open(job.ConfigFileName, os.O_WRONLY|os.O_TRUNC)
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
	if data, err := os.ReadFile(filepath.Join(templateDir, job.ConfigFileName)); err != nil || string(data) != original {
		t.Fatalf("template config changed: %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(jobDir, job.UpperDirName, job.ConfigFileName)); err != nil || string(data) != replacement {
		t.Fatalf("upper config = %q, %v", data, err)
	}
	config, _, err := control.loadWorkspace(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 29 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestTemplateWithoutConfigAllowsUpperConfig(t *testing.T) {
	root := t.TempDir()
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	layers, err := control.layersFor(jobPath, jobDir)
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
	config, _, err := control.loadWorkspace(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.Version != 1 {
		t.Fatalf("default config version = %d", config.Version)
	}
	if err := os.MkdirAll(filepath.Join(jobDir, job.UpperDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.UpperDirName, job.ConfigFileName), []byte(`{"maxTurns":23}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config, _, err = control.loadWorkspace(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 23 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestEmptyTemplateUsesJobLocalWorkspace(t *testing.T) {
	root := t.TempDir()
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	layers, err := control.layersFor(jobPath, jobDir)
	if err != nil {
		t.Fatal(err)
	}
	expectedLower, err := filepath.EvalSymlinks(filepath.Join(jobDir, job.EmptyLowerDirName))
	if err != nil {
		t.Fatal(err)
	}
	if layers.Lower != expectedLower {
		t.Fatalf("lower = %q, want %q", layers.Lower, expectedLower)
	}
	if config, _, err := control.loadWorkspace(jobDir); err != nil || config.Version != 1 {
		t.Fatalf("loadWorkspace config=%+v err=%v", config, err)
	}
}

func TestInvalidTemplateConfigRemainsEditable(t *testing.T) {
	root := t.TempDir()
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	invalid := `{"maxTurns":`
	if err := os.WriteFile(filepath.Join(templateDir, job.ConfigFileName), []byte(invalid), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	layers, err := control.layersFor(jobPath, jobDir)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(layers.Lower, job.ConfigFileName))
	if err != nil || string(data) != invalid {
		t.Fatalf("config = %q, %v", data, err)
	}
	if _, _, err := control.loadWorkspace(jobDir); err == nil {
		t.Fatal("invalid config passed workspace validation")
	}
}

func TestStateCommandRunsInJobDirectory(t *testing.T) {
	root := t.TempDir()
	jobPath := "job-1"
	jobDir := job.StoragePath(filepath.Join(root, "jobs"), jobPath)
	lower := filepath.Join(root, "lower")
	for _, directory := range []string{jobDir, lower} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := filepath.Join(jobDir, "done-hook.sh")
	content := `#!/bin/sh
printf '%s\n' "$PWD|$REACTIVEFUSE_JOB|$REACTIVEFUSE_STATE|$REACTIVEFUSE_PREVIOUS_STATE|$REACTIVEFUSE_REASON|$*" > hook-result
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	config := `{"stateCommands":{"done":["./done-hook.sh","--custom"]}}`
	if err := os.WriteFile(filepath.Join(lower, job.ConfigFileName), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(lower+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(jobDir, status.Running, "working"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(jobPath, 501); err != nil {
		t.Fatal(err)
	}
	control := &controller{identities: identities, adminUID: 501, jobsRoot: filepath.Join(root, "jobs")}
	if err := control.writeStatus(jobPath, jobDir, status.Done, "finished"); err != nil {
		t.Fatal(err)
	}
	result, err := os.ReadFile(filepath.Join(jobDir, "hook-result"))
	if err != nil {
		t.Fatal(err)
	}
	realJobDir, err := filepath.EvalSymlinks(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	expected := realJobDir + "|job-1|done|running|finished|--custom --job job-1 --state done --previous-state running --reason finished --job-dir " + jobDir + "\n"
	if string(result) != expected {
		t.Fatalf("hook result = %q, want %q", result, expected)
	}
}

func TestRuntimeExclusionsHideStateAndMount(t *testing.T) {
	root := t.TempDir()
	lower := filepath.Join(root, "project")
	stateRoot := filepath.Join(root, "project", ".reactivestate")
	mountRoot := filepath.Join(root, "project", "mount")
	for _, directory := range []string{lower, stateRoot, mountRoot} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	control := &controller{
		jobsRoot:  filepath.Join(stateRoot, "jobs"),
		mountRoot: mountRoot,
	}
	excluded, err := control.runtimeExclusions(lower)
	if err != nil {
		t.Fatal(err)
	}
	if len(excluded) != 2 || excluded[0] != ".reactivestate" || excluded[1] != "mount" {
		t.Fatalf("excluded = %v", excluded)
	}
	if _, err := control.runtimeExclusions(filepath.Join(stateRoot, "nested")); err == nil {
		t.Fatal("template inside state was accepted")
	}
}

func TestRuntimeExclusionsAllowStateTemplates(t *testing.T) {
	root := t.TempDir()
	stateRoot := filepath.Join(root, ".reactivestate")
	templates := filepath.Join(stateRoot, "templates", "repository")
	if err := os.MkdirAll(templates, 0o755); err != nil {
		t.Fatal(err)
	}
	control := &controller{
		jobsRoot:  filepath.Join(stateRoot, "jobs"),
		mountRoot: filepath.Join(root, "mount"),
	}
	excluded, err := control.runtimeExclusions(templates)
	if err != nil {
		t.Fatal(err)
	}
	if len(excluded) != 0 {
		t.Fatalf("excluded = %v", excluded)
	}
}
