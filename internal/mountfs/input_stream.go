// Input streams tail physical append files and journal complete newline records.
package mountfs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/chativy/raf/internal/agent"
)

type inputStream struct {
	offset  int64
	pending []byte
}

func (c *controller) initializeInputStreams() {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	c.inputs = make(map[string]*inputStream)
	for _, record := range c.identities.Records() {
		path := filepath.Join(agent.StoragePath(c.agentsRoot, record.Path), agent.InputFileName)
		info, err := os.Stat(path)
		if err != nil {
			continue
		}
		c.inputs[record.Path] = &inputStream{offset: info.Size()}
	}
}

func (c *controller) watchInputStreams(stop <-chan struct{}) {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if err := c.consumeInputStreams(); err != nil {
				fmt.Fprintf(os.Stderr, "input watcher: %v\n", err)
			}
		}
	}
}

func (c *controller) consumeInputStreams() error {
	for _, record := range c.identities.Records() {
		agentDir := agent.StoragePath(c.agentsRoot, record.Path)
		if !c.inputVisible(agentDir) {
			continue
		}
		if err := c.consumeInputStream(record.Path, agentDir); err != nil {
			return fmt.Errorf("%s: %w", record.Path, err)
		}
	}
	return nil
}

func (c *controller) consumeInputStream(agentPath, agentDir string) error {
	lines := c.takeInputLines(agentPath, agentDir)
	for _, line := range lines {
		if err := c.commitInput(agentPath, agentDir, line, c.adminUID); err != nil {
			return err
		}
	}
	return nil
}

func (c *controller) takeInputLines(agentPath, agentDir string) []string {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	if c.inputs == nil {
		c.inputs = make(map[string]*inputStream)
	}
	stream := c.inputs[agentPath]
	if stream == nil {
		stream = &inputStream{}
		c.inputs[agentPath] = stream
	}
	path := filepath.Join(agentDir, agent.InputFileName)
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "input watcher: open %s: %v\n", path, err)
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		fmt.Fprintf(os.Stderr, "input watcher: stat %s: %v\n", path, err)
		return nil
	}
	if info.Size() < stream.offset {
		stream.offset = 0
		stream.pending = nil
	}
	if info.Size() == stream.offset {
		return nil
	}
	buffer := make([]byte, info.Size()-stream.offset)
	count, err := file.ReadAt(buffer, stream.offset)
	if err != nil && !errors.Is(err, io.EOF) {
		fmt.Fprintf(os.Stderr, "input watcher: read %s: %v\n", path, err)
		return nil
	}
	buffer = buffer[:count]
	stream.offset += int64(count)
	stream.pending = append(stream.pending, buffer...)
	var lines []string
	for {
		index := bytes.IndexByte(stream.pending, '\n')
		if index < 0 {
			return lines
		}
		lines = append(lines, string(stream.pending[:index]))
		stream.pending = stream.pending[index+1:]
	}
}

func (c *controller) resetInputStream(agentPath string) error {
	c.inputMu.Lock()
	defer c.inputMu.Unlock()
	delete(c.inputs, agentPath)
	path := filepath.Join(agent.StoragePath(c.agentsRoot, agentPath), agent.InputFileName)
	err := os.Truncate(path, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
