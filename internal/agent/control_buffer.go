package agent

import (
	"fmt"
	"strings"
	"sync"
)

type ControlBuffer struct {
	mu      sync.Mutex
	pending []byte
}

func (b *ControlBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending = append(b.pending, data...)
	return len(data), nil
}

func (b *ControlBuffer) Commit() (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	text := strings.TrimSpace(string(b.pending))
	if text == "" {
		b.pending = nil
		return "", fmt.Errorf("control message is empty")
	}
	b.pending = nil
	return text, nil
}

func (b *ControlBuffer) Discard() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending = nil
}
