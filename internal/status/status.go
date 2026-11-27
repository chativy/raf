package status

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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

func EnsureJobsRoot(root string) error {
	if err := os.MkdirAll(filepath.Join(root, "jobs"), 0o755); err != nil {
		return fmt.Errorf("create jobs directory: %w", err)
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
