package status

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Status string

const (
	Setup    Status = "setup"
	Queued   Status = "queued"
	Running  Status = "running"
	Waiting  Status = "waiting"
	Done     Status = "done"
	Failed   Status = "failed"
	Canceled Status = "canceled"
)

var All = []Status{Setup, Queued, Running, Waiting, Done, Failed, Canceled}

type Record struct {
	Status     Status    `json:"status"`
	Reason     string    `json:"reason,omitempty"`
	OwnerUID   uint32    `json:"ownerUid,omitempty"`
	OwnerGID   uint32    `json:"ownerGid,omitempty"`
	CreatorUID uint32    `json:"creatorUid,omitempty"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

func Parse(value string) (Status, error) {
	switch Status(value) {
	case Setup, Queued, Running, Waiting, Done, Failed, Canceled:
		return Status(value), nil
	default:
		return "", fmt.Errorf("unsupported status %q", value)
	}
}

func EnsureRoot(root string) error {
	if err := os.MkdirAll(filepath.Join(root, "jobs"), 0o755); err != nil {
		return fmt.Errorf("create jobs directory: %w", err)
	}
	for _, value := range All {
		if err := os.MkdirAll(filepath.Join(root, "by-status", string(value)), 0o755); err != nil {
			return fmt.Errorf("create status %s: %w", value, err)
		}
	}
	return nil
}

func Write(jobDir string, value Status, reason string) error {
	existing, err := Read(jobDir)
	if err != nil {
		existing = Record{}
	}
	return WriteWithIdentity(jobDir, value, reason, existing.OwnerUID, existing.OwnerGID, existing.CreatorUID)
}

func WriteWithIdentity(jobDir string, value Status, reason string, ownerUID, ownerGID, creatorUID uint32) error {
	record := Record{
		Status:     value,
		Reason:     reason,
		OwnerUID:   ownerUID,
		OwnerGID:   ownerGID,
		CreatorUID: creatorUID,
		UpdatedAt:  time.Now().UTC(),
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal status: %w", err)
	}
	data = append(data, '\n')

	temporary, err := os.CreateTemp(jobDir, ".status-*.tmp")
	if err != nil {
		return fmt.Errorf("create status temp file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o644); err != nil {
		temporary.Close()
		return fmt.Errorf("chmod status temp file: %w", err)
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write status temp file: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return fmt.Errorf("sync status temp file: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close status temp file: %w", err)
	}
	if err := os.Rename(temporaryPath, filepath.Join(jobDir, "status.json")); err != nil {
		return fmt.Errorf("replace status file: %w", err)
	}
	return nil
}

func Read(jobDir string) (Record, error) {
	data, err := os.ReadFile(filepath.Join(jobDir, "status.json"))
	if os.IsNotExist(err) {
		return Record{Status: Setup}, nil
	}
	if err != nil {
		return Record{}, fmt.Errorf("read status file: %w", err)
	}
	var record Record
	if err := json.Unmarshal(data, &record); err != nil {
		return Record{}, fmt.Errorf("decode status file: %w", err)
	}
	if _, err := Parse(string(record.Status)); err != nil {
		return Record{}, err
	}
	return record, nil
}

func Reconcile(root string) error {
	if err := EnsureRoot(root); err != nil {
		return err
	}
	entries, err := os.ReadDir(filepath.Join(root, "jobs"))
	if err != nil {
		return fmt.Errorf("read jobs: %w", err)
	}

	expected := make(map[string]string)
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		record, err := Read(filepath.Join(root, "jobs", entry.Name()))
		if err != nil {
			return fmt.Errorf("read job %s status: %w", entry.Name(), err)
		}
		expected[filepath.Join(string(record.Status), entry.Name())] = entry.Name()
	}

	for _, value := range All {
		dir := filepath.Join(root, "by-status", string(value))
		links, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("read status directory %s: %w", value, err)
		}
		for _, link := range links {
			path := filepath.Join(dir, link.Name())
			if _, keep := expected[filepath.Join(string(value), link.Name())]; !keep {
				if err := os.Remove(path); err != nil {
					return fmt.Errorf("remove stale status link: %w", err)
				}
			}
		}
	}

	for key, name := range expected {
		parts := strings.SplitN(key, string(filepath.Separator), 2)
		link := filepath.Join(root, "by-status", parts[0], parts[1])
		target := filepath.Join("..", "..", "jobs", name)
		if err := os.Symlink(target, link); err != nil && !os.IsExist(err) {
			return fmt.Errorf("create status link %s: %w", key, err)
		}
	}
	return nil
}
