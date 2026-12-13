// How many agent CLIs are connected to this window through their native IDE
// integrations (Claude Code, Gemini CLI). Set from IDEService.Status when the
// project changes and from ide.state events; read by the status item, the
// terminal tab markers and the integrations themselves.

import { project } from '../app/state';
import { ideApi, on, Topics } from '../lib/api';
import type { IDEAgent, IDEStateEvent } from '../lib/api';
import { computed, effect, signal } from '../lib/store';
import type { ReadSignal } from '../lib/store';

export type IdeClients = Record<IDEAgent, number>;

const same = (a: IdeClients, b: IdeClients): boolean => a.claude === b.claude && a.gemini === b.gemini;

export const ideClients = signal<IdeClients>({ claude: 0, gemini: 0 }, same);
export const claudeClients: ReadSignal<number> = computed(() => ideClients().claude);
export const geminiClients: ReadSignal<number> = computed(() => ideClients().gemini);

/** The status bar text for the connected agents, or null when none is. */
export function connectedLabel(c: IdeClients): string | null {
  const parts: string[] = [];
  if (c.claude) parts.push(c.claude > 1 ? `Claude Code (${c.claude})` : 'Claude Code');
  if (c.gemini) parts.push(c.gemini > 1 ? `Gemini CLI (${c.gemini})` : 'Gemini CLI');
  return parts.length ? `✦ ${parts.join(' + ')} connected` : null;
}

let installed = false;

/** Keeps ideClients current; safe to call more than once. */
export function installIdeClients(): void {
  if (installed) return;
  installed = true;
  let lastRoot = '';
  effect(() => {
    const p = project();
    if ((p?.root ?? '') === lastRoot) return;
    lastRoot = p?.root ?? '';
    ideClients.set({ claude: 0, gemini: 0 });
    if (p) {
      void ideApi
        .status()
        .then((st) => ideClients.set({ claude: st.clients, gemini: st.geminiClients }))
        .catch(() => {});
    }
  });
  on<IDEStateEvent>(Topics.ideState, (e) => ideClients.set({ ...ideClients.peek(), [e.agent]: e.clients }));
}
