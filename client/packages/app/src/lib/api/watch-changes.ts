import type { ApiClient } from './client';
import { ApiError } from './errors';
import type { Change, ChangesResponse } from './types';

import { logger } from '@/lib/logger';

/** 等待 ms 毫秒；signal 触发时提前返回（不抛错）。测试注入可控的实现。 */
export type Sleep = (ms: number, signal: AbortSignal) => Promise<void>;

/** 窗口是否在后台，以及它变化时的通知。 */
export interface Visibility {
  hidden(): boolean;
  subscribe(listener: () => void): () => void;
}

export type WatchState =
  /** 拿到了响应。`recovered` 表示这是一次失败之后的第一次成功。 */
  | { kind: 'live'; recovered: boolean }
  /** 请求失败，delay 毫秒后第 attempt 次重试。 */
  | { kind: 'retrying'; error: unknown; attempt: number; delay: number }
  /** token 被拒（401），循环停止，等用户改连接。 */
  | { kind: 'stopped'; error: ApiError };

export interface WatchOptions {
  client: Pick<ApiClient, 'changes'>;
  /** 实体变了：调用方去重新读对应的资源。 */
  onChanges(changes: Change[]): void;
  /** cursor 过期（`reset: true`）或服务的 seq 倒退：调用方重新加载全部视图。 */
  onReset(): void;
  onState(state: WatchState): void;
  sleep?: Sleep;
  visibility?: Visibility;
  /** 长轮询的 wait 秒数，0 到 25。 */
  wait?: number;
  /** 窗口在后台时两次请求之间至少隔多久。 */
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
}

export interface Watcher {
  stop(): void;
  /** 立即结束当前的等待（退避或后台节流），马上发下一次请求。 */
  poke(): void;
}

const DEFAULT_WAIT = 25;
const HIDDEN_INTERVAL = 60_000;
const BACKOFF = { initial: 1000, max: 30_000 };
/**
 * 服务的 seq 还是 0（从没有过变化）时，`after=0` 会被当成首次连接立即返回，挂不住；
 * 这时每隔这么久问一次，直到 seq 大于 0。
 */
export const EMPTY_INTERVAL = 5000;
/** 长轮询比 wait 多等这么久仍没有响应，按网络错误处理。 */
const GRACE = 10_000;

export class PollTimeoutError extends Error {
  constructor() {
    super('长轮询超时');
    this.name = 'PollTimeoutError';
  }
}

export const realSleep: Sleep = (ms, signal) =>
  new Promise((resolve) => {
    if (signal.aborted) {
      resolve();
      return;
    }
    const timer = setTimeout(done, ms);
    signal.addEventListener('abort', done, { once: true });
    function done() {
      clearTimeout(timer);
      signal.removeEventListener('abort', done);
      resolve();
    }
  });

export const documentVisibility: Visibility = {
  hidden: () => document.visibilityState === 'hidden',
  subscribe(listener) {
    document.addEventListener('visibilitychange', listener);
    return () => {
      document.removeEventListener('visibilitychange', listener);
    };
  },
};

function safeDispatch(label: string, fn: () => void): void {
  try {
    fn();
  } catch (error) {
    logger.error(`watchChanges ${label} 回调异常`, {
      error: error instanceof Error ? error.message : String(error),
    });
  }
}

/**
 * `GET /v1/changes` 的长轮询循环。第一次用 `after=0` 取当前 seq，之后每次用上次的 seq。
 * 失败时指数退避重试（1s 起，最多 30s）；401 停止；窗口在后台时降低频率，回到前台立即续上。
 */
export function watchChanges(options: WatchOptions): Watcher {
  const sleep = options.sleep ?? realSleep;
  const visibility = options.visibility ?? documentVisibility;
  const wait = options.wait ?? DEFAULT_WAIT;
  const hiddenInterval = options.hiddenInterval ?? HIDDEN_INTERVAL;
  const backoff = options.backoff ?? BACKOFF;
  const life = new AbortController();
  let wake = new AbortController();

  const poke = () => {
    wake.abort();
    wake = new AbortController();
  };
  const unsubscribe = visibility.subscribe(() => {
    if (!visibility.hidden()) poke();
  });

  const pause = async (ms: number) => {
    const signal = wake.signal;
    await sleep(ms, AbortSignal.any([signal, life.signal]));
  };

  const request = async (after: number, seconds: number) => {
    const attempt = new AbortController();
    const stopTimer = new AbortController();
    const state = { timedOut: false };
    void sleep(
      (seconds * 1000 || 0) + GRACE,
      AbortSignal.any([stopTimer.signal, life.signal]),
    ).then(() => {
      if (stopTimer.signal.aborted || life.signal.aborted) return;
      state.timedOut = true;
      attempt.abort();
    });
    try {
      return await options.client.changes(
        after,
        seconds,
        AbortSignal.any([attempt.signal, life.signal]),
      );
    } catch (error) {
      if (state.timedOut) throw new PollTimeoutError();
      throw error;
    } finally {
      stopTimer.abort();
    }
  };

  const isAborted = () => life.signal.aborted;

  void (async () => {
    let after: number | null = null;
    let failures = 0;
    while (!isAborted()) {
      let response: ChangesResponse;
      try {
        // 首次连接和失败之后的第一次用 wait=0：服务一恢复就立即知道，不用等满一次长轮询。
        response = await request(
          after ?? 0,
          after === null || failures > 0 ? 0 : wait,
        );
      } catch (error) {
        if (isAborted()) return;
        if (error instanceof ApiError && error.unauthorized) {
          safeDispatch('onState', () => {
            options.onState({ kind: 'stopped', error });
          });
          return;
        }
        failures += 1;
        const delay = Math.min(
          backoff.max,
          backoff.initial * 2 ** (failures - 1),
        );
        safeDispatch('onState', () => {
          options.onState({
            kind: 'retrying',
            error,
            attempt: failures,
            delay,
          });
        });
        await pause(delay);
        continue;
      }

      if (isAborted()) return;
      const previousAfter = after;
      const recovered = failures > 0;
      failures = 0;
      // 先推进游标，再隔离派发回调：下游回调异常绝不触发假断线死循环。
      after = response.seq;

      safeDispatch('onState', () => {
        options.onState({ kind: 'live', recovered });
      });

      if (previousAfter !== null) {
        if (
          response.reset ||
          response.seq < previousAfter ||
          (previousAfter === 0 && response.seq > 0)
        ) {
          safeDispatch('onReset', () => {
            options.onReset();
          });
        } else if (response.changes.length) {
          safeDispatch('onChanges', () => {
            options.onChanges(response.changes);
          });
        }
      }

      if (visibility.hidden()) await pause(hiddenInterval);
      else if (after === 0) await pause(EMPTY_INTERVAL);
    }
  })();

  return {
    stop() {
      life.abort();
      unsubscribe();
    },
    poke,
  };
}
