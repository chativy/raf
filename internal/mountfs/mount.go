// Package mountfs implements the RAF macFUSE namespace.
package mountfs

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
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
	events  <-chan struct{}
	stop    chan struct{}
	done    chan struct{}
	once    sync.Once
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
	if err := ensureMountSystemPrompt(absoluteRoot); err != nil {
		return nil, fmt.Errorf("prepare mount system prompt: %w", err)
	}
	if err := ensureMountSkills(absoluteRoot); err != nil {
		return nil, fmt.Errorf("prepare mount skills: %w", err)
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
	skills, err := fs.NewLoopbackRoot(mountSkillsPath(absoluteRoot))
	if err != nil {
		journal.Close()
		return nil, fmt.Errorf("open mount skills root: %w", err)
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
	if info, err := os.Stat(installedExecHelper); err == nil && info.Mode()&os.ModeSetuid != 0 {
		control.execHelper = installedExecHelper
	}
	control.deleteNode = os.Getenv("RAF_DELETE_NODE")
	control.deleteWorker = os.Getenv("RAF_DELETE_SCRIPT")
	eventNotify := make(chan struct{}, 1)
	control.notifyEvent = func() {
		select {
		case eventNotify <- struct{}{}:
		default:
		}
	}
	if err := control.discoverAgents("", filepath.Join(absoluteRoot, "agents")); err != nil {
		journal.Close()
		return nil, err
	}
	control.initializeInputStreams()
	root := newRoot(absoluteRoot, agents, control, skills)

	timeout := time.Duration(0)
	if !fskit.Available() {
		journal.Close()
		return nil, fmt.Errorf("macFUSE FSKit backend is unavailable; install macFUSE 5.3 or newer")
	}
	mountOptions := fuse.MountOptions{
		AllowOther:    true,
		Debug:         os.Getenv("RAF_DEBUG") == "1",
		FsName:        absoluteRoot,
		Name:          "raf",
		Options: []string{
			"volname=" + mountVolumeName(absoluteMount),
			"default_permissions",
		},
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
	if os.Getenv("RAF_BACKEND") == "kernel" {
		server, err = fs.Mount(absoluteMount, root, options)
	} else {
		server, err = fskit.Mount(absoluteMount, root, options)
	}
	if err != nil {
		journal.Close()
		return nil, fmt.Errorf("mount %s: %w", absoluteMount, err)
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		control.watchInputStreams(stop)
	}()
	return &Mounted{
		Server:  server,
		journal: journal,
		control: control,
		events:  eventNotify,
		stop:    stop,
		done:    done,
	}, nil
}

func mountVolumeName(mountpoint string) string {
	name := filepath.Base(filepath.Clean(mountpoint))
	if name == "." || name == string(filepath.Separator) || name == "" {
		return "RAF"
	}
	return name
}

func (m *Mounted) Wait() {
	m.Server.Wait()
}

func (m *Mounted) Events() <-chan struct{} {
	return m.events
}

func (m *Mounted) Close() error {
	m.once.Do(func() { close(m.stop) })
	<-m.done
	unmountErr := m.Server.Unmount()
	journalErr := m.journal.Close()
	if unmountErr != nil {
		return unmountErr
	}
	return journalErr
}
