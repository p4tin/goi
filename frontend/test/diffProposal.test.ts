// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest';

vi.mock('../src/editor/install', () => ({ editors: { buffers: new Map() } }));
vi.mock('../src/lib/api', () => ({ files: {}, gitApi: {} }));
vi.mock('../src/editor/languages', () => ({ languageIdFor: () => 'plain', loadLanguage: () => Promise.reject(new Error('none')) }));
vi.mock('../src/app/dialog', () => ({ confirmDialog: vi.fn() }));

import { closeDiff, openDiff, proposalText } from '../src/git/diffView';
import type { ProposalHandlers } from '../src/git/diffView';
import { setGitWorkbench } from '../src/git/state';
import type { Workbench } from '../src/app/workbench';
import { EditorView } from '@codemirror/view';

const center = document.createElement('div');
document.body.append(center);
setGitWorkbench({ center } as unknown as Workbench);

function handlers(): ProposalHandlers & { calls: string[] } {
  const calls: string[] = [];
  return { calls, onAccept: (t) => calls.push(`accept:${t}`), onReject: () => calls.push('reject'), onClose: () => calls.push('close') };
}

const open = (key: string, h: ProposalHandlers): Promise<void> =>
  openDiff({ path: '/p/a.go', mode: 'proposal', key, left: 'old\n', right: 'new\n', leftLabel: 'Current', proposal: h });

const button = (label: string): HTMLButtonElement =>
  [...center.querySelectorAll<HTMLButtonElement>('.diff-tab-body:not([hidden]) .diff-info .btn')].find((b) => b.textContent === label)!;

describe('proposal diffs', () => {
  it('accepts the edited right side once', async () => {
    const h = handlers();
    await open('claude:t1', h);
    const tab = center.querySelector('.diff-tab-proposal .run-tab-label');
    expect(tab?.textContent).toBe('✦ a.go (proposed)');
    // Edit the proposal (right side) before accepting.
    const views = [...center.querySelectorAll('.diff-tab-body:not([hidden]) .cm-editor')].map((el) => EditorView.findFromDOM(el as HTMLElement)!);
    const right = views[1];
    expect(right.state.readOnly).toBe(false);
    expect(views[0].state.readOnly).toBe(true);
    right.dispatch({ changes: { from: 0, to: right.state.doc.length, insert: 'mine\n' } });
    expect(proposalText('claude:t1')).toBe('mine\n');
    expect(proposalText('nope')).toBeNull();
    button('Accept').click();
    expect(h.calls).toEqual(['accept:mine\n']);
    expect(center.querySelector('.diff-tab-proposal')).toBeNull();
    closeDiff('claude:t1');
    expect(h.calls).toHaveLength(1);
  });

  it('rejects, and reports closing without a choice', async () => {
    const a = handlers();
    await open('claude:a', a);
    button('Reject').click();
    expect(a.calls).toEqual(['reject']);

    const b = handlers();
    await open('claude:b', b);
    (center.querySelector('.diff-tab-proposal .run-tab-close') as HTMLElement).click();
    expect(b.calls).toEqual(['close']);
  });
});
