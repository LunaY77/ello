import type { ShellStore } from '../../store';

import {
  belongsTo,
  compareSessions,
  EMPTY_LIST,
  type SessionList,
} from './initial-state';

import type { Page, Session } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellSessionsActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  /** 列表开始加载：已有数据时保留，只改状态。 */
  listLoading = (key: string, more = false): void => {
    this.#set((state) => {
      const list = state.lists[key];
      return {
        lists: {
          ...state.lists,
          [key]: list
            ? more
              ? { ...list, loadingMore: true }
              : { ...list, status: list.ids.length ? list.status : 'loading' }
            : EMPTY_LIST,
        },
      };
    });
  };

  /** 翻下一页的请求被取消：清掉“正在加载”，之后还能再翻。 */
  listMoreCancelled = (key: string): void => {
    this.#set((state) => {
      const list = state.lists[key];
      if (!list?.loadingMore) return {};
      return {
        lists: { ...state.lists, [key]: { ...list, loadingMore: false } },
      };
    });
  };

  listFailed = (key: string, error: ErrorView): void => {
    this.#set((state) => {
      const list = state.lists[key] ?? EMPTY_LIST;
      return {
        lists: {
          ...state.lists,
          [key]: { ...list, status: 'error', error, loadingMore: false },
        },
      };
    });
  };

  /**
   * 收到一页。第一页（`append` 为 false）替换列表：重新读第一页时，已经翻过的后几页丢弃，
   * 由滚动再翻。后续页接在末尾，重复的 ID 去掉。
   */
  receivePage = (key: string, page: Page<Session>, append: boolean): void => {
    this.#set((state) => {
      const sessions = { ...state.sessions };
      for (const session of page.items) sessions[session.id] = session;
      const previous = state.lists[key];
      const incoming = page.items.map((session) => session.id);
      const ids = append
        ? [
            ...(previous?.ids ?? []),
            ...incoming.filter((id) => !previous?.ids.includes(id)),
          ]
        : incoming;
      const list: SessionList = {
        ids,
        nextCursor: page.next_cursor,
        status: 'ready',
        error: null,
        loadingMore: false,
      };
      return { sessions, lists: { ...state.lists, [key]: list } };
    });
  };

  /**
   * 一个会话变了：更新会话对象，并在已加载的列表里挪到按 `updated_at` 应在的位置。
   * 位置落在已加载部分之后、列表还有下一页时，先不放进来，翻页时自然出现。
   */
  upsertSession = (session: Session): void => {
    this.#set((state) => {
      const sessions = { ...state.sessions, [session.id]: session };
      const lists: Record<string, SessionList> = {};
      for (const [key, list] of Object.entries(state.lists)) {
        const rest = list.ids.filter((id) => id !== session.id);
        if (!belongsTo(key, session)) {
          lists[key] =
            rest.length === list.ids.length ? list : { ...list, ids: rest };
          continue;
        }
        let index = rest.findIndex((id) => {
          const other = sessions[id];
          return other !== undefined && compareSessions(session, other) < 0;
        });
        if (index === -1) {
          // 比已加载的都旧：还有下一页时它属于后面的页，除非它本来就在已加载部分的末尾。
          const wasLoaded = rest.length !== list.ids.length;
          if (list.nextCursor !== null && !wasLoaded) {
            lists[key] =
              rest.length === list.ids.length ? list : { ...list, ids: rest };
            continue;
          }
          index = rest.length;
        }
        const ids = [...rest.slice(0, index), session.id, ...rest.slice(index)];
        lists[key] = { ...list, ids };
      }
      return { sessions, lists };
    });
  };
}

export type ShellSessionsAction = Pick<
  ShellSessionsActionImpl,
  keyof ShellSessionsActionImpl
>;

export const createSessionsSlice = (set: StoreSetter<ShellStore>) =>
  new ShellSessionsActionImpl(set);
