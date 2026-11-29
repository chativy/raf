package main

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type bridgeProcess struct {
	command *exec.Cmd
	done    chan struct{}
	err     error
	once    sync.Once
	started time.Time
}

type bridgeSupervisor struct {
	stateRoot string
	mountRoot string
	mu        sync.Mutex
	current   *bridgeProcess
	stopped   bool
	retryAt   time.Time
}

func newBridgeSupervisor(stateRoot, mountRoot string) *bridgeSupervisor {
	return &bridgeSupervisor{stateRoot: stateRoot, mountRoot: mountRoot}
}

func (s *bridgeSupervisor) ensure() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return nil
	}
	now := time.Now()
	if now.Before(s.retryAt) {
		return nil
	}
	if s.current != nil {
		select {
		case <-s.current.done:
			if s.current.err != nil {
				fmt.Fprintf(os.Stderr, "bridge exited: %v\n", s.current.err)
			} else {
				fmt.Fprintln(os.Stderr, "bridge exited")
			}
			if now.Sub(s.current.started) < 5*time.Second {
				s.retryAt = now.Add(5 * time.Second)
			}
			s.current = nil
		default:
			return nil
		}
	}
	bridge, err := startBridge(s.stateRoot, s.mountRoot)
	if err != nil {
		s.retryAt = now.Add(5 * time.Second)
		return err
	}
	s.current = bridge
	s.retryAt = time.Time{}
	return nil
}

func (s *bridgeSupervisor) stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	bridge := s.current
	s.current = nil
	s.mu.Unlock()
	bridge.stop()
}

func startBridge(stateRoot, mountRoot string) (*bridgeProcess, error) {
	node := os.Getenv("RAF_BRIDGE_NODE")
	script := os.Getenv("RAF_BRIDGE_SCRIPT")
	if node == "" && script == "" {
		return nil, nil
	}
	if node == "" || script == "" {
		return nil, fmt.Errorf("RAF_BRIDGE_NODE and RAF_BRIDGE_SCRIPT must be set together")
	}
	pollMS := os.Getenv("RAF_BRIDGE_POLL_MS")
	if pollMS == "" {
		pollMS = "200"
	}
	args := []string{
		"--experimental-strip-types",
		script,
		"--state-root",
		stateRoot,
		"--mount-root",
		mountRoot,
		"--poll-ms",
		pollMS,
	}
	if execPath := os.Getenv("RAF_BRIDGE_EXEC"); execPath != "" {
		args = append(args, "--exec", execPath)
	}
	command := exec.Command(node, args...)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	command.Stdin = os.Stdin
	command.Env = os.Environ()
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start bridge: %w", err)
	}
	bridge := &bridgeProcess{
		command: command,
		done:    make(chan struct{}),
		started: time.Now(),
	}
	go func() {
		bridge.err = command.Wait()
		close(bridge.done)
	}()
	return bridge, nil
}

func (b *bridgeProcess) stop() {
	if b == nil {
		return
	}
	b.once.Do(func() {
		select {
		case <-b.done:
			return
		default:
		}
		_ = b.command.Process.Signal(syscall.SIGTERM)
		select {
		case <-b.done:
			return
		case <-time.After(5 * time.Second):
			_ = b.command.Process.Kill()
			<-b.done
		}
	})
}
