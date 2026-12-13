package rpc

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/p4tin/goi/internal/agent"
	"github.com/p4tin/goi/internal/events"
	"github.com/p4tin/goi/internal/product"
	"github.com/p4tin/goi/internal/terminal"
)

// TermOutputEvent is the payload of term.output.
type TermOutputEvent struct {
	ID   string `json:"id"`
	Data string `json:"data"`
}

// TermExitEvent is the payload of term.exit.
type TermExitEvent struct {
	ID   string `json:"id"`
	Code int    `json:"code"`
}

// TermInfo describes an opened terminal.
type TermInfo struct {
	ID    string `json:"id"`
	Shell string `json:"shell"`
	Cwd   string `json:"cwd"`
}

// termSession owns the project's terminals and batches their output.
type termSession struct {
	app *App
	win *window
	mgr *terminal.Manager

	mu       sync.Mutex
	batchers map[string]*outputBatcher
}

func newTermSession(w *window) *termSession {
	ts := &termSession{app: w.app, win: w, batchers: map[string]*outputBatcher{}}
	ts.mgr = terminal.NewManager(ts.output, ts.exit)
	return ts
}

func (ts *termSession) batcher(id string) *outputBatcher {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	b := ts.batchers[id]
	if b == nil {
		b = newOutputBatcher(func(chunks []OutputChunk) {
			data := ""
			for _, c := range chunks {
				data += c.Text
			}
			ts.win.bus.Emit(events.TopicTermOutput, TermOutputEvent{ID: id, Data: data})
		})
		ts.batchers[id] = b
	}
	return b
}

func (ts *termSession) output(id string, data []byte) {
	ts.batcher(id).Write("pty", data)
}

func (ts *termSession) exit(id string, code int) {
	ts.batcher(id).Close()
	ts.mu.Lock()
	delete(ts.batchers, id)
	ts.mu.Unlock()
	ts.win.bus.Emit(events.TopicTermExit, TermExitEvent{ID: id, Code: code})
}

func (ts *termSession) close() { ts.mgr.CloseAll() }

// TerminalService runs integrated terminals for the open project.
type TerminalService struct {
	app *App
}

func (s *TerminalService) session(ctx context.Context) (*termSession, string, error) {
	sess, err := s.app.sessionFor(ctx)
	if err != nil {
		return nil, "", err
	}
	if sess.terms == nil {
		return nil, "", errNoProject
	}
	return sess.terms, sess.root, nil
}

// Open starts a shell in the project root with the project environment.
func (s *TerminalService) Open(ctx context.Context, cols, rows int) (TermInfo, error) {
	return s.open(ctx, cols, rows, nil)
}

// AgentTermInfo describes a terminal opened for an agent CLI.
type AgentTermInfo struct {
	TermInfo
	// Command starts the agent; the frontend types it into the shell.
	Command string `json:"command"`
	// IDETools reports whether the agent is connected to the IDE's MCP
	// tools (off when Settings › AI › MCP server is off).
	IDETools bool `json:"ideTools"`
}

// OpenAgent starts a shell for an agent's own CLI (claude, gemini, codex, or
// one from ai.terminalAgents),
// set up so the agent reaches this window's IDE tools over MCP, as the chat's
// agents do. The frontend types Command into the shell.
func (s *TerminalService) OpenAgent(ctx context.Context, cols, rows int, agentID string) (AgentTermInfo, error) {
	w, err := s.app.windowFor(ctx)
	if err != nil {
		return AgentTermInfo{}, err
	}
	cli, ok := agent.LookupCLI(agentID, w.settings.Effective().AI.TerminalAgents)
	if !ok {
		return AgentTermInfo{}, fmt.Errorf("unknown agent %q", agentID)
	}
	var srv *agent.IDEServer
	if w.settings.Effective().AI.MCPServer {
		l, err := s.app.mcp.internalListener()
		if err != nil {
			s.app.log.Warn("mcp server", "err", err)
		} else {
			// One session key per window and agent: the IDE's change log
			// groups the terminal agent's edits under it.
			srv = &agent.IDEServer{
				Name:     product.Program(),
				URL:      fmt.Sprintf("%s/mcp/%d/term-%s", l.base, w.id, cli.ID),
				Token:    l.token,
				TokenEnv: product.Current().MCPTokenEnv(),
			}
		}
	}
	var launch agent.CLILaunch
	info, err := s.open(ctx, cols, rows, func(env []string) ([]string, error) {
		launch, err = agent.PrepareCLI(cli, srv, filepath.Join(s.app.cacheDir, "agent-terminals"), fmt.Sprintf("w%d", w.id), env)
		return append(env, launch.Env...), err
	})
	if err != nil {
		return AgentTermInfo{}, err
	}
	return AgentTermInfo{TermInfo: info, Command: launch.Command, IDETools: srv != nil}, nil
}

func (s *TerminalService) open(ctx context.Context, cols, rows int, extraEnv func([]string) ([]string, error)) (TermInfo, error) {
	w, err := s.app.windowFor(ctx)
	if err != nil {
		return TermInfo{}, err
	}
	ts, root, err := s.session(ctx)
	if err != nil {
		return TermInfo{}, err
	}
	cfg := w.settings.Effective().Terminal
	shell := terminal.DefaultShell(cfg.Shell)
	ectx, cancel := context.WithTimeout(context.Background(), toolEnvTimeout)
	env := w.toolEnv(ectx)
	cancel()
	if sess, err := s.app.sessionFor(ctx); err == nil {
		// claude and gemini started here connect to this window (their
		// IDE integrations).
		env = append(env, sess.ide.env()...)
		env = append(env, sess.gemini.env()...)
	}
	if extraEnv != nil {
		if env, err = extraEnv(env); err != nil {
			return TermInfo{}, err
		}
	}
	args := terminal.LoginArgs(shell)
	if cfg.ShellIntegration {
		a, e, err := terminal.Integration(filepath.Join(s.app.cacheDir, "shell"), shell, env)
		if err != nil {
			s.app.log.Warn("shell integration", "err", err)
		} else {
			args, env = a, e
		}
	}
	id, err := ts.mgr.Open(terminal.Spec{Shell: shell, Args: args, Dir: root, Env: terminal.Environ(env), Cols: cols, Rows: rows})
	if err != nil {
		return TermInfo{}, err
	}
	return TermInfo{ID: id, Shell: shell, Cwd: root}, nil
}

// Write sends keyboard input to a terminal.
func (s *TerminalService) Write(ctx context.Context, id, data string) error {
	ts, _, err := s.session(ctx)
	if err != nil {
		return err
	}
	return ts.mgr.Write(id, []byte(data))
}

// Resize changes a terminal's size.
func (s *TerminalService) Resize(ctx context.Context, id string, cols, rows int) error {
	ts, _, err := s.session(ctx)
	if err != nil {
		return err
	}
	return ts.mgr.Resize(id, cols, rows)
}

// Close kills a terminal's shell.
func (s *TerminalService) Close(ctx context.Context, id string) error {
	ts, _, err := s.session(ctx)
	if err != nil {
		return err
	}
	err = ts.mgr.Close(id)
	if err == terminal.ErrNoTerminal {
		return nil
	}
	return err
}

// Count is the number of open terminals.
func (s *TerminalService) Count(ctx context.Context) int {
	ts, _, err := s.session(ctx)
	if err != nil {
		return 0
	}
	return ts.mgr.Count()
}
