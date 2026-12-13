# Gemini CLI and Codex IDE integration — Tasks

The user approved the requirements and asked for the feature to be fully implemented without pausing (2026-11-20).

1. [x] `internal/geminiide`: discovery file; stateful Streamable HTTP MCP (sessions, SSE, DELETE, grace period, per-session queue); tests with `-race`.
2. [x] Settings `ai.geminiIde` and `ai.terminalAgents`. Events gain `agent`.
3. [x] `internal/agent/cli.go`: custom CLIs, the standard MCP config file and env vars for every agent terminal, Gemini `ide.enabled`, placeholders. Tests.
4. [x] rpc: `geminiide.go` host and tools, session wiring, terminal env, `IDEService` additions, `OpenAgent` with custom CLIs, MCP instructions (R4.3). Tests.
5. [x] Bindings; `lib/api.ts`.
6. [x] Frontend: `agentClients.ts`, `diffView.proposalText`, `geminiIde.ts`, `install.ts` routing, `terminalAgent.ts` (custom CLIs, Codex chat entry, status), mention command → AI Agent, settings schema, CSS. Vitest.
7. [x] Full checks: go vet/test (+race), tsc, vitest, both builds, and a live check with the installed `gemini`.
8. [x] Docs: `CLAUDE.md`, steering, `acceptance.md`, `retro.md`.
