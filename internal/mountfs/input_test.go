package mountfs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
)

func TestInputHandleCommitsOnCloseAndReadsEmpty(t *testing.T) {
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
	if err := status.WriteWithIdentity(agentDir, status.Queued, "prompt committed", 45000, 45000, 501); err != nil {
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

	handle := &inputHandle{
		agentPath: agentPath,
		agentDir:  agentDir,
		control:   control,
		callerUID: 501,
		writable:  true,
	}
	if written, errno := handle.Write(context.Background(), []byte("change direction"), 0); errno != 0 || written != 16 {
		t.Fatalf("write = %d, %v", written, errno)
	}
	if errno := handle.Flush(context.Background()); errno != 0 {
		t.Fatal(errno)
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
	if decoded.Kind != event.Input || decoded.Text != "change direction" {
		t.Fatalf("got %+v", decoded)
	}

	readOnly := &inputHandle{agentPath: agentPath, control: control, callerUID: 501}
	result, errno := readOnly.Read(context.Background(), make([]byte, 32), 0)
	if errno != 0 || result == nil || result.Size() != 0 {
		t.Fatalf("read result=%v errno=%v", result, errno)
	}
}

func TestAtomicInputSaveCommitsOnRename(t *testing.T) {
	root := t.TempDir()
	agentPath := "agent-1"
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentPath)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(agentDir, status.Running, "running"); err != nil {
		t.Fatal(err)
	}
	identities, err := identity.Open(root, 501)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identities.Ensure(agentPath, 501); err != nil {
		t.Fatal(err)
	}
	journal, err := event.OpenJournal(root)
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	node := &agentNode{
		agentPath: agentPath,
		agentDir:  agentDir,
		control: &controller{
			journal:    journal,
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
	}
	temporary := "input.123.tmp"
	if err := os.WriteFile(filepath.Join(agentDir, temporary), []byte("continue"), 0o600); err != nil {
		t.Fatal(err)
	}
	if errno := node.Rename(context.Background(), temporary, node, agent.InputFileName, 0); errno != 0 {
		t.Fatal(errno)
	}
	if _, err := os.Stat(filepath.Join(agentDir, temporary)); !os.IsNotExist(err) {
		t.Fatalf("temporary input remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(agentDir, agent.InputFileName)); !os.IsNotExist(err) {
		t.Fatalf("physical input remains: %v", err)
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
	if decoded.Kind != event.Input || decoded.Text != "continue" {
		t.Fatalf("got %+v", decoded)
	}
}

func TestInputHandleCommitsSplitMessageOnce(t *testing.T) {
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
	handle := &inputHandle{
		agentPath: agentPath,
		agentDir:  agentDir,
		control: &controller{
			journal:    journal,
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
		callerUID: 501,
		writable:  true,
	}
	if _, errno := handle.Write(context.Background(), []byte("partial "), 0); errno != 0 {
		t.Fatal(errno)
	}
	if _, errno := handle.Write(context.Background(), []byte("message"), 8); errno != 0 {
		t.Fatal(errno)
	}
	if errno := handle.Flush(context.Background()); errno != 0 {
		t.Fatal(errno)
	}
	if count := countJournalEvents(t, root); count != 1 {
		t.Fatalf("journal events = %d", count)
	}
}

func TestInputHandlePreservesConcurrentOffsetZeroWrites(t *testing.T) {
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
	handle := &inputHandle{
		agentPath: agentPath,
		agentDir:  agentDir,
		control: &controller{
			journal:    journal,
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
		callerUID: 501,
		writable:  true,
	}
	const writes = 32
	var group sync.WaitGroup
	errs := make(chan syscall.Errno, writes)
	for index := 0; index < writes; index++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			_, errno := handle.Write(
				context.Background(),
				[]byte(fmt.Sprintf("message-%02d", index)),
				0,
			)
			errs <- errno
		}(index)
	}
	group.Wait()
	close(errs)
	for errno := range errs {
		if errno != 0 {
			t.Fatal(errno)
		}
	}
	if errno := handle.Release(context.Background()); errno != 0 {
		t.Fatal(errno)
	}
	if count := countJournalEvents(t, root); count != writes {
		t.Fatalf("journal events = %d, want %d", count, writes)
	}
}

func TestInputHandleCommitsAppendLinesAsSeparateMessages(t *testing.T) {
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
	handle := &inputHandle{
		agentPath: agentPath,
		agentDir:  agentDir,
		control: &controller{
			journal:    journal,
			identities: identities,
			adminUID:   501,
			agentsRoot: filepath.Join(root, "agents"),
		},
		callerUID: 501,
		writable:  true,
		append:    true,
	}
	if _, errno := handle.Write(context.Background(), []byte("first\nsecond\npartial"), 0); errno != 0 {
		t.Fatal(errno)
	}
	if count := countJournalEvents(t, root); count != 2 {
		t.Fatalf("journal events after complete lines = %d", count)
	}
	if errno := handle.Flush(context.Background()); errno != 0 {
		t.Fatal(errno)
	}
	if count := countJournalEvents(t, root); count != 3 {
		t.Fatalf("journal events after flush = %d", count)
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
