// Package geminiide is the IDE side of Gemini CLI's IDE mode (the "IDE
// companion" spec): a discovery file in os.tmpdir()/gemini/ide and an MCP
// server over stateful Streamable HTTP (sessions, an SSE stream per session
// for the IDE's notifications). Gemini calls openDiff/closeDiff; the IDE
// sends ide/contextUpdate and ide/diffAccepted|diffRejected. It knows nothing
// about Goi's windows; tool calls go to Options.Call with the session id.
package geminiide

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/p4tin/goi/internal/mcp"
)

// SessionHeader carries the MCP session id.
const SessionHeader = "Mcp-Session-Id"

// Timings (variables so tests can shorten them).
var (
	// graceGone is how long a session may be without an open stream before
	// it counts as gone (Gemini killed, or never opened one).
	graceGone = 10 * time.Second
	// pingEvery is the SSE keepalive interval.
	pingEvery = 15 * time.Second
)

// queueSize bounds a session's undelivered notifications.
const queueSize = 64

// Options configures a Server.
type Options struct {
	// Name is ideInfo.name (a short lowercase id); DisplayName is shown by
	// Gemini's /ide status.
	Name, DisplayName string
	Version           string
	// Folders are the workspace roots; Gemini connects when its working
	// directory is inside one.
	Folders []string
	// Dir is where the discovery file goes; "" means DefaultDir().
	Dir string
	// PID names the discovery file (Gemini looks for its IDE's pid); 0 means
	// this process.
	PID          int
	Instructions string
	Tools        []mcp.Tool
	// Call runs a tool for session.
	Call func(ctx context.Context, session, name string, args json.RawMessage) (mcp.ToolResult, error)
	// OnSessions reports the number of connected sessions after a change.
	OnSessions func(n int)
	// OnSessionGone reports a session that ended.
	OnSessionGone func(id string)
	Log           *slog.Logger
}

// Server is one running IDE endpoint.
type Server struct {
	opts  Options
	token string
	port  int
	file  string
	srv   *http.Server
	mcp   *mcp.Server

	mu       sync.Mutex
	next     int
	sessions map[string]*session
	closed   bool
}

type session struct {
	id        string
	connected bool // counted in Sessions (initialized or streaming)
	queue     chan []byte
	stream    context.CancelFunc // the open GET stream, if any
	streamN   int                // identifies the current stream
	timer     *time.Timer
}

// Start listens on a random 127.0.0.1 port and writes the discovery file.
func Start(opts Options) (*Server, error) {
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	if opts.Dir == "" {
		opts.Dir = DefaultDir()
	}
	if opts.PID == 0 {
		opts.PID = os.Getpid()
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	s := &Server{opts: opts, token: hex.EncodeToString(b), sessions: map[string]*session{}}
	s.mcp = mcp.NewServer(mcp.Options{
		Info:         mcp.Implementation{Name: opts.DisplayName, Version: opts.Version},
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
		return nil, fmt.Errorf("gemini ide: listen: %w", err)
	}
	s.port = ln.Addr().(*net.TCPAddr).Port
	s.file = FilePath(opts.Dir, opts.PID, s.port)
	err = writeDiscovery(s.file, Discovery{
		Port:          s.port,
		WorkspacePath: strings.Join(opts.Folders, string(os.PathListSeparator)),
		AuthToken:     s.token,
		IDEInfo:       IDEInfo{Name: opts.Name, DisplayName: opts.DisplayName},
	})
	if err != nil {
		ln.Close()
		return nil, fmt.Errorf("gemini ide: discovery file: %w", err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", s.serveHTTP)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			opts.Log.Warn("gemini ide server", "err", err)
		}
	}()
	return s, nil
}

// Port is the listening port (GEMINI_CLI_IDE_SERVER_PORT).
func (s *Server) Port() int { return s.port }

// File is the discovery file's path.
func (s *Server) File() string { return s.file }

// Token is the bearer token from the discovery file.
func (s *Server) Token() string { return s.token }

// Sessions is the number of connected sessions.
func (s *Server) Sessions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.countLocked()
}

func (s *Server) countLocked() int {
	n := 0
	for _, ss := range s.sessions {
		if ss.connected {
			n++
		}
	}
	return n
}

func (s *Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !mcp.LocalOrigin(r.Header.Get("Origin")) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	got, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if subtle.ConstantTimeCompare([]byte(got), []byte(s.token)) != 1 {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method {
	case http.MethodPost:
		s.post(w, r)
	case http.MethodGet:
		s.get(w, r)
	case http.MethodDelete:
		id := r.Header.Get(SessionHeader)
		if !s.end(id) {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	default:
		w.Header().Set("Allow", "GET, POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) post(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64<<20))
	if err != nil {
		http.Error(w, "read error", http.StatusBadRequest)
		return
	}
	var head struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	_ = json.Unmarshal(body, &head)
	id := r.Header.Get(SessionHeader)
	if head.Method == "initialize" {
		if id = s.newSession(); id == "" {
			http.Error(w, "closing", http.StatusServiceUnavailable)
			return
		}
	} else if !s.known(id) {
		// 404 tells the client to start a new session.
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	if head.Method == "notifications/initialized" {
		s.markConnected(id)
	}
	resp, ok := s.mcp.Handle(r.Context(), id, body)
	w.Header().Set(SessionHeader, id)
	if !ok {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(resp)
}

// get serves a session's SSE stream until the client goes away.
func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	if !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "not acceptable", http.StatusNotAcceptable)
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	id := r.Header.Get(SessionHeader)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	s.mu.Lock()
	ss := s.sessions[id]
	if ss == nil || s.closed {
		s.mu.Unlock()
		http.Error(w, "unknown session", http.StatusNotFound)
		return
	}
	if ss.stream != nil {
		ss.stream() // a new stream replaces the old one
	}
	ss.streamN++
	n := ss.streamN
	ss.stream = cancel
	if ss.timer != nil {
		ss.timer.Stop()
	}
	became := !ss.connected
	ss.connected = true
	count := s.countLocked()
	q := ss.queue
	s.mu.Unlock()
	if became {
		s.reportSessions(count)
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set(SessionHeader, id)
	w.WriteHeader(http.StatusOK)
	fl.Flush()
	ping := time.NewTicker(pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			s.streamEnded(id, n)
			return
		case msg := <-q:
			if _, err := fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg); err != nil {
				// Put it back for the next stream; the queue is ours to fill.
				select {
				case q <- msg:
				default:
				}
				s.streamEnded(id, n)
				return
			}
			fl.Flush()
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				s.streamEnded(id, n)
				return
			}
			fl.Flush()
		}
	}
}

func (s *Server) newSession() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ""
	}
	s.next++
	ss := &session{id: fmt.Sprintf("s%d-%s", s.next, hex.EncodeToString(b)), queue: make(chan []byte, queueSize)}
	s.sessions[ss.id] = ss
	s.armLocked(ss)
	return ss.id
}

// armLocked starts ss's grace timer: without a stream it ends then.
func (s *Server) armLocked(ss *session) {
	if ss.timer != nil {
		ss.timer.Stop()
	}
	id := ss.id
	ss.timer = time.AfterFunc(graceGone, func() {
		s.mu.Lock()
		cur := s.sessions[id]
		idle := cur == ss && ss.stream == nil
		s.mu.Unlock()
		if idle {
			s.end(id)
		}
	})
}

func (s *Server) known(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return id != "" && s.sessions[id] != nil
}

func (s *Server) markConnected(id string) {
	s.mu.Lock()
	ss := s.sessions[id]
	if ss == nil || ss.connected {
		s.mu.Unlock()
		return
	}
	ss.connected = true
	n := s.countLocked()
	s.mu.Unlock()
	s.opts.Log.Info("gemini cli connected", "session", id)
	s.reportSessions(n)
}

func (s *Server) streamEnded(id string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[id]
	if ss == nil || ss.streamN != n {
		return
	}
	ss.stream = nil
	if !s.closed {
		s.armLocked(ss)
	}
}

// end removes a session; false if it didn't exist.
func (s *Server) end(id string) bool {
	s.mu.Lock()
	ss := s.sessions[id]
	if ss == nil {
		s.mu.Unlock()
		return false
	}
	delete(s.sessions, id)
	if ss.stream != nil {
		ss.stream()
	}
	if ss.timer != nil {
		ss.timer.Stop()
	}
	n := s.countLocked()
	closed := s.closed
	s.mu.Unlock()
	s.opts.Log.Info("gemini cli disconnected", "session", id)
	if closed {
		return true
	}
	if s.opts.OnSessionGone != nil {
		s.opts.OnSessionGone(id)
	}
	if ss.connected {
		s.reportSessions(n)
	}
	return true
}

func (s *Server) reportSessions(n int) {
	if s.opts.OnSessions != nil {
		s.opts.OnSessions(n)
	}
}

func notification(method string, params any) ([]byte, error) {
	return json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// Notify sends a notification to every session with an open stream (it's
// state the next update replaces, so sessions without one skip it); it
// returns how many it queued for.
func (s *Server) Notify(method string, params any) int {
	b, err := notification(method, params)
	if err != nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, ss := range s.sessions {
		if ss.stream == nil {
			continue
		}
		select {
		case ss.queue <- b:
			n++
		default:
		}
	}
	return n
}

// NotifySession queues a notification for one session, delivered on its
// current or next stream; false if the session is gone or its queue full.
func (s *Server) NotifySession(id, method string, params any) bool {
	b, err := notification(method, params)
	if err != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ss := s.sessions[id]
	if ss == nil {
		return false
	}
	select {
	case ss.queue <- b:
		return true
	default:
		return false
	}
}

// Close ends every session, stops listening and removes the discovery file.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	for _, ss := range s.sessions {
		if ss.stream != nil {
			ss.stream()
		}
		if ss.timer != nil {
			ss.timer.Stop()
		}
	}
	s.sessions = map[string]*session{}
	s.mu.Unlock()
	_ = os.Remove(s.file)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}
