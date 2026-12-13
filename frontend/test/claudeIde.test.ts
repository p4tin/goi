// @vitest-environment happy-dom
import { EditorSelection, EditorState } from '@codemirror/state';
import { describe, expect, it, vi } from 'vitest';

vi.mock('../src/editor/install', () => ({ editors: undefined }));
vi.mock('../src/lib/api', () => ({ ideApi: {}, on: () => () => {}, Topics: {} }));
vi.mock('../src/git/diffView', () => ({ openDiff: vi.fn(), closeDiff: vi.fn() }));
vi.mock('../src/agent/ports', () => ({ diskPort: vi.fn(), editorPort: vi.fn(), idePort: vi.fn() }));
vi.mock('../src/views/projectTree', () => ({ treeMenuContributors: [] }));
vi.mock('../src/editor/languages', () => ({ languageIdFor: () => 'go' }));

import { ClaudeIdeTools, fileUrl, mentionLines, pathFromUrl, selectionOf } from '../src/agent/claudeIde';
import type { ClaudeIdePorts, IdeResult } from '../src/agent/claudeIde';
import type { ProposalHandlers } from '../src/git/diffView';
import type { DiagnosticItem } from '../src/agent/tools';
import type { IDESelection } from '../src/lib/api';

class World {
  disk = new Map<string, string>();
  buffers = new Map<string, { text: string; dirty: boolean }>();
  active = '/p/a.go';
  sel: IDESelection | null = null;
  diags: DiagnosticItem[] = [];
  diffs = new Map<string, { path: string; left: string; right: string; leftLabel: string; handlers: ProposalHandlers }>();
  selected: [string, number, number][] = [];
  saved: string[] = [];

  ports(): ClaudeIdePorts {
    return {
      editor: {
        buffer: (path) => {
          const b = this.buffers.get(path);
          return b ? { path, text: () => b.text, dirty: b.dirty, readOnly: false } : null;
        },
        openEditors: () => [...this.buffers].map(([path, b]) => ({ path, dirty: b.dirty, active: path === this.active })),
        open: async (path) => {
          if (!this.buffers.has(path)) {
            const t = this.disk.get(path);
            if (t === undefined) return false;
            this.buffers.set(path, { text: t, dirty: false });
          }
          this.active = path;
          return true;
        },
        save: async (path) => {
          this.saved.push(path);
          const b = this.buffers.get(path);
          if (b) b.dirty = false;
          return true;
        },
      },
      disk: { read: async (p) => this.disk.get(p) ?? null },
      ide: { projectRoot: () => '/p', diagnostics: () => this.diags },
      diff: {
        show: (r) => void this.diffs.set(r.key, r),
        // closing a tab calls onClose, as diffView does
        close: (key) => {
          const d = this.diffs.get(key);
          this.diffs.delete(key);
          d?.handlers.onClose();
        },
      },
      selection: () => this.sel,
      select: (path, from, to) => void this.selected.push([path, from, to]),
      languageId: () => 'go',
    };
  }
}

const textOf = (r: IdeResult): string => r.content.map((c) => c.text).join('|');
const jsonOf = (r: IdeResult): any => JSON.parse(r.content[0].text);
const tick = (): Promise<void> => new Promise((r) => setTimeout(r, 0));

function setup(): { w: World; tools: ClaudeIdeTools } {
  const w = new World();
  w.disk.set('/p/a.go', 'package a\n');
  w.buffers.set('/p/a.go', { text: 'package a\n\nfunc A() {}\n', dirty: true });
  return { w, tools: new ClaudeIdeTools(w.ports()) };
}

const diffArgs = (name: string, path = '/p/a.go', contents = 'package a\n\nfunc B() {}\n') => ({ old_file_path: path, new_file_path: path, new_file_contents: contents, tab_name: name });

describe('Claude Code openDiff', () => {
  it('accepts with the edited right side', async () => {
    const { w, tools } = setup();
    const p = tools.call('c1', 'openDiff', diffArgs('t1'));
    await tick();
    const d = w.diffs.get('claude:t1')!;
    expect(d.left).toBe('package a\n\nfunc A() {}\n'); // the buffer, unsaved edits included
    expect(d.right).toContain('func B');
    expect(d.leftLabel).toBe('Current');
    d.handlers.onAccept('edited by the user');
    expect((await p).content).toEqual([{ type: 'text', text: 'FILE_SAVED' }, { type: 'text', text: 'edited by the user' }]);
    expect(tools.openProposals()).toEqual([]);
  });

  it('rejects, and reports a closed tab', async () => {
    const { w, tools } = setup();
    const p1 = tools.call('c1', 'openDiff', diffArgs('t1'));
    await tick();
    w.diffs.get('claude:t1')!.handlers.onReject();
    expect(textOf(await p1)).toBe('DIFF_REJECTED');
    const p2 = tools.call('c1', 'openDiff', diffArgs('t2'));
    await tick();
    w.diffs.get('claude:t2')!.handlers.onClose();
    expect(textOf(await p2)).toBe('TAB_CLOSED');
  });

  it('shows a new file against an empty left side', async () => {
    const { w, tools } = setup();
    void tools.call('c1', 'openDiff', diffArgs('n', '/p/new.go', 'package n\n'));
    await tick();
    expect(w.diffs.get('claude:n')).toMatchObject({ left: '', leftLabel: 'New file' });
  });

  it('closes by tab name, all at once, on reconnects and when replaced', async () => {
    const { w, tools } = setup();
    const a = tools.call('c1', 'openDiff', diffArgs('a'));
    const b = tools.call('c1', 'openDiff', diffArgs('b'));
    const c = tools.call('c2', 'openDiff', diffArgs('c'));
    await tick();
    expect(textOf(await tools.call('c1', 'close_tab', { tab_name: 'a' }))).toBe('TAB_CLOSED');
    expect(textOf(await a)).toBe('TAB_CLOSED');
    expect(w.diffs.has('claude:a')).toBe(false);
    expect(textOf(await tools.call('c1', 'close_tab', { tab_name: 'nope' }))).toBe('TAB_CLOSED');

    tools.clientGone('c2');
    expect(textOf(await c)).toBe('TAB_CLOSED');
    expect(tools.openProposals()).toEqual(['b']);

    // Same tab name again: the old call ends, the new one is shown.
    const b2 = tools.call('c1', 'openDiff', diffArgs('b', '/p/a.go', 'second'));
    expect(textOf(await b)).toBe('TAB_CLOSED');
    await tick();
    expect(w.diffs.get('claude:b')!.right).toBe('second');
    const d = tools.call('c1', 'openDiff', diffArgs('d'));
    await tick();
    expect(textOf(await tools.call('c1', 'closeAllDiffTabs', {}))).toBe('CLOSED_2_DIFF_TABS');
    expect(textOf(await b2)).toBe('TAB_CLOSED');
    expect(textOf(await d)).toBe('TAB_CLOSED');
    expect(w.diffs.size).toBe(0);
  });
});

describe('Claude Code IDE tools', () => {
  it('opens a file and selects from startText to endText', async () => {
    const { w, tools } = setup();
    w.disk.set('/p/b.go', 'package b\n\nfunc Hello() {\n\treturn\n}\n');
    expect(textOf(await tools.call('c1', 'openFile', { filePath: '/p/b.go', startText: 'func Hello', endText: 'return' }))).toBe('Opened file: /p/b.go');
    const doc = w.buffers.get('/p/b.go')!.text;
    expect(w.selected).toEqual([['/p/b.go', doc.indexOf('func Hello'), doc.indexOf('return') + 'return'.length]]);
    const bg = jsonOf(await tools.call('c1', 'openFile', { filePath: '/p/b.go', startText: 'package', selectToEndOfLine: true, makeFrontmost: false }));
    expect(bg).toEqual({ success: true, filePath: '/p/b.go', languageId: 'go', lineCount: 6 });
    expect(w.selected[1]).toEqual(['/p/b.go', 0, 'package b'.length]);
    await expect(tools.call('c1', 'openFile', { filePath: '/p/missing.go' })).rejects.toThrow(/cannot open/);
  });

  it('reports the current and latest selection', async () => {
    const { w, tools } = setup();
    expect(jsonOf(await tools.call('c1', 'getCurrentSelection', {}))).toEqual({ success: false, message: 'No active editor found' });
    expect(jsonOf(await tools.call('c1', 'getLatestSelection', {}))).toEqual({ success: false, message: 'No selection available' });
    const sel = { filePath: '/p/a.go', text: 'func', startLine: 2, startChar: 0, endLine: 2, endChar: 4 };
    tools.noteSelection(sel);
    w.sel = { ...sel, text: '', endChar: 0 };
    expect(jsonOf(await tools.call('c1', 'getCurrentSelection', {}))).toMatchObject({ success: true, text: '', selection: { isEmpty: true } });
    expect(jsonOf(await tools.call('c1', 'getLatestSelection', {}))).toEqual({
      success: true, text: 'func', filePath: '/p/a.go', fileUrl: 'file:///p/a.go',
      selection: { start: { line: 2, character: 0 }, end: { line: 2, character: 4 }, isEmpty: false },
    });
  });

  it('lists editors and workspace folders', async () => {
    const { tools } = setup();
    expect(jsonOf(await tools.call('c1', 'getOpenEditors', {}))).toEqual({ tabs: [{ uri: 'file:///p/a.go', isActive: true, label: 'a.go', languageId: 'go', isDirty: true }] });
    expect(jsonOf(await tools.call('c1', 'getWorkspaceFolders', {}))).toEqual({ success: true, folders: [{ name: 'p', uri: 'file:///p', path: '/p' }], rootPath: '/p' });
  });

  it('groups diagnostics by file, 0-based, optionally for one uri', async () => {
    const { w, tools } = setup();
    w.diags = [
      { path: '/p/a.go', line: 3, column: 6, severity: 'error', source: 'compiler', message: 'undefined: x' },
      { path: '/p/b.go', line: 1, column: 1, severity: 'hint', source: 'lint', message: 'meh' },
    ];
    const all = jsonOf(await tools.call('c1', 'getDiagnostics', {}));
    expect(all).toHaveLength(2);
    expect(all[0]).toEqual({ uri: 'file:///p/a.go', diagnostics: [{ message: 'undefined: x', severity: 'Error', range: { start: { line: 2, character: 5 }, end: { line: 2, character: 5 } }, source: 'compiler' }] });
    const one = jsonOf(await tools.call('c1', 'getDiagnostics', { uri: 'file:///p/b.go' }));
    expect(one).toEqual([{ uri: 'file:///p/b.go', diagnostics: [expect.objectContaining({ severity: 'Hint' })] }]);
  });

  it('checks dirty state and saves', async () => {
    const { w, tools } = setup();
    expect(jsonOf(await tools.call('c1', 'checkDocumentDirty', { filePath: '/p/a.go' }))).toEqual({ success: true, filePath: '/p/a.go', isDirty: true, isUntitled: false });
    expect(jsonOf(await tools.call('c1', 'checkDocumentDirty', { filePath: '/p/x.go' }))).toEqual({ success: false, message: 'Document not open: /p/x.go' });
    expect(jsonOf(await tools.call('c1', 'saveDocument', { filePath: '/p/a.go' }))).toMatchObject({ success: true, saved: true });
    expect(w.saved).toEqual(['/p/a.go']);
    expect(jsonOf(await tools.call('c1', 'saveDocument', { filePath: '/p/x.go' }))).toMatchObject({ success: false });
    await expect(tools.call('c1', 'executeCode', { code: '1' })).rejects.toThrow(/unknown tool/);
  });
});

describe('Claude Code selection helpers', () => {
  it('uses 0-based lines and UTF-16 characters', () => {
    const doc = 'héllo 😀 wörld\nsecond line\n';
    const from = doc.indexOf('wörld');
    const to = doc.indexOf('line') + 4;
    const state = EditorState.create({ doc, selection: EditorSelection.single(from, to) });
    expect(selectionOf(state, '/p/a.txt')).toEqual({ filePath: '/p/a.txt', text: 'wörld\nsecond line', startLine: 0, startChar: 9, endLine: 1, endChar: 11 });
  });

  it('turns a selection into @-mention lines', () => {
    const s = (sl: number, sc: number, el: number, ec: number): IDESelection => ({ filePath: '/p', text: 'x', startLine: sl, startChar: sc, endLine: el, endChar: ec });
    expect(mentionLines(s(2, 0, 2, 0))).toBeNull();
    expect(mentionLines(s(2, 0, 5, 3))).toEqual([2, 5]);
    expect(mentionLines(s(2, 0, 5, 0))).toEqual([2, 4]); // whole lines selected
  });

  it('converts paths and file URLs', () => {
    expect(fileUrl('/Users/me/my proj/a#b.go')).toBe('file:///Users/me/my%20proj/a%23b.go');
    expect(pathFromUrl('file:///Users/me/my%20proj/a%23b.go')).toBe('/Users/me/my proj/a#b.go');
    expect(fileUrl('C:\\src\\a.go')).toBe('file:///C:/src/a.go');
    expect(pathFromUrl('file:///C:/src/a.go')).toBe('C:\\src\\a.go');
  });
});
