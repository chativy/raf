// Package event records filesystem commits for the durable runtime.
package event

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Kind string

const (
	Prompt Kind = "prompt"
	Input  Kind = "input"
	Answer Kind = "answer"
	Cancel Kind = "cancel"
)

type Event struct {
	ID           string    `json:"id"`
	Kind         Kind      `json:"kind"`
	AgentID      string    `json:"agentId"`
	CreatorUID   uint32    `json:"creatorUid"`
	PrincipalUID uint32    `json:"principalUid"`
	PrincipalGID uint32    `json:"principalGid"`
	Text         string    `json:"text,omitempty"`
	TextSHA256   string    `json:"textSha256,omitempty"`
	InquiryID    string    `json:"inquiryId,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
}

type Journal struct {
	mu   sync.Mutex
	file *os.File
}

func OpenJournal(root string) (*Journal, error) {
	directory := filepath.Join(root, ".raf")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create raf state directory: %w", err)
	}
	file, err := os.OpenFile(
		filepath.Join(directory, "events.jsonl"),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY,
		0o600,
	)
	if err != nil {
		return nil, fmt.Errorf("open event journal: %w", err)
	}
	return &Journal{file: file}, nil
}

func (j *Journal) Append(kind Kind, agentID, text string, creatorUID, principalUID, principalGID uint32) error {
	return j.append(kind, agentID, text, "", creatorUID, principalUID, principalGID)
}

func (j *Journal) AppendAnswer(
	agentID string,
	text string,
	inquiryID string,
	creatorUID uint32,
	principalUID uint32,
	principalGID uint32,
) error {
	return j.append(Answer, agentID, text, inquiryID, creatorUID, principalUID, principalGID)
}

func (j *Journal) append(
	kind Kind,
	agentID string,
	text string,
	inquiryID string,
	creatorUID uint32,
	principalUID uint32,
	principalGID uint32,
) error {
	id, err := eventID()
	if err != nil {
		return err
	}
	event := Event{
		ID:           id,
		Kind:         kind,
		AgentID:      agentID,
		CreatorUID:   creatorUID,
		PrincipalUID: principalUID,
		PrincipalGID: principalGID,
		Text:         text,
		TextSHA256:   HashText(text),
		InquiryID:    inquiryID,
		CreatedAt:    time.Now().UTC(),
	}
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	data = append(data, '\n')

	j.mu.Lock()
	defer j.mu.Unlock()
	if _, err := j.file.Write(data); err != nil {
		return fmt.Errorf("append event: %w", err)
	}
	if err := j.file.Sync(); err != nil {
		return fmt.Errorf("sync event journal: %w", err)
	}
	return nil
}

func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.file == nil {
		return nil
	}
	err := j.file.Close()
	j.file = nil
	return err
}

func eventID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", fmt.Errorf("generate event id: %w", err)
	}
	return hex.EncodeToString(value[:]), nil
}
