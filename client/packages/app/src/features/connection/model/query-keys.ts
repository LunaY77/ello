import type {
  OutboxQuery,
  RunQuery,
  SessionQuery,
  TimerQuery,
} from '@/lib/api';

export const queryKeys = {
  health: () => ['health'] as const,
  sessions: (query: Omit<SessionQuery, 'cursor'> = {}) =>
    ['sessions', query] as const,
  session: (id: string) => ['session', id] as const,
  transcript: (id: string) => ['transcript', id] as const,
  raw: (id: string) => ['raw', id] as const,
  sessionOutbox: (id: string) => ['sessionOutbox', id] as const,
  runs: (query: Omit<RunQuery, 'cursor'> = {}) => ['runs', query] as const,
  timers: (query: Omit<TimerQuery, 'cursor'> = {}) =>
    ['timers', query] as const,
  timersPaged: (query: Omit<TimerQuery, 'cursor'> = {}) =>
    ['timers', 'paged', query] as const,
  outbox: (query: Omit<OutboxQuery, 'cursor'> = {}) =>
    ['outbox', query] as const,
  approvals: (kind: 'pending' | 'history') => ['approvals', kind] as const,
  approvalById: (id: number) => ['approval', id] as const,
  agents: () => ['agents'] as const,
  models: () => ['models'] as const,
  workbench: () => ['workbench'] as const,
  memoryList: () => ['memory', 'list'] as const,
  memoryTopic: (name: string) => ['memory', 'topic', name] as const,
  instructions: () => ['memory', 'instructions'] as const,
  dreamRuns: () => ['memory', 'dream'] as const,
};
