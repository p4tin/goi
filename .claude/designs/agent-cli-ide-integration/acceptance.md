# Gemini CLI and Codex IDE integration — Acceptance

## Automated (2026-11-20, all passing)

| Check | Result |
|---|---|
| `go vet ./...` | clean |
| `go test ./internal/... ./packs/...` | pass |
| `go test -race` geminiide, claudeide, rpc, agent, mcp | pass |
| `npx tsc --noEmit` | clean |
| `npm test` (vitest) | 62 files, 524 tests pass |
| `npm run build` (Goi and Pyi) | pass |
| `GOI_REAL_GEMINI=1 … ./internal/geminiide` | Gemini CLI 0.44.1 opened a session and its SSE stream in 2.0 s (no prompt, no model call); discovery file removed |
| `GOI_REAL_CLAUDE=1 … ./internal/claudeide` | Claude Code 2.1.311 still connects (0.8 s) |

## Requirement coverage

| Req | Covered by |
|---|---|
| R1.1, R1.4–R1.6 | `geminiide` TestDiscoveryFile, TestRefusesBadAuthAndOrigin, TestDeleteEndsTheSession, TestStreamLossEndsTheSessionAfterGrace, TestCloseEndsStreams; rpc TestGeminiIDELifecycle |
| R1.2 | rpc TestGeminiIDELifecycle (env, token not in env); `terminal.go` appends `sess.gemini.env()` |
| R1.3 | agent TestPrepareCLIGeminiKeepsSystemSettings (`ide.enabled`); TestRealGeminiConnects |
| R1.7 | terminalAgent.test "says which agents are connected"; CSS `gemini-connected` |
| R2.1, R2.2 | rpc TestGeminiIDEToolsReachTheFrontend (context filtering, no `isTrusted`), TestGeminiContextCaps; geminiIde.test context; `installGeminiIde` sends on a new session |
| R2.3 | `claudeIde.ts` mention: Claude → Gemini (focus + notice) → open the default agent |
| R3.1–R3.6 | geminiIde.test openDiff (accept, reject, close, closeDiff, replace, session gone); rpc diff outcomes per session; diffProposal.test `proposalText` |
| R4.1, R4.3 | agent TestPrepareCLICodex; `mcpInstructions` mentions `get_active_editor` |
| R4.4 | terminalAgent.test "the ✦ menu lists every agent, then Codex in the chat" |
| R5.1–R5.3 | path checks (rpc tests), 0600 files, crypto/rand tokens; Claude tests unchanged and passing |
| R6.1–R6.5 | agent TestCustomCLIs, TestEveryAgentGetsTheMCPEnv, TestPrepareCLIUnknown (empty command); terminalAgent.test custom CLIs |
| R7.1 | settings description for `ai.agents` (`pi = "pi-acp"`) |

## Changes from the requirements

- **R3.5, replacing a diff:** when the same Gemini session opens a new diff for a file it already has one open for, the old diff is closed **without** a rejection. Gemini handles one diff at a time and has already moved on, and since it tracks diffs by file path, a rejection would cancel the new one. A diff from a *different* session is rejected as specified.
- **R2.1:** `isTrusted` is not sent (decided while writing the requirements): it drives Gemini's own folder-trust prompt.

## Manual checks (after restarting Goi)

1. ✦ › New Gemini CLI Terminal. Gemini starts without asking about IDE mode, its `/ide status` names Goi, and the status bar says "✦ Gemini CLI connected" with a dot on the tab.
2. Ask Gemini to change a file. A "✦ file (proposed)" diff opens. Edit the right side and click Accept: Gemini says the change was applied and writes your edited version.
3. Repeat and click Reject (or close the tab): Gemini reports the change as cancelled.
4. Repeat and answer in Gemini's terminal prompt instead: the diff tab closes by itself.
5. Select some code, then ask Gemini "what does the selection do?": it answers about that code.
6. Open Claude Code too: the status says "✦ Claude Code + Gemini CLI connected". Cmd-Esc sends the selection to Claude.
7. With only Gemini connected, Cmd-Esc focuses the Gemini terminal and says it already sees the selection.
8. ✦ (right-click) › "Codex in AI Agent Chat (diff review)" opens the chat with Codex.
9. Settings › AI › Terminal Agents: add `pi = "pi"` (or `copilot = "copilot --additional-mcp-config @{mcpConfig}"`). It appears in the ✦ menu and the palette. In that terminal, `echo $GOI_MCP_CONFIG` prints a private file.
10. Turn off Settings › AI › Gemini CLI IDE Integration and reopen the project: no `$TMPDIR/gemini/ide/gemini-ide-server-*` file for Goi.
