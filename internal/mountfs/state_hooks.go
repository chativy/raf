// State hooks run configured commands after an agent changes status.
package mountfs

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/chativy/raf/internal/agent"
	"github.com/chativy/raf/internal/status"
)

func (c *controller) runStateCommand(agentPath, agentDir string, previous, next status.Status, reason string) {
	config, _, err := c.loadWorkspace(agentDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[state %s] load config: %v\n", agentPath, err)
		return
	}
	command := config.StateCommands[string(next)]
	if len(command) == 0 {
		return
	}
	agentDirectory := agentDir
	if c.mountRoot != "" {
		agentDirectory = filepath.Join(c.mountRoot, "agents", agent.StorageRelative(agentPath))
	}
	args := append([]string(nil), command[1:]...)
	args = append(args,
		"--agent", agentPath,
		"--state", string(next),
		"--previous-state", string(previous),
		"--reason", reason,
		"--agent-dir", agentDirectory,
	)
	process := exec.Command(command[0], args...)
	process.Dir = agentDirectory
	process.Env = append(os.Environ(),
		"REACTIVEFUSE_AGENT="+agentPath,
		"REACTIVEFUSE_STATE="+string(next),
		"REACTIVEFUSE_PREVIOUS_STATE="+string(previous),
		"REACTIVEFUSE_REASON="+reason,
		"REACTIVEFUSE_AGENT_DIR="+agentDirectory,
	)
	process.Stdout = os.Stdout
	process.Stderr = os.Stderr
	if err := process.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "[state %s] %s command: %v\n", agentPath, next, err)
	}
}
