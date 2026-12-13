package geminiide

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/p4tin/goi/internal/mcp"
)

// TestRealGeminiConnects starts the endpoint (discovery file in the real
// os.tmpdir()/gemini/ide, removed afterwards) and an interactive `gemini` in
// a pseudo-terminal with IDE mode on, without sending a prompt (no model
// call), and checks it opens a session and its notification stream.
//
//	GOI_REAL_GEMINI=1 go test -run RealGemini -v ./internal/geminiide
func TestRealGeminiConnects(t *testing.T) {
	if os.Getenv("GOI_REAL_GEMINI") == "" {
		t.Skip("set GOI_REAL_GEMINI=1 to run against the installed gemini")
	}
	if runtime.GOOS == "windows" {
		t.Skip("uses script(1)")
	}
	gemini, err := exec.LookPath("gemini")
	if err != nil {
		t.Skip("gemini not on PATH")
	}
	wd, _ := os.Getwd()
	root, _ := filepath.Abs(filepath.Join(wd, "..", ".."))
	tools := []mcp.Tool{
		{Name: "openDiff", Description: "d", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)},
		{Name: "closeDiff", Description: "d", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)},
	}
	s, err := Start(Options{
		Name: "goi", DisplayName: "Goi (test)", Version: "test", Folders: []string{root}, Tools: tools,
		Call: func(ctx context.Context, session, name string, args json.RawMessage) (mcp.ToolResult, error) {
			return mcp.ToolResult{Content: []mcp.Content{}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Logf("discovery file %s", s.File())

	settings := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(settings, []byte(`{"ide":{"enabled":true}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	args := []string{"-q", "/dev/null", gemini}
	if runtime.GOOS == "linux" {
		args = []string{"-q", "-c", gemini, "/dev/null"}
	}
	cmd := exec.CommandContext(ctx, "script", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(),
		"GEMINI_CLI_IDE_SERVER_PORT="+strconv.Itoa(s.Port()),
		"GEMINI_CLI_IDE_PID="+strconv.Itoa(os.Getpid()),
		"GEMINI_CLI_IDE_WORKSPACE_PATH="+root,
		"GEMINI_CLI_SYSTEM_SETTINGS_PATH="+settings,
		"TERM=xterm-256color")
	stdin, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	deadline := time.Now().Add(45 * time.Second)
	for {
		s.mu.Lock()
		streaming := 0
		for _, ss := range s.sessions {
			if ss.stream != nil {
				streaming++
			}
		}
		s.mu.Unlock()
		if s.Sessions() > 0 && streaming > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("gemini did not connect (sessions %d, streams %d)", s.Sessions(), streaming)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("connected: %d session(s) with a stream", s.Sessions())
	if n := s.Notify("ide/contextUpdate", map[string]any{"workspaceState": map[string]any{"openFiles": []any{}}}); n != 1 {
		t.Errorf("context reached %d sessions", n)
	}
}
