package claudeide

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/p4tin/goi/internal/mcp"
)

// logSink records log messages.
type logSink struct {
	mu   sync.Mutex
	msgs []string
}

func (l *logSink) Enabled(context.Context, slog.Level) bool { return true }
func (l *logSink) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Message)
	r.Attrs(func(a slog.Attr) bool { b.WriteString(" " + a.String()); return true })
	l.mu.Lock()
	l.msgs = append(l.msgs, b.String())
	l.mu.Unlock()
	return nil
}
func (l *logSink) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *logSink) WithGroup(string) slog.Handler      { return l }
func (l *logSink) has(s string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, m := range l.msgs {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// TestRealClaudeConnects starts the endpoint (lock file in the real
// ~/.claude/ide, removed afterwards) and an interactive `claude` with
// CLAUDE_CODE_SSE_PORT in a pseudo-terminal, without sending a prompt (no
// model call), and checks it connects and says ide_connected.
//
//	GOI_REAL_CLAUDE=1 go test -run RealClaude -v ./internal/claudeide
func TestRealClaudeConnects(t *testing.T) {
	if os.Getenv("GOI_REAL_CLAUDE") == "" {
		t.Skip("set GOI_REAL_CLAUDE=1 to run against the installed claude")
	}
	if runtime.GOOS == "windows" {
		t.Skip("uses script(1)")
	}
	claude, err := exec.LookPath("claude")
	if err != nil {
		t.Skip("claude not on PATH")
	}
	wd, _ := os.Getwd()
	root, _ := filepath.Abs(filepath.Join(wd, "..", ".."))
	sink := &logSink{}
	s, err := Start(Options{
		IDEName: "Goi (test)", Version: "test", Folders: []string{root},
		Tools: []mcp.Tool{{Name: "getDiagnostics", Description: "d", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}},
		Call: func(ctx context.Context, client, name string, args json.RawMessage) (mcp.ToolResult, error) {
			return mcp.TextResult("[]"), nil
		},
		Log: slog.New(sink),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	t.Logf("lock file %s", s.LockFile())

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// script gives claude a terminal; it runs in the repo root (trusted).
	args := []string{"-q", "/dev/null", claude}
	if runtime.GOOS == "linux" {
		args = []string{"-q", "-c", claude, "/dev/null"}
	}
	cmd := exec.CommandContext(ctx, "script", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CLAUDE_CODE_SSE_PORT="+strconv.Itoa(s.Port()), "ENABLE_IDE_INTEGRATION=true", "TERM=xterm-256color")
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
	for !(s.Clients() > 0 && sink.has("ide_connected")) {
		if time.Now().After(deadline) {
			t.Fatalf("claude did not connect (clients %d); log: %v", s.Clients(), sink.msgs)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("connected; log: %v", sink.msgs)
	// The selection reaches it without error.
	if n := s.Notify("selection_changed", map[string]any{"text": "", "filePath": filepath.Join(root, "go.mod"), "fileUrl": "file://" + filepath.Join(root, "go.mod"),
		"selection": map[string]any{"start": map[string]int{"line": 0, "character": 0}, "end": map[string]int{"line": 0, "character": 0}, "isEmpty": true}}); n != 1 {
		t.Errorf("notified %d clients", n)
	}
}
