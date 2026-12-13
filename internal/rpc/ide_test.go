package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/p4tin/goi/internal/claudeide"
	"github.com/p4tin/goi/internal/events"
	"github.com/p4tin/goi/internal/settings"
)

// claudeClient connects to the window's Claude Code endpoint the way Claude
// Code does: from the lock file.
func claudeClient(t *testing.T, h *agentHarness) *websocket.Conn {
	t.Helper()
	sess, err := h.w.current()
	if err != nil || sess.ide == nil {
		t.Fatalf("no ide host: %v", err)
	}
	b, err := os.ReadFile(claudeide.LockPath(ideLockDir(), sess.ide.port()))
	if err != nil {
		t.Fatal(err)
	}
	var l claudeide.Lock
	json.Unmarshal(b, &l)
	if len(l.WorkspaceFolders) != 1 || l.WorkspaceFolders[0] != sess.root || l.IDEName != "Goi" {
		t.Errorf("lock = %+v", l)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, fmt.Sprintf("ws://127.0.0.1:%d", sess.ide.port()), &websocket.DialOptions{
		Subprotocols: []string{claudeide.Subprotocol},
		HTTPHeader:   http.Header{claudeide.AuthHeader: {l.AuthToken}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

func wsCall(t *testing.T, c *websocket.Conn, id int, name string, args any) map[string]any {
	t.Helper()
	a, _ := json.Marshal(args)
	msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, name, a)
	if err := c.Write(context.Background(), websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	return wsRead(t, c)
}

func wsRead(t *testing.T, c *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	json.Unmarshal(b, &v)
	return v
}

func TestClaudeIDEToolsReachTheFrontend(t *testing.T) {
	h := agentSetup(t)
	h.setRespond(func(ev AgentRequestEvent) (any, error) {
		if ev.Kind != "ide" {
			return nil, nil
		}
		p := ev.Params.(map[string]any)
		return map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("%s for %s", p["name"], ev.Session)}}}, nil
	})
	c := claudeClient(t, h)

	r := wsCall(t, c, 1, "getOpenEditors", map[string]any{})
	if !strings.Contains(fmt.Sprint(r["result"]), "getOpenEditors for c1") {
		t.Errorf("getOpenEditors = %v", r)
	}
	inside := filepath.Join(h.root, "main.go")
	r = wsCall(t, c, 2, "openFile", map[string]any{"filePath": inside})
	if !strings.Contains(fmt.Sprint(r["result"]), "openFile for c1") {
		t.Errorf("openFile = %v", r)
	}
	// Paths outside the project never reach the editor.
	before := len(h.seen("ide"))
	r = wsCall(t, c, 3, "openDiff", map[string]any{"old_file_path": "/etc/hosts", "new_file_path": "/etc/hosts", "new_file_contents": "x", "tab_name": "t"})
	res := r["result"].(map[string]any)
	if res["isError"] != true || !strings.Contains(fmt.Sprint(res), "outside the project") {
		t.Errorf("outside openDiff = %v", r)
	}
	if len(h.seen("ide")) != before {
		t.Error("outside path forwarded")
	}

	st, err := h.a.ideSvc.Status(h.ctx())
	if err != nil || !st.Enabled || st.Clients != 1 || st.Port == 0 {
		t.Errorf("status = %+v %v", st, err)
	}
	var sawState bool
	for _, e := range h.rec.Events(events.TopicIDEState) {
		if e.Payload.(IDEStateEvent).Clients == 1 {
			sawState = true
		}
	}
	if !sawState {
		t.Error("no ide.state with one client")
	}

	// Selection and @-mentions reach Claude.
	if err := h.a.ideSvc.Selection(h.ctx(), IDESelection{FilePath: inside, Text: "pack", StartLine: 0, StartChar: 0, EndLine: 0, EndChar: 4}); err != nil {
		t.Fatal(err)
	}
	n := wsRead(t, c)
	p := n["params"].(map[string]any)
	if n["method"] != "selection_changed" || p["text"] != "pack" || !strings.HasPrefix(p["fileUrl"].(string), "file:///") || p["selection"].(map[string]any)["isEmpty"] != false {
		t.Errorf("selection = %v", n)
	}
	if ok, err := h.a.ideSvc.AtMention(h.ctx(), inside, 2, 4); !ok || err != nil {
		t.Errorf("mention = %v %v", ok, err)
	}
	n = wsRead(t, c)
	if p := n["params"].(map[string]any); n["method"] != "at_mentioned" || p["filePath"] != inside || p["lineStart"] != 2.0 || p["lineEnd"] != 4.0 {
		t.Errorf("mention = %v", n)
	}
	if _, err := h.a.ideSvc.AtMention(h.ctx(), "/etc/hosts", -1, -1); err == nil {
		t.Error("outside mention accepted")
	}

	// A dropped connection is reported so the frontend closes its diffs.
	c.Close(websocket.StatusNormalClosure, "")
	deadline := time.Now().Add(5 * time.Second)
	for len(h.rec.Events(events.TopicIDEClientGone)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no ide.clientGone")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ok, _ := h.a.ideSvc.AtMention(h.ctx(), inside, -1, -1); ok {
		t.Error("mention sent with no client")
	}
}

func TestClaudeIDELifecycle(t *testing.T) {
	h := agentSetup(t)
	sess, _ := h.w.current()
	lock := claudeide.LockPath(ideLockDir(), sess.ide.port())
	if _, err := os.Stat(lock); err != nil {
		t.Fatal(err)
	}
	env := strings.Join(sess.ide.env(), " ")
	if !strings.Contains(env, fmt.Sprintf("CLAUDE_CODE_SSE_PORT=%d", sess.ide.port())) {
		t.Errorf("env = %s", env)
	}
	if err := h.w.closeProject(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lock); !os.IsNotExist(err) {
		t.Error("lock file left after closing the project")
	}

	h.w.settings.Set(settings.LayerUser, "ai.claudeIde", false)
	if err := h.w.openProject(h.root); err != nil {
		t.Fatal(err)
	}
	if st, err := h.a.ideSvc.Status(h.ctx()); err != nil || st.Enabled {
		t.Errorf("disabled status = %+v %v", st, err)
	}
}

// The IDE tools the backend lists are the ones claudeIde.ts implements.
func TestIDEToolNamesMatchFrontend(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "agent", "claudeIde.ts"))
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(src), "export const IDE_TOOL_NAMES = [")
	end := strings.Index(string(src[start:]), "] as const")
	if start < 0 || end < 0 {
		t.Fatal("IDE_TOOL_NAMES not found in claudeIde.ts")
	}
	var front []string
	for _, f := range strings.Split(string(src[start:start+end]), "\n")[1:] {
		if f = strings.Trim(strings.TrimSpace(f), "',"); f != "" {
			front = append(front, f)
		}
	}
	var back []string
	for _, tool := range ideTools() {
		back = append(back, tool.Name)
	}
	if strings.Join(front, ",") != strings.Join(back, ",") {
		t.Errorf("frontend %v, backend %v", front, back)
	}
}
