# Gemini CLI and Codex IDE integration — Design

## Overview

| Piece | Where | What |
|---|---|---|
| Gemini endpoint | `internal/geminiide` (new, protocol only) | Discovery file, and a stateful MCP Streamable HTTP server: sessions, an SSE stream per session for notifications, `DELETE`. Tool dispatch reuses `mcp.Server.Handle`. |
| Window host | `internal/rpc/geminiide.go` (new) | `geminiHost` per project session, gated on `ai.geminiIde`. Terminal env. Path checks. Forwards `openDiff`/`closeDiff` to the frontend as `agent.request` kind `gemini`. |
| Service | `IDEService` (extended) | `Status` adds Gemini. `GeminiContext(ctx)` sends `ide/contextUpdate`. `GeminiDiff(session, path, outcome, content)` sends `ide/diffAccepted`/`ide/diffRejected`. |
| Events | `ide.state` / `ide.clientGone` gain `agent` (`claude` \| `gemini`) | One pair of topics for both. |
| Terminal agents | `internal/agent/cli.go`, `rpc/terminal.go` | `CLIs(custom)` adds `ai.terminalAgents`. `PrepareCLI` writes the standard MCP config file for every agent and sets `<PROGRAM>_MCP_URL/_TOKEN/_CONFIG`. Gemini settings add `ide.enabled: true`. Custom command lines get their placeholders replaced. |
| Frontend | `agent/geminiIde.ts` (new) | Answers `openDiff`/`closeDiff` with the shared proposal diff. Context tracker (50 ms). |
| Frontend | `agent/claudeIde.ts`, `agent/terminalAgent.ts` | Connected status per agent; custom CLIs from settings; the ✦ menu's "Codex in AI Agent Chat"; the mention command renamed "Send Selection to AI Agent". |
| MCP instructions | `rpc/agenttools.go` | Tell agents to use `get_active_editor` for "this", "the selection" or "here" (R4.3). |

## `internal/geminiide`

```go
type Options struct {
    Name, DisplayName, Version string // ideInfo.name = program, displayName = product
    Folders []string                  // workspacePath, joined with os.PathListSeparator
    Dir     string                    // "" = DefaultDir() = os.TempDir()/gemini/ide
    PID     int                       // file name; 0 = os.Getpid()
    Instructions string
    Tools   []mcp.Tool
    Call    func(ctx context.Context, session, name string, args json.RawMessage) (mcp.ToolResult, error)
    OnSessions    func(n int)
    OnSessionGone func(id string)
    Log *slog.Logger
}
func Start(Options) (*Server, error)
func (s *Server) Port() int; File() string; Token() string; Sessions() int
func (s *Server) Notify(method string, params any) int          // every session
func (s *Server) NotifySession(id, method string, params any) bool
func (s *Server) Close() error
```

- **Listener.** 127.0.0.1:0, one route `/mcp`. It checks Origin with `mcp.LocalOrigin` and the token with `Authorization: Bearer`, in constant time.
- **POST.**
  - The body is one JSON-RPC message. For `initialize`, the server creates a session (`s<n>` plus 16 random hex) and returns it in the `Mcp-Session-Id` header.
  - Other requests must carry a known `Mcp-Session-Id`. An unknown id gets 404, which tells the client to re-initialize.
  - Requests are answered as `application/json` via `mcp.Server.Handle(ctx, sessionID, body)`. Notifications and responses get 202.
- **GET.** With `Accept: text/event-stream` and a known session, the server opens the session's SSE stream: headers, flush, then frames `event: message\ndata: <json>\n\n`. It writes `: ping` every 15 s, and the stream holds until the request ends. A second GET replaces the first.
- **DELETE.** Ends the session. OnSessionGone and OnSessions fire.
- **Liveness.** A session with no open stream for 10 s (`graceGone`) is gone; this covers a killed Gemini. A session that never opened a stream counts once it has initialized. The timer is armed at initialize and whenever a stream ends.
- **Sessions() and connected.** A session counts from `notifications/initialized` (or its first stream) until it is gone.
- **Writes.** Each session has a queue: a buffered channel of 64 that the GET handler drains. If no stream is open, notifications are dropped (Gemini gets the context again on the next change). Diff outcomes are retried on the next stream within the grace period: up to 16 undelivered messages are kept per session.
- **Discovery file.** `gemini-ide-server-<pid>-<port>.json` holds `{port, workspacePath, authToken, ideInfo}`. It's written atomically (temp file, then rename), mode 0600, in a 0700 directory, and removed on Close.
- **Close.** Removes the file, cancels every session (streams end), then `Shutdown` with a 1 s cap.

## rpc

- `geminiide.go`:
  - `var geminiDir = geminiide.DefaultDir` (tests use a temp dir; `TestMain` sets it).
  - `startGemini(w, root)` returns `*geminiHost`, or nil when off or on failure.
  - `env()` returns `GEMINI_CLI_IDE_SERVER_PORT`, `GEMINI_CLI_IDE_PID` and `GEMINI_CLI_IDE_WORKSPACE_PATH`.
  - `call` checks `filePath` is inside the project for `openDiff`/`closeDiff`, then sends `ui.request(ctx, "gemini", session, {name, args}, 30s)`.
  - Tools: `openDiff {filePath, newContent}` and `closeDiff {filePath, suppressNotification?}`.
- `session.go`: a `gemini *geminiHost` field, started after `ide`, closed with it. Terminals append `sess.gemini.env()`.
- `IDEService`:
  - `Status` adds `geminiEnabled` and `geminiClients`.
  - `GeminiContext(ctx, files []GeminiFile)` is ignored when there are no sessions. It caps the list at 10 files and the selected text at 16 KB.
  - `GeminiDiff(ctx, session, filePath, accepted bool, content string)` checks the path is inside the project. It sends `ide/diffAccepted {filePath, content}` or `ide/diffRejected {filePath}`, and returns false when the session is gone.
- Events: `IDEStateEvent{Agent, Clients, Port}`, `IDEClientGoneEvent{Agent, Client}`.
- Settings: `AI.GeminiIDE` (`geminiIde = true`) and `AI.TerminalAgents map[string]string` (`terminalAgents = {}`). The map is made non-nil after loading, like `Agents`.

## Terminal agents (`internal/agent/cli.go`)

- `CLI` gains `Custom bool`. `CLIs(custom map[string]string)` returns the built-ins plus custom ids, sorted; a custom id that matches a built-in overrides its command. `LookupCLI(id, custom)`.
- `IDEServer` is unchanged. `PrepareCLI`:
  - always writes `<key>-<id>-mcp.json` (the standard `mcpServers` file, which Claude's existing `--mcp-config` file already is) and adds `<P>_MCP_URL`, `<P>_MCP_TOKEN` and `<P>_MCP_CONFIG` to Env. `IDEServer` gains `EnvPrefix` (`GOI`).
  - claude: as before, using that file.
  - gemini: as before, plus `"ide": {"enabled": true}` merged over the system settings' `ide`.
  - codex: as before.
  - custom: replace `{mcpConfig}` and `{mcpUrl}` (quoted with `quoteArg`) in the command line. An empty command line is an error.
  - With a nil server: the command, with the placeholders replaced by "".
- `TerminalService.OpenAgent` looks up with `w.settings.Effective().AI.TerminalAgents`.

## Frontend

- `lib/api.ts`:
  - `AgentRequestKind` adds `'gemini'`.
  - `IDEStatus` adds `geminiEnabled` and `geminiClients`. `IDEStateEvent` and `IDEClientGoneEvent` add `agent`.
  - `ideApi.geminiContext(files)` and `ideApi.geminiDiff(session, path, accepted, content)`. A `GeminiFile` type.
- `agent/agentClients.ts` (new, tiny):
  - `agentClients = signal<{claude: number; gemini: number}>`, set from `ideApi.status()` on project change and from `ide.state` events. This replaces `claudeClients`; `claudeIde.ts` keeps exporting a computed `claudeClients` for its tests.
  - Moving the counting here keeps both integrations from each subscribing to the same events.
- `agent/geminiIde.ts`:
  - `GeminiIdeTools(ports)` with `call(session, name, args)` and `sessionGone(session)`.
  - **openDiff.** Opens `diff.show({key: 'gemini:'+path, …, handlers})` and records `{session, path}` by path. Opening the same path again replaces the old diff, sending a reject for it.
  - **Diff outcomes.** Accept sends `geminiDiff(session, path, true, text)`, and Reject or close sends `geminiDiff(session, path, false, '')`. Both happen only if the diff is unsettled.
  - **closeDiff.** Reads the right side's current text through `diff.current(key)` (new in `diffView`: the open proposal's right text), marks the diff settled so no notification is sent, closes it, and answers `{"content": text|null}`.
  - **openDiff's answer.** `{content: []}` once the diff is shown.
  - **Context tracker.** While Gemini is connected, on selection, active-editor, opened or closed changes, with a 50 ms debounce, it builds `openFiles`: open buffers on disk inside the project, timestamps from a last-focused map, and the active file with a 1-based cursor and the selected text. It sends them deduplicated. A new session triggers an immediate send.
- `git/diffView.ts`: `proposalText(key): string | null` (the right side's text of an open proposal).
- `agent/install.ts`: routes `kind 'gemini'` to `geminiIde.call`. `ide.clientGone` goes to Claude or Gemini by `agent`.
- `agent/terminalAgent.ts`:
  - `agentClis()` is the built-ins plus `settings.ai.terminalAgents` (name = id).
  - Per-CLI commands are registered for built-ins at install; custom ones are re-registered when settings change. `commands.register` replaces by id; ids that went away get `when: () => false`.
  - The ✦ picker lists every CLI, then a separator and "Codex in AI Agent Chat (diff review)", which opens the chat with `codex` (callback from `install.ts`: `panel.start('codex')` after showing the panel).
  - Status:
    - "✦ Claude Code connected", "✦ Gemini CLI connected", or "✦ Claude Code + Gemini CLI connected".
    - Body classes `claude-connected` and `gemini-connected`; the CSS dot also covers `data-agent='gemini'`.
- `claudeIde.ts`'s mention command becomes "Send Selection to AI Agent":
  - Claude connected: `at_mentioned` and focus Claude, as before.
  - Otherwise Gemini connected: focus the Gemini terminal and say "Gemini CLI sees your selection".
  - Neither: open the default agent terminal.
  - The tree item becomes "Send to AI Agent", and goes to Claude only (Gemini has no mention).
- Settings schema: `ai.geminiIde` (bool) and `ai.terminalAgents` (map) with the Copilot example. `ai.agents` gets the `pi-acp` example (R7). `ai.defaultAgent` mentions custom terminal agents.

## Testing

- `geminiide` (Go):
  - auth and Origin are refused;
  - initialize gives a session id, and an unknown session gets 404;
  - tools/call reaches Call with the session id;
  - GET SSE receives `Notify`/`NotifySession` frames;
  - DELETE fires OnSessionGone;
  - a stream that closes and isn't reopened leads to gone after the grace period (made short in the test);
  - the discovery file is written 0600 with the right content, and removed on Close.
  - Plus `-race`.
- A real-Gemini test (`GOI_REAL_GEMINI=1`) runs `gemini` in a pty with `ide.enabled` and the env set, and expects a session to initialize and open its stream. No prompt, so no model call. That's what proves the transport.
- `rpc`: a Gemini host lifecycle test (open project → file exists → close → gone), tools forwarded as kind `gemini` with path checks, `GeminiDiff` routes to the session, and terminal env.
- `agent`: `PrepareCLI` for custom placeholders, the env vars, Gemini's `ide.enabled` merge, and custom overrides in `CLIs`.
- vitest:
  - `geminiIde.test.ts`: openDiff/accept/reject/close/closeDiff/replace/sessionGone, and the context builder (1-based cursor, 10 files, 16 KB, only files inside the project).
  - `terminalAgent.test.ts`: custom CLIs and the status text.
  - `diffProposal` for `proposalText`.
