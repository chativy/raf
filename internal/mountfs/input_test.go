package mountfs

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
)

func TestConsumeInputStreamCommitsCompleteRecordsOnce(t *testing.T) {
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
	if err := status.Write(agentDir, status.Running, "running"); err != nil {
		t.Fatal(err)
	}
	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	control := &controller{
		journal:    journal,
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
	}
	inputPath := filepath.Join(agentDir, agent.InputFileName)
	if err := os.WriteFile(inputPath, []byte("first\nsecond\npartial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := control.consumeInputStreams(); err != nil {
		t.Fatal(err)
	}
	if count := countJournalEvents(t, root); count != 2 {
		t.Fatalf("journal events after complete records = %d", count)
	}
	file, err := os.OpenFile(inputPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(" message\n"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if err := control.consumeInputStreams(); err != nil {
		t.Fatal(err)
	}
	if count := countJournalEvents(t, root); count != 3 {
		t.Fatalf("journal events after partial completion = %d", count)
	}
	file, err = os.Open(filepath.Join(root, ".raf", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	var texts []string
	for scanner.Scan() {
		var value event.Event
		if err := json.Unmarshal(scanner.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		texts = append(texts, value.Text)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	expected := []string{"first", "second", "partial message"}
	if len(texts) != len(expected) {
		t.Fatalf("texts = %v", texts)
	}
	for index := range expected {
		if texts[index] != expected[index] {
			t.Fatalf("texts = %v", texts)
		}
	}
}

func TestResetInputStreamTruncatesAndRestartsOffset(t *testing.T) {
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
		identities: identities,
		adminUID:   501,
		agentsRoot: filepath.Join(root, "agents"),
		inputs: map[string]*inputStream{
			agentPath: {offset: 8, pending: []byte("old")},
		},
	}
	if err := os.WriteFile(filepath.Join(agentDir, agent.InputFileName), []byte("old data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := control.resetInputStream(agentPath); err != nil {
		t.Fatal(err)
	}
	if _, exists := control.inputs[agentPath]; exists {
		t.Fatal("input stream state remains after reset")
	}
	data, err := os.ReadFile(filepath.Join(agentDir, agent.InputFileName))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatalf("input file = %q", data)
	}
}

func countJournalEvents(t *testing.T, root string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, ".raf", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return 0
	}
	return len(bytes.Split(trimmed, []byte{'\n'}))
}
