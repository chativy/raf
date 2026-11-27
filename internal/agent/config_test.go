package agent

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseConfigDefaults(t *testing.T) {
	config, err := ParseConfig([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if config.Version != 1 || config.Mode != ModeOneShot {
		t.Fatalf("unexpected defaults: %+v", config)
	}
	if config.Skills != SkillsAll || len(config.Tools) != 4 {
		t.Fatalf("unexpected config: %+v", config)
	}
}

func TestParseConfigRejectsRemovedWorkingDirectory(t *testing.T) {
	_, err := ParseConfig([]byte(`{"workingDirectory":"../template"}`))
	if err == nil || !strings.Contains(err.Error(), "workingDirectory") {
		t.Fatalf("got %v", err)
	}
}

func TestParseConfigRejectsRemovedOverlay(t *testing.T) {
	_, err := ParseConfig([]byte(`{"overlay":true}`))
	if err == nil || !strings.Contains(err.Error(), "overlay") {
		t.Fatalf("got %v", err)
	}
}

func TestParseConfigModel(t *testing.T) {
	config, err := ParseConfig([]byte(`{"model":{"provider":"openai","modelId":"gpt-5.4-mini","thinkingLevel":"high","baseUrl":"https://example.invalid","apiKey":"test-key","authToken":"test-token"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if config.Model == nil ||
		config.Model.Provider != "openai" ||
		config.Model.ModelID != "gpt-5.4-mini" ||
		config.Model.BaseURL != "https://example.invalid" ||
		config.Model.APIKey != "test-key" ||
		config.Model.AuthToken != "test-token" {
		t.Fatalf("got %+v", config.Model)
	}
}

func TestParseConfigStateCommands(t *testing.T) {
	config, err := ParseConfig([]byte(`{"stateCommands":{"done":["./done.sh","--notify"],"waiting":["./waiting.sh"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := config.StateCommands["done"]; len(got) != 2 || got[0] != "./done.sh" || got[1] != "--notify" {
		t.Fatalf("done command = %v", got)
	}
	if _, err := ParseConfig([]byte(`{"stateCommands":{"unknown":["./hook"]}}`)); err == nil {
		t.Fatal("unknown target state was accepted")
	}
	if _, err := ParseConfig([]byte(`{"stateCommands":{"done":[]}}`)); err == nil {
		t.Fatal("empty command was accepted")
	}
}

func TestValidateID(t *testing.T) {
	for _, id := range []string{"agent-1", "2026-11-24_task"} {
		if err := ValidateID(id); err != nil {
			t.Fatalf("%q: %v", id, err)
		}
	}
	for _, id := range []string{"", ".", "..", ".hidden", "../agent", "a/b", `a\b`} {
		if err := ValidateID(id); err == nil {
			t.Fatalf("%q should be rejected", id)
		}
	}
}

func TestNestedAgentPaths(t *testing.T) {
	if err := ValidatePath("actual/child/grandchild"); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", ".", "../agent", "actual//child", "/absolute"} {
		if err := ValidatePath(value); err == nil {
			t.Fatalf("%q should be rejected", value)
		}
	}
	if got := ParentPath("actual/child"); got != "actual" {
		t.Fatalf("got %q", got)
	}
	if got := StorageRelative("actual/child"); got != filepath.Join("actual", "agents", "child") {
		t.Fatalf("got %q", got)
	}
}
