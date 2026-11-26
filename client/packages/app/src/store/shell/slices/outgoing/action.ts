import type { ShellStore } from '../../store';

import type { Outgoing } from './initial-state';

import type { RecordLine } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { SliceCreator } from '@/store/types';

export interface ShellOutgoingAction {
  putOutgoing: (item: Outgoing) => void;
  outgoingAccepted: (
    clientId: string,
    eventId: number,
    sessionId?: string,
    records?: readonly RecordLine[],
  ) => void;
  outgoingFailed: (
    clientId: string,
    error: ErrorView,
    rejected: boolean,
  ) => void;
  outgoingDropped: (clientId: string, error: ErrorView) => void;
  discardOutgoing: (clientId: string) => void;
  confirmDelivered: (records: readonly RecordLine[]) => void;
}

export function filterDeliveredOutgoing(
  outgoing: Record<string, Outgoing>,
  records: readonly RecordLine[],
): Record<string, Outgoing> {
  const delivered = new Set<string>();
  for (const line of records) {
    if (line.kind !== 'item') continue;
    const inputId = line.data.meta.input_id;
    if (inputId?.startsWith('event:')) delivered.add(inputId);
  }
  if (!delivered.size) return outgoing;
  let changed = false;
  const next: Record<string, Outgoing> = {};
  for (const [key, item] of Object.entries(outgoing)) {
    if (item.eventId !== null && delivered.has(`event:${item.eventId}`)) {
      changed = true;
      continue;
    }
    next[key] = item;
  }
  return changed ? next : outgoing;
}

export const createOutgoingSlice: SliceCreator<
  ShellStore,
  ShellOutgoingAction
> = (set) => {
  const patch = (clientId: string, update: Partial<Outgoing>) => {
    set((state) => {
      const item = state.outgoing[clientId];
      if (!item) return {};
      return {
        outgoing: { ...state.outgoing, [clientId]: { ...item, ...update } },
      };
    });
  };

  return {
    putOutgoing: (item) => {
      set((state) => {
        const existing = state.outgoing[item.clientId];
        return {
          outgoing: {
            ...state.outgoing,
            [item.clientId]: existing
              ? { ...existing, status: 'sending', error: null }
              : item,
          },
        };
      });
    },

    outgoingAccepted: (clientId, eventId, sessionId, records) => {
      set((state) => {
        const item = state.outgoing[clientId];
        if (!item) return {};
        const target = sessionId ?? item.sessionId;
        const accepted: Outgoing = {
          ...item,
          status: 'queued',
          eventId,
          error: null,
          sessionId: target,
        };
        const outgoing = { ...state.outgoing, [clientId]: accepted };
        return {
          outgoing: records
            ? filterDeliveredOutgoing(outgoing, records)
            : outgoing,
        };
      });
    },

    outgoingFailed: (clientId, error, rejected) => {
      patch(clientId, { status: rejected ? 'rejected' : 'failed', error });
    },

    outgoingDropped: (clientId, error) => {
      patch(clientId, { status: 'dropped', error });
    },

    discardOutgoing: (clientId) => {
      set((state) => {
        const { [clientId]: _removed, ...outgoing } = state.outgoing;
        return { outgoing };
      });
    },

    confirmDelivered: (records) => {
      set((state) => {
        const next = filterDeliveredOutgoing(state.outgoing, records);
        return next === state.outgoing ? {} : { outgoing: next };
      });
    },
  };
};
