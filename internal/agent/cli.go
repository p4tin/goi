package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// CLI is an agent's own interactive command-line program, run in a terminal
// tab (the "AI Agent" terminals). It is typed into the user's shell, so it
// resolves on their PATH like any command they would type.
type CLI struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Command string `json:"command"`
	// Custom marks agents from the ai.terminalAgents setting.
	Custom bool `json:"custom"`
}

// Placeholders in a terminal agent's command line.
const (
	PlaceholderMCPConfig = "{mcpConfig}"
	PlaceholderMCPURL    = "{mcpUrl}"
)

// builtinCLIs are the agent CLIs Goi knows how to connect.
func builtinCLIs() []CLI {
	return []CLI{
		{ID: "claude", Name: "Claude Code", Command: "claude"},
		{ID: "gemini", Name: "Gemini CLI", Command: "gemini"},
		{ID: "codex", Name: "Codex", Command: "codex"},
	}
}

// CLIs returns the agent CLIs Goi can open in a terminal: the built-in ones,
// then the custom ones (ai.terminalAgents: id = command line) by id. A custom
// entry with a built-in id replaces that CLI's command.
func CLIs(custom map[string]string) []CLI {
	out := builtinCLIs()
	var ids []string
	for id, cmd := range custom {
		id = strings.TrimSpace(id)
		if id == "" || strings.TrimSpace(cmd) == "" {
			continue
		}
		if i := slices.IndexFunc(out, func(c CLI) bool { return c.ID == id }); i >= 0 {
			out[i].Command = strings.TrimSpace(cmd)
			continue
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		out = append(out, CLI{ID: id, Name: id, Command: strings.TrimSpace(custom[id]), Custom: true})
	}
	return out
}

// LookupCLI returns the CLI with id (custom as for CLIs).
func LookupCLI(id string, custom map[string]string) (CLI, bool) {
	for _, c := range CLIs(custom) {
		if c.ID == id {
			return c, true
		}
	}
	return CLI{}, false
}

// IDEServer is the MCP server that gives a terminal agent the IDE's tools.
type IDEServer struct {
	// Name is the server's name in the agent's config ("goi").
	Name string
	// URL is the Streamable HTTP endpoint.
	URL string
	// Token is the bearer token.
	Token string
	// TokenEnv is the environment variable that carries Token
	// ("GOI_MCP_TOKEN"). Its prefix also names <P>_MCP_URL and
	// <P>_MCP_CONFIG.
	TokenEnv string
}

func (s *IDEServer) envName(suffix string) string {
	return strings.TrimSuffix(s.TokenEnv, "_TOKEN") + "_" + suffix
}

// CLILaunch is how to start a CLI agent connected to the IDE.
type CLILaunch struct {
	// Command is typed into the terminal's shell.
	Command string
	// Env is added to the terminal's environment (KEY=value).
	Env []string
}

// GeminiSystemSettingsEnv names the file Gemini CLI reads system settings
// from; Goi points it at a copy of the system settings plus its MCP server.
const GeminiSystemSettingsEnv = "GEMINI_CLI_SYSTEM_SETTINGS_PATH"

// PrepareCLI returns how to start cli connected to srv. Config files that
// hold the token are written to dir (mode 0600) with names derived from key,
// so each window and agent reuses one file. env is the terminal's
// environment (for an existing Gemini system settings override).
//
// Every agent gets a standard MCP config file ({"mcpServers": …}) and
// <P>_MCP_URL, <P>_MCP_TOKEN and <P>_MCP_CONFIG in its environment; custom
// command lines get {mcpConfig} and {mcpUrl} replaced. Gemini's settings also
// turn on its IDE mode. A nil srv starts the CLI without the IDE's tools.
func PrepareCLI(cli CLI, srv *IDEServer, dir, key string, env []string) (CLILaunch, error) {
	if strings.TrimSpace(cli.Command) == "" {
		return CLILaunch{}, fmt.Errorf("agent %s: no command line", cli.ID)
	}
	if srv == nil {
		return CLILaunch{Command: expand(cli.Command, "", "")}, nil
	}
	cfg, err := writeSecret(dir, key+"-"+safeName(cli.ID)+"-mcp.json", map[string]any{"mcpServers": map[string]any{srv.Name: map[string]any{
		"type": "http", "url": srv.URL, "headers": map[string]string{"Authorization": "Bearer " + srv.Token},
	}}})
	if err != nil {
		return CLILaunch{}, err
	}
	l := CLILaunch{
		Command: expand(cli.Command, quoteArg(cfg), srv.URL),
		Env:     []string{srv.envName("URL") + "=" + srv.URL, srv.TokenEnv + "=" + srv.Token, srv.envName("CONFIG") + "=" + cfg},
	}
	if cli.Custom {
		return l, nil
	}
	switch cli.ID {
	case "claude":
		l.Command += " --mcp-config " + quoteArg(cfg)
	case "gemini":
		settings := map[string]any{}
		if b, err := os.ReadFile(geminiSystemSettings(env)); err == nil {
			_ = json.Unmarshal(stripJSONComments(b), &settings)
		}
		servers, _ := settings["mcpServers"].(map[string]any)
		if servers == nil {
			servers = map[string]any{}
		}
		servers[srv.Name] = map[string]any{"httpUrl": srv.URL, "headers": map[string]string{"Authorization": "Bearer " + srv.Token}}
		settings["mcpServers"] = servers
		// IDE mode: connect to the window's Gemini endpoint (diffs, context).
		ide, _ := settings["ide"].(map[string]any)
		if ide == nil {
			ide = map[string]any{}
		}
		ide["enabled"] = true
		settings["ide"] = ide
		path, err := writeSecret(dir, key+"-gemini-settings.json", settings)
		if err != nil {
			return CLILaunch{}, err
		}
		l.Env = append(l.Env, GeminiSystemSettingsEnv+"="+path)
	case "codex":
		// -c values that don't parse as TOML are taken as plain strings, so
		// neither needs quoting in any shell.
		pfx := "mcp_servers." + srv.Name + "."
		l.Command += fmt.Sprintf(" -c %surl=%s -c %sbearer_token_env_var=%s", pfx, srv.URL, pfx, srv.TokenEnv)
	default:
		return CLILaunch{}, fmt.Errorf("unknown agent CLI %q", cli.ID)
	}
	return l, nil
}

// expand replaces the placeholders in a command line.
func expand(cmd, cfg, url string) string {
	return strings.NewReplacer(PlaceholderMCPConfig, cfg, PlaceholderMCPURL, url).Replace(cmd)
}

// safeName keeps an id usable in a file name.
func safeName(id string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, id)
}

func writeSecret(dir, name string, v any) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	// WriteFile keeps an existing file's mode; make sure it's private.
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	_ = os.Chmod(path, 0o600)
	return path, nil
}

// geminiSystemSettings is the system settings file Gemini CLI would read.
func geminiSystemSettings(env []string) string {
	for _, kv := range slices.Backward(env) {
		if v, ok := strings.CutPrefix(kv, GeminiSystemSettingsEnv+"="); ok && v != "" {
			return v
		}
	}
	switch runtime.GOOS {
	case "darwin":
		return "/Library/Application Support/GeminiCli/settings.json"
	case "windows":
		return `C:\ProgramData\gemini-cli\settings.json`
	}
	return "/etc/gemini-cli/settings.json"
}

// stripJSONComments removes // and /* */ comments outside strings (Gemini's
// settings files may have them).
func stripJSONComments(b []byte) []byte {
	out := make([]byte, 0, len(b))
	inStr, esc := false, false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case inStr:
			out = append(out, c)
			if esc {
				esc = false
			} else if c == '\\' {
				esc = true
			} else if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
			out = append(out, c)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			if i < len(b) {
				out = append(out, '\n')
			}
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			i += 2
			for i+1 < len(b) && (b[i] != '*' || b[i+1] != '/') {
				i++
			}
			i++
		default:
			out = append(out, c)
		}
	}
	return out
}

// quoteArg quotes a path for the user's shell. Double quotes work in POSIX
// shells, PowerShell and cmd for paths without ", $, ` or %.
func quoteArg(s string) string {
	if !strings.ContainsAny(s, " \t'\"$`%&;|<>()*?[]{}#~!") {
		return s
	}
	if runtime.GOOS != "windows" && strings.ContainsAny(s, "\"$`\\") {
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return `"` + s + `"`
}
