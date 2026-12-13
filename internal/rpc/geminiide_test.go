package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/p4tin/goi/internal/events"
	"github.com/p4tin/goi/internal/geminiide"
	"github.com/p4tin/goi/internal/settings"
)

// geminiClient talks to the window's Gemini endpoint the way Gemini CLI
// does: from the discovery file, over Streamable HTTP with a session.
type geminiClient struct {
	t       *testing.T
	url     string
	token   string
	session string
	events  chan map[string]any
	stop    func()
}

func newGeminiClient(t *testing.T, h *agentHarness) *geminiClient {
	t.Helper()
	sess, err := h.w.current()
	if err != nil || sess.gemini == nil {
		t.Fatalf("no gemini host: %v", err)
	}
	b, err := os.ReadFile(geminiide.FilePath(geminiDir(), os.Getpid(), sess.gemini.port()))
	if err != nil {
		t.Fatal(err)
	}
	var d geminiide.Discovery
	json.Unmarshal(b, &d)
	if d.WorkspacePath != sess.root || d.IDEInfo.DisplayName != "Goi" || d.IDEInfo.Name != "goi" {
		t.Errorf("discovery = %+v", d)
	}
	c := &geminiClient{t: t, url: fmt.Sprintf("http://127.0.0.1:%d/mcp", d.Port), token: d.AuthToken, events: make(chan map[string]any, 16)}
	c.post(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	c.post(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", c.url, nil)
	c.headers(req)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("stream: %v %v", resp, err)
	}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
				var v map[string]any
				json.Unmarshal([]byte(d), &v)
				c.events <- v
			}
		}
	}()
	c.stop = func() { cancel(); resp.Body.Close() }
	t.Cleanup(c.stop)
	return c
}

func (c *geminiClient) headers(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.session != "" {
		req.Header.Set(geminiide.SessionHeader, c.session)
	}
}

func (c *geminiClient) post(body string) map[string]any {
	c.t.Helper()
	req, _ := http.NewRequest("POST", c.url, strings.NewReader(body))
	c.headers(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if id := resp.Header.Get(geminiide.SessionHeader); id != "" {
		c.session = id
	}
	b, _ := io.ReadAll(resp.Body)
	var v map[string]any
	json.Unmarshal(b, &v)
	return v
}

func (c *geminiClient) call(id int, name string, args any) map[string]any {
	a, _ := json.Marshal(args)
	return c.post(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, a))
}

func (c *geminiClient) next() map[string]any {
	c.t.Helper()
	select {
	case v := <-c.events:
		return v
	case <-time.After(5 * time.Second):
		c.t.Fatal("no notification")
	}
	return nil
}

func TestGeminiIDEToolsReachTheFrontend(t *testing.T) {
	h := agentSetup(t)
	h.setRespond(func(ev AgentRequestEvent) (any, error) {
		if ev.Kind != "gemini" {
			return nil, nil
		}
		p := ev.Params.(map[string]any)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("%s for %s", p["name"], ev.Session)}}}, nil
	})
	c := newGeminiClient(t, h)

	inside := filepath.Join(h.root, "main.go")
	r := c.call(1, "openDiff", map[string]any{"filePath": inside, "newContent": "package main\n"})
	if !strings.Contains(fmt.Sprint(r["result"]), "openDiff for "+c.session) {
		t.Errorf("openDiff = %v", r)
	}
	// Paths outside the project never reach the editor.
	before := len(h.seen("gemini"))
	r = c.call(2, "openDiff", map[string]any{"filePath": "/etc/hosts", "newContent": "x"})
	if res := r["result"].(map[string]any); res["isError"] != true || !strings.Contains(fmt.Sprint(res), "outside the project") {
		t.Errorf("outside openDiff = %v", r)
	}
	if len(h.seen("gemini")) != before {
		t.Error("outside path forwarded")
	}

	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := h.a.ideSvc.Status(h.ctx())
		if err == nil && st.GeminiEnabled && st.GeminiClients == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status = %+v %v", st, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	var sawState bool
	for _, e := range h.rec.Events(events.TopicIDEState) {
		if ev := e.Payload.(IDEStateEvent); ev.Agent == "gemini" && ev.Clients == 1 {
			sawState = true
		}
	}
	if !sawState {
		t.Error("no ide.state for gemini")
	}

	// Context: only files inside the project; cursor and selection only on
	// the active one.
	files := []GeminiFile{
		{Path: inside, Timestamp: 2, IsActive: true, Line: 3, Character: 5, SelectedText: "pack"},
		{Path: "/etc/hosts", Timestamp: 1},
		{Path: filepath.Join(h.root, "b.go"), Timestamp: 1, Line: 9, SelectedText: "nope"},
	}
	if err := h.a.ideSvc.GeminiContext(h.ctx(), files); err != nil {
		t.Fatal(err)
	}
	n := c.next()
	open := n["params"].(map[string]any)["workspaceState"].(map[string]any)["openFiles"].([]any)
	if n["method"] != "ide/contextUpdate" || len(open) != 2 {
		t.Fatalf("context = %v", n)
	}
	a, b := open[0].(map[string]any), open[1].(map[string]any)
	if a["path"] != inside || a["isActive"] != true || a["selectedText"] != "pack" || a["cursor"].(map[string]any)["line"] != 3.0 {
		t.Errorf("active = %v", a)
	}
	if b["cursor"] != nil || b["selectedText"] != nil || b["isActive"] != nil {
		t.Errorf("inactive = %v", b)
	}
	if _, ok := n["params"].(map[string]any)["workspaceState"].(map[string]any)["isTrusted"]; ok {
		t.Error("isTrusted sent")
	}

	// Diff outcomes go to the session that proposed the diff.
	if ok, err := h.a.ideSvc.GeminiDiff(h.ctx(), c.session, inside, true, "final\n"); !ok || err != nil {
		t.Fatalf("accept = %v %v", ok, err)
	}
	n = c.next()
	if p := n["params"].(map[string]any); n["method"] != "ide/diffAccepted" || p["filePath"] != inside || p["content"] != "final\n" {
		t.Errorf("accepted = %v", n)
	}
	h.a.ideSvc.GeminiDiff(h.ctx(), c.session, inside, false, "")
	if n = c.next(); n["method"] != "ide/diffRejected" {
		t.Errorf("rejected = %v", n)
	}
	if _, err := h.a.ideSvc.GeminiDiff(h.ctx(), c.session, "/etc/hosts", true, "x"); err == nil {
		t.Error("outside diff outcome accepted")
	}
	if ok, _ := h.a.ideSvc.GeminiDiff(h.ctx(), "gone", inside, true, "x"); ok {
		t.Error("unknown session reached")
	}

	// Ending the session is reported so the frontend closes its diffs.
	req, _ := http.NewRequest("DELETE", c.url, nil)
	c.headers(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	var gone bool
	for _, e := range h.rec.Events(events.TopicIDEClientGone) {
		if ev := e.Payload.(IDEClientGoneEvent); ev.Agent == "gemini" && ev.Client == c.session {
			gone = true
		}
	}
	if !gone {
		t.Error("no ide.clientGone for gemini")
	}
}

func TestGeminiIDELifecycle(t *testing.T) {
	h := agentSetup(t)
	sess, _ := h.w.current()
	file := geminiide.FilePath(geminiDir(), os.Getpid(), sess.gemini.port())
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	env := strings.Join(sess.gemini.env(), " ")
	for _, want := range []string{
		fmt.Sprintf("GEMINI_CLI_IDE_SERVER_PORT=%d", sess.gemini.port()),
		fmt.Sprintf("GEMINI_CLI_IDE_PID=%d", os.Getpid()),
		"GEMINI_CLI_IDE_WORKSPACE_PATH=" + sess.root,
	} {
		if !strings.Contains(env, want) {
			t.Errorf("env %s lacks %s", env, want)
		}
	}
	if strings.Contains(env, sess.gemini.srv.Token()) {
		t.Error("token in the terminal environment")
	}
	if err := h.w.closeProject(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("discovery file left after closing the project")
	}

	h.w.settings.Set(settings.LayerUser, "ai.geminiIde", false)
	if err := h.w.openProject(h.root); err != nil {
		t.Fatal(err)
	}
	if st, err := h.a.ideSvc.Status(h.ctx()); err != nil || st.GeminiEnabled {
		t.Errorf("disabled status = %+v %v", st, err)
	}
}

// The Gemini tools the backend lists are the ones geminiIde.ts implements.
func TestGeminiToolNamesMatchFrontend(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "agent", "geminiIde.ts"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "export const GEMINI_TOOL_NAMES = [")
	if start < 0 {
		t.Fatal("GEMINI_TOOL_NAMES not found in geminiIde.ts")
	}
	end := strings.Index(s[start:], "]")
	var front []string
	for _, f := range strings.Split(s[start+len("export const GEMINI_TOOL_NAMES = ["):start+end], ",") {
		if f = strings.Trim(strings.TrimSpace(f), "'"); f != "" {
			front = append(front, f)
		}
	}
	var back []string
	for _, tool := range geminiTools() {
		back = append(back, tool.Name)
	}
	if strings.Join(front, ",") != strings.Join(back, ",") {
		t.Errorf("frontend %v, backend %v", front, back)
	}
}

func TestGeminiContextCaps(t *testing.T) {
	root := t.TempDir() // a drive-less path like \p is not absolute on Windows
	var files []GeminiFile
	for i := range 12 {
		files = append(files, GeminiFile{Path: filepath.Join(root, fmt.Sprintf("f%d.go", i)), Timestamp: int64(i)})
	}
	big := strings.Repeat("é", geminiMaxSelection) // 2 bytes each
	files[0].IsActive, files[0].SelectedText, files[0].Line = true, big, 1
	got := geminiContext(root, files)["workspaceState"].(map[string]any)["openFiles"].([]map[string]any)
	if len(got) != geminiMaxFiles {
		t.Fatalf("%d files", len(got))
	}
	sel := got[0]["selectedText"].(string)
	if len(sel) > geminiMaxSelection || !strings.HasPrefix(big, sel) || len(sel)%2 != 0 {
		t.Errorf("selection %d bytes", len(sel))
	}
	if c := got[0]["cursor"].(map[string]int); c["character"] != 1 {
		t.Errorf("cursor %v", c)
	}
}
