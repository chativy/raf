package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/identity"
	"github.com/chativy/raf/internal/mountfs"
	"github.com/chativy/raf/internal/status"
	"github.com/chativy/raf/internal/workspace"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "rafd:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: rafd <prepare|mount> ...")
	}
	switch args[0] {
	case "prepare":
		if len(args) != 3 {
			return fmt.Errorf("usage: rafd prepare <root> <agent-id>")
		}
		return prepare(args[1], args[2])
	case "mount":
		if len(args) != 3 {
			return fmt.Errorf("usage: rafd mount <state-root> <mount-point>")
		}
		return mount(args[1], args[2])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func prepare(root, agentID string) error {
	if err := agent.ValidatePath(agentID); err != nil {
		return err
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve root: %w", err)
	}
	agentDir := agent.StoragePath(filepath.Join(root, "agents"), agentID)
	_, result, err := workspace.Load(agentDir)
	if err != nil {
		return err
	}
	identities, err := identity.Open(root, uint32(os.Getuid()))
	if err != nil {
		return err
	}
	record, err := identities.Ensure(agentID, uint32(os.Getuid()))
	if err != nil {
		return err
	}
	if err := status.WriteWithIdentity(agentDir, status.Setup, "workspace prepared", record.UID, record.GID, record.CreatorUID); err != nil {
		return err
	}
	fmt.Printf("prepared %s\n", result.View)
	return nil
}

func mount(root, mountpoint string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve state root: %w", err)
	}
	mountpoint, err = filepath.Abs(mountpoint)
	if err != nil {
		return fmt.Errorf("resolve mountpoint: %w", err)
	}
	defer removeDaemonMetadataIfOwned(root, os.Getpid())
	mounted, err := mountfs.Mount(root, mountpoint)
	if err != nil {
		return err
	}
	defer mounted.Close()

	bridge := newBridgeSupervisor(root, mountpoint)
	if err := bridge.ensure(); err != nil {
		fmt.Fprintf(os.Stderr, "bridge: %v\n", err)
	}
	defer bridge.stop()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	fmt.Printf("mounted %s\n", mountpoint)
	mountDone := make(chan struct{})
	go func() {
		mounted.Wait()
		close(mountDone)
	}()
	watchdog := time.NewTicker(5 * time.Second)
	defer watchdog.Stop()
loop:
	for {
		select {
		case <-signals:
			break loop
		case <-mountDone:
			break loop
		case <-watchdog.C:
			if err := bridge.ensure(); err != nil {
				fmt.Fprintf(os.Stderr, "bridge: %v\n", err)
			}
		case <-mounted.Events():
			if err := bridge.ensure(); err != nil {
				fmt.Fprintf(os.Stderr, "bridge: %v\n", err)
			}
		}
	}
	bridge.stop()
	return nil
}
