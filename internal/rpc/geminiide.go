package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/p4tin/goi/internal/events"
	"github.com/p4tin/goi/internal/geminiide"
	"github.com/p4tin/goi/internal/mcp"
	"github.com/p4tin/goi/internal/product"
)

// geminiDir is where Gemini CLI discovery files go; tests point it at a temp
// dir so they never touch the real one.
var geminiDir = geminiide.DefaultDir

// geminiToolTimeout bounds Gemini's IDE tool calls (openDiff answers once the
// diff is shown; the user's decision arrives later as a notification).
const geminiToolTimeout = 30 * time.Second

// Agent names in ide.state / ide.clientGone.
const (
	ideAgentClaude = "claude"
	ideAgentGemini = "gemini"
)

// geminiHost is a project window's Gemini CLI IDE endpoint
// (internal/geminiide): tool calls go to the window's frontend as
// agent.request kind "gemini", with the MCP session id as the session.
type geminiHost struct {
	win  *window
	root string
	srv  *geminiide.Server
}

// startGemini starts the endpoint when ai.geminiIde is on; nil otherwise or
// on failure (terminals then simply lack the GEMINI_CLI_IDE_* variables).
func startGemini(w *window, root string) *geminiHost {
	if !w.settings.Effective().AI.GeminiIDE {
		return nil
	}
	h := &geminiHost{win: w, root: root}
	srv, err := geminiide.Start(geminiide.Options{
		Name:         product.Program(),
		DisplayName:  product.Name(),
		Version:      product.Current().Version,
		Folders:      []string{root},
		Dir:          geminiDir(),
		Instructions: mcpInstructions(),
		Tools:        geminiTools(),
		Call:         h.call,
		OnSessions: func(n int) {
			w.bus.Emit(events.TopicIDEState, IDEStateEvent{Agent: ideAgentGemini, Clients: n, Port: h.port()})
		},
		OnSessionGone: func(id string) {
			w.bus.Emit(events.TopicIDEClientGone, IDEClientGoneEvent{Agent: ideAgentGemini, Client: id})
		},
		Log: w.app.log,
	})
	if err != nil {
		w.app.log.Warn("gemini cli ide integration", "err", err)
		return nil
	}
	h.srv = srv
	w.app.log.Info("gemini cli ide endpoint", "port", srv.Port(), "file", srv.File())
	return h
}

func (h *geminiHost) port() int {
	if h == nil || h.srv == nil {
		return 0
	}
	return h.srv.Port()
}

func (h *geminiHost) sessions() int {
	if h == nil || h.srv == nil {
		return 0
	}
	return h.srv.Sessions()
}

// env makes a `gemini` started in this window's terminals find this window
// (the token stays in the private discovery file).
func (h *geminiHost) env() []string {
	if h == nil || h.srv == nil {
		return nil
	}
	return []string{
		"GEMINI_CLI_IDE_SERVER_PORT=" + strconv.Itoa(h.srv.Port()),
		"GEMINI_CLI_IDE_PID=" + strconv.Itoa(os.Getpid()),
		"GEMINI_CLI_IDE_WORKSPACE_PATH=" + h.root,
	}
}

func (h *geminiHost) close() {
	if h != nil && h.srv != nil {
		_ = h.srv.Close()
	}
}

// inside checks path is an absolute path inside the project.
func (h *geminiHost) inside(path string) error {
	if path == "" {
		return fmt.Errorf("filePath is required")
	}
	if !filepath.IsAbs(path) || !within(h.root, filepath.Clean(path)) {
		return fmt.Errorf("%s is outside the project %s", path, h.root)
	}
	return nil
}

func (h *geminiHost) call(ctx context.Context, session, name string, args json.RawMessage) (mcp.ToolResult, error) {
	var a struct {
		FilePath string `json:"filePath"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return mcp.ToolResult{}, fmt.Errorf("bad arguments: %w", err)
	}
	if err := h.inside(a.FilePath); err != nil {
		return mcp.ToolResult{}, err
	}
	raw, err := h.win.ui.request(ctx, ideAgentGemini, session, map[string]any{"name": name, "args": args}, geminiToolTimeout)
	if err != nil {
		return mcp.ToolResult{}, err
	}
	var res mcp.ToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return mcp.ToolResult{}, fmt.Errorf("bad answer from the IDE: %w", err)
	}
	return res, nil
}

// geminiTools are the tools of Gemini CLI's IDE companion spec.
func geminiTools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name:        "openDiff",
			Description: "(IDE tool) Open a diff view proposing new content for a file; the user accepts (possibly after editing) or rejects it.",
			InputSchema: ideSchema([]string{"filePath", "newContent"}, map[string]prop{
				"filePath":   {Type: "string", Description: "Absolute path of the file."},
				"newContent": {Type: "string", Description: "Proposed new content."},
			}),
		},
		{
			Name:        "closeDiff",
			Description: "(IDE tool) Close a file's diff view and return its final content.",
			InputSchema: ideSchema([]string{"filePath"}, map[string]prop{
				"filePath":             {Type: "string", Description: "Absolute path of the file."},
				"suppressNotification": {Type: "boolean", Description: "Don't send ide/diffClosed."},
			}),
		},
	}
}

// GeminiFile is one open file in Gemini's IDE context: cursor 1-based, the
// selection only for the active file.
type GeminiFile struct {
	Path         string `json:"path"`
	Timestamp    int64  `json:"timestamp"`
	IsActive     bool   `json:"isActive"`
	Line         int    `json:"line"`
	Character    int    `json:"character"`
	SelectedText string `json:"selectedText"`
}

// Limits from the Gemini spec (the CLI truncates to the same).
const (
	geminiMaxFiles     = 10
	geminiMaxSelection = 16 << 10
)

// geminiContext builds ide/contextUpdate's params: at most 10 files inside
// root, the selection capped at 16 KB, cursor and selection only on the
// active file.
func geminiContext(root string, files []GeminiFile) map[string]any {
	open := []map[string]any{}
	for _, f := range files {
		if len(open) == geminiMaxFiles {
			break
		}
		if !filepath.IsAbs(f.Path) || !within(root, filepath.Clean(f.Path)) {
			continue
		}
		m := map[string]any{"path": f.Path, "timestamp": f.Timestamp}
		if f.IsActive {
			m["isActive"] = true
			if f.Line > 0 {
				m["cursor"] = map[string]int{"line": f.Line, "character": max(f.Character, 1)}
			}
			if t := f.SelectedText; t != "" {
				if len(t) > geminiMaxSelection {
					t = t[:geminiMaxSelection]
					for !utf8.ValidString(t) {
						t = t[:len(t)-1]
					}
				}
				m["selectedText"] = t
			}
		}
		open = append(open, m)
	}
	return map[string]any{"workspaceState": map[string]any{"openFiles": open}}
}
