// Package claudeide is the IDE side of Claude Code's IDE integration: a
// discovery lock file in ~/.claude/ide and an MCP server over WebSocket
// (subprotocol "mcp", token in X-Claude-Code-Ide-Authorization) that Claude
// Code connects to for diffs, selections and editor tools. It knows nothing
// about Goi's windows; tool calls go to Options.Call with the client's id.
package claudeide

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/p4tin/goi/internal/mcp"
)

// AuthHeader carries the lock file's authToken on the WebSocket upgrade.
const AuthHeader = "X-Claude-Code-Ide-Authorization"

// Subprotocol is the WebSocket subprotocol Claude Code asks for.
const Subprotocol = "mcp"

// pingEvery is the keepalive interval; a ping that gets no pong within it
// closes the connection.
var pingEvery = 30 * time.Second

// Options configures a Server.
type Options struct {
	// IDEName is shown by Claude's /ide ("Goi").
	IDEName string
	// Version is the server version reported at initialize.
	Version string
	// Folders are the workspace folders; Claude connects when its working
	// directory is inside one.
	Folders []string
	// LockDir is where the lock file goes; "" means DefaultLockDir().
	LockDir string
	// Instructions is sent to clients at initialize.
	Instructions string
	Tools        []mcp.Tool
	// Call runs a tool for client (a connection id). ctx ends when the
	// connection closes.
	Call func(ctx context.Context, client, name string, args json.RawMessage) (mcp.ToolResult, error)
	// OnClients reports the number of connected clients after a change.
	OnClients func(n int)
	// OnClientGone reports a closed connection.
	OnClientGone func(client string)
	Log          *slog.Logger
}

// Server is one running IDE endpoint.
type Server struct {
	opts  Options
	token string
	port  int
	lock  string
	srv   *http.Server
	mcp   *mcp.Server

	mu      sync.Mutex
	next    int
	clients map[string]*client
	closed  bool
}

type client struct {
	id     string
	conn   *websocket.Conn
	wmu    sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
}

// Start listens on a random 127.0.0.1 port and writes the lock file.
func Start(opts Options) (*Server, error) {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.LockDir == "" {
		opts.LockDir = DefaultLockDir()
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	s := &Server{opts: opts, token: hex.EncodeToString(b), clients: map[string]*client{}}
	s.mcp = mcp.NewServer(mcp.Options{
		Info:         mcp.Implementation{Name: opts.IDEName, Version: opts.Version},
		Instructions: opts.Instructions,
		Tools:        opts.Tools,
		Call: func(ctx context.Context, target, name string, args json.RawMessage) (mcp.ToolResult, error) {
			if opts.Call == nil {
				return mcp.ToolResult{}, errors.New("no tool handler")
			}
			return opts.Call(ctx, target, name, args)
		},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("claude ide: listen: %w", err)
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	folders := opts.Folders
	if folders == nil {
		folders = []string{}
	}
	s.lock, err = writeLock(opts.LockDir, s.port, Lock{PID: os.Getpid(), WorkspaceFolders: folders, IDEName: opts.IDEName, Transport: "ws", AuthToken: s.token})
	if err != nil {
		ln.Close()
		return nil, fmt.Errorf("claude ide: lock file: %w", err)
	}
	s.srv = &http.Server{Handler: http.HandlerFunc(s.serveHTTP), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			opts.Log.Warn("claude ide server", "err", err)
		}
	}()
	return s, nil
}

// Port is the listening port (CLAUDE_CODE_SSE_PORT).
func (s *Server) Port() int { return s.port }

// LockFile is the lock file's path.
func (s *Server) LockFile() string { return s.lock }

// Token is the auth token from the lock file.
func (s *Server) Token() string { return s.token }

// Clients is the number of connected clients.
func (s *Server) Clients() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !mcp.LocalOrigin(r.Header.Get("Origin")) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get(AuthHeader)), []byte(s.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	// Origin was checked above (absent for CLI clients).
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}, InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(64 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		conn.Close(websocket.StatusGoingAway, "IDE closing")
		return
	}
	s.next++
	c := &client{id: fmt.Sprintf("c%d", s.next), conn: conn, ctx: ctx, cancel: cancel}
	s.clients[c.id] = c
	n := len(s.clients)
	s.mu.Unlock()
	s.opts.Log.Info("claude code connected", "client", c.id)
	if s.opts.OnClients != nil {
		s.opts.OnClients(n)
	}
	go s.keepalive(c)
	s.readLoop(c)

	cancel()
	conn.CloseNow()
	s.mu.Lock()
	_, was := s.clients[c.id]
	delete(s.clients, c.id)
	n = len(s.clients)
	s.mu.Unlock()
	s.opts.Log.Info("claude code disconnected", "client", c.id)
	if s.opts.OnClientGone != nil {
		s.opts.OnClientGone(c.id)
	}
	if was && s.opts.OnClients != nil {
		s.opts.OnClients(n)
	}
}

func (s *Server) readLoop(c *client) {
	for {
		typ, msg, err := c.conn.Read(c.ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var head struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(msg, &head)
		if head.ID == nil && head.Method != "" {
			s.opts.Log.Debug("claude code notification", "client", c.id, "method", head.Method)
			continue
		}
		// Each request on its own: openDiff blocks until the user decides,
		// while close_tab and selection queries keep flowing.
		go func() {
			if resp, ok := s.mcp.Handle(c.ctx, c.id, msg); ok {
				_ = c.write(resp)
			}
		}()
	}
}

func (s *Server) keepalive(c *client) {
	t := time.NewTicker(pingEvery)
	defer t.Stop()
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-t.C:
			ctx, cancel := context.WithTimeout(c.ctx, pingEvery)
			err := c.conn.Ping(ctx)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		}
	}
}

func (c *client) write(b []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	ctx, cancel := context.WithTimeout(c.ctx, 10*time.Second)
	defer cancel()
	return c.conn.Write(ctx, websocket.MessageText, b)
}

// Notify sends a JSON-RPC notification to every connected client; it
// returns how many it reached.
func (s *Server) Notify(method string, params any) int {
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		return 0
	}
	s.mu.Lock()
	cs := make([]*client, 0, len(s.clients))
	for _, c := range s.clients {
		cs = append(cs, c)
	}
	s.mu.Unlock()
	n := 0
	for _, c := range cs {
		if c.write(b) == nil {
			n++
		}
	}
	return n
}

// Close disconnects clients, stops listening and removes the lock file.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	cs := make([]*client, 0, len(s.clients))
	for _, c := range s.clients {
		cs = append(cs, c)
	}
	s.mu.Unlock()
	if s.lock != "" {
		_ = os.Remove(s.lock)
	}
	// Say goodbye in the background: the close handshake waits for the
	// client's reply, and quitting shouldn't.
	for _, c := range cs {
		go func() {
			c.wmu.Lock()
			_ = c.conn.Close(websocket.StatusGoingAway, "IDE closing")
			c.wmu.Unlock()
			c.cancel()
		}()
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}
