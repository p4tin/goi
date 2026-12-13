package geminiide

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/p4tin/goi/internal/mcp"
)

type recorder struct {
	mu    sync.Mutex
	calls []string
	gone  []string
	n     []int
}

func (r *recorder) add(f func()) { r.mu.Lock(); f(); r.mu.Unlock() }
func (r *recorder) snapshot() (calls, gone []string, n []int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...), append([]string(nil), r.gone...), append([]int(nil), r.n...)
}

func start(t *testing.T) (*Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	s, err := Start(Options{
		Name: "goi", DisplayName: "Goi", Version: "test", Folders: []string{"/p/one", "/p/two"}, Dir: filepath.Join(t.TempDir(), "gemini", "ide"), PID: 4242,
		Tools: []mcp.Tool{{Name: "openDiff", Description: "d", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Call: func(ctx context.Context, session, name string, args json.RawMessage) (mcp.ToolResult, error) {
			rec.add(func() { rec.calls = append(rec.calls, session+" "+name+" "+string(args)) })
			return mcp.ToolResult{Content: []mcp.Content{}}, nil
		},
		OnSessions:    func(n int) { rec.add(func() { rec.n = append(rec.n, n) }) },
		OnSessionGone: func(id string) { rec.add(func() { rec.gone = append(rec.gone, id) }) },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, rec
}

func (s *Server) url() string { return fmt.Sprintf("http://127.0.0.1:%d/mcp", s.port) }

func do(t *testing.T, s *Server, method, session, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, s.url(), strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+s.Token())
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set(SessionHeader, session)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func initialize(t *testing.T, s *Server) string {
	t.Helper()
	resp := do(t, s, "POST", "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil)
	defer resp.Body.Close()
	id := resp.Header.Get(SessionHeader)
	if resp.StatusCode != 200 || id == "" {
		t.Fatalf("initialize: %d session %q", resp.StatusCode, id)
	}
	resp2 := do(t, s, "POST", id, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusAccepted {
		t.Fatalf("initialized: %d", resp2.StatusCode)
	}
	return id
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiscoveryFile(t *testing.T) {
	s, _ := start(t)
	if filepath.Base(s.File()) != fmt.Sprintf("gemini-ide-server-4242-%d.json", s.Port()) {
		t.Fatalf("file %s", s.File())
	}
	b, err := os.ReadFile(s.File())
	if err != nil {
		t.Fatal(err)
	}
	var d Discovery
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	want := "/p/one" + string(os.PathListSeparator) + "/p/two"
	if d.Port != s.Port() || d.AuthToken != s.Token() || d.WorkspacePath != want || d.IDEInfo != (IDEInfo{"goi", "Goi"}) {
		t.Fatalf("discovery %+v", d)
	}
	if len(d.AuthToken) != 32 {
		t.Fatalf("token %q", d.AuthToken)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(s.File())
		if st.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v", st.Mode())
		}
		dst, _ := os.Stat(filepath.Dir(s.File()))
		if dst.Mode().Perm() != 0o700 {
			t.Fatalf("dir mode %v", dst.Mode())
		}
	}
	s.Close()
	if _, err := os.Stat(s.File()); !os.IsNotExist(err) {
		t.Fatalf("discovery file left behind: %v", err)
	}
}

func TestDefaultDir(t *testing.T) {
	if got := DefaultDir(); got != filepath.Join(os.TempDir(), "gemini", "ide") {
		t.Fatal(got)
	}
}

func TestRefusesBadAuthAndOrigin(t *testing.T) {
	s, _ := start(t)
	resp := do(t, s, "POST", "", `{}`, map[string]string{"Authorization": "Bearer nope"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", resp.StatusCode)
	}
	resp = do(t, s, "POST", "", `{}`, map[string]string{"Origin": "https://evil.example"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin: %d", resp.StatusCode)
	}
	resp = do(t, s, "POST", "nope", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown session: %d", resp.StatusCode)
	}
}

func TestToolCallsCarryTheSession(t *testing.T) {
	s, rec := start(t)
	id := initialize(t, s)
	if s.Sessions() != 1 {
		t.Fatalf("sessions %d", s.Sessions())
	}
	resp := do(t, s, "POST", id, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"openDiff","arguments":{"filePath":"/p/one/a.go"}}}`, nil)
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"content":[]`) {
		t.Fatalf("result %s", b)
	}
	calls, _, n := rec.snapshot()
	if len(calls) != 1 || calls[0] != id+` openDiff {"filePath":"/p/one/a.go"}` {
		t.Fatalf("calls %v", calls)
	}
	if len(n) != 1 || n[0] != 1 {
		t.Fatalf("OnSessions %v", n)
	}
}

// stream opens a session's SSE stream and returns its data lines.
func stream(t *testing.T, s *Server, id string) (lines <-chan string, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", s.url(), nil)
	req.Header.Set("Authorization", "Bearer "+s.Token())
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set(SessionHeader, id)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	ch := make(chan string, 16)
	go func() {
		defer close(ch)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				ch <- d
			}
		}
	}()
	return ch, func() { cancel(); resp.Body.Close() }
}

func next(t *testing.T, ch <-chan string) string {
	t.Helper()
	select {
	case l := <-ch:
		return l
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
	return ""
}

func TestNotificationsOnTheStream(t *testing.T) {
	s, _ := start(t)
	a, b := initialize(t, s), initialize(t, s)
	la, stopA := stream(t, s, a)
	defer stopA()
	lb, stopB := stream(t, s, b)
	defer stopB()
	waitFor(t, "streams", func() bool { return s.Notify("ide/contextUpdate", map[string]any{"x": 1}) == 2 })
	for _, ch := range []<-chan string{la, lb} {
		if got := next(t, ch); got != `{"jsonrpc":"2.0","method":"ide/contextUpdate","params":{"x":1}}` {
			t.Fatalf("got %s", got)
		}
	}
	if !s.NotifySession(b, "ide/diffAccepted", map[string]string{"filePath": "/p/one/a.go", "content": "x"}) {
		t.Fatal("NotifySession failed")
	}
	if got := next(t, lb); !strings.Contains(got, "ide/diffAccepted") {
		t.Fatalf("got %s", got)
	}
	select {
	case got := <-la:
		t.Fatalf("other session got %s", got)
	case <-time.After(50 * time.Millisecond):
	}
	if s.NotifySession("nope", "x", nil) {
		t.Fatal("unknown session accepted")
	}
}

func TestQueuedUntilTheStreamOpens(t *testing.T) {
	s, _ := start(t)
	id := initialize(t, s)
	if s.Notify("ide/contextUpdate", nil) != 0 {
		t.Fatal("context queued without a stream")
	}
	if !s.NotifySession(id, "ide/diffRejected", map[string]string{"filePath": "/p/one/a.go"}) {
		t.Fatal("NotifySession failed")
	}
	ch, stop := stream(t, s, id)
	defer stop()
	if got := next(t, ch); !strings.Contains(got, "ide/diffRejected") {
		t.Fatalf("got %s", got)
	}
}

func TestDeleteEndsTheSession(t *testing.T) {
	s, rec := start(t)
	id := initialize(t, s)
	resp := do(t, s, "DELETE", id, "", nil)
	resp.Body.Close()
	if resp.StatusCode != 200 || s.Sessions() != 0 {
		t.Fatalf("delete: %d, %d sessions", resp.StatusCode, s.Sessions())
	}
	_, gone, n := rec.snapshot()
	if len(gone) != 1 || gone[0] != id || n[len(n)-1] != 0 {
		t.Fatalf("gone %v n %v", gone, n)
	}
}

func TestStreamLossEndsTheSessionAfterGrace(t *testing.T) {
	old := graceGone
	graceGone = 100 * time.Millisecond
	defer func() { graceGone = old }()
	s, rec := start(t)
	id := initialize(t, s)
	_, stop := stream(t, s, id)
	time.Sleep(2 * graceGone) // a live stream keeps it
	if s.Sessions() != 1 {
		t.Fatal("session ended while streaming")
	}
	stop()
	waitFor(t, "session gone", func() bool { _, gone, _ := rec.snapshot(); return len(gone) == 1 })
	if s.Sessions() != 0 {
		t.Fatalf("sessions %d", s.Sessions())
	}
}

func TestCloseEndsStreams(t *testing.T) {
	s, _ := start(t)
	id := initialize(t, s)
	ch, stop := stream(t, s, id)
	defer stop()
	done := make(chan struct{})
	go func() {
		for range ch {
		}
		close(done)
	}()
	start := time.Now()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream still open after Close")
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("Close took %v", d)
	}
}
