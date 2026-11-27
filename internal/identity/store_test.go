package identity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/status"
)

func TestCreatorAndExecutionIdentityAreSeparated(t *testing.T) {
	root := t.TempDir()
	store, err := Open(root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.Ensure("actual", 1000)
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.Ensure("actual/child", parent.UID)
	if err != nil {
		t.Fatal(err)
	}
	if parent.UID == child.UID || child.CreatorUID != parent.UID || child.CreatorAgent != "actual" {
		t.Fatalf("unexpected identities: parent=%+v child=%+v", parent, child)
	}
	if !store.CanAccess("actual/child", parent.UID, true) {
		t.Fatal("creator should provision a setup child agent")
	}
	if store.CanAccess("actual", child.UID, false) {
		t.Fatal("child must not see its parent")
	}

	childDir := agent.StoragePath(filepath.Join(root, "agents"), "actual/child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := status.Write(childDir, status.Queued, "prompt committed"); err != nil {
		t.Fatal(err)
	}
	if store.CanAccess("actual/child", parent.UID, true) {
		t.Fatal("creator write access was not revoked after activation")
	}
	if !store.CanAccess("actual/child", parent.UID, false) {
		t.Fatal("parent lost read access after activation")
	}
}

func TestIdentityStorePersistsAllocations(t *testing.T) {
	root := t.TempDir()
	store, err := Open(root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	userAgent, err := store.Ensure("user-agent", 1000)
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	reloaded, exists := reopened.Record("user-agent")
	if !exists || reloaded.UID != userAgent.UID {
		t.Fatalf("got %+v", reloaded)
	}
	if _, err := reopened.Ensure("forbidden", 2000); err == nil {
		t.Fatal("non-admin created a top-level agent")
	}
}

func TestIdentityStoreReadsLegacyCreatorField(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, ".reactivefuse")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(
		filepath.Join(directory, "identities.json"),
		[]byte(`{"records":[{"path":"parent/child","uid":45001,"gid":45001,"creatorUid":45000,"creatorJob":"parent","createdAt":"2026-01-01T00:00:00Z"}]}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}
	store, err := Open(root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	record, exists := store.Record("parent/child")
	if !exists || record.CreatorAgent != "parent" {
		t.Fatalf("record = %+v, exists = %v", record, exists)
	}
	data, err := os.ReadFile(filepath.Join(directory, "identities.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"creatorJob"`) || !strings.Contains(string(data), `"creatorAgent": "parent"`) {
		t.Fatalf("identity file was not migrated: %s", data)
	}
}
