// Gemini CLI IDE mode, the frontend half. The backend (internal/geminiide via
// rpc/geminiide.go) lets a `gemini` in this window's terminals connect; its
// openDiff/closeDiff calls arrive as agent.request kind "gemini" and are
// answered here. Proposed edits open as the same diffs Claude Code's do; the
// user's decision goes back as a notification (IDEService.GeminiDiff), since
// openDiff answers as soon as the diff is shown. The open files, cursor and
// selection go to Gemini as ide/contextUpdate (IDEService.GeminiContext).
// GEMINI_TOOL_NAMES must match internal/rpc/geminiide.go.

import { EditorView } from '@codemirror/view';
import type { EditorState } from '@codemirror/state';
import { editors } from '../editor/install';
import { closeDiff, openDiff, proposalText } from '../git/diffView';
import { ideApi, on, Topics } from '../lib/api';
import type { GeminiFile, IDEClientGoneEvent, IDEStateEvent } from '../lib/api';
import { effect } from '../lib/store';
import { geminiClients } from './agentClients';
import type { DiffPort, IdeResult } from './claudeIde';
import { diskPort, editorPort } from './ports';
import type { DiskPort, EditorPort } from './tools';

export const GEMINI_TOOL_NAMES = ['openDiff', 'closeDiff'] as const;

export type GeminiToolName = (typeof GEMINI_TOOL_NAMES)[number];

/** An empty MCP result (openDiff's "shown"). */
export interface GeminiResult {
  content: IdeResult['content'];
}

export interface GeminiIdePorts {
  editor: Pick<EditorPort, 'buffer'>;
  disk: Pick<DiskPort, 'read'>;
  diff: DiffPort & {
    /** The right side's current text of an open proposal, or null. */
    text(key: string): string | null;
  };
  /** Reports a diff's outcome to the session that proposed it. */
  report(session: string, path: string, accepted: boolean, content: string): void;
}

type Args = Record<string, unknown>;
const str = (a: Args, k: string): string => (typeof a[k] === 'string' ? (a[k] as string) : '');
const text = (s: string): GeminiResult => ({ content: [{ type: 'text', text: s }] });

interface Proposal {
  session: string;
  path: string;
  settled: boolean;
}

const diffKey = (path: string): string => `gemini:${path}`;

/** Answers Gemini CLI's IDE tool calls. */
export class GeminiIdeTools {
  /** Open proposals by file path (Gemini identifies diffs by path). */
  private proposals = new Map<string, Proposal>();

  constructor(private p: GeminiIdePorts) {}

  /** Open proposals' paths (tests). */
  openProposals(): string[] {
    return [...this.proposals.keys()];
  }

  async call(session: string, name: string, args: Args): Promise<GeminiResult> {
    switch (name as GeminiToolName) {
      case 'openDiff':
        return this.openDiff(session, args);
      case 'closeDiff':
        return this.closeDiff(str(args, 'filePath'));
    }
    throw new Error(`unknown tool ${name}`);
  }

  /** Closes a gone session's diffs (nobody is left to tell). */
  sessionGone(session: string): void {
    for (const pr of [...this.proposals.values()]) {
      if (pr.session !== session) continue;
      pr.settled = true;
      this.drop(pr);
    }
  }

  private drop(pr: Proposal): void {
    if (this.proposals.get(pr.path) === pr) this.proposals.delete(pr.path);
    this.p.diff.close(diffKey(pr.path));
  }

  private settle(pr: Proposal, accepted: boolean, content: string): void {
    if (pr.settled) return;
    pr.settled = true;
    if (this.proposals.get(pr.path) === pr) this.proposals.delete(pr.path);
    this.p.report(pr.session, pr.path, accepted, content);
  }

  private async openDiff(session: string, args: Args): Promise<GeminiResult> {
    const path = str(args, 'filePath');
    const old = this.proposals.get(path);
    if (old) {
      // Gemini keeps one pending diff per path: from the same session the
      // old one is already over on its side (a reply would resolve the new
      // one), so it just goes; another session's is rejected.
      if (old.session === session) old.settled = true;
      else this.settle(old, false, '');
      this.drop(old);
    }
    const buf = this.p.editor.buffer(path);
    let left = buf ? buf.text() : await this.p.disk.read(path);
    const isNew = left === null;
    left ??= '';
    const pr: Proposal = { session, path, settled: false };
    this.proposals.set(path, pr);
    this.p.diff.show({
      key: diffKey(path),
      path,
      left,
      right: str(args, 'newContent'),
      leftLabel: isNew ? 'New file' : 'Current',
      handlers: {
        onAccept: (t) => this.settle(pr, true, t),
        onReject: () => this.settle(pr, false, ''),
        onClose: () => this.settle(pr, false, ''),
      },
    });
    return { content: [] };
  }

  /** Gemini closes a diff it settled itself (e.g. the user answered in the
   * terminal): no notification, and it gets the final text. */
  private closeDiff(path: string): GeminiResult {
    const pr = this.proposals.get(path);
    if (!pr) return text(JSON.stringify({ content: null }));
    const content = this.p.diff.text(diffKey(path));
    pr.settled = true;
    this.drop(pr);
    return text(JSON.stringify({ content }));
  }
}

/** Gemini's 1-based cursor and the selected text for an editor state. */
export function cursorOf(state: EditorState): { line: number; character: number; selectedText: string } {
  const sel = state.selection.main;
  const line = state.doc.lineAt(sel.head);
  return { line: line.number, character: sel.head - line.from + 1, selectedText: state.sliceDoc(sel.from, sel.to) };
}

/** The open files for ide/contextUpdate, most recently focused first; the
 * active one carries the cursor and selection. The backend drops files
 * outside the project and keeps 10. */
export function contextFiles(
  open: { path: string; active: boolean }[],
  focused: ReadonlyMap<string, number>,
  active: { line: number; character: number; selectedText: string } | null,
): GeminiFile[] {
  const files = open.map((e) => {
    const f: GeminiFile = { path: e.path, timestamp: focused.get(e.path) ?? 0, isActive: false, line: 0, character: 0, selectedText: '' };
    if (e.active && active) Object.assign(f, { isActive: true, ...active });
    return f;
  });
  return files.sort((a, b) => Number(b.isActive) - Number(a.isActive) || b.timestamp - a.timestamp);
}

const CONTEXT_DEBOUNCE_MS = 50;

function realPorts(): GeminiIdePorts {
  return {
    editor: editorPort(),
    disk: diskPort(),
    diff: {
      show: (r) => void openDiff({ path: r.path, mode: 'proposal', key: r.key, left: r.left, right: r.right, leftLabel: r.leftLabel, proposal: r.handlers }),
      close: (key) => closeDiff(key),
      text: (key) => proposalText(key),
    },
    report: (session, path, accepted, content) => void ideApi.geminiDiff(session, path, accepted, content).catch(() => {}),
  };
}

/** Installs the Gemini CLI side; returns the tool handler for agent.request. */
export function installGeminiIde(): GeminiIdeTools {
  const tools = new GeminiIdeTools(realPorts());
  const ed = editorPort();
  on<IDEClientGoneEvent>(Topics.ideClientGone, (e) => {
    if (e.agent === 'gemini') tools.sessionGone(e.client);
  });

  // Context: open files (by last focus), cursor and selection.
  const focused = new Map<string, number>();
  const noteFocus = (): void => {
    const path = editors.activePath.peek();
    if (path) focused.set(path, Date.now());
  };
  let timer: ReturnType<typeof setTimeout> | undefined;
  let lastSent = '';
  const flush = (): void => {
    timer = undefined;
    if (geminiClients.peek() === 0) return;
    const view = editors.activeView();
    const files = contextFiles(ed.openEditors(), focused, view && editors.activePath.peek() ? cursorOf(view.state) : null);
    const key = JSON.stringify(files);
    if (key === lastSent) return;
    lastSent = key;
    void ideApi.geminiContext(files).catch(() => {});
  };
  const schedule = (): void => {
    if (timer === undefined) timer = setTimeout(flush, CONTEXT_DEBOUNCE_MS);
  };
  editors.addExtension(() => EditorView.updateListener.of((u) => {
    if (u.selectionSet || u.focusChanged) schedule();
  }));
  editors.hooks.activeChanged.on(() => {
    noteFocus();
    schedule();
  });
  editors.hooks.opened.on(() => schedule());
  editors.hooks.closed.on((buf) => {
    focused.delete(buf.path);
    schedule();
  });
  // A new session gets the context straight away.
  on<IDEStateEvent>(Topics.ideState, (e) => {
    if (e.agent === 'gemini' && e.clients > 0) {
      lastSent = '';
      schedule();
    }
  });
  effect(() => {
    if (geminiClients() > 0) schedule();
  });
  noteFocus();
  return tools;
}
