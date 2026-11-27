// Adopt assigns backing files to their allocated execution identity when privileged.
package identity

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/chativy/raf/internal/agent"
)

func (s *Store) Adopt(agentPath, path string) error {
	if os.Geteuid() != 0 {
		return nil
	}
	record, exists := s.Record(agentPath)
	if !exists {
		return nil
	}
	childAgents := filepath.Join(agent.StoragePath(s.agentsRoot, agentPath), agent.SubagentsDirName)
	return filepath.WalkDir(path, func(current string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == childAgents {
			return filepath.SkipDir
		}
		return os.Lchown(current, int(record.UID), int(record.GID))
	})
}
