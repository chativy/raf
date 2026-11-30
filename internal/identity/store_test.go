package identity

import (
	"os"
	"path/filepath"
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

func TestRemoveTreeDeletesAgentAndDescendants(t *testing.T) {
	root := t.TempDir()
	store, err := Open(root, 1000)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.Ensure("parent", 1000)
	if err != nil {
		t.Fatal(err)
	}
	child, err := store.Ensure("parent/child", parent.UID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Ensure("other", 1000); err != nil {
		t.Fatal(err)
	}

	if err := store.RemoveTree("parent"); err != nil {
		t.Fatal(err)
	}
	if _, exists := store.Record(parent.Path); exists {
		t.Fatal("parent identity remains")
	}
	if _, exists := store.Record(child.Path); exists {
		t.Fatal("child identity remains")
	}
	if _, exists := store.Record("other"); !exists {
		t.Fatal("unrelated identity was removed")
	}
}
