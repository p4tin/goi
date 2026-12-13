// @vitest-environment happy-dom
import { EditorSelection, EditorState } from '@codemirror/state';
import { describe, expect, it, vi } from 'vitest';

vi.mock('../src/editor/install', () => ({ editors: undefined }));
vi.mock('../src/lib/api', () => ({ ideApi: {}, on: () => () => {}, Topics: {} }));
vi.mock('../src/git/diffView', () => ({ openDiff: vi.fn(), closeDiff: vi.fn(), proposalText: vi.fn() }));
vi.mock('../src/agent/ports', () => ({ diskPort: vi.fn(), editorPort: vi.fn(), idePort: vi.fn() }));
vi.mock('../src/views/projectTree', () => ({ treeMenuContributors: [] }));
vi.mock('../src/editor/languages', () => ({ languageIdFor: () => 'go' }));

import { contextFiles, cursorOf, GeminiIdeTools } from '../src/agent/geminiIde';
import type { GeminiIdePorts } from '../src/agent/geminiIde';
import type { ProposalHandlers } from '../src/git/diffView';

class World {
  disk = new Map<string, string>();
  buffers = new Map<string, string>();
  diffs = new Map<string, { path: string; left: string; right: string; leftLabel: string; handlers: ProposalHandlers; edited?: string }>();
  reports: string[] = [];

  ports(): GeminiIdePorts {
    return {
      editor: {
        buffer: (path) => {
          const t = this.buffers.get(path);
          return t === undefined ? null : { path, text: () => t, dirty: false, readOnly: false };
        },
      },
      disk: { read: async (p) => this.disk.get(p) ?? null },
      diff: {
        show: (r) => void this.diffs.set(r.key, r),
        // closing a tab calls onClose, as diffView does
        close: (key) => {
          const d = this.diffs.get(key);
          this.diffs.delete(key);
          d?.handlers.onClose();
        },
        text: (key) => {
          const d = this.diffs.get(key);
          return d ? (d.edited ?? d.right) : null;
        },
      },
      report: (session, path, accepted, content) => void this.reports.push(`${session} ${path} ${accepted ? 'accepted' : 'rejected'}${content ? ` ${content}` : ''}`),
    };
  }
}

function setup(): { w: World; tools: GeminiIdeTools } {
  const w = new World();
  w.disk.set('/p/a.go', 'package a\n');
  w.buffers.set('/p/b.go', 'package b // unsaved\n');
  return { w, tools: new GeminiIdeTools(w.ports()) };
}

const open = (tools: GeminiIdeTools, session: string, path: string, content = 'new\n') => tools.call(session, 'openDiff', { filePath: path, newContent: content });

describe('Gemini CLI openDiff', () => {
  it('opens a proposal and answers at once; Accept reports the edited text', async () => {
    const { w, tools } = setup();
    expect(await open(tools, 's1', '/p/a.go')).toEqual({ content: [] });
    const d = w.diffs.get('gemini:/p/a.go')!;
    expect(d).toMatchObject({ path: '/p/a.go', left: 'package a\n', right: 'new\n', leftLabel: 'Current' });
    d.handlers.onAccept('mine\n');
    d.handlers.onClose(); // the tab closes after Accept
    expect(w.reports).toEqual(['s1 /p/a.go accepted mine\n']);
    expect(tools.openProposals()).toEqual([]);
  });

  it('shows the unsaved buffer, and an empty "New file" side for new files', async () => {
    const { w, tools } = setup();
    await open(tools, 's1', '/p/b.go');
    expect(w.diffs.get('gemini:/p/b.go')!.left).toBe('package b // unsaved\n');
    await open(tools, 's1', '/p/new.go');
    expect(w.diffs.get('gemini:/p/new.go')).toMatchObject({ left: '', leftLabel: 'New file' });
  });

  it('Reject and closing the tab report a rejection once', async () => {
    const { w, tools } = setup();
    await open(tools, 's1', '/p/a.go');
    w.diffs.get('gemini:/p/a.go')!.handlers.onReject();
    await open(tools, 's1', '/p/b.go');
    w.ports().diff.close('gemini:/p/b.go');
    expect(w.reports).toEqual(['s1 /p/a.go rejected', 's1 /p/b.go rejected']);
  });

  it('closeDiff returns the current text without a notification', async () => {
    const { w, tools } = setup();
    await open(tools, 's1', '/p/a.go');
    w.diffs.get('gemini:/p/a.go')!.edited = 'edited\n';
    const r = await tools.call('s1', 'closeDiff', { filePath: '/p/a.go' });
    expect(JSON.parse(r.content[0].text)).toEqual({ content: 'edited\n' });
    expect(w.diffs.size).toBe(0);
    expect(w.reports).toEqual([]);
    const none = await tools.call('s1', 'closeDiff', { filePath: '/p/a.go' });
    expect(JSON.parse(none.content[0].text)).toEqual({ content: null });
  });

  it('a new diff for the same file replaces the old one', async () => {
    const { w, tools } = setup();
    await open(tools, 's1', '/p/a.go', 'one\n');
    await open(tools, 's1', '/p/a.go', 'two\n');
    // Same session: Gemini already moved on, so nothing is reported.
    expect(w.reports).toEqual([]);
    expect(w.diffs.get('gemini:/p/a.go')!.right).toBe('two\n');
    // Another session's diff is rejected for it.
    await open(tools, 's2', '/p/a.go', 'three\n');
    expect(w.reports).toEqual(['s1 /p/a.go rejected']);
    w.diffs.get('gemini:/p/a.go')!.handlers.onAccept('three\n');
    expect(w.reports).toEqual(['s1 /p/a.go rejected', 's2 /p/a.go accepted three\n']);
  });

  it('a gone session loses its diffs silently', async () => {
    const { w, tools } = setup();
    await open(tools, 's1', '/p/a.go');
    await open(tools, 's2', '/p/b.go');
    tools.sessionGone('s1');
    expect([...w.diffs.keys()]).toEqual(['gemini:/p/b.go']);
    expect(w.reports).toEqual([]);
    expect(tools.openProposals()).toEqual(['/p/b.go']);
  });

  it('rejects unknown tools', async () => {
    const { tools } = setup();
    await expect(tools.call('s1', 'executeCode', {})).rejects.toThrow('unknown tool');
  });
});

describe('Gemini CLI context', () => {
  it('gives a 1-based cursor and the selected text', () => {
    const state = EditorState.create({ doc: 'line one\nline two\n', selection: EditorSelection.range(9, 13) });
    expect(cursorOf(state)).toEqual({ line: 2, character: 5, selectedText: 'line' });
  });

  it('puts the active file first, then the most recently focused', () => {
    const focused = new Map([['/p/a.go', 10], ['/p/b.go', 30], ['/p/c.go', 20]]);
    const files = contextFiles(
      [{ path: '/p/a.go', active: true }, { path: '/p/b.go', active: false }, { path: '/p/c.go', active: false }],
      focused,
      { line: 3, character: 1, selectedText: 'x' },
    );
    expect(files.map((f) => f.path)).toEqual(['/p/a.go', '/p/b.go', '/p/c.go']);
    expect(files[0]).toMatchObject({ isActive: true, line: 3, character: 1, selectedText: 'x', timestamp: 10 });
    expect(files[1]).toMatchObject({ isActive: false, line: 0, selectedText: '' });
  });
});
