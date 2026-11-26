import { EMPTY_DRAFTS } from './slices/drafts/initial-state';
import type { ShellStore } from './store';

export const shellSelectors = {
  connection: (state: ShellStore) => state.connection,
  health: (state: ShellStore) => state.connection.health,
  outgoing: (state: ShellStore) => state.outgoing,
  drafts: (id: string) => (state: ShellStore) =>
    state.drafts[id] ?? EMPTY_DRAFTS,
};
