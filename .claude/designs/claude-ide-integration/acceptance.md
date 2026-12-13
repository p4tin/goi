# Claude Code IDE integration — Acceptance

## Automated (2026-11-19)

| Check | Result |
|---|---|
| `go test -race ./internal/claudeide` (lock file, auth/Origin refusal, MCP over WebSocket, blocking call doesn't hold up others, notifications, disconnect cancels calls, close) | pass |
| `go test -race ./internal/rpc -run 'ClaudeIDE\|IDEToolNames\|TerminalOpenAgent'` (lock per project, `CLAUDE_CODE_SSE_PORT`, outside paths refused, round trip through the UI broker with session = connection id, selection/@-mention notifications, `ide.state`/`ide.clientGone`, removed on project close, `ai.claudeIde` off) | pass |
| `GOI_REAL_CLAUDE=1 go test -run RealClaude ./internal/claudeide` with Claude Code 2.1.311: reads the lock file, connects with the token, `notifications/initialized` + `ide_connected` in 0.6 s, lock removed afterwards | pass |
| `frontend/test/claudeIde.test.ts` (openDiff accept with edits / reject / close / close_tab / closeAllDiffTabs / replace / client gone; openFile selection; selection, editors, folders, diagnostics, dirty/save; UTF-16 positions; file URLs) | pass |
| `frontend/test/diffProposal.test.ts` (proposal tab: editable right side, Accept once, Reject, close) | pass |
| Full suites: `go test ./internal/... ./packs/...`, `go vet ./...`, `npx tsc --noEmit`, `npx vitest run` (512 tests), `npm run build` | pass |

## Manual checks for the reviewer (needs a model call)

1. Restart Goi, open a project, click ✦ (Claude Code). The status bar says "✦ Claude Code connected" and the Claude tab shows a dot. `/ide` in Claude lists Goi as connected.
2. Ask Claude to change a function. A "✦ file (proposed)" diff opens over the editor. Edit the right side and click **Accept**. The file on disk has your edit and the open buffer reloads.
3. Ask for another change and click **Reject**: Claude reports the rejection. Ask again and answer in the terminal instead: the diff tab closes by itself.
4. Close a proposal tab without choosing (Esc or ×): Claude asks in the terminal.
5. Select some lines and ask "what did I select?": Claude knows. Press Cmd-Esc: `@file#L…` appears in Claude's prompt and the Claude tab is focused.
6. In the project tree, right-click a file › Send to Claude Code: it's mentioned.
7. Run plain `claude` in a regular Goi terminal: it connects too. Close the project: `~/.claude/ide/` no longer has its lock file.
8. Settings › AI › Claude Code IDE Integration off, reopen the project: no lock file, and Claude in the terminal works without the IDE.
