package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func testServer() *IDEServer {
	return &IDEServer{Name: "goi", URL: "http://127.0.0.1:4242/mcp/1/term-x", Token: "tok123", TokenEnv: "GOI_MCP_TOKEN"}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, want 0600", path, st.Mode().Perm())
		}
	}
	return v
}

func TestPrepareCLIWithoutIDE(t *testing.T) {
	for _, c := range CLIs(nil) {
		l, err := PrepareCLI(c, nil, t.TempDir(), "w1", nil)
		if err != nil || l.Command != c.Command || len(l.Env) != 0 {
			t.Errorf("%s: %+v %v", c.ID, l, err)
		}
	}
}

func TestPrepareCLIClaude(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with space")
	cli, _ := LookupCLI("claude", nil)
	l, err := PrepareCLI(cli, testServer(), dir, "w1", nil)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "w1-claude-mcp.json")
	if l.Command != "claude --mcp-config "+quoteArg(path) || !strings.Contains(l.Command, `"`) && !strings.Contains(l.Command, `'`) {
		t.Errorf("command = %q", l.Command)
	}
	srv := readJSON(t, path)["mcpServers"].(map[string]any)["goi"].(map[string]any)
	if srv["type"] != "http" || srv["url"] != testServer().URL || srv["headers"].(map[string]any)["Authorization"] != "Bearer tok123" {
		t.Errorf("server = %v", srv)
	}
}

func TestPrepareCLIGeminiKeepsSystemSettings(t *testing.T) {
	dir := t.TempDir()
	sys := filepath.Join(dir, "system.json")
	os.WriteFile(sys, []byte(`{
  // admin settings
  "telemetry": {"enabled": false}, /* note */
  "url": "http://x//y",
  "mcpServers": {"corp": {"command": "corp-mcp"}}
}`), 0o644)
	cli, _ := LookupCLI("gemini", nil)
	l, err := PrepareCLI(cli, testServer(), filepath.Join(dir, "out"), "w2", []string{GeminiSystemSettingsEnv + "=" + sys})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "out", "w2-gemini-settings.json")
	if l.Command != "gemini" || l.Env[len(l.Env)-1] != GeminiSystemSettingsEnv+"="+path {
		t.Fatalf("launch = %+v", l)
	}
	v := readJSON(t, path)
	servers := v["mcpServers"].(map[string]any)
	if servers["corp"] == nil || servers["goi"].(map[string]any)["httpUrl"] != testServer().URL {
		t.Errorf("servers = %v", servers)
	}
	if v["telemetry"] == nil || v["url"] != "http://x//y" {
		t.Errorf("system settings lost: %v", v)
	}
	if ide, _ := v["ide"].(map[string]any); ide["enabled"] != true {
		t.Errorf("ide mode not enabled: %v", v["ide"])
	}
}

func TestPrepareCLICodex(t *testing.T) {
	cli, _ := LookupCLI("codex", nil)
	l, err := PrepareCLI(cli, testServer(), t.TempDir(), "w3", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "codex -c mcp_servers.goi.url=http://127.0.0.1:4242/mcp/1/term-x -c mcp_servers.goi.bearer_token_env_var=GOI_MCP_TOKEN"
	if l.Command != want || !slices.Contains(l.Env, "GOI_MCP_TOKEN=tok123") {
		t.Errorf("launch = %+v", l)
	}
	if strings.Contains(l.Command, "tok123") {
		t.Error("token on the command line")
	}
}

func TestPrepareCLIUnknown(t *testing.T) {
	if _, ok := LookupCLI("nope", nil); ok {
		t.Error("unknown CLI found")
	}
	if _, err := PrepareCLI(CLI{ID: "nope", Command: "nope"}, testServer(), t.TempDir(), "w", nil); err == nil {
		t.Error("unknown CLI prepared")
	}
	if _, err := PrepareCLI(CLI{ID: "x", Command: "  ", Custom: true}, testServer(), t.TempDir(), "w", nil); err == nil {
		t.Error("empty command line prepared")
	}
}

func TestEveryAgentGetsTheMCPEnv(t *testing.T) {
	dir := t.TempDir()
	for _, c := range CLIs(nil) {
		l, err := PrepareCLI(c, testServer(), dir, "w9", nil)
		if err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(dir, "w9-"+c.ID+"-mcp.json")
		for _, want := range []string{"GOI_MCP_URL=" + testServer().URL, "GOI_MCP_TOKEN=tok123", "GOI_MCP_CONFIG=" + cfg} {
			if !slices.Contains(l.Env, want) {
				t.Errorf("%s: env %v lacks %s", c.ID, l.Env, want)
			}
		}
		readJSON(t, cfg)
	}
}

func TestCustomCLIs(t *testing.T) {
	custom := map[string]string{"pi": "pi", "copilot": "copilot --additional-mcp-config @{mcpConfig}", "codex": "codex --profile work", "empty": " "}
	got := CLIs(custom)
	var ids []string
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	if strings.Join(ids, ",") != "claude,gemini,codex,copilot,pi" {
		t.Fatalf("ids %v", ids)
	}
	if got[2].Command != "codex --profile work" || got[2].Custom {
		t.Errorf("codex override %+v", got[2])
	}
	cp, ok := LookupCLI("copilot", custom)
	if !ok || !cp.Custom || cp.Name != "copilot" {
		t.Fatalf("copilot %+v", cp)
	}
	dir := filepath.Join(t.TempDir(), "a dir")
	l, err := PrepareCLI(cp, testServer(), dir, "w1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := "copilot --additional-mcp-config @" + quoteArg(filepath.Join(dir, "w1-copilot-mcp.json")); l.Command != want {
		t.Errorf("command %q, want %q", l.Command, want)
	}
	url, _ := LookupCLI("u", map[string]string{"u": "agent --mcp {mcpUrl}"})
	if l, _ := PrepareCLI(url, testServer(), dir, "w1", nil); l.Command != "agent --mcp "+testServer().URL {
		t.Errorf("url command %q", l.Command)
	}
	// Without the MCP server the placeholders go away.
	if l, _ := PrepareCLI(cp, nil, dir, "w1", nil); l.Command != "copilot --additional-mcp-config @" || len(l.Env) != 0 {
		t.Errorf("no server: %+v", l)
	}
	// Codex override keeps its MCP flags.
	if l, _ := PrepareCLI(got[2], testServer(), dir, "w1", nil); !strings.HasPrefix(l.Command, "codex --profile work -c mcp_servers.goi.url=") {
		t.Errorf("codex override command %q", l.Command)
	}
}

func TestQuoteArg(t *testing.T) {
	if quoteArg("/plain/path.json") != "/plain/path.json" {
		t.Error("plain path quoted")
	}
	if got := quoteArg("/Library/Application Support/x.json"); got != `"/Library/Application Support/x.json"` {
		t.Errorf("spaced path = %s", got)
	}
}
