import { EMPTY_DRAFTS } from './slices/drafts/initial-state';
import { EMPTY_LIST } from './slices/sessions/initial-state';
import { EMPTY_TRANSCRIPT } from './slices/transcripts/initial-state';
import type { ShellStore } from './store';

export const shellSelectors = {
  connection: (state: ShellStore) => state.connection,
  health: (state: ShellStore) => state.connection.health,
  session: (id: string | null) => (state: ShellStore) =>
    id === null ? undefined : state.sessions[id],
  list: (key: string) => (state: ShellStore) => state.lists[key] ?? EMPTY_LIST,
  transcript: (id: string) => (state: ShellStore) =>
    state.transcripts[id] ?? EMPTY_TRANSCRIPT,
  outgoing: (state: ShellStore) => state.outgoing,
  drafts: (id: string) => (state: ShellStore) =>
    state.drafts[id] ?? EMPTY_DRAFTS,
};
