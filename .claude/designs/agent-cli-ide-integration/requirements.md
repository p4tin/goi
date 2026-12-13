# Gemini CLI and Codex IDE integration — Requirements

## Goal

The ✦ agent terminals for **Gemini CLI** and **Codex** behave like the Claude Code one:
- the agent sees what you're looking at;
- for Gemini, it proposes edits as diffs you review in the editor (Accept/Reject, with your own edits kept);
- nothing needs configuring.

This builds on the agent terminals (`TerminalService.OpenAgent`, Goi's HTTP MCP tools) and the Claude Code integration (`.claude/designs/claude-ide-integration/`). Both stay as they are.

## Background: what each CLI supports (checked 2026-11-19)

### Gemini CLI: a public, documented protocol (checked against the installed 0.44.1)

The spec is `docs/ide-integration/ide-companion-spec.md` in the Gemini CLI bundle. Gemini CLI itself supports JetBrains IDEs this way.

- **Turning it on.** IDE mode only runs when the setting `ide.enabled` is `true`. Goi's Gemini terminals already get a merged system-settings file, so Goi can set it there.
- **Discovery.**
  - Gemini looks for a discovery file `os.tmpdir()/gemini/ide/gemini-ide-server-<idePid>-<port>.json`, containing `{port, workspacePath, authToken, ideInfo:{name, displayName}}`. `workspacePath` is the project folders, joined with the OS path separator.
  - `<idePid>` is found by walking up the process tree from Gemini. Setting `GEMINI_CLI_IDE_PID` overrides that walk.
  - `GEMINI_CLI_IDE_SERVER_PORT` picks the right window when several files match.
  - A file with `ideInfo` is accepted even when Gemini doesn't recognise the editor.
- **Transport.**
  - MCP over **Streamable HTTP** at `http://127.0.0.1:<port>/mcp`, with `Authorization: Bearer <token>`.
  - The connection is **stateful**: the server sends notifications to Gemini. That calls for sessions (`Mcp-Session-Id`) and a server-to-client SSE stream. Goi's existing MCP server is stateless and JSON-only, so it can't do this as it is.
- **Tools Gemini calls.**
  - `openDiff {filePath, newContent}` answers straight away with `content: []`. The user's decision arrives later as a notification.
  - `closeDiff {filePath}` answers with the file's final content.
  - Gemini opens one diff at a time.
- **Notifications from the IDE.**
  - `ide/contextUpdate {workspaceState:{openFiles:[{path, timestamp, isActive, cursor:{line, character} (1-based), selectedText}], isTrusted}}`, sent at most once per 50 ms.
  - `ide/diffAccepted {filePath, content}`.
  - `ide/diffRejected {filePath}`.
  - `ide/diffClosed {filePath, content?}`.
- **No @-mention.** Gemini has nothing like `at_mentioned`. The selection reaches it through the context update.

### Codex: private, context only (checked against `openai/codex` `codex-rs/tui/src/ide_context/ipc.rs`)

- Codex's `/ide` asks a **private IPC router** for the editor's context. The router is a Unix socket at `~/.codex/ipc/ipc.sock`, or `$TMPDIR/codex-ipc/ipc-<uid>.sock` (a named pipe on Windows).
- The router is run by OpenAI's Codex app and editor extension. The source calls it a "Private transport". There is no published spec.
- It provides **context only**: the active file, the selection and open tabs. There is **no diff review in the editor**.
- JetBrains doesn't give the Codex terminal IDE access either. Its Codex support runs inside the JetBrains AI chat (Agent Client Protocol), which is Goi's "AI Agent Chat". Users report that `codex /ide` fails in PhpStorm and GoLand terminals ([openai/codex#29428](https://github.com/openai/codex/issues/29428), [discussion #26608](https://github.com/openai/codex/discussions/26608)).
- Running that router in Goi would also collide with a real Codex app or extension that uses the same socket.

## Requirements

### R1 Gemini CLI: discovery and connection
- R1.1 WHEN a project is open and `ai.geminiIde` is on (default true) THEN Goi SHALL run, for that window, an MCP Streamable HTTP server on 127.0.0.1 at a random port, with a random 128-bit token. It SHALL also write `os.tmpdir()/gemini/ide/gemini-ide-server-<Goi pid>-<port>.json` with mode 0600, in a 0700 directory. The file SHALL contain `port`, `workspacePath` = the project root, `authToken`, and `ideInfo` = `{name: <program>, displayName: <product name>}`.
- R1.2 WHEN any terminal opens in that window THEN its environment SHALL include `GEMINI_CLI_IDE_SERVER_PORT=<port>`, `GEMINI_CLI_IDE_PID=<Goi pid>` and `GEMINI_CLI_IDE_WORKSPACE_PATH=<root>`.
  - The token SHALL stay in the private file only, not in the environment.
  - As a result, `gemini` in any Goi terminal finds that window. Several windows on the same project pick the right one by port.
- R1.3 WHEN the ✦ Gemini terminal starts THEN its merged system settings SHALL include `ide.enabled: true`, so it connects with no `/ide enable`. A plain `gemini` in another terminal connects after `/ide enable`, or if the user has turned that on.
- R1.4 IF a request lacks the correct Bearer token, or comes from a non-local Origin, THEN the server SHALL refuse it (401/403).
- R1.5 The server SHALL keep one MCP session per Gemini process, and SHALL send notifications on that session's SSE stream. WHEN the session's stream drops or Gemini sends `DELETE` THEN Goi SHALL treat it as disconnected.
- R1.6 WHEN the project closes, the window closes or Goi quits THEN Goi SHALL stop the server and delete the discovery file.
- R1.7 WHEN Gemini is connected THEN its ✦ tab SHALL show the connected dot, and the status bar item SHALL say it (for example "✦ Gemini CLI connected"), as it does for Claude Code.

### R2 Gemini CLI: context
- R2.1 WHEN the active editor, cursor or selection changes, or a file opens or closes, THEN Goi SHALL send `ide/contextUpdate` to the connected Gemini sessions, at most once per 50 ms and only while one is connected. The update SHALL contain:
  - the open project files on disk, at most 10, each with a last-focused timestamp;
  - for the active file only, `isActive`, a 1-based cursor, and the selected text (at most 16 KB).

  Goi SHALL NOT send `isTrusted`: Gemini uses it for its own folder-trust prompt, and Goi has no trust model of its own to report.
- R2.2 WHEN Gemini connects THEN Goi SHALL send the current context immediately.
- R2.3 WHEN the user runs "Send Selection to Claude Code" and no Claude is connected but Gemini is, THEN Goi SHALL focus the Gemini terminal. Gemini already sees the selection, because there is no mention message to send. The command's title becomes "Send Selection to AI Agent".

### R3 Gemini CLI: diff review
- R3.1 WHEN Gemini calls `openDiff` THEN Goi SHALL open the same proposal diff the Claude integration uses (`✦ <file> (proposed)`, current text on the left, the editable proposal on the right, Accept and Reject), and answer `content: []` straight away.
  - IF the path is outside the project, or the diff can't open, THEN Goi SHALL answer `isError` with a reason.
- R3.2 WHEN the user clicks Accept THEN Goi SHALL send `ide/diffAccepted {filePath, content}` with the right side's text, and close the tab. Gemini writes the file.
- R3.3 WHEN the user clicks Reject, or closes the tab without choosing, THEN Goi SHALL send `ide/diffRejected {filePath}`.
- R3.4 WHEN Gemini calls `closeDiff` (for example, the user answered in the terminal) THEN Goi SHALL close that file's diff without sending a notification, and answer with the text `{"content": <right side's current text>}`, or `{"content": null}` when no diff is open.
- R3.5 WHEN `openDiff` arrives for a file whose diff is already open THEN Goi SHALL replace it, sending `ide/diffRejected` for the old one.
- R3.6 IF the session disconnects THEN Goi SHALL close that session's diff tabs.

### R4 Codex
- R4.1 The ✦ Codex terminal SHALL keep Goi's MCP tools: read unsaved buffers, references, definitions, diagnostics, run tests and configurations, and editing through the editor with review/revert in Goi's change log.
- R4.2 Goi SHALL NOT pose as Codex's private IPC router. That protocol is undocumented, offers context only, and would collide with OpenAI's own app and extension.
- R4.3 To give Codex the editor's selection, Goi's MCP tool `get_active_editor` already returns the active file and selection. Goi's MCP server instructions SHALL tell agents to call it when the user says "this", "the selection" or "here". This helps every agent and touches no Codex setting.
- R4.4 For Codex with diff review in the editor, the path is Goi's **AI Agent Chat**, the same route JetBrains uses for Codex. Its ✦ menu entry SHALL say so: "Codex (chat, with review)" next to "Codex (terminal)".

### R6 Your own terminal agents (Pi, Copilot CLI, …)
- R6.1 The setting `ai.terminalAgents` (id = command line) SHALL add agents to the ✦ menu, the command palette ("New AI Agent Terminal: <id>") and the `ai.defaultAgent` choices.
- R6.2 In that command line, `{mcpConfig}` SHALL be replaced by the path of a private (0600) standard MCP config file, `{"mcpServers":{"<program>":{"type":"http","url":…,"headers":{"Authorization":"Bearer …"}}}}`, and `{mcpUrl}` by the server URL.
  - Example: `copilot = "copilot --additional-mcp-config @{mcpConfig}"`.
- R6.3 Every agent terminal (built-in and custom) SHALL have `<PROGRAM>_MCP_URL` and `<PROGRAM>_MCP_TOKEN` in its environment, plus `<PROGRAM>_MCP_CONFIG` = that file. Agents configured by their own files can then reach Goi's tools.
- R6.4 IF the command line is empty THEN Goi SHALL say so, and not open the terminal.
- R6.5 IF the MCP server is off THEN placeholders SHALL be replaced by empty strings, and Goi SHALL show the "runs without the IDE tools" notice.

### R7 Your own chat agents
- R7.1 This already exists: `ai.agents` (id = command line) adds any ACP agent to AI Agent Chat, for example `pi = "pi-acp"`. Its setting description SHALL give that example and point to agent terminals for agents without ACP.

### R5 Shared
- R5.1 Tool paths SHALL be checked to be inside the project before Goi opens, diffs or saves them. Discovery files SHALL be private. Tokens SHALL come from crypto/rand.
- R5.2 IF the discovery directory can't be written THEN Goi SHALL log a warning, and the terminal SHALL still open with the MCP tools.
- R5.3 The Claude Code integration SHALL keep working unchanged, and both can be connected at once.

## Out of scope
- Codex's private `/ide` IPC router (see R4.2). If OpenAI publishes it, it can become a follow-up feature.
- Copilot CLI's own editor connection (undocumented; a follow-up once Copilot CLI is installed to test against).
- Gemini's stdio transport, `isTrusted`, and the Gemini VS Code companion's install prompt (`/ide install`).
