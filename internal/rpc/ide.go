package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/p4tin/goi/internal/claudeide"
	"github.com/p4tin/goi/internal/events"
	"github.com/p4tin/goi/internal/mcp"
	"github.com/p4tin/goi/internal/product"
)

// ideLockDir is where Claude Code IDE lock files go; tests point it at a
// temp dir so they never touch ~/.claude.
var ideLockDir = claudeide.DefaultLockDir

// ideToolTimeout bounds IDE tool calls other than openDiff (which waits for
// the user).
const ideToolTimeout = 30 * time.Second

// IDEStateEvent is the payload of ide.state.
type IDEStateEvent struct {
	// Agent is "claude" (Claude Code) or "gemini" (Gemini CLI).
	Agent   string `json:"agent"`
	Clients int    `json:"clients"`
	Port    int    `json:"port"`
}

// IDEClientGoneEvent is the payload of ide.clientGone.
type IDEClientGoneEvent struct {
	Agent  string `json:"agent"`
	Client string `json:"client"`
}

// ideHost is a project window's Claude Code IDE endpoint (internal/claudeide):
// tool calls go to the window's frontend as agent.request kind "ide", with
// the connection id as the session.
type ideHost struct {
	win  *window
	root string
	srv  *claudeide.Server
}

// startIDE starts the endpoint when ai.claudeIde is on; nil otherwise or on
// failure (terminals then simply lack CLAUDE_CODE_SSE_PORT).
func startIDE(w *window, root string) *ideHost {
	if !w.settings.Effective().AI.ClaudeIDE {
		return nil
	}
	h := &ideHost{win: w, root: root}
	srv, err := claudeide.Start(claudeide.Options{
		IDEName:      product.Name(),
		Version:      product.Current().Version,
		Folders:      []string{root},
		LockDir:      ideLockDir(),
		Instructions: mcpInstructions(),
		Tools:        ideTools(),
		Call:         h.call,
		OnClients: func(n int) {
			w.bus.Emit(events.TopicIDEState, IDEStateEvent{Agent: ideAgentClaude, Clients: n, Port: h.port()})
		},
		OnClientGone: func(c string) {
			w.bus.Emit(events.TopicIDEClientGone, IDEClientGoneEvent{Agent: ideAgentClaude, Client: c})
		},
		Log: w.app.log,
	})
	if err != nil {
		w.app.log.Warn("claude code ide integration", "err", err)
		return nil
	}
	h.srv = srv
	w.app.log.Info("claude code ide endpoint", "port", srv.Port(), "lock", srv.LockFile())
	return h
}

func (h *ideHost) port() int {
	if h == nil || h.srv == nil {
		return 0
	}
	return h.srv.Port()
}

func (h *ideHost) clients() int {
	if h == nil || h.srv == nil {
		return 0
	}
	return h.srv.Clients()
}

// env makes a `claude` started in this window's terminals connect to it.
func (h *ideHost) env() []string {
	if h == nil || h.srv == nil {
		return nil
	}
	return []string{"CLAUDE_CODE_SSE_PORT=" + strconv.Itoa(h.srv.Port()), "ENABLE_IDE_INTEGRATION=true"}
}

func (h *ideHost) close() {
	if h != nil && h.srv != nil {
		_ = h.srv.Close()
	}
}

// ideProjectPaths lists, per tool, the arguments that must name a file
// inside the project.
var ideProjectPaths = map[string][]string{
	"openFile":           {"filePath"},
	"checkDocumentDirty": {"filePath"},
	"saveDocument":       {"filePath"},
	"openDiff":           {"new_file_path"},
}

func (h *ideHost) call(ctx context.Context, client, name string, args json.RawMessage) (mcp.ToolResult, error) {
	var m map[string]any
	if err := json.Unmarshal(args, &m); err != nil {
		return mcp.ToolResult{}, fmt.Errorf("bad arguments: %w", err)
	}
	for _, key := range ideProjectPaths[name] {
		p, _ := m[key].(string)
		if p == "" {
			return mcp.ToolResult{}, fmt.Errorf("%s is required", key)
		}
		if !filepath.IsAbs(p) || !within(h.root, filepath.Clean(p)) {
			return mcp.ToolResult{}, fmt.Errorf("%s is outside the project %s", p, h.root)
		}
	}
	timeout := ideToolTimeout
	if name == "openDiff" {
		timeout = 0
	}
	raw, err := h.win.ui.request(ctx, "ide", client, map[string]any{"name": name, "args": args}, timeout)
	if err != nil {
		return mcp.ToolResult{}, err
	}
	var res mcp.ToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return mcp.ToolResult{}, fmt.Errorf("bad answer from the IDE: %w", err)
	}
	return res, nil
}

// IDEService is the frontend's side of the agent CLI IDE integrations
// (Claude Code, Gemini CLI): status, selection and context updates,
// @-mentions and diff outcomes.
type IDEService struct{ app *App }

// IDEStatus describes the window's Claude Code and Gemini CLI endpoints.
type IDEStatus struct {
	// Enabled is false when ai.claudeIde was off when the project opened.
	Enabled bool `json:"enabled"`
	Port    int  `json:"port"`
	Clients int  `json:"clients"`
	// GeminiEnabled is false when ai.geminiIde was off when the project
	// opened.
	GeminiEnabled bool `json:"geminiEnabled"`
	GeminiClients int  `json:"geminiClients"`
}

// IDESelection is the active editor's selection: 0-based lines, UTF-16
// characters, end exclusive.
type IDESelection struct {
	FilePath  string `json:"filePath"`
	Text      string `json:"text"`
	StartLine int    `json:"startLine"`
	StartChar int    `json:"startChar"`
	EndLine   int    `json:"endLine"`
	EndChar   int    `json:"endChar"`
}

func (s *IDEService) host(ctx context.Context) (*ideHost, error) {
	sess, err := s.app.sessionFor(ctx)
	if err != nil {
		return nil, err
	}
	return sess.ide, nil
}

func (s *IDEService) gemini(ctx context.Context) (*geminiHost, error) {
	sess, err := s.app.sessionFor(ctx)
	if err != nil {
		return nil, err
	}
	return sess.gemini, nil
}

// Status reports whether Claude Code and Gemini CLI can connect and how
// many have.
func (s *IDEService) Status(ctx context.Context) (IDEStatus, error) {
	sess, err := s.app.sessionFor(ctx)
	if err != nil {
		return IDEStatus{}, err
	}
	h, g := sess.ide, sess.gemini
	return IDEStatus{Enabled: h != nil, Port: h.port(), Clients: h.clients(), GeminiEnabled: g != nil, GeminiClients: g.sessions()}, nil
}

// GeminiContext tells connected Gemini CLI sessions which files are open and
// what is selected (ide/contextUpdate). Files outside the project are left
// out; at most 10 are sent.
func (s *IDEService) GeminiContext(ctx context.Context, files []GeminiFile) error {
	g, err := s.gemini(ctx)
	if err != nil || g.sessions() == 0 {
		return err
	}
	g.srv.Notify("ide/contextUpdate", geminiContext(g.root, files))
	return nil
}

// GeminiDiff reports the user's decision on a Gemini CLI diff to the session
// that proposed it: ide/diffAccepted with the final content, or
// ide/diffRejected. It returns false when that session is gone.
func (s *IDEService) GeminiDiff(ctx context.Context, session, filePath string, accepted bool, content string) (bool, error) {
	g, err := s.gemini(ctx)
	if err != nil {
		return false, err
	}
	if g == nil {
		return false, nil
	}
	if err := g.inside(filePath); err != nil {
		return false, err
	}
	if accepted {
		return g.srv.NotifySession(session, "ide/diffAccepted", map[string]string{"filePath": filePath, "content": content}), nil
	}
	return g.srv.NotifySession(session, "ide/diffRejected", map[string]string{"filePath": filePath}), nil
}

func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// Selection tells connected Claude Code clients what the user is looking at.
func (s *IDEService) Selection(ctx context.Context, sel IDESelection) error {
	h, err := s.host(ctx)
	if err != nil || h.clients() == 0 {
		return err
	}
	empty := sel.StartLine == sel.EndLine && sel.StartChar == sel.EndChar
	h.srv.Notify("selection_changed", map[string]any{
		"text":     sel.Text,
		"filePath": sel.FilePath,
		"fileUrl":  fileURL(sel.FilePath),
		"selection": map[string]any{
			"start":   map[string]int{"line": sel.StartLine, "character": sel.StartChar},
			"end":     map[string]int{"line": sel.EndLine, "character": sel.EndChar},
			"isEmpty": empty,
		},
	})
	return nil
}

// AtMention adds an @-mention of path (lines 0-based, inclusive; -1 for the
// whole file) to the prompt of connected Claude Code clients. It returns
// false when none is connected.
func (s *IDEService) AtMention(ctx context.Context, path string, lineStart, lineEnd int) (bool, error) {
	h, err := s.host(ctx)
	if err != nil {
		return false, err
	}
	if h.clients() == 0 {
		return false, nil
	}
	if !filepath.IsAbs(path) || !within(h.root, filepath.Clean(path)) {
		return false, fmt.Errorf("%s is outside the project", path)
	}
	params := map[string]any{"filePath": path}
	if lineStart >= 0 {
		if lineEnd < lineStart {
			lineEnd = lineStart
		}
		params["lineStart"], params["lineEnd"] = lineStart, lineEnd
	}
	return h.srv.Notify("at_mentioned", params) > 0, nil
}
