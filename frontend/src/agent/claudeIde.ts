// Claude Code IDE integration, the frontend half. The backend
// (internal/claudeide via rpc/ide.go) lets a `claude` in this window's
// terminals connect; its tool calls arrive as agent.request kind "ide" and
// are answered here: proposed edits open as diffs to accept, edit or reject;
// selection, open editors, diagnostics, dirty/save. Selection changes and
// "Send Selection to AI Agent" (an @-mention for Claude) go back through
// IDEService.
// IDE_TOOL_NAMES must match internal/rpc/idetools.go.

import { EditorView } from '@codemirror/view';
import type { EditorState } from '@codemirror/state';
import { project } from '../app/state';
import type { Workbench } from '../app/workbench';
import { baseName } from '../editor/buffer';
import { editors } from '../editor/install';
import { languageIdFor } from '../editor/languages';
import { closeDiff, openDiff } from '../git/diffView';
import type { ProposalHandlers } from '../git/diffView';
import { ideApi, on, Topics } from '../lib/api';
import type { IDEClientGoneEvent, IDESelection, IDEStateEvent } from '../lib/api';
import { commands } from '../lib/commands';
import { treeMenuContributors } from '../views/projectTree';
import { claudeClients, geminiClients } from './agentClients';
import { diskPort, editorPort, idePort } from './ports';
import type { DiagnosticItem, DiskPort, EditorPort, IdePort } from './tools';

export const IDE_TOOL_NAMES = [
  'openDiff',
  'close_tab',
  'closeAllDiffTabs',
  'openFile',
  'getCurrentSelection',
  'getLatestSelection',
  'getOpenEditors',
  'getWorkspaceFolders',
  'getDiagnostics',
  'checkDocumentDirty',
  'saveDocument',
] as const;

export type IdeToolName = (typeof IDE_TOOL_NAMES)[number];

/** An MCP tool result as Claude Code expects it. */
export interface IdeResult {
  content: { type: 'text'; text: string }[];
}

export interface DiffPort {
  show(req: { key: string; path: string; left: string; right: string; leftLabel: string; handlers: ProposalHandlers }): void;
  close(key: string): void;
}

export interface ClaudeIdePorts {
  editor: Pick<EditorPort, 'buffer' | 'openEditors' | 'open' | 'save'>;
  disk: Pick<DiskPort, 'read'>;
  ide: Pick<IdePort, 'projectRoot' | 'diagnostics'>;
  diff: DiffPort;
  /** The active editor's selection (0-based lines, UTF-16 characters). */
  selection(): IDESelection | null;
  /** Selects [from, to) (document offsets) in path's editor. */
  select(path: string, from: number, to: number): void;
  languageId(path: string): string;
}

/** file:// URL for an OS path. */
export function fileUrl(path: string): string {
  let p = path.replace(/\\/g, '/');
  if (/^[A-Za-z]:/.test(p)) p = '/' + p;
  return 'file://' + encodeURI(p).replace(/[?#]/g, encodeURIComponent);
}

/** OS path for a file:// URL (the inverse of fileUrl). */
export function pathFromUrl(uri: string): string {
  if (!uri.startsWith('file://')) return uri;
  const p = decodeURIComponent(uri.slice('file://'.length).replace(/^[^/]*/, ''));
  return /^\/[A-Za-z]:/.test(p) ? p.slice(1).replace(/\//g, '\\') : p;
}

/** The selection of state as Claude Code's selection_changed describes it. */
export function selectionOf(state: EditorState, path: string): IDESelection {
  const sel = state.selection.main;
  const a = state.doc.lineAt(sel.from);
  const b = state.doc.lineAt(sel.to);
  return {
    filePath: path,
    text: state.sliceDoc(sel.from, sel.to),
    startLine: a.number - 1,
    startChar: sel.from - a.from,
    endLine: b.number - 1,
    endChar: sel.to - b.from,
  };
}

/** The lines a selection covers for an @-mention (0-based, inclusive); a
 * selection ending at the start of a line doesn't include that line. */
export function mentionLines(sel: IDESelection): [number, number] | null {
  if (sel.startLine === sel.endLine && sel.startChar === sel.endChar) return null;
  const end = sel.endChar === 0 && sel.endLine > sel.startLine ? sel.endLine - 1 : sel.endLine;
  return [sel.startLine, end];
}

function selectionJSON(sel: IDESelection): Record<string, unknown> {
  return {
    success: true,
    text: sel.text,
    filePath: sel.filePath,
    fileUrl: fileUrl(sel.filePath),
    selection: {
      start: { line: sel.startLine, character: sel.startChar },
      end: { line: sel.endLine, character: sel.endChar },
      isEmpty: sel.startLine === sel.endLine && sel.startChar === sel.endChar,
    },
  };
}

const text = (s: string): IdeResult => ({ content: [{ type: 'text', text: s }] });
const json = (v: unknown): IdeResult => text(JSON.stringify(v));

const SEVERITY: Record<DiagnosticItem['severity'], string> = { error: 'Error', warning: 'Warning', info: 'Information', hint: 'Hint' };

type Args = Record<string, unknown>;
const str = (a: Args, k: string): string => (typeof a[k] === 'string' ? (a[k] as string) : '');

interface Proposal {
  client: string;
  settle(r: IdeResult): void;
}

/** Answers Claude Code's IDE tool calls. */
export class ClaudeIdeTools {
  private proposals = new Map<string, Proposal>();
  private latest: IDESelection | null = null;

  constructor(private p: ClaudeIdePorts) {}

  /** Remembers the last non-empty selection (getLatestSelection). */
  noteSelection(sel: IDESelection | null): void {
    if (sel && sel.text) this.latest = sel;
  }

  /** Open proposals' tab names (tests). */
  openProposals(): string[] {
    return [...this.proposals.keys()];
  }

  async call(client: string, name: string, args: Args): Promise<IdeResult> {
    switch (name as IdeToolName) {
      case 'openDiff':
        return this.openDiff(client, args);
      case 'close_tab':
        this.closeProposal(str(args, 'tab_name'));
        return text('TAB_CLOSED');
      case 'closeAllDiffTabs': {
        const names = [...this.proposals.keys()];
        for (const n of names) this.closeProposal(n);
        return text(`CLOSED_${names.length}_DIFF_TABS`);
      }
      case 'openFile':
        return this.openFile(args);
      case 'getCurrentSelection': {
        const sel = this.p.selection();
        return json(sel ? selectionJSON(sel) : { success: false, message: 'No active editor found' });
      }
      case 'getLatestSelection': {
        const sel = this.p.selection();
        const best = sel && sel.text ? sel : (this.latest ?? sel);
        return json(best ? selectionJSON(best) : { success: false, message: 'No selection available' });
      }
      case 'getOpenEditors':
        return json({
          tabs: this.p.editor.openEditors().map((e) => ({
            uri: fileUrl(e.path),
            isActive: e.active,
            label: baseName(e.path),
            languageId: this.p.languageId(e.path),
            isDirty: e.dirty,
          })),
        });
      case 'getWorkspaceFolders': {
        const root = this.p.ide.projectRoot();
        return json({ success: true, folders: root ? [{ name: baseName(root), uri: fileUrl(root), path: root }] : [], rootPath: root });
      }
      case 'getDiagnostics':
        return json(this.diagnostics(str(args, 'uri')));
      case 'checkDocumentDirty': {
        const path = str(args, 'filePath');
        const buf = this.p.editor.buffer(path);
        return json(buf ? { success: true, filePath: path, isDirty: buf.dirty, isUntitled: false } : { success: false, message: `Document not open: ${path}` });
      }
      case 'saveDocument': {
        const path = str(args, 'filePath');
        if (!this.p.editor.buffer(path)) return json({ success: false, message: `Document not open: ${path}` });
        const saved = await this.p.editor.save(path);
        return json(saved ? { success: true, filePath: path, saved: true, message: 'Document saved successfully' } : { success: false, filePath: path, message: 'The document was not saved' });
      }
    }
    throw new Error(`unknown tool ${name}`);
  }

  /** Settles and closes the proposals of a disconnected client. */
  clientGone(client: string): void {
    for (const [name, pr] of [...this.proposals]) if (pr.client === client) this.closeProposal(name);
  }

  private closeProposal(name: string): void {
    const pr = this.proposals.get(name);
    if (!pr) return;
    pr.settle(text('TAB_CLOSED'));
    this.p.diff.close(diffKey(name));
  }

  private async openDiff(client: string, args: Args): Promise<IdeResult> {
    const path = str(args, 'new_file_path');
    const oldPath = str(args, 'old_file_path') || path;
    const name = str(args, 'tab_name') || path;
    // The same tab name again replaces the open proposal.
    this.closeProposal(name);
    const buf = this.p.editor.buffer(oldPath);
    let left = buf ? buf.text() : await this.p.disk.read(oldPath);
    const isNew = left === null;
    left ??= '';
    return new Promise<IdeResult>((resolve) => {
      let done = false;
      const pr: Proposal = {
        client,
        settle: (r) => {
          if (done) return;
          done = true;
          if (this.proposals.get(name) === pr) this.proposals.delete(name);
          resolve(r);
        },
      };
      this.proposals.set(name, pr);
      this.p.diff.show({
        key: diffKey(name),
        path,
        left,
        right: str(args, 'new_file_contents'),
        leftLabel: isNew ? 'New file' : 'Current',
        handlers: {
          onAccept: (t) => pr.settle({ content: [{ type: 'text', text: 'FILE_SAVED' }, { type: 'text', text: t }] }),
          onReject: () => pr.settle(text('DIFF_REJECTED')),
          onClose: () => pr.settle(text('TAB_CLOSED')),
        },
      });
    });
  }

  private async openFile(args: Args): Promise<IdeResult> {
    const path = str(args, 'filePath');
    if (!(await this.p.editor.open(path))) throw new Error(`cannot open ${path}`);
    const start = str(args, 'startText');
    const doc = this.p.editor.buffer(path)?.text() ?? '';
    if (start) {
      const from = doc.indexOf(start);
      if (from >= 0) {
        const endText = str(args, 'endText');
        let to = from + start.length;
        if (endText) {
          const e = doc.indexOf(endText, to);
          if (e >= 0) to = e + endText.length;
        }
        if (args.selectToEndOfLine === true) {
          const nl = doc.indexOf('\n', to);
          to = nl < 0 ? doc.length : nl;
        }
        this.p.select(path, from, to);
      }
    }
    if (args.makeFrontmost === false) {
      return json({ success: true, filePath: path, languageId: this.p.languageId(path), lineCount: doc.split('\n').length });
    }
    return text(`Opened file: ${path}`);
  }

  private diagnostics(uri: string): unknown[] {
    const only = uri ? pathFromUrl(uri) : '';
    const byPath = new Map<string, unknown[]>();
    for (const d of this.p.ide.diagnostics()) {
      if (only && d.path !== only) continue;
      const pos = { line: Math.max(0, d.line - 1), character: Math.max(0, d.column - 1) };
      const list = byPath.get(d.path) ?? [];
      list.push({ message: d.message, severity: SEVERITY[d.severity], range: { start: pos, end: pos }, source: d.source });
      byPath.set(d.path, list);
    }
    return [...byPath].map(([path, diagnostics]) => ({ uri: fileUrl(path), diagnostics }));
  }
}

const diffKey = (tabName: string): string => `claude:${tabName}`;

function realPorts(): ClaudeIdePorts {
  const ide = idePort();
  return {
    editor: editorPort(),
    disk: diskPort(),
    ide,
    diff: {
      show: (r) => void openDiff({ path: r.path, mode: 'proposal', key: r.key, left: r.left, right: r.right, leftLabel: r.leftLabel, proposal: r.handlers }),
      close: (key) => closeDiff(key),
    },
    selection: () => {
      const path = editors.activePath.peek();
      const view = editors.activeView();
      return path && view ? selectionOf(view.state, path) : null;
    },
    select: (path, from, to) => {
      const view = editors.buffers.get(path)?.views.values().next().value as EditorView | undefined;
      if (!view) return;
      const n = view.state.doc.length;
      view.dispatch({ selection: { anchor: Math.min(from, n), head: Math.min(to, n) }, effects: EditorView.scrollIntoView(Math.min(from, n), { y: 'center' }) });
    },
    languageId: (path) => languageIdFor(path),
  };
}

const SELECTION_DEBOUNCE_MS = 150;

/** What "Send Selection to AI Agent" can reach (terminalAgent.ts). */
export interface MentionTargets {
  focusClaude(): boolean;
  focusGemini(): boolean;
  /** Opens the default agent's terminal. */
  openDefault(): Promise<unknown>;
}

/** Installs the Claude Code IDE side; returns the tool handler for agent.request. */
export function installClaudeIde(wb: Workbench, targets: MentionTargets): ClaudeIdeTools {
  const ports = realPorts();
  const tools = new ClaudeIdeTools(ports);

  let clients = claudeClients.peek();
  on<IDEStateEvent>(Topics.ideState, (e) => {
    if (e.agent !== 'claude') return;
    if (e.clients > clients) lastSent = ''; // a new client: tell it where we are
    clients = e.clients;
    schedule();
  });
  on<IDEClientGoneEvent>(Topics.ideClientGone, (e) => {
    if (e.agent === 'claude') tools.clientGone(e.client);
  });

  // Selection tracking.
  let timer: ReturnType<typeof setTimeout> | undefined;
  let lastSent = '';
  const flush = (): void => {
    timer = undefined;
    const sel = ports.selection();
    tools.noteSelection(sel);
    if (!sel || claudeClients.peek() === 0) return;
    const key = JSON.stringify(sel);
    if (key === lastSent) return;
    lastSent = key;
    void ideApi.selection(sel).catch(() => {});
  };
  function schedule(): void {
    if (timer === undefined) timer = setTimeout(flush, SELECTION_DEBOUNCE_MS);
  }
  editors.addExtension(() => EditorView.updateListener.of((u) => {
    if (u.selectionSet || u.focusChanged) schedule();
  }));
  editors.hooks.activeChanged.on(() => schedule());

  // @-mentions (Claude), or Gemini, which already sees the selection.
  const mention = async (path: string, lines: [number, number] | null, fromEditor: boolean): Promise<void> => {
    let sent = false;
    try {
      sent = await ideApi.atMention(path, lines?.[0] ?? -1, lines?.[1] ?? -1);
    } catch (err) {
      wb.notifications.push({ id: 'claude.mention', level: 'warn', title: 'Cannot send to Claude Code', body: err instanceof Error ? err.message : String(err) });
      return;
    }
    if (sent) {
      targets.focusClaude();
      return;
    }
    if (fromEditor && geminiClients.peek() > 0) {
      targets.focusGemini();
      wb.notifications.push({ id: 'claude.mention', level: 'info', title: 'Gemini CLI sees your selection', body: 'Refer to it as "the selection" in your prompt.' });
      return;
    }
    wb.notifications.push({
      id: 'claude.mention',
      level: 'info',
      title: 'No agent is connected to this window',
      body: 'Opening an AI Agent terminal. Send the selection again once it has started.',
    });
    await targets.openDefault();
  };
  const hasProject = (): boolean => !!project.peek();
  commands.register({
    id: 'claude.mention',
    title: 'Send Selection to AI Agent',
    category: 'Code',
    when: () => hasProject() && !!editors.activeView(),
    run: async () => {
      const sel = ports.selection();
      if (sel) await mention(sel.filePath, mentionLines(sel), true);
    },
  });
  treeMenuContributors.push((row) =>
    row.isDir || !hasProject() ? [] : [{ label: 'Send to Claude Code', run: () => void mention(row.path, null, false) }],
  );
  return tools;
}
