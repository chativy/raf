package event

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestJournalAppendsCompleteEvents(t *testing.T) {
	root := t.TempDir()
	journal, err := OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Append(Steer, "agent-1", "focus on tests", 501, 45000, 45000); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(filepath.Join(root, ".reactivefuse", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var decoded Event
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != Steer || decoded.AgentID != "agent-1" || decoded.Text != "focus on tests" {
		t.Fatalf("got %+v", decoded)
	}
	if decoded.CreatorUID != 501 || decoded.PrincipalUID != 45000 || decoded.PrincipalGID != 45000 {
		t.Fatalf("got identities %+v", decoded)
	}
	if decoded.TextSHA256 != HashText(decoded.Text) {
		t.Fatalf("unexpected hash %q", decoded.TextSHA256)
	}
}
