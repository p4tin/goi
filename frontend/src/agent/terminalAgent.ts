// AI Agent terminals, as in GoLand/PyCharm: a button opens a terminal tab in
// the project that runs an agent's own CLI in the user's shell, connected to
// this window's IDE tools over MCP (the backend's TerminalService.OpenAgent
// writes the agent's MCP config). Built in: claude, gemini, codex; more come
// from the ai.terminalAgents setting (Pi, Copilot CLI, …). Claude Code and
// Gemini CLI also connect natively (claudeIde.ts, geminiIde.ts). The chat
// window (view.ts) is the ACP alternative, and Codex's route to diff review.

import { showMenu } from '../app/menu';
import type { MenuItem } from '../app/menu';
import { project, settings } from '../app/state';
import type { Workbench } from '../app/workbench';
import { terminalApi } from '../lib/api';
import { commands } from '../lib/commands';
import { effect } from '../lib/store';
import { connectedLabel, ideClients } from './agentClients';
import { iconButton } from '../run/icons';
import { addTerminalButton, focusTerminal, newTerminal } from '../terminal/terminal';

export interface AgentCli {
  id: string;
  name: string;
  /** The program (the backend adds the IDE's MCP config when it types it). */
  command: string;
  /** From ai.terminalAgents. */
  custom?: boolean;
}

export const AGENT_CLIS: AgentCli[] = [
  { id: 'claude', name: 'Claude Code', command: 'claude' },
  { id: 'gemini', name: 'Gemini CLI', command: 'gemini' },
  { id: 'codex', name: 'Codex', command: 'codex' },
];

/** The built-in CLIs plus ai.terminalAgents (id = command line), as the
 * backend's agent.CLIs lists them: custom ids sorted, a built-in id only
 * overrides that CLI's command. */
export function agentClis(custom: Record<string, string | undefined> | null | undefined = settings.peek()?.ai?.terminalAgents): AgentCli[] {
  const out = AGENT_CLIS.map((c) => ({ ...c }));
  const extra: AgentCli[] = [];
  for (const [rawId, rawCmd] of Object.entries(custom ?? {})) {
    const id = rawId.trim();
    const cmd = (rawCmd ?? '').trim();
    if (!id || !cmd) continue;
    const builtin = out.find((c) => c.id === id);
    if (builtin) builtin.command = cmd;
    else extra.push({ id, name: id, command: cmd, custom: true });
  }
  extra.sort((a, b) => (a.id < b.id ? -1 : a.id > b.id ? 1 : 0));
  return [...out, ...extra];
}

/** The CLI for ai.defaultAgent, else Claude Code. */
export function defaultAgentCli(pref = settings.peek()?.ai?.defaultAgent ?? '', clis = agentClis()): AgentCli {
  return clis.find((c) => c.id === pref) ?? clis[0];
}

/** Opens or focuses agent terminals by CLI id (used by the IDE integrations). */
export interface AgentTerminals {
  open(id: string): Promise<string | null>;
  /** Opens the default agent's terminal. */
  openDefault(): Promise<string | null>;
  /** Focuses the newest live terminal of that agent; false when none. */
  focus(id: string): boolean;
}

/** The ✦ menu: a terminal per CLI, then Codex in the chat (its route to
 * diff review, as in JetBrains IDEs). */
export function agentMenu(clis: AgentCli[], open: (cli: AgentCli) => void, chat: ((id: string) => void) | null): MenuItem[] {
  const items: MenuItem[] = clis.map((cli) => ({ label: `New ${cli.name} Terminal`, run: () => open(cli) }));
  if (chat) items.push({ separator: true }, { label: 'Codex in AI Agent Chat (diff review)', run: () => chat('codex') });
  return items;
}

/** Status item text and tooltip for the connected agents. */
export function agentStatus(c: { claude: number; gemini: number }): { text: string; title: string } {
  const label = connectedLabel(c);
  if (!label) return { text: '✦ AI Agent', title: 'Open an AI Agent terminal (right-click to choose the agent)' };
  return { text: label, title: 'Connected: proposed edits open here as diffs, and the agent sees your open files and selection. Click to show its terminal.' };
}

export function installAgentTerminals(wb: Workbench, openChat: ((agentId: string) => void) | null = null): AgentTerminals {
  const hasProject = (): boolean => !!project.peek();
  const open = (cli: AgentCli): Promise<string | null> =>
    newTerminal(wb, {
      title: cli.name,
      tabClass: 'term-tab-agent',
      tabData: { agent: cli.id },
      open: async (cols, rows) => {
        const info = await terminalApi.openAgent(cols, rows, cli.id);
        if (!info.ideTools) {
          wb.notifications.push({
            id: 'agent.terminal.ide',
            level: 'info',
            title: `${cli.name} runs without the IDE tools`,
            body: 'Turn on Settings › AI › IDE Tools for Agents to let agent terminals use the editor, diagnostics, navigation and runs.',
          });
        }
        return info;
      },
    });
  const pick = (x: number, y: number): void => showMenu(x, y, agentMenu(agentClis(), (cli) => void open(cli), openChat));

  commands.register({
    id: 'agent.terminal',
    title: 'AI Agent Terminal',
    category: 'View',
    when: hasProject,
    run: async () => {
      if (!focusTerminal(wb, (t) => t.agent)) await open(defaultAgentCli());
    },
  });
  commands.register({
    id: 'agent.newTerminal',
    title: 'New AI Agent Terminal',
    category: 'Tools',
    when: hasProject,
    run: async () => void (await open(defaultAgentCli())),
  });
  // One command per CLI; custom ones follow the setting.
  const registered = new Map<string, () => void>();
  effect(() => {
    const clis = agentClis(settings()?.ai?.terminalAgents);
    const ids = new Set(clis.map((c) => c.id));
    for (const [id, unregister] of registered) {
      if (!ids.has(id)) {
        unregister();
        registered.delete(id);
      }
    }
    for (const cli of clis) {
      if (registered.has(cli.id)) continue;
      registered.set(
        cli.id,
        commands.register({
          id: `agent.terminal.${cli.id}`,
          title: `New AI Agent Terminal: ${cli.name}`,
          category: 'Tools',
          when: hasProject,
          run: async () => {
            const cur = agentClis().find((c) => c.id === cli.id);
            if (cur) await open(cur);
          },
        }),
      );
    }
  });

  const btn = iconButton('sparkle', 'New AI Agent terminal (right-click to choose the agent)', () => void open(defaultAgentCli()), 'term-agent-add');
  btn.addEventListener('contextmenu', (e) => {
    e.preventDefault();
    pick(e.clientX, e.clientY);
  });
  addTerminalButton(btn);

  const status = wb.status.add({
    id: 'agentTerminal',
    side: 'right',
    priority: 5,
    title: 'Open an AI Agent terminal (right-click to choose the agent)',
    onClick: () => void commands.runFrom('status', 'agent.terminal'),
  });
  status.addEventListener('contextmenu', (e) => {
    e.preventDefault();
    pick(e.clientX, e.clientY);
  });
  // Agents connected to this window (Claude Code / Gemini CLI IDE integrations).
  effect(() => {
    const c = ideClients();
    const st = agentStatus(c);
    status.textContent = st.text;
    status.title = st.title;
    status.classList.toggle('agent-status-connected', c.claude + c.gemini > 0);
    document.body.classList.toggle('claude-connected', c.claude > 0);
    document.body.classList.toggle('gemini-connected', c.gemini > 0);
  });

  const byId = (id: string): AgentCli | undefined => agentClis().find((c) => c.id === id);
  return {
    open: (id) => open(byId(id) ?? defaultAgentCli()),
    openDefault: () => open(defaultAgentCli()),
    focus: (id) => {
      const cli = byId(id);
      return !!cli && focusTerminal(wb, (t) => t.agent && t.title === cli.name);
    },
  };
}
