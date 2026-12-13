# Gemini CLI and Codex IDE integration — Retro

## What went right
- **We read the real clients before designing.** Gemini's bundled spec plus its source (`getConnectionConfigFromFile`, `GEMINI_CLI_IDE_PID`, the `ide.enabled` gate, `closeDiff`'s `{"content"}` JSON, `suppressNotification`) settled the design up front. Reading Codex's `ipc.rs` turned "make Codex the same" into a clear, documented no, instead of a half-working guess.
- **We put the riskiest part first.** The stateful MCP server (sessions + SSE) was built and checked against the real `gemini` before any wiring. It connected on the first run.
- **Reuse.** `mcp.Server.Handle`, the Claude proposal diff, `ui.request`, and the `ide.state` / `ide.clientGone` topics (now with `agent`) carried most of the load. The Gemini side was mostly new transport, not new UI.
- **Custom terminal agents became data.** With `{mcpConfig}` and the `GOI_MCP_*` variables, Pi, Copilot CLI and others need no code.

## What went wrong
- **Shell friction again:** gvm's `cd` wrapper and zsh's `=word` expansion (`echo ====`) broke several commands, and one python edit silently didn't run after a failed `cd`. Using `builtin cd` and checking that edits landed fixed it.
- **A protocol subtlety found late:** Gemini tracks diffs by file path, so rejecting a replaced diff from the same session would cancel the new one. It was caught while writing the replace logic, not by a test against the real client. It's now documented and unit-tested.
- **Not verified live:** the openDiff → Accept/Reject round trip needs a model call. It's covered by unit and rpc tests and listed in the manual checks.
- `claudeClients` moved into `agentClients.ts`. That's a small refactor beyond the tasks, but it avoided two modules each counting the same events.

## Action items
1. For each new agent protocol, write the `GOI_REAL_*` connect test before the rpc wiring. It's cheap and catches transport mistakes early.
2. For Copilot CLI's editor connection (follow-up), start from the installed binary's source as we did for Gemini; it's undocumented, so pin what we verify in a test.
