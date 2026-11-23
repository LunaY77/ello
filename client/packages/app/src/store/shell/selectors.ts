import {
  EMPTY_SESSION_OUTBOX,
  type ActivityKey,
} from './slices/activity/initial-state';
import { EMPTY_RAW } from './slices/delegation/initial-state';
import { EMPTY_DRAFTS } from './slices/drafts/initial-state';
import { EMPTY_TOPIC } from './slices/memory/initial-state';
import { EMPTY_LIST } from './slices/sessions/initial-state';
import { EMPTY_TRANSCRIPT } from './slices/transcripts/initial-state';
import type { ShellStore } from './store';

export const shellSelectors = {
  connection: (state: ShellStore) => state.connection,
  health: (state: ShellStore) => state.connection.health,
  models: (state: ShellStore) => state.models,
  agents: (state: ShellStore) => state.agents,
  session: (id: string | null) => (state: ShellStore) =>
    id === null ? undefined : state.sessions[id],
  list: (key: string) => (state: ShellStore) => state.lists[key] ?? EMPTY_LIST,
  transcript: (id: string) => (state: ShellStore) =>
    state.transcripts[id] ?? EMPTY_TRANSCRIPT,
  outgoing: (state: ShellStore) => state.outgoing,
  activity:
    <K extends ActivityKey>(key: K) =>
    (state: ShellStore) =>
      state.activity[key],
  sessionOutbox: (id: string) => (state: ShellStore) =>
    state.sessionOutbox[id] ?? EMPTY_SESSION_OUTBOX,
  memoryList: (state: ShellStore) => state.memory.list,
  topic: (name: string) => (state: ShellStore) =>
    state.memory.topics[name] ?? EMPTY_TOPIC,
  instructions: (state: ShellStore) => state.memory.instructions,
  dream: (state: ShellStore) => state.memory.dream,
  approvals: (state: ShellStore) => state.approvals,
  drafts: (id: string) => (state: ShellStore) =>
    state.drafts[id] ?? EMPTY_DRAFTS,
  raw: (id: string) => (state: ShellStore) => state.raw[id] ?? EMPTY_RAW,
  receipt: (id: string) => (state: ShellStore) => state.receipts[id] ?? null,
  agent: (name: string | null | undefined) => (state: ShellStore) =>
    name ? state.agents.byName[name] : undefined,
};
