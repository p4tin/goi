// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest';

vi.mock('../src/editor/install', () => ({ editors: undefined }));
vi.mock('../src/lib/api', () => ({ agentApi: {}, files: {}, gitApi: {}, ideApi: {}, on: () => () => {}, Topics: {}, terminalApi: {} }));

import { promptBlocks } from '../src/agent/view';

const ctx = {
  file: { path: '/p/release.yml', text: 'name: release\n' },
  selection: { path: '/p/release.yml', startLine: 59, endLine: 59, text: 'PRODUCT: x' },
  embedded: true,
};

describe('prompt blocks', () => {
  it('adds the selection and the file to a message', () => {
    const { blocks, labels } = promptBlocks('explain this', ctx);
    expect(blocks.map((b) => b.type)).toEqual(['text', 'text', 'resource']);
    expect(labels).toEqual(['release.yml:59', 'release.yml']);
  });
  it('sends a slash command on its own', () => {
    // The agent joins text blocks: "/model" + "Selected code…" was no
    // longer a command.
    const { blocks, labels } = promptBlocks('/model', ctx);
    expect(blocks).toEqual([{ type: 'text', text: '/model', uri: '', name: '', mimeType: '' }]);
    expect(labels).toEqual([]);
    expect(promptBlocks('  /compact keep the plan', ctx).blocks).toHaveLength(1);
  });
});
