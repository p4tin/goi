# Claude Code IDE integration — Tasks

The user approved running these straight through (2026-11-19).

1. [x] `internal/claudeide`: lock file (write/remove, 0600/0700, `DefaultLockDir`). WebSocket server: auth, Origin check, `mcp` subprotocol, per-request goroutines, write lock, ping, `Notify`, `OnClients`/`OnClientGone`. Tests.
2. [x] `go.mod`: make `coder/websocket` a direct dependency.
3. [x] Settings: `ai.claudeIde` (default true). Events: `ide.state`, `ide.clientGone`.
4. [x] `internal/rpc/ide.go` + `idetools.go`: `ideHost` started in `openProject` and closed in `session.close`; path checks; forwarding through `w.ui.request("ide", …)`; `IDEService` (`Status`, `Selection`, `AtMention`) bound in `app.go`. Terminal env `CLAUDE_CODE_SSE_PORT`. Tests.
5. [x] Regenerate bindings. `lib/api.ts`: `ideApi`, topics, `IDEStatus` and `IDESelection` types.
6. [x] `git/diffView.ts`: `proposal` mode (editable right side, Accept/Reject, close callback, replace by key). CSS.
7. [x] `agent/claudeIde.ts`: tools over ports, the proposal registry, the selection tracker, the `claude.mention` command + keymap + editor and tree menus, connected status. Route `kind: 'ide'` in `install.ts`. Vitest.
8. [x] Settings UI entry for `ai.claudeIde`.
9. [x] Full checks: go vet/test, tsc, vitest, both frontend builds. A live check with the installed `claude`, which needs no model call: `/ide`-style connection via the lock file and a WebSocket handshake.
10. [x] Docs: `CLAUDE.md`, `.claude/steering/tech.md`/`structure.md`, `acceptance.md`, `retro.md`.
