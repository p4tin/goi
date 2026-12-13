# Claude Code IDE integration — Design

Requirements: `requirements.md`. Protocol details were verified against the Claude Code 2.1.311 binary.

## Overview

```
 claude (terminal)  ──WebSocket "mcp" + X-Claude-Code-Ide-Authorization──►  internal/claudeide.Server   (one per project window)
        ▲                                                                       │ tools/call (client id)
        │ selection_changed / at_mentioned                                      ▼
        └──────────── rpc/ide.go (ideHost) ◄── IDEService.Selection/AtMention ── frontend agent/claudeIde.ts
                               │ w.ui.request("ide", client, {name,args})            ▲
                               └──────────── agent.request event ───────────────────┘ (tools, diffs)
```

- The lock file is `~/.claude/ide/<port>.lock` (`$CLAUDE_CONFIG_DIR/ide` when that's set), written when the window opens a project.
- Every terminal in that window gets `CLAUDE_CODE_SSE_PORT=<port>`, so `claude` auto-connects to its own window. That includes plain terminals, as in VS Code.

## Backend

### `internal/claudeide` (new, protocol only, no Wails)

This package speaks Claude Code's IDE protocol: discovery, transport and notifications. It knows nothing about Goi's windows.

```go
type Options struct {
    IDEName   string                 // product.Name()
    Folders   []string               // workspaceFolders
    LockDir   string                 // "" → DefaultLockDir()
    Tools     []mcp.Tool             // advertised in tools/list
    Call      func(ctx context.Context, client, name string, args json.RawMessage) (mcp.ToolResult, error)
    OnClients func(n int)            // connection count changed
    OnClientGone func(client string) // a connection ended (close its diffs)
    Log       *slog.Logger
}
func Start(opts Options) (*Server, error)  // listen 127.0.0.1:0, write lock file
func (s *Server) Port() int
func (s *Server) Notify(method string, params any) // broadcast to connected clients
func (s *Server) Clients() int
func (s *Server) Close() error             // close conns (1001), remove lock file
func DefaultLockDir() string               // $CLAUDE_CONFIG_DIR/ide or ~/.claude/ide
```

**HTTP and WebSocket**
- It uses `github.com/coder/websocket`, already in `go.sum` as an indirect dependency; this promotes it to direct. Each connection accepts the subprotocol `mcp`.
- Before the upgrade, the request is checked against the same loopback-Origin rule `internal/mcp` uses, and the token is compared with `subtle.ConstantTimeCompare` against `X-Claude-Code-Ide-Authorization`.
- Each connection gets a client id `c<n>`.

**JSON-RPC**
- Messages are handled by reusing `mcp.Server.Handle(ctx, client, frame)`. This needs one change in `internal/mcp`: `Handle` must be usable without HTTP. It already is; `target` carries the client id.
- Each request frame is handled in its own goroutine, because `openDiff` blocks while other calls (`close_tab`, `getCurrentSelection`) must keep flowing.
- Writes are serialized with a per-connection mutex.
- Notifications from Claude (`ide_connected`, `log_event`, `notifications/initialized`) are logged at debug level and otherwise ignored.
- Each connection's context is cancelled when it closes. Pending tool calls see `ctx.Done()`, and `OnClientGone(client)` fires.

**Keepalive.** A ping every 30 s; a connection that misses two pongs is closed.

**Lock file**
- Fields: `{"pid": os.Getpid(), "workspaceFolders": Folders, "ideName": IDEName, "transport": "ws", "authToken": <32 hex chars>}`. `runningInWindows` is false, so it's omitted.
- It's written to a temporary file (mode 0600) and then renamed into place. The directory is 0700.
- `Close` removes it. Stale files left by a crash are cleaned up by Claude itself, which checks whether the `pid` is alive.

### `internal/rpc/ide.go` (new)

`ideHost` is a per-session field (`session.ide`), started in `openProject` when `ai.claudeIde` is on. That's a new setting, default `true`, in `defaults.toml` under `[ai]`. `session.close` closes it.

- **Starting.** `start` calls `claudeide.Start` with `IDEName: product.Name()`, `Folders: [root]` and the IDE tool list (`ideTools()` in `idetools.go`: names, descriptions, input schemas).
- **Tool calls.** `call(ctx, client, name, args)`:
  - Path arguments (`filePath` for `openFile`, `checkDocumentDirty` and `saveDocument`; `new_file_path` for `openDiff`) are checked with `within(root, abs)`. Anything outside the project gets the error "outside the project".
  - The call is then forwarded with `w.ui.request(ctx, "ide", client, {name, args}, timeout)`. The timeout is 0 (none) for `openDiff` and 30 s otherwise.
  - The frontend's answer is `{content: [{type, text}…]}` and passes through unchanged as an `mcp.ToolResult`.
- **Connection events.**
  - `OnClients(n)` emits `ide.state` `{clients: n, port}` on the window's bus.
  - `OnClientGone(c)` emits `ide.clientGone` `{client}`; the frontend closes that client's diffs (R3.7).
- **Environment.** `env()` returns `CLAUDE_CODE_SSE_PORT=<port>` and `ENABLE_IDE_INTEGRATION=true`. `TerminalService.open` adds it to every terminal in the window.

`IDEService` is a new bound service registered in `app.go`. It is thin:
- `Status(ctx) IDEStatus{Enabled bool, Port int, Clients int}`.
- `Selection(ctx, sel IDESelection) error`: calls `Notify("selection_changed", …)`. `IDESelection` is `{Text, FilePath string; StartLine, StartChar, EndLine, EndChar int; IsEmpty bool}`, and the backend builds `fileUrl` and the nested selection object from it.
- `AtMention(ctx, path string, lineStart, lineEnd int) (bool, error)`: calls `Notify("at_mentioned", …)`, with `lineStart`/`lineEnd` omitted when they're -1. It returns false when no client is connected. The path is checked to be inside the project.

Events: `TopicIDEState = "ide.state"` and `TopicIDEClientGone = "ide.clientGone"`, in `internal/events` and `api.ts` `Topics`.

## Frontend

### `agent/claudeIde.ts` (new; `installClaudeIde(wb)` is called from `installAgent`)

**Requests.** `handleRequest` in `agent/install.ts` routes `req.kind === 'ide'` to `ideTools.call(req.session, name, args)`. The result is `{content: […]}` and is answered with `agentApi.respond`.

**Tools.** Implemented over the existing ports, `editorPort`/`idePort` in `ports.ts`. A thin `IdePorts` interface keeps them testable with fakes, as `AgentTools` is.
- `openFile`: opens the file. If `startText` is given, it selects from its first match through `endText` (to the end of the line if `selectToEndOfLine`). `makeFrontmost=false` returns the JSON-string shape; otherwise the result is `Opened file: <path>`.
- `getCurrentSelection` and `getLatestSelection`:
  - The active editor's selection, as `{success, text, filePath, fileUrl, selection: {start, end, isEmpty}}`.
  - "Latest" falls back to the last non-empty selection seen, kept by the selection tracker.
- `getOpenEditors`: `{tabs: [{uri, isActive, label, languageId, isDirty}]}`.
- `getWorkspaceFolders`: `{success, folders: [{name, uri, path}], rootPath}`.
- `getDiagnostics`: `[{uri, diagnostics: [{message, severity: Error|Warning|Information|Hint, range: {start, end}, source}]}]`. It uses the existing diagnostics port, filtered by the `uri` argument.
- `checkDocumentDirty` and `saveDocument`: the shapes in the requirements, built from `editors` buffers.
- `openDiff`: see below.
- `close_tab`: closes the proposal with that `tab_name`, then returns `TAB_CLOSED`.
- `closeAllDiffTabs`: closes every proposal and returns `CLOSED_<n>_DIFF_TABS`.

**Selection tracker.**
- It hooks `editors.hooks.viewCreated` (an `EditorView.updateListener` on `selectionSet`) and `activeChanged`.
- It sends `ideApi.selection(…)` trailing-debounced at 150 ms, only while `clients > 0`. The count comes from the `ide.state` event and an initial `ideApi.status()`.
- Positions: the line is `doc.lineAt(pos).number - 1`, and the character is `pos - line.from`. Both are UTF-16, as LSP positions are elsewhere in Goi.

**Command `claude.mention`** ("Send Selection to Claude Code"):
- Default shortcut Cmd-Alt-K on macOS, Ctrl-Alt-K elsewhere, in `keymaps.ts`.
- It's added to the editor context menu and as a project tree menu contributor (`treeMenuContributors`). From the tree it mentions the file with no lines.
- It calls `ideApi.atMention`. If that returns false, it offers to open a Claude agent terminal. Otherwise it focuses the newest Claude agent tab (`focusTerminal(wb, t => t.agent && t.title === 'Claude Code')`).

**Status.**
- While `clients > 0`, the ✦ AI Agent status item reads `✦ Claude Code connected`, and Claude agent tabs get a `term-tab-connected` class (an accent dot).
- Disconnected, it reads `✦ AI Agent` as before.

### Proposal diffs (`git/diffView.ts`, small extension)

- `DiffRequest` gains mode `'proposal'` with `left` (current text), `right` (the proposal) and `proposal: { title, onAccept(text), onReject(), onClose() }`.
- For this mode:
  - The right side is editable (MergeView `b` is not read-only), and the left is read-only.
  - The toolbar gains **Accept** and **Reject** buttons, primary and secondary styled.
  - The tab label is `✦ <file> (proposed)`.
  - Closing the tab calls `onClose` unless Accept or Reject already settled it.
- The tab key is the `tab_name`, so a repeated `openDiff` with the same name replaces the tab (R3.6). The old call is answered `TAB_CLOSED`.
- `claudeIde.ts` keeps a `Map<tab_name, {client, settle(result)}>`:
  - `openDiff` returns a promise that `settle` resolves.
  - The left side comes from the open buffer's text, or the file on disk (`files.read`), or `''` with the label "New file".
  - `ide.clientGone` settles that client's diffs with `TAB_CLOSED` and closes their tabs.
- Accept answers `[{type: 'text', text: 'FILE_SAVED'}, {type: 'text', text: rightText}]`. Goi doesn't write the file; Claude does, and disk sync reloads the open buffer.

### API (`lib/api.ts`)

`ideApi = { status, selection, atMention }` wraps `IDEService`, plus the topics `ideState` and `ideClientGone`.

## Settings
- `ai.claudeIde` (bool, default true): "Claude Code IDE integration (diffs, selection, @-mentions)". It shows in Settings › AI, next to the MCP server switch.

## Testing
- **Go, `internal/claudeide`:**
  - The lock file's contents and permissions, and that `Close` removes it.
  - A WebSocket without the token or with a bad Origin is refused.
  - A client using `coder/websocket` runs initialize → tools/list → tools/call against a fake `Call`.
  - A blocking call doesn't hold up a second call.
  - `Notify` reaches the client.
  - Closing the connection cancels the call's ctx and fires `OnClientGone`.
- **Go, `internal/rpc`:**
  - Opening a project starts the host when `ai.claudeIde` is on, and not when it's off.
  - The terminal environment carries `CLAUDE_CODE_SSE_PORT`.
  - A tool call with an outside path is refused.
  - Tool calls round-trip through the UI broker, with `kind: "ide"`.
  - `AtMention` returns false with no clients.
- **Vitest:**
  - The `claudeIde` tools against fake ports, including `openFile` startText selection, the diagnostics and selection shapes, and dirty/save.
  - The `openDiff` lifecycle: accept with an edited right side, reject, close, `close_tab`, `closeAllDiffTabs`, replacing a tab, `clientGone`.
  - Selection positions with non-ASCII text.
- **Manual (acceptance.md):** a real `claude` in a ✦ terminal.
  - `/ide` shows Goi connected.
  - Ask for an edit: the diff opens, edit it, Accept, and the file has your edit.
  - Reject. Answer in the terminal instead: the tab closes.
  - Select lines, then Cmd-Alt-K: the @-mention appears in Claude's prompt.
  - Ask "what did I select": Claude knows.

## Files

New:
- `internal/claudeide/{server.go,lock.go,server_test.go}`
- `internal/rpc/{ide.go,idetools.go,ide_test.go}`
- `frontend/src/agent/claudeIde.ts`
- `frontend/test/claudeIde.test.ts`

Changed:
- `internal/rpc/{app.go,session.go,terminal.go}`
- `internal/events/events.go`
- `internal/settings/{settings.go,defaults.toml}`
- `frontend/src/lib/api.ts`
- `frontend/src/agent/{install.ts,terminalAgent.ts}`
- `frontend/src/git/diffView.ts` (+ css)
- `frontend/src/keymap/keymaps.ts`
- the settings UI section for AI
- bindings (regenerated)
- `go.mod` (`coder/websocket` becomes direct)
- `CLAUDE.md`
