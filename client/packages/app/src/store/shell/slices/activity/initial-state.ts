import type { OutboxRow, Run, Timer } from '@/lib/api';
import type { ErrorView } from '@/lib/errors';

/** 一个跨会话的视图读到的内容：运行、定时器或发件箱行。 */
export interface PagedList<T> {
  items: readonly T[];
  nextCursor: string | null;
  status: 'loading' | 'ready' | 'error';
  error: ErrorView | null;
  loadingMore: boolean;
}

/**
 * 五个跨会话的列表：
 * - `runs`：当前和最近的运行；
 * - `timers`：还在生效的定时器（active 与 paused），读到底，不会被历史挤出去；
 * - `timerHistory`：已完成和已取消的定时器，展开“已结束”时才读，分页；
 * - `proactive`：`kind=proactive` 的发件箱行，新的在前；
 * - `attention`：需要主人看一眼的投递：`uncertain` 和 `dead` 的行，新的在前。
 */
export interface ActivityLists {
  runs: PagedList<Run>;
  timers: PagedList<Timer>;
  timerHistory: PagedList<Timer>;
  proactive: PagedList<OutboxRow>;
  attention: PagedList<OutboxRow>;
}

export type ActivityKey = keyof ActivityLists;

/** 列表里一项的类型。 */
export type ActivityItem<K extends ActivityKey> =
  ActivityLists[K] extends PagedList<infer T> ? T : never;

/** 一个会话产生的发件箱行（`GET /v1/sessions/{id}/outbox`），按 id 升序。 */
export interface SessionOutbox {
  items: readonly OutboxRow[];
  status: 'loading' | 'ready' | 'error';
}

export interface ShellActivityState {
  activity: ActivityLists;
  /** key 是会话 ID。 */
  sessionOutbox: Record<string, SessionOutbox>;
}

export const EMPTY_PAGED: PagedList<never> = {
  items: [],
  nextCursor: null,
  status: 'loading',
  error: null,
  loadingMore: false,
};

export const EMPTY_SESSION_OUTBOX: SessionOutbox = {
  items: [],
  status: 'loading',
};

export const initialActivityState: ShellActivityState = {
  activity: {
    runs: EMPTY_PAGED,
    timers: EMPTY_PAGED,
    timerHistory: EMPTY_PAGED,
    proactive: EMPTY_PAGED,
    attention: EMPTY_PAGED,
  },
  sessionOutbox: {},
};

/** `attention` 里放的投递状态。 */
export function needsAttention(row: Pick<OutboxRow, 'status'>): boolean {
  return row.status === 'uncertain' || row.status === 'dead';
}
