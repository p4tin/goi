package claudeide

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/p4tin/goi/internal/mcp"
)

type harness struct {
	s    *Server
	dir  string
	mu   sync.Mutex
	gone []string
	n    []int
	// release unblocks the "block" tool.
	release chan struct{}
}

func start(t *testing.T) *harness {
	t.Helper()
	h := &harness{dir: t.TempDir(), release: make(chan struct{})}
	s, err := Start(Options{
		IDEName: "Goi", Version: "1.2.3", Folders: []string{"/p/root"}, LockDir: h.dir,
		Tools: []mcp.Tool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}, {Name: "block", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(ctx context.Context, client, name string, args json.RawMessage) (mcp.ToolResult, error) {
			if name == "block" {
				select {
				case <-h.release:
					return mcp.TextResult("released"), nil
				case <-ctx.Done():
					return mcp.ToolResult{}, ctx.Err()
				}
			}
			return mcp.TextResult(client + ":" + string(args)), nil
		},
		OnClients: func(n int) { h.mu.Lock(); h.n = append(h.n, n); h.mu.Unlock() },
		OnClientGone: func(c string) {
			h.mu.Lock()
			h.gone = append(h.gone, c)
			h.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.s = s
	t.Cleanup(func() { s.Close() })
	return h
}

func (h *harness) dial(t *testing.T, header http.Header) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d", h.s.Port()), &websocket.DialOptions{Subprotocols: []string{Subprotocol}, HTTPHeader: header})
}

func (h *harness) connect(t *testing.T) *websocket.Conn {
	t.Helper()
	c, _, err := h.dial(t, http.Header{AuthHeader: {h.s.Token()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func send(t *testing.T, c *websocket.Conn, msg string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
}

func recv(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestLockFile(t *testing.T) {
	h := start(t)
	path := LockPath(h.dir, h.s.Port())
	if h.s.LockFile() != path {
		t.Fatalf("lock = %s, want %s", h.s.LockFile(), path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var l Lock
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	if l.PID != os.Getpid() || l.IDEName != "Goi" || l.Transport != "ws" || len(l.AuthToken) != 32 || len(l.WorkspaceFolders) != 1 || l.WorkspaceFolders[0] != "/p/root" {
		t.Errorf("lock = %+v", l)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("lock mode %v", st.Mode().Perm())
		}
		if st, _ := os.Stat(h.dir); st.Mode().Perm() != 0o700 && st.Mode().Perm() != 0o755 {
			t.Errorf("dir mode %v", st.Mode().Perm())
		}
	}
	entries, _ := os.ReadDir(h.dir)
	if len(entries) != 1 {
		t.Errorf("stray files: %v", entries)
	}
	h.s.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("lock file left after Close")
	}
}

func TestDefaultLockDir(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/cfg")
	if d := DefaultLockDir(); d != "/cfg/ide" && d != `\cfg\ide` {
		t.Errorf("dir = %s", d)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if d := DefaultLockDir(); !strings.HasSuffix(d, ".claude"+string(os.PathSeparator)+"ide") {
		t.Errorf("dir = %s", d)
	}
}

func TestRefusesBadAuthAndOrigin(t *testing.T) {
	h := start(t)
	if _, resp, err := h.dial(t, nil); err == nil || resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("no token: %v %v", resp, err)
	}
	if _, resp, err := h.dial(t, http.Header{AuthHeader: {"wrong"}}); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("bad token: %v", err)
	}
	if _, resp, err := h.dial(t, http.Header{AuthHeader: {h.s.Token()}, "Origin": {"https://evil.example"}}); err == nil || resp.StatusCode != http.StatusForbidden {
		t.Errorf("bad origin: %v", err)
	}
}

func TestMCPOverWebSocket(t *testing.T) {
	h := start(t)
	c := h.connect(t)
	if c.Subprotocol() != Subprotocol {
		t.Errorf("subprotocol = %q", c.Subprotocol())
	}
	send(t, c, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","clientInfo":{"name":"claude-code"}}}`)
	init := recv(t, c)
	if init["result"].(map[string]any)["serverInfo"].(map[string]any)["name"] != "Goi" {
		t.Errorf("initialize = %v", init)
	}
	send(t, c, `{"jsonrpc":"2.0","method":"ide_connected","params":{"pid":1}}`)
	send(t, c, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if tools := recv(t, c)["result"].(map[string]any)["tools"].([]any); len(tools) != 2 {
		t.Errorf("tools = %v", tools)
	}

	// A blocked call doesn't hold up the next one.
	send(t, c, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"block","arguments":{}}}`)
	send(t, c, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo","arguments":{"x":1}}}`)
	r := recv(t, c)
	if r["id"].(float64) != 4 || !strings.Contains(fmt.Sprint(r["result"]), `c1:{"x":1}`) {
		t.Fatalf("echo = %v", r)
	}
	// Notifications reach the client.
	if n := h.s.Notify("selection_changed", map[string]any{"text": "hi"}); n != 1 {
		t.Errorf("notified %d", n)
	}
	if r := recv(t, c); r["method"] != "selection_changed" {
		t.Errorf("notification = %v", r)
	}
	close(h.release)
	if r := recv(t, c); r["id"].(float64) != 3 || !strings.Contains(fmt.Sprint(r["result"]), "released") {
		t.Errorf("block = %v", r)
	}
	if h.s.Clients() != 1 {
		t.Errorf("clients = %d", h.s.Clients())
	}
}

func TestDisconnectCancelsCalls(t *testing.T) {
	h := start(t)
	c := h.connect(t)
	send(t, c, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"block","arguments":{}}}`)
	time.Sleep(50 * time.Millisecond)
	c.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(5 * time.Second)
	for {
		h.mu.Lock()
		gone, n := append([]string(nil), h.gone...), append([]int(nil), h.n...)
		h.mu.Unlock()
		if len(gone) == 1 && gone[0] == "c1" && len(n) == 2 && n[0] == 1 && n[1] == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("gone = %v counts = %v", gone, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if h.s.Clients() != 0 {
		t.Error("client still counted")
	}
}

func TestCloseDisconnectsClients(t *testing.T) {
	h := start(t)
	c := h.connect(t)
	for h.s.Clients() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	h.s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Errorf("read after close: %v", err)
	}
}
