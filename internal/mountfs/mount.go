// Package mountfs implements the ReactiveFuse macFUSE namespace.
package mountfs

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/chativy/raf/internal/event"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/status"
	"github.com/hanwen/go-fuse/v3/fs"
	"github.com/hanwen/go-fuse/v3/fskit"
	"github.com/hanwen/go-fuse/v3/fuse"
)

type server interface {
	Wait()
	Unmount() error
}

type Mounted struct {
	Server  server
	journal *event.Journal
	control *controller
}

func Mount(stateRoot, mountpoint string) (*Mounted, error) {
	absoluteRoot, err := filepath.Abs(stateRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve state root: %w", err)
	}
	absoluteMount, err := filepath.Abs(mountpoint)
	if err != nil {
		return nil, fmt.Errorf("resolve mount point: %w", err)
	}
	if err := os.MkdirAll(absoluteRoot, 0o755); err != nil {
		return nil, fmt.Errorf("create state root: %w", err)
	}
	if err := status.EnsureAgentsRoot(absoluteRoot); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(absoluteMount, 0o755); err != nil {
		return nil, fmt.Errorf("create mount point: %w", err)
	}

	journal, err := event.OpenJournal(absoluteRoot)
	if err != nil {
		return nil, err
	}
	agents, err := fs.NewLoopbackRoot(filepath.Join(absoluteRoot, "agents"))
	if err != nil {
		journal.Close()
		return nil, fmt.Errorf("open agents root: %w", err)
	}
	identities, err := identity.Open(absoluteRoot, uint32(os.Getuid()))
	if err != nil {
		journal.Close()
		return nil, err
	}
	control := &controller{
		journal:    journal,
		identities: identities,
		adminUID:   uint32(os.Getuid()),
		agentsRoot: filepath.Join(absoluteRoot, "agents"),
		mountRoot:  absoluteMount,
	}
	if err := control.discoverAgents("", filepath.Join(absoluteRoot, "agents")); err != nil {
		journal.Close()
		return nil, err
	}
	root := newRoot(absoluteRoot, agents, control)

	timeout := time.Duration(0)
	if !fskit.Available() {
		journal.Close()
		return nil, fmt.Errorf("macFUSE FSKit backend is unavailable; install macFUSE 5.3 or newer")
	}
	mountOptions := fuse.MountOptions{
		AllowOther:    true,
		Debug:         os.Getenv("REACTIVEFUSE_DEBUG") == "1",
		FsName:        absoluteRoot,
		Name:          "reactivefuse",
		DisableXAttrs: true,
		MaxBackground: 32,
		MaxWrite:      1 << 20,
		MaxReadAhead:  1 << 20,
	}
	options := &fs.Options{
		MountOptions:    mountOptions,
		EntryTimeout:    &timeout,
		AttrTimeout:     &timeout,
		NegativeTimeout: &timeout,
	}
	var server server
	if os.Getenv("REACTIVEFUSE_BACKEND") == "kernel" {
		server, err = fs.Mount(absoluteMount, root, options)
	} else {
		server, err = fskit.Mount(absoluteMount, root, options)
	}
	if err != nil {
		journal.Close()
		return nil, fmt.Errorf("mount %s: %w", absoluteMount, err)
	}
	return &Mounted{Server: server, journal: journal, control: control}, nil
}

func (m *Mounted) Wait() {
	m.Server.Wait()
}

func (m *Mounted) Close() error {
	unmountErr := m.Server.Unmount()
	journalErr := m.journal.Close()
	if unmountErr != nil {
		return unmountErr
	}
	return journalErr
}
