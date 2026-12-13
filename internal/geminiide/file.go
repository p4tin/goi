package geminiide

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// IDEInfo names the IDE in the discovery file; Gemini shows DisplayName.
type IDEInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
}

// Discovery is the file Gemini CLI reads from
// <dir>/gemini-ide-server-<pid>-<port>.json.
type Discovery struct {
	Port          int     `json:"port"`
	WorkspacePath string  `json:"workspacePath"`
	AuthToken     string  `json:"authToken"`
	IDEInfo       IDEInfo `json:"ideInfo"`
}

// DefaultDir is where Gemini CLI looks for discovery files:
// os.tmpdir()/gemini/ide (Node's os.tmpdir() reads TMPDIR like Go's).
func DefaultDir() string {
	return filepath.Join(os.TempDir(), "gemini", "ide")
}

// FilePath is the discovery file for pid and port in dir.
func FilePath(dir string, pid, port int) string {
	return filepath.Join(dir, fmt.Sprintf("gemini-ide-server-%d-%d.json", pid, port))
}

// writeDiscovery writes d atomically with mode 0600 (directory 0700).
func writeDiscovery(path string, d Discovery) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gemini-ide-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
