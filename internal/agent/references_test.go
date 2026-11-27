package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseReferences(t *testing.T) {
	references, err := ParseReferences(`compare @./docs/spec.pdf with @"images/current screen.png"`)
	if err != nil {
		t.Fatal(err)
	}
	if len(references) != 2 {
		t.Fatalf("got %+v", references)
	}
	if references[0].Path != "./docs/spec.pdf" || references[1].Path != "images/current screen.png" {
		t.Fatalf("got %+v", references)
	}
}

func TestBuildInstructionPinsAttachments(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "spec.md"), []byte("spec"), 0o644); err != nil {
		t.Fatal(err)
	}

	instruction, err := BuildInstruction(root, "read @./docs/spec.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(instruction.Attachments) != 1 || instruction.Attachments[0].Size != 4 {
		t.Fatalf("got %+v", instruction)
	}
	if !strings.HasPrefix(instruction.TextSHA256, "sha256:") {
		t.Fatalf("got %q", instruction.TextSHA256)
	}
}

func TestResolveReferenceRejectsEscape(t *testing.T) {
	root := t.TempDir()
	_, err := ResolveReference(root, "../outside")
	if err == nil {
		t.Fatal("expected escape rejection")
	}
}
