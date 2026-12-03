import type { ShellStore } from '../../store';

import {
  initialConnection,
  type ConnectionView,
  type OfflineReason,
} from './initial-state';

import type { Health } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { SliceCreator } from '@/store/types';

export interface ShellConnectionAction {
  beginConnection: () => void;
  markLive: () => void;
  markOffline: (
    reason: OfflineReason,
    error: ErrorView,
    attempt: number,
    retryIn: number,
    nextRetryAt?: number,
  ) => void;
  markUnauthorized: (error: ErrorView) => void;
  setHealth: (health: Health) => void;
}

export const createConnectionSlice: SliceCreator<
  ShellStore,
  ShellConnectionAction
> = (set) => {
  const patch = (update: Partial<ConnectionView>) => {
    set((state) => ({ connection: { ...state.connection, ...update } }));
  };

  return {
    beginConnection: () => {
      set({
        connection: initialConnection,
        outgoing: {},
        deliveredClientByInputId: {},
        drafts: {},
      });
    },
    markLive: () => {
      patch({
        phase: 'live',
        reason: null,
        error: null,
        attempt: 0,
        retryIn: null,
        nextRetryAt: null,
        everLive: true,
      });
    },
    markOffline: (reason, error, attempt, retryIn, nextRetryAt) => {
      patch({
        phase: 'offline',
        reason,
        error,
        attempt,
        retryIn,
        nextRetryAt: nextRetryAt ?? Date.now() + retryIn,
      });
    },
    markUnauthorized: (error) => {
      patch({
        phase: 'unauthorized',
        reason: null,
        error,
        retryIn: null,
        nextRetryAt: null,
      });
    },
    setHealth: (health) => {
      patch({ health });
    },
  };
};
