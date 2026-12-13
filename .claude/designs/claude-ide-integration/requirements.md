# Claude Code IDE integration — Requirements

## Goal

A Claude Code session started from a Goi/Pyi **AI Agent terminal** (the ✦ button) connects to the IDE the way it does in PyCharm/VS Code. Claude sees what you're looking at, proposes edits as diffs you review in the editor, and can use the IDE's tools, with nothing to configure.

Builds on the agent terminals (`TerminalService.OpenAgent`, `--mcp-config` with Goi's HTTP MCP tools), which stay as they are.

## Background: the protocol (verified against Claude Code 2.1.311)

- **Discovery.** The IDE writes `~/.claude/ide/<port>.lock` (or `$CLAUDE_CONFIG_DIR/ide/`). It is JSON with these fields: `pid`, `workspaceFolders`, `ideName`, `transport: "ws"`, `authToken`, and optionally `runningInWindows`.
  - Claude deletes a lock file when its `pid` is dead.
  - Claude only uses an IDE whose `workspaceFolders` contain its working directory.
  - `CLAUDE_CODE_SSE_PORT=<port>` in the terminal makes Claude auto-connect to that port.
- **Transport.** WebSocket on `127.0.0.1:<port>`, subprotocol `mcp`, and the header `X-Claude-Code-Ide-Authorization: <authToken>`. The messages are MCP JSON-RPC, one per frame.
  - After `initialize`, Claude sends the `ide_connected` notification with `{pid}`.
  - Claude also sends `log_event` notifications.
- **Tools Claude calls.** `openDiff`, `close_tab`, `closeAllDiffTabs`, `openFile`, `getCurrentSelection`, `getLatestSelection`, `getOpenEditors`, `getWorkspaceFolders`, `getDiagnostics`, `checkDocumentDirty`, `saveDocument`, and `executeCode` (Jupyter only).
- **openDiff** takes `{old_file_path, new_file_path, new_file_contents, tab_name}` and blocks until one of these results:
  - `[{text:"FILE_SAVED"},{text:<final contents>}]`: accepted, possibly after the user edited the proposal.
  - `[{text:"DIFF_REJECTED"}]`: rejected.
  - `[{text:"TAB_CLOSED"}]`: Claude falls back to its own terminal prompt.
- **Notifications the IDE sends.**
  - `selection_changed`: `{text, filePath, fileUrl, selection:{start,end,isEmpty}}`. Lines are 0-based and `end` is exclusive.
  - `at_mentioned`: `{filePath, lineStart, lineEnd}`, with 0-based lines.

## Requirements

### R1 Discovery and connection
- R1.1 WHEN a window opens a Claude Code agent terminal THEN Goi SHALL start (or reuse) that window's IDE server on a random port on 127.0.0.1 and write a lock file for it. The lock file SHALL contain Goi's pid, `ideName` = the product name, `workspaceFolders` = [project root], `transport: "ws"` and a random 128-bit `authToken`. The file SHALL be created with mode 0600, in a 0700 directory.
- R1.2 WHEN the Claude terminal starts THEN its environment SHALL include `CLAUDE_CODE_SSE_PORT=<port>`, so Claude connects to that window without `/ide`.
- R1.3 IF a WebSocket upgrade lacks the correct `X-Claude-Code-Ide-Authorization` token, or comes from a non-local Origin, THEN the server SHALL refuse it (401/403).
- R1.4 WHEN the window closes its project, the window closes, or Goi quits THEN Goi SHALL close the server and delete the lock file.
- R1.5 IF the user runs `claude` in a plain Goi terminal, or in an outside terminal inside the project, THEN `/ide` SHALL list the Goi window, because the lock file matches the project folder.
- R1.6 WHEN Claude is connected THEN the ✦ agent tab SHALL show that it is connected (a status dot or tooltip), and the status bar item SHALL say "Claude Code connected".

### R2 Selection and @-mentions
- R2.1 WHEN the selection or cursor changes in the active text editor, or the active editor changes, THEN Goi SHALL send `selection_changed` to connected clients. The notification SHALL use 0-based lines and UTF-16 characters, with an exclusive end, and SHALL be sent at most once per 150 ms.
- R2.2 WHEN the user runs "Send Selection to Claude Code" (command palette and Tools menu; shortcut Cmd/Ctrl-Esc, because Cmd/Ctrl-Alt-K is Commit in Goi; there is no editor context menu) THEN Goi SHALL send `at_mentioned` with the file and line range, and focus the Claude terminal tab. IF no Claude is connected THEN it SHALL open one.
- R2.3 WHEN the user runs that command from the project tree on a file THEN Goi SHALL send `at_mentioned` for that file, with no line range.

### R3 Diff review (openDiff)
- R3.1 WHEN Claude calls `openDiff` THEN Goi SHALL open a diff tab named after the file, showing the current contents (the editor's buffer if open, else disk) on the left and the proposal on the right. The proposal SHALL be editable, and the tab SHALL have **Accept** and **Reject** buttons.
- R3.2 WHEN the user clicks Accept THEN Goi SHALL answer `FILE_SAVED` with the right side's text, and close the tab. Claude writes the file. If the file is open, Goi's disk sync reloads the buffer.
- R3.3 WHEN the user clicks Reject THEN Goi SHALL answer `DIFF_REJECTED` and close the tab.
- R3.4 WHEN the user closes the diff tab without choosing THEN Goi SHALL answer `TAB_CLOSED`, so Claude asks in the terminal.
- R3.5 WHEN Claude calls `close_tab` with the tab's name (for example, the user answered in the terminal) or `closeAllDiffTabs` THEN Goi SHALL close the matching tabs. It SHALL answer their pending `openDiff` calls with `TAB_CLOSED`, then reply `TAB_CLOSED` or `CLOSED_<n>_DIFF_TABS`.
- R3.6 WHEN `openDiff` arrives with a `tab_name` that is already open THEN Goi SHALL replace that diff, answering the old call `TAB_CLOSED`.
- R3.7 IF the connection drops THEN Goi SHALL close that client's diff tabs.
- R3.8 WHEN `new_file_path` names a file that doesn't exist THEN the left side SHALL be empty, labelled "New file".

### R4 IDE tools
- R4.1 Goi SHALL implement these tools with the result shapes Claude expects (each result a text item, JSON-encoded where the protocol uses JSON):
  - `openFile`: honours `startText`/`endText` selection and `makeFrontmost`.
  - `getCurrentSelection` and `getLatestSelection`.
  - `getOpenEditors`.
  - `getWorkspaceFolders`.
  - `getDiagnostics`: optional `uri`; the language server's and lint diagnostics.
  - `checkDocumentDirty`.
  - `saveDocument`.
- R4.2 IF Claude calls `executeCode` or an unknown tool THEN Goi SHALL return an MCP error. Goi SHALL NOT list `executeCode`.
- R4.3 Goi's existing editor-aware tools (read unsaved buffers, references, definition, run tests, run configurations…) SHALL keep coming through the `--mcp-config` HTTP server, unchanged.

### R5 Safety and robustness
- R5.1 The server SHALL listen on 127.0.0.1 only. The token SHALL come from crypto/rand. Lock files SHALL be private.
- R5.2 The server SHALL serve several Claude clients per window. Each owns its diffs.
- R5.3 IF the lock directory can't be written THEN Goi SHALL log a warning and still open the terminal, with the HTTP MCP tools only.
- R5.4 Paths in tool arguments SHALL be checked to be inside the project before Goi opens, saves or diffs them. Reading a file for a diff SHALL be allowed for absolute paths, as with `fs/read`.

## Out of scope
- Gemini CLI's and Codex's IDE companion protocols. They keep the HTTP MCP tools from the agent terminals.
- Installing Claude Code from Goi. Telemetry from `log_event`. `executeCode`/notebooks. WSL path translation.
