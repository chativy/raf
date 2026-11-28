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
	if err := journal.Append(Input, "agent-1", "focus on tests", 501, 45000, 45000); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}

	file, err := os.Open(filepath.Join(root, ".raf", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	var decoded Event
	if err := json.NewDecoder(bufio.NewReader(file)).Decode(&decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != Input || decoded.AgentID != "agent-1" || decoded.Text != "focus on tests" {
		t.Fatalf("got %+v", decoded)
	}
	if decoded.CreatorUID != 501 || decoded.PrincipalUID != 45000 || decoded.PrincipalGID != 45000 {
		t.Fatalf("got identities %+v", decoded)
	}
	if decoded.TextSHA256 != HashText(decoded.Text) {
		t.Fatalf("unexpected hash %q", decoded.TextSHA256)
	}
}

func TestJournalAnswerCarriesInquiryID(t *testing.T) {
	root := t.TempDir()
	journal, err := OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.AppendAnswer("agent-1", `{"selected":"b"}`, "inquiry-1", 501, 45000, 45000); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, ".raf", "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Event
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Kind != Answer || decoded.InquiryID != "inquiry-1" {
		t.Fatalf("got %+v", decoded)
	}
}
