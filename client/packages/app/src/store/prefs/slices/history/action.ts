import type { PrefsStore } from '../../store';

import { RECENT_MAX } from './initial-state';

import type { StoreSetter } from '@/store/types';

export class PrefsHistoryActionImpl {
  readonly #set: StoreSetter<PrefsStore>;

  constructor(set: StoreSetter<PrefsStore>) {
    this.#set = set;
  }

  rememberCwd = (cwd: string): void => {
    this.#set({ lastCwd: cwd });
  };

  /** 打开会话：更新 lastSession 与最近访问（去重，最多 20 条）。 */
  visit = (connectionId: string, sessionId: string): void => {
    this.#set((state) => ({
      lastSession: { ...state.lastSession, [connectionId]: sessionId },
      recentSessions: [
        { connectionId, sessionId, at: Date.now() },
        ...state.recentSessions.filter(
          (item) =>
            item.connectionId !== connectionId || item.sessionId !== sessionId,
        ),
      ].slice(0, RECENT_MAX),
    }));
  };

  /** 会话被删除或不存在：从访问记录中去掉。 */
  forget = (connectionId: string, sessionId: string): void => {
    this.#set((state) => {
      const lastSession = { ...state.lastSession };
      if (lastSession[connectionId] === sessionId)
        delete lastSession[connectionId];
      return {
        lastSession,
        recentSessions: state.recentSessions.filter(
          (item) =>
            item.connectionId !== connectionId || item.sessionId !== sessionId,
        ),
      };
    });
  };
}

export type PrefsHistoryAction = Pick<
  PrefsHistoryActionImpl,
  keyof PrefsHistoryActionImpl
>;

export const createHistorySlice = (set: StoreSetter<PrefsStore>) =>
  new PrefsHistoryActionImpl(set);
