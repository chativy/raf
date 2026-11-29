package main

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func removeDaemonMetadataIfOwned(stateRoot string, pid int) {
	path := filepath.Join(stateRoot, ".raf", "daemon.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var value struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &value) == nil && value.PID == pid {
		_ = os.Remove(path)
	}
}
