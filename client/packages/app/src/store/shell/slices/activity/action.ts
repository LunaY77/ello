import type { ShellStore } from '../../store';

import {
  EMPTY_PAGED,
  needsAttention,
  type ActivityItem,
  type ActivityKey,
  type PagedList,
} from './initial-state';

import type { OutboxRow, Timer } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';
import type { StoreSetter } from '@/store/types';

export class ShellActivityActionImpl {
  readonly #set: StoreSetter<ShellStore>;

  constructor(set: StoreSetter<ShellStore>) {
    this.#set = set;
  }

  #patch(key: ActivityKey, patch: Partial<PagedList<unknown>>): void {
    this.#set((state) => ({
      activity: {
        ...state.activity,
        [key]: { ...state.activity[key], ...patch },
      },
    }));
  }

  /** 开始读：已有数据时保留，只在什么都没有时显示“加载中”；翻页时只标记 `loadingMore`。 */
  activityLoading = (key: ActivityKey, more = false): void => {
    this.#set((state) => {
      const list = state.activity[key];
      const next = more
        ? { ...list, loadingMore: true }
        : list.items.length
          ? list
          : { ...EMPTY_PAGED };
      return { activity: { ...state.activity, [key]: next } };
    });
  };

  activityFailed = (key: ActivityKey, error: ErrorView): void => {
    this.#patch(key, { status: 'error', error, loadingMore: false });
  };

  /** 翻页的请求被取消：清掉“正在加载”，之后还能再翻。 */
  activityMoreCancelled = (key: ActivityKey): void => {
    this.#set((state) => {
      if (!state.activity[key].loadingMore) return {};
      return {
        activity: {
          ...state.activity,
          [key]: { ...state.activity[key], loadingMore: false },
        },
      };
    });
  };

  /** 收到一页。第一页替换列表；后续页接在末尾，重复的去掉。 */
  activityReceive = <K extends ActivityKey>(
    key: K,
    items: readonly ActivityItem<K>[],
    nextCursor: string | null,
    append: boolean,
  ): void => {
    this.#set((state) => {
      const previous = state.activity[key].items as readonly {
        id: string | number;
      }[];
      const incoming = items as readonly { id: string | number }[];
      const merged = append
        ? [
            ...previous,
            ...incoming.filter(
              (item) => !previous.some((known) => known.id === item.id),
            ),
          ]
        : incoming;
      return {
        activity: {
          ...state.activity,
          [key]: {
            items: merged,
            nextCursor,
            status: 'ready',
            error: null,
            loadingMore: false,
          },
        },
      };
    });
  };

  /**
   * 暂停、恢复、取消之后：用外壳返回的定时器替换已知的那一条。还在生效的在 `timers`，
   * 已结束的在 `timerHistory`（历史还没读过时不往里放，展开时会整页读到）。
   */
  upsertTimer = (timer: Timer): void => {
    this.#set((state) => placeTimer(state, timer));
  };

  /** 定时器被取消（`DELETE` 只返回 `{id, status}`）：改成已取消，不再有下一次。 */
  timerCancelled = (id: number): void => {
    this.#set((state) => {
      const { timers, timerHistory } = state.activity;
      const timer = [...timers.items, ...timerHistory.items].find(
        (item) => item.id === id,
      );
      if (!timer) return {};
      return placeTimer(state, {
        ...timer,
        status: 'cancelled',
        next_fire_at: null,
        next_fire_local: null,
      });
    });
  };

  /**
   * 核对过一行不确定的投递之后：用外壳返回的行替换各处的那一条。需要看一眼的列表里，
   * 不再是 `uncertain`、`dead` 的行移出。
   */
  upsertOutboxRow = (row: OutboxRow): void => {
    this.#set((state) => {
      const swap = (items: readonly OutboxRow[]) =>
        items.map((item) => (item.id === row.id ? { ...item, ...row } : item));
      const { activity } = state;
      const sessionOutbox = Object.fromEntries(
        Object.entries(state.sessionOutbox).map(([id, mine]) => [
          id,
          { ...mine, items: swap(mine.items) },
        ]),
      );
      return {
        activity: {
          ...activity,
          proactive: {
            ...activity.proactive,
            items: swap(activity.proactive.items),
          },
          attention: {
            ...activity.attention,
            items: needsAttention(row)
              ? swap(activity.attention.items)
              : activity.attention.items.filter((item) => item.id !== row.id),
          },
        },
        sessionOutbox,
      };
    });
  };

  sessionOutboxLoaded = (
    sessionId: string,
    items: readonly OutboxRow[],
  ): void => {
    this.#set((state) => ({
      sessionOutbox: {
        ...state.sessionOutbox,
        [sessionId]: { items, status: 'ready' },
      },
    }));
  };

  /** 读失败：已有数据时保留，没有数据时记为错误（对话视图照常显示，只是没有投递状态）。 */
  sessionOutboxFailed = (sessionId: string): void => {
    this.#set((state) => {
      const known = state.sessionOutbox[sessionId];
      if (known?.status === 'ready') return {};
      return {
        sessionOutbox: {
          ...state.sessionOutbox,
          [sessionId]: { items: known?.items ?? [], status: 'error' },
        },
      };
    });
  };

  /** 会话不再显示：丢掉它的发件箱行。 */
  clearSessionOutbox = (sessionId: string): void => {
    this.#set((state) => {
      if (!(sessionId in state.sessionOutbox)) return {};
      const { [sessionId]: _removed, ...rest } = state.sessionOutbox;
      return { sessionOutbox: rest };
    });
  };
}

function placeTimer(state: ShellStore, timer: Timer): Partial<ShellStore> {
  const { timers, timerHistory } = state.activity;
  const known =
    timers.items.some((item) => item.id === timer.id) ||
    timerHistory.items.some((item) => item.id === timer.id);
  if (!known) return {};
  const without = (list: PagedList<Timer>): readonly Timer[] =>
    list.items.filter((item) => item.id !== timer.id);
  const place = (items: readonly Timer[]): readonly Timer[] =>
    [...items, timer].sort((a, b) => b.id - a.id);
  const ended = timer.status === 'done' || timer.status === 'cancelled';
  return {
    activity: {
      ...state.activity,
      timers: {
        ...timers,
        items: ended ? without(timers) : place(without(timers)),
      },
      timerHistory: {
        ...timerHistory,
        items:
          ended && timerHistory.status === 'ready'
            ? place(without(timerHistory))
            : without(timerHistory),
      },
    },
  };
}

export type ShellActivityAction = Pick<
  ShellActivityActionImpl,
  keyof ShellActivityActionImpl
>;

export const createActivitySlice = (set: StoreSetter<ShellStore>) =>
  new ShellActivityActionImpl(set);
