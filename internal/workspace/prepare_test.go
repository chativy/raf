package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/job"
)

func TestPrepareKeepsLowerDirectoryUnchanged(t *testing.T) {
	root := t.TempDir()
	lower := filepath.Join(root, "lower")
	jobDir := filepath.Join(root, "jobs", "job-1")
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lower, "input.txt"), []byte("lower"), 0o644); err != nil {
		t.Fatal(err)
	}

	result, err := Prepare(jobDir, lower)
	if err != nil {
		t.Fatal(err)
	}
	file, err := result.Layers.Open("input.txt", os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("job"); err != nil {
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
	jobDir := filepath.Join(t.TempDir(), "jobs", "job-1")
	if err := os.MkdirAll(lower, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := Prepare(jobDir, "~/project")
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
	jobDir := filepath.Join(root, "jobs", "job-1")
	for _, directory := range []string{template, jobDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Prepare(jobDir, template)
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
	template := filepath.Join(home, "job-template")
	jobDir := filepath.Join(t.TempDir(), "jobs", "job-1")
	for _, directory := range []string{template, jobDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	result, err := Prepare(jobDir, "~/job-template")
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(template); err != nil || result.Lower != resolved {
		t.Fatalf("lower=%q want=%q err=%v", result.Lower, resolved, err)
	}
}

func TestLoadPrefersUpperConfig(t *testing.T) {
	root := t.TempDir()
	jobDir := filepath.Join(root, "jobs", "job-1")
	templateDir := filepath.Join(root, "template")
	for _, directory := range []string{jobDir, templateDir} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.TemplateFileName), []byte(templateDir+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(templateDir, job.ConfigFileName), []byte(`{"maxTurns":11}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config, _, err := Load(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 11 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
	if err := os.MkdirAll(filepath.Join(jobDir, job.UpperDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(jobDir, job.UpperDirName, job.ConfigFileName), []byte(`{"maxTurns":22}`), 0o644); err != nil {
		t.Fatal(err)
	}
	config, _, err = Load(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	if config.MaxTurns != 22 {
		t.Fatalf("maxTurns = %d", config.MaxTurns)
	}
}

func TestPrepareEmptyUsesHiddenLocalLower(t *testing.T) {
	jobDir := filepath.Join(t.TempDir(), "jobs", "job-1")
	if err := os.MkdirAll(jobDir, 0o755); err != nil {
		t.Fatal(err)
	}
	result, err := PrepareEmpty(jobDir)
	if err != nil {
		t.Fatal(err)
	}
	expected, err := filepath.EvalSymlinks(filepath.Join(jobDir, job.EmptyLowerDirName))
	if err != nil {
		t.Fatal(err)
	}
	if result.Lower != expected {
		t.Fatalf("lower = %q, want %q", result.Lower, expected)
	}
}
