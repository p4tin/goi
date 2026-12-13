# Claude Code IDE integration — Retro

## What went right
- **Checking the protocol against the installed `claude` binary** (strings and code near `FILE_SAVED`, `ws-ide`, the lock file reader) settled what the community docs left open:
  - the subprotocol `mcp`;
  - the `X-Claude-Code-Ide-Authorization` header;
  - `FILE_SAVED` must carry the final text as a second item;
  - `TAB_CLOSED` falls back to the terminal prompt;
  - stale locks are judged by pid.

  Without this, accept would have silently failed.
- **Reusing `mcp.Server.Handle`** made the new package only a transport: lock file, auth and WebSocket. Tool dispatch, initialize and errors were already tested.
- **Reusing the UI broker (`agent.request`)** meant no new frontend plumbing. The connection id is the session, so disconnects map cleanly to "close that client's diffs".
- **The opt-in live test (`GOI_REAL_CLAUDE`)** proves discovery and the handshake against the real CLI without a model call.

## What went wrong
- **A shortcut clash:** the plan's Cmd/Ctrl-Alt-K is Commit in Goi's default keymap. It's now Cmd/Ctrl-Esc.
- **No editor context menu:** the plan assumed one, so the command lives in the palette, the Tools menu and the project tree.
- **The first `Close` waited on each client's close handshake** (up to 5 s each) because coder/websocket's `Close` blocks. Goodbyes now go out in the background.
- **The connected marker first tagged existing tab elements,** which missed tabs opened later. It's now one body class and a CSS selector.
- **The diff flow is only covered by unit tests and the manual checklist.** Driving openDiff live needs a model call.

## Action items
1. Before planning keybindings or menu placements, grep `keymaps.ts` and the context-menu sources. Write the real anchors into the design, not assumed ones.
2. For any reverse-engineered protocol, add a `GOI_REAL_*` check early (task 1, not task 9), so the wire format is proven before the UI is built on it.
