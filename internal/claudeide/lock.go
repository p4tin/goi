package claudeide

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Lock is the discovery file Claude Code reads from <lock dir>/<port>.lock.
type Lock struct {
	PID              int      `json:"pid"`
	WorkspaceFolders []string `json:"workspaceFolders"`
	IDEName          string   `json:"ideName"`
	Transport        string   `json:"transport"`
	AuthToken        string   `json:"authToken"`
}

// DefaultLockDir is where Claude Code looks for IDE lock files:
// $CLAUDE_CONFIG_DIR/ide, else ~/.claude/ide.
func DefaultLockDir() string {
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		return filepath.Join(d, "ide")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude", "ide")
}

// LockPath is the lock file for port in dir.
func LockPath(dir string, port int) string {
	return filepath.Join(dir, strconv.Itoa(port)+".lock")
}

// writeLock writes l atomically with mode 0600 (directory 0700).
func writeLock(dir string, port int, l Lock) (string, error) {
	if dir == "" {
		return "", fmt.Errorf("no lock directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".lock-*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return "", err
	}
	path := LockPath(dir, port)
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return "", err
	}
	return path, nil
}
