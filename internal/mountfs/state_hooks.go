// State hooks run configured commands after a job changes status.
package mountfs

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/chativy/raf/internal/job"
	"github.com/chativy/raf/internal/status"
)

func (c *controller) runStateCommand(jobPath, jobDir string, previous, next status.Status, reason string) {
	config, _, err := c.loadWorkspace(jobDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[state %s] load config: %v\n", jobPath, err)
		return
	}
	command := config.StateCommands[string(next)]
	if len(command) == 0 {
		return
	}
	jobDirectory := jobDir
	if c.mountRoot != "" {
		jobDirectory = filepath.Join(c.mountRoot, "jobs", job.StorageRelative(jobPath))
	}
	args := append([]string(nil), command[1:]...)
	args = append(args,
		"--job", jobPath,
		"--state", string(next),
		"--previous-state", string(previous),
		"--reason", reason,
		"--job-dir", jobDirectory,
	)
	process := exec.Command(command[0], args...)
	process.Dir = jobDirectory
	process.Env = append(os.Environ(),
		"REACTIVEFUSE_JOB="+jobPath,
		"REACTIVEFUSE_STATE="+string(next),
		"REACTIVEFUSE_PREVIOUS_STATE="+string(previous),
		"REACTIVEFUSE_REASON="+reason,
		"REACTIVEFUSE_JOB_DIR="+jobDirectory,
	)
	process.Stdout = os.Stdout
	process.Stderr = os.Stderr
	if err := process.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "[state %s] %s command: %v\n", jobPath, next, err)
	}
}
