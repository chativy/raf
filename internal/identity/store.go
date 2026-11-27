// Package identity allocates persistent execution identities for nested jobs.
package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/status"
)

const (
	firstJobUID = 45000
	uidPoolSize = 1000
)

type Record struct {
	Path        string     `json:"path"`
	UID         uint32     `json:"uid"`
	GID         uint32     `json:"gid"`
	CreatorUID  uint32     `json:"creatorUid"`
	CreatorJob  string     `json:"creatorJob,omitempty"`
	CreatedAt   time.Time  `json:"createdAt"`
	ActivatedAt *time.Time `json:"activatedAt,omitempty"`
}

type state struct {
	Records []Record `json:"records"`
}

type Store struct {
	mu       sync.Mutex
	path     string
	jobsRoot string
	adminUID uint32
	records  map[string]Record
}

func Open(stateRoot string, adminUID uint32) (*Store, error) {
	store := &Store{
		path:     filepath.Join(stateRoot, ".reactivefuse", "identities.json"),
		jobsRoot: filepath.Join(stateRoot, "jobs"),
		adminUID: adminUID,
		records:  make(map[string]Record),
	}
	data, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read identities: %w", err)
	}
	var saved state
	if err := json.Unmarshal(data, &saved); err != nil {
		return nil, fmt.Errorf("decode identities: %w", err)
	}
	for _, record := range saved.Records {
		store.records[record.Path] = record
	}
	return store, nil
}

func (s *Store) Ensure(jobPath string, callerUID uint32) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if record, exists := s.records[jobPath]; exists {
		return record, nil
	}
	if err := job.ValidatePath(jobPath); err != nil {
		return Record{}, err
	}
	parentPath := parentJob(jobPath)
	if !s.IsAdmin(callerUID) {
		parent, exists := s.records[parentPath]
		if parentPath == "" || !exists || parent.UID != callerUID {
			return Record{}, fmt.Errorf("identity %d cannot create job %q", callerUID, jobPath)
		}
	}

	uid, err := s.allocateUID()
	if err != nil {
		return Record{}, err
	}
	record := Record{
		Path:       jobPath,
		UID:        uid,
		GID:        uid,
		CreatorUID: callerUID,
		CreatorJob: parentPath,
		CreatedAt:  time.Now().UTC(),
	}
	s.records[jobPath] = record
	if err := s.save(); err != nil {
		delete(s.records, jobPath)
		return Record{}, err
	}
	return record, nil
}

func (s *Store) Record(jobPath string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[jobPath]
	return record, exists
}

func (s *Store) RecordForUID(uid uint32) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, record := range s.records {
		if record.UID == uid {
			return record, true
		}
	}
	return Record{}, false
}

func (s *Store) RecordForUIDExists(uid uint32) bool {
	_, exists := s.RecordForUID(uid)
	return exists
}

func (s *Store) Records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	records := make([]Record, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record)
	}
	return records
}

func (s *Store) Activate(jobPath string, callerUID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.records[jobPath]
	if !exists {
		return fmt.Errorf("identity for job %q does not exist", jobPath)
	}
	if !s.IsAdmin(callerUID) && callerUID != record.CreatorUID && callerUID != record.UID {
		return fmt.Errorf("identity %d cannot activate job %q", callerUID, jobPath)
	}
	now := time.Now().UTC()
	record.ActivatedAt = &now
	s.records[jobPath] = record
	return s.save()
}

func (s *Store) CanCreate(parentJob string, callerUID uint32) bool {
	if s.IsAdmin(callerUID) {
		return true
	}
	record, exists := s.Record(parentJob)
	return exists && record.UID == callerUID
}

func (s *Store) CanAccess(jobPath string, callerUID uint32, write bool) bool {
	if s.IsAdmin(callerUID) {
		return true
	}
	s.mu.Lock()
	record, exists := s.records[jobPath]
	s.mu.Unlock()
	if !exists {
		return false
	}
	if record.UID == callerUID {
		return true
	}
	parentPath := parentJob(jobPath)
	if parentPath == "" {
		return false
	}
	parent, exists := s.Record(parentPath)
	if !exists || parent.UID != callerUID {
		return false
	}
	if write && record.CreatorUID == callerUID && s.jobIsSetup(jobPath) {
		return true
	}
	return !write
}

func (s *Store) CanTraverse(jobPath string, callerUID uint32) bool {
	if s.IsAdmin(callerUID) {
		return true
	}
	record, exists := s.RecordForUID(callerUID)
	if !exists {
		return false
	}
	return jobPath == record.Path || isDescendant(jobPath, record.Path)
}

func (s *Store) IsAdmin(uid uint32) bool {
	return uid == s.adminUID || uid == 0
}

func (s *Store) allocateUID() (uint32, error) {
	used := make(map[uint32]struct{}, len(s.records))
	for _, record := range s.records {
		used[record.UID] = struct{}{}
	}
	for offset := uint32(0); offset < uidPoolSize; offset++ {
		uid := firstJobUID + offset
		if uid == s.adminUID {
			continue
		}
		if _, exists := used[uid]; !exists {
			return uid, nil
		}
	}
	return 0, fmt.Errorf("job identity pool is exhausted")
}

func (s *Store) save() error {
	records := make([]Record, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record)
	}
	for index := 1; index < len(records); index++ {
		for cursor := index; cursor > 0 && records[cursor].Path < records[cursor-1].Path; cursor-- {
			records[cursor], records[cursor-1] = records[cursor-1], records[cursor]
		}
	}
	data, err := json.MarshalIndent(state{Records: records}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode identities: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create identity directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(s.path), ".identities-*.tmp")
	if err != nil {
		return fmt.Errorf("create identity temp file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryPath, s.path)
}

func parentJob(jobPath string) string {
	parent := filepath.Dir(jobPath)
	if parent == "." {
		return ""
	}
	return parent
}

func isDescendant(ancestor, value string) bool {
	return len(value) > len(ancestor) &&
		value[:len(ancestor)] == ancestor &&
		value[len(ancestor)] == filepath.Separator
}

func (s *Store) jobIsSetup(jobPath string) bool {
	record, err := status.Read(job.StoragePath(s.jobsRoot, jobPath))
	return err == nil && record.Status == status.Setup
}
