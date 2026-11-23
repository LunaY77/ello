import type { ShellStore } from '../../store';
import { initialActivityState } from '../activity/initial-state';

import {
  initialConnection,
  type ConnectionView,
  type OfflineReason,
} from './initial-state';

import type { Health } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellConnectionActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #patch(patch: Partial<ConnectionView>): void {
    this.#set((state) => ({ connection: { ...state.connection, ...patch } }));
  }

  /** 开始一次新的连接：清掉上一次连接的全部数据。 */
  beginConnection = (): void => {
    this.#set({
      connection: initialConnection,
      sessions: {},
      lists: {},
      transcripts: {},
      outgoing: {},
      drafts: {},
      ...initialActivityState,
    });
  };

  markLive = (): void => {
    this.#patch({
      phase: 'live',
      reason: null,
      error: null,
      attempt: 0,
      retryIn: null,
      everLive: true,
    });
  };

  markOffline = (
    reason: OfflineReason,
    error: ErrorView,
    attempt: number,
    retryIn: number,
  ): void => {
    this.#patch({ phase: 'offline', reason, error, attempt, retryIn });
  };

  markUnauthorized = (error: ErrorView): void => {
    this.#patch({
      phase: 'unauthorized',
      reason: null,
      error,
      retryIn: null,
    });
  };

  setHealth = (health: Health): void => {
    this.#patch({ health });
  };
}

export type ShellConnectionAction = Pick<
  ShellConnectionActionImpl,
  keyof ShellConnectionActionImpl
>;

export const createConnectionSlice = (set: StoreSetter<ShellStore>) =>
  new ShellConnectionActionImpl(set);
