// @vitest-environment happy-dom
import { describe, expect, it, vi } from 'vitest';

vi.mock('../src/lib/api', () => ({ ideApi: {}, on: () => () => {}, Topics: {}, terminalApi: {} }));

import { connectedLabel } from '../src/agent/agentClients';
import { AGENT_CLIS, agentClis, agentMenu, agentStatus, defaultAgentCli } from '../src/agent/terminalAgent';

describe('AI Agent terminals', () => {
  it('offers Claude Code, Gemini CLI and Codex', () => {
    expect(AGENT_CLIS.map((c) => c.command)).toEqual(['claude', 'gemini', 'codex']);
  });
  it('follows ai.defaultAgent and falls back to Claude Code', () => {
    expect(defaultAgentCli('gemini', AGENT_CLIS).name).toBe('Gemini CLI');
    expect(defaultAgentCli('codex', AGENT_CLIS).command).toBe('codex');
    expect(defaultAgentCli('', AGENT_CLIS).id).toBe('claude');
    expect(defaultAgentCli('my-custom-acp-agent', AGENT_CLIS).id).toBe('claude');
  });
  it('adds terminal agents from ai.terminalAgents, as the backend does', () => {
    const clis = agentClis({ pi: 'pi', copilot: ' copilot --additional-mcp-config @{mcpConfig} ', codex: 'codex --profile work', empty: ' ', ' ': 'x' });
    expect(clis.map((c) => c.id)).toEqual(['claude', 'gemini', 'codex', 'copilot', 'pi']);
    expect(clis[2]).toMatchObject({ name: 'Codex', command: 'codex --profile work' });
    expect(clis[2].custom).toBeUndefined();
    expect(clis[3]).toEqual({ id: 'copilot', name: 'copilot', command: 'copilot --additional-mcp-config @{mcpConfig}', custom: true });
    expect(AGENT_CLIS[2].command).toBe('codex'); // the built-ins aren't changed
    expect(defaultAgentCli('pi', clis).id).toBe('pi');
    expect(agentClis(null)).toEqual(AGENT_CLIS);
  });
  it('the ✦ menu lists every agent, then Codex in the chat', () => {
    const opened: string[] = [];
    const chats: string[] = [];
    const items = agentMenu(agentClis({ pi: 'pi' }), (c) => opened.push(c.id), (id) => chats.push(id));
    const labels = items.map((i) => ('separator' in i ? '—' : i.label));
    expect(labels).toEqual(['New Claude Code Terminal', 'New Gemini CLI Terminal', 'New Codex Terminal', 'New pi Terminal', '—', 'Codex in AI Agent Chat (diff review)']);
    const last = items[items.length - 1];
    if (!('separator' in last)) last.run();
    expect(chats).toEqual(['codex']);
    expect(agentMenu(AGENT_CLIS, () => {}, null)).toHaveLength(3);
  });
  it('says which agents are connected', () => {
    expect(connectedLabel({ claude: 0, gemini: 0 })).toBeNull();
    expect(agentStatus({ claude: 0, gemini: 0 }).text).toBe('✦ AI Agent');
    expect(agentStatus({ claude: 1, gemini: 0 }).text).toBe('✦ Claude Code connected');
    expect(agentStatus({ claude: 0, gemini: 1 }).text).toBe('✦ Gemini CLI connected');
    expect(agentStatus({ claude: 2, gemini: 1 }).text).toBe('✦ Claude Code (2) + Gemini CLI connected');
  });
});
