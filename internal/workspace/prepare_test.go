package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/agent"
)

func TestPrepareKeepsLowerDirectoryUnchanged(t *testing.T) {
	root := t.TempDir()
	lower := filepath.Join(root, "lower")
	agentDir := filepath.Join(root, "agents", "agent-1")
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "input.txt"), []byte("lower"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Prepare(agentDir, lower)
	if err != nil {
		t.Fatal(err)
	}
	file, err := result.Layers.Open("input.txt", os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("agent"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	lowerData, err := os.ReadFile(filepath.Join(lower, "input.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(lowerData) != "lower" {
		t.Fatalf("lower changed to %q", lowerData)
	}
}

func TestPrepareExpandsHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	lower := filepath.Join(home, "project")
	agentDir := filepath.Join(t.TempDir(), "agents", "agent-1")
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := Prepare(agentDir, "~/project")
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(lower); err != nil || result.Lower != resolved {
		t.Fatalf("lower=%q want=%q err=%v", result.Lower, resolved, err)
	}
}

func TestPrepareUsesBootstrapDirectory(t *testing.T) {
	root := t.TempDir()
	template := filepath.Join(root, "template")
	agentDir := filepath.Join(root, "agents", "agent-1")
	for _, directory := range []string{template, agentDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Prepare(agentDir, template)
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(template); err != nil || result.Lower != resolved {
		t.Fatalf("lower=%q want=%q err=%v", result.Lower, resolved, err)
	}
}

func TestPrepareExpandsBootstrapHomeDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	template := filepath.Join(home, "agent-template")
	agentDir := filepath.Join(t.TempDir(), "agents", "agent-1")
	for _, directory := range []string{template, agentDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Prepare(agentDir, "~/agent-template")
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(template); err != nil || result.Lower != resolved {
		t.Fatalf("lower=%q want=%q err=%v", result.Lower, resolved, err)
	}
}

func TestLoadPrefersUpperConfig(t *testing.T) {
	root := t.TempDir()
	agentDir := filepath.Join(root, "agents", "agent-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{agentDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, agent.ConfigFileName), []byte(`{"maxTurns":11}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config, _, err := Load(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 11 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
	if err := os.MkdirAll(filepath.Join(agentDir, agent.UpperDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.UpperDirName, agent.ConfigFileName), []byte(`{"maxTurns":22}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config, _, err = Load(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 22 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestPrepareEmptyUsesHiddenLocalLower(t *testing.T) {
	agentDir := filepath.Join(t.TempDir(), "agents", "agent-1")
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := PrepareEmpty(agentDir)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := filepath.EvalSymlinks(filepath.Join(agentDir, agent.EmptyLowerDirName))
	if err != nil {
		t.Fatal(err)
	}
	if result.Lower != expected {
		t.Fatalf("lower = %q, want %q", result.Lower, expected)
	}
}
