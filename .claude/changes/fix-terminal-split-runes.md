# Fix: terminal selection one line off (split UTF-8 characters)

**Symptom:** In an agent terminal running Claude Code with `"tui": "fullscreen"`, dragging the mouse highlights and copies the line *above* the pointer. It should select the line under the pointer.

**Root cause:** `outputBatcher.Flush` (`internal/rpc/batch.go`) runs from the 30 ms timer and also emits the carried, incomplete UTF-8 bytes at the end of a PTY read. When a read ends in the middle of a character (e.g. the 3-byte `─`) and the timer fires before the next read, the two halves go out in separate events. Each half is invalid UTF-8 and becomes U+FFFD on the way to the frontend: one `─` (1 cell) turns into `���` (3 cells). The full-width border line wraps, everything Claude drew scrolls up one row, and Claude, which handles mouse selection itself in fullscreen mode, maps the pointer one row below what is drawn. The highlight therefore appears one line above.

Evidence: instrumented server build + WebKit; the batcher emitted `"…────\xe2"` followed by `"\x94\x80──…"`. The raw PTY output (recorded with `script`) was valid UTF-8, and xterm's buffer had `fffd,fffd,fffd` on the broken row.

**Reproduction:** in `TestOutputBatcherKeepsRunesAndOrder`'s style, write the first byte of `─`, call `Flush()` (what the timer does), then write the rest. Every emitted chunk must be valid UTF-8, and the joined text must be `─`.

**Fix:** the timer flush keeps the carry; only `Close` (end of stream) emits leftover bytes.

- [x] Failing test
- [x] Fix
- [x] Regression run
