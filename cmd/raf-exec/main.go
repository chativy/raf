// raf-exec starts a trusted RAF worker as an allocated agent identity.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

const (
	firstIdentity = 45000
	lastIdentity  = 45999
)

type identityRecord struct {
	Path         string `json:"path"`
	UID          uint32 `json:"uid"`
	GID          uint32 `json:"gid"`
	CreatorUID   uint32 `json:"creatorUid"`
	CreatorAgent string `json:"creatorAgent,omitempty"`
}

type identityState struct {
	Records []identityRecord `json:"records"`
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "raf-exec:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("raf-exec", flag.ContinueOnError)
	stateRoot := flags.String("state-root", "", "RAF state root")
	mountRoot := flags.String("mount-root", "", "RAF mount root")
	agentPath := flags.String("agent", "", "canonical agent path")
	nodePath := flags.String("node", "", "Node.js executable")
	workerPath := flags.String("worker", "", "worker script")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return fmt.Errorf("must be root or use the installed setuid helper")
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}
	for name, value := range map[string]string{
		"state-root": *stateRoot,
		"mount-root": *mountRoot,
		"agent":      *agentPath,
		"node":       *nodePath,
		"worker":     *workerPath,
	} {
		if value == "" {
			return fmt.Errorf("--%s is required", name)
		}
	}
	resolvedState, err := resolveDirectory(*stateRoot)
	if err != nil {
		return fmt.Errorf("state root: %w", err)
	}
	resolvedMount, err := resolveDirectory(*mountRoot)
	if err != nil {
		return fmt.Errorf("mount root: %w", err)
	}
	if err := authorizeCaller(resolvedState); err != nil {
		return err
	}
	record, err := loadIdentity(resolvedState, *agentPath)
	if err != nil {
		return err
	}
	if err := validateIdentity(record.UID, record.GID); err != nil {
		return err
	}
	if err := prepareSession(resolvedState, record); err != nil {
		return err
	}

	workDir := filepath.Join(resolvedMount, "agents", storageRelative(record.Path))
	workerArgs := []string{
		"--experimental-strip-types",
		*workerPath,
		"--state-root",
		resolvedState,
		"--mount-root",
		resolvedMount,
		"--agent",
		record.Path,
		"--uid",
		strconv.FormatUint(uint64(record.UID), 10),
		"--gid",
		strconv.FormatUint(uint64(record.GID), 10),
		"--creator-uid",
		strconv.FormatUint(uint64(record.CreatorUID), 10),
	}
	workerArgs = append(workerArgs, creatorAgentArgs(record.CreatorAgent)...)
	command := exec.Command(*nodePath, workerArgs...)
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	command.Dir = workDir
	command.Env = os.Environ()
	command.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: record.UID,
			Gid: uint32(os.Getgid()),
		},
	}
	return command.Run()
}

func validateIdentity(uid, gid uint32) error {
	if uid < firstIdentity || uid > lastIdentity {
		return fmt.Errorf("uid %d is outside the agent identity range", uid)
	}
	if gid < firstIdentity || gid > lastIdentity {
		return fmt.Errorf("gid %d is outside the agent identity range", gid)
	}
	return nil
}

func loadIdentity(stateRoot, agentPath string) (identityRecord, error) {
	if err := validateAgentPath(agentPath); err != nil {
		return identityRecord{}, err
	}
	data, err := os.ReadFile(filepath.Join(stateRoot, ".raf", "identities.json"))
	if err != nil {
		return identityRecord{}, fmt.Errorf("read identities: %w", err)
	}
	var state identityState
	if err := json.Unmarshal(data, &state); err != nil {
		return identityRecord{}, fmt.Errorf("decode identities: %w", err)
	}
	for _, record := range state.Records {
		if record.Path == agentPath {
			return record, nil
		}
	}
	return identityRecord{}, fmt.Errorf("unknown agent %q", agentPath)
}

func prepareSession(stateRoot string, record identityRecord) error {
	controlRoot := filepath.Join(stateRoot, ".raf")
	sessionsRoot := filepath.Join(controlRoot, "sessions")
	directory, err := ensureSessionDirectory(sessionsRoot, storageRelative(record.Path))
	if err != nil {
		return fmt.Errorf("create session directory: %w", err)
	}
	for _, path := range []string{controlRoot, sessionsRoot} {
		if err := os.Chown(path, os.Getuid(), os.Getgid()); err != nil {
			return err
		}
		if err := os.Chmod(path, 0o711); err != nil {
			return err
		}
	}
	if err := os.Chown(directory, int(record.UID), int(record.GID)); err != nil {
		return err
	}
	return os.Chmod(directory, 0o700)
}

func ensureSessionDirectory(sessionsRoot, relative string) (string, error) {
	components := strings.Split(filepath.Clean(relative), string(filepath.Separator))
	current := sessionsRoot
	for index, component := range components {
		current = filepath.Join(current, component)
		if index == len(components)-1 {
			if err := os.MkdirAll(current, 0o700); err != nil {
				return "", err
			}
			if err := grantSessionAccess(current); err != nil {
				return "", err
			}
			continue
		}
		if err := os.MkdirAll(current, 0o711); err != nil {
			return "", err
		}
		if err := os.Chmod(current, 0o711); err != nil {
			return "", err
		}
		if err := grantSessionAccess(current); err != nil {
			return "", err
		}
	}
	return current, nil
}

func grantSessionAccess(path string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	uid := callerUID()
	if uid == 0 {
		return nil
	}
	account, err := user.LookupId(strconv.FormatUint(uint64(uid), 10))
	if err != nil {
		return fmt.Errorf("lookup caller uid %d: %w", uid, err)
	}
	rule := fmt.Sprintf("user:%s allow read,write,append,execute,delete", account.Username)
	output, err := exec.Command("chmod", "+a", rule, path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("grant session access to %s: %s", path, strings.TrimSpace(string(output)))
	}
	return nil
}

func authorizeCaller(stateRoot string) error {
	caller := callerUID()
	if caller == 0 {
		return nil
	}
	info, err := os.Stat(stateRoot)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot identify state root owner")
	}
	if caller != stat.Uid {
		return fmt.Errorf("uid %d does not own state root %s", caller, stateRoot)
	}
	return nil
}

func callerUID() uint32 {
	if uid := os.Getuid(); uid != 0 {
		return uint32(uid)
	}
	if value := os.Getenv("SUDO_UID"); value != "" {
		if parsed, err := strconv.ParseUint(value, 10, 32); err == nil {
			return uint32(parsed)
		}
	}
	return 0
}

func resolveDirectory(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", path)
	}
	return filepath.Abs(resolved)
}

func storageRelative(agentPath string) string {
	parts := strings.Split(agentPath, string(filepath.Separator))
	result := make([]string, 0, len(parts)*2)
	for index, part := range parts {
		if index > 0 {
			result = append(result, "agents")
		}
		result = append(result, part)
	}
	return filepath.Join(result...)
}

func validateAgentPath(agentPath string) error {
	if agentPath == "" || filepath.IsAbs(agentPath) {
		return fmt.Errorf("invalid agent path %q", agentPath)
	}
	for _, part := range strings.Split(agentPath, string(filepath.Separator)) {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") || filepath.Base(part) != part {
			return fmt.Errorf("invalid agent path %q", agentPath)
		}
	}
	return nil
}

func creatorAgentArgs(creatorAgent string) []string {
	if creatorAgent == "" {
		return nil
	}
	return []string{"--creator-agent", creatorAgent}
}
