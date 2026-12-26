import type { ApiClient, GlobalStreamHandlers } from './client';
import { ApiError, isAbort } from './errors';
import type { ChangeEvent, GlobalDeltaEvent } from './types';

import { logger } from '@/lib/logger';

/** 等待 ms 毫秒；signal 触发时提前返回（不抛错）。测试注入可控的实现。 */
export type Sleep = (ms: number, signal: AbortSignal) => Promise<void>;

/** 窗口是否在后台，以及它变化时的通知。 */
export interface Visibility {
  hidden(): boolean;
  subscribe(listener: () => void): () => void;
}

export type WatchState =
  /** 拿到了实时流或兜底响应。`recovered` 表示这是一次失败之后的第一次成功。 */
  | { kind: 'live'; recovered: boolean }
  /** 连接失败，delay 毫秒后第 attempt 次重试。 */
  | { kind: 'retrying'; error: unknown; attempt: number; delay: number }
  /** token 被拒（401），循环停止，等用户改连接。 */
  | { kind: 'stopped'; error: ApiError };

export interface WatchOptions {
  client: Pick<ApiClient, 'streamGlobalEvents' | 'listChanges'>;
  /** 初始游标（通常来自 `GET /v1/bootstrap` 的 `latest_change_seq`）。 */
  initialSeq?: number;
  /** 收到增量变更事件（SSE Delta 或兜底 `/v1/events/changes` 批量转换）。 */
  onDeltas(deltas: GlobalDeltaEvent[]): void;
  /** 服务端下发 `resync_required` 或游标倒退：调用方定向重拉最新快照。 */
  onReset(): void;
  onState(state: WatchState): void;
  sleep?: Sleep;
  visibility?: Visibility;
  /** 窗口在后台时断流后的重连间隔。 */
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
}

export interface Watcher {
  stop(): void;
  /** 立即结束当前退避等待并重连。 */
  poke(): void;
}

const HIDDEN_INTERVAL = 30_000;
const BACKOFF = { initial: 1000, max: 30_000 };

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
    logger.error(`watchChanges ${label} callback failed`, {
      error: error instanceof Error ? error.message : String(error),
    });
  }
}

function changeEventToDelta(item: ChangeEvent): GlobalDeltaEvent {
  const op: GlobalDeltaEvent['op'] =
    item.action === 'created' ||
    item.action === 'updated' ||
    item.action === 'deleted' ||
    item.action === 'revoked' ||
    item.action === 'state_changed' ||
    item.action === 'activity' ||
    item.action === 'command' ||
    item.action === 'navigate'
      ? item.action
      : 'updated';
  const scope: Record<string, string> = {};
  for (const [k, v] of Object.entries(item.scope)) {
    if (typeof v === 'string') scope[k] = v;
  }
  return {
    seq: item.seq,
    event: 'entity.changed',
    entity: item.entity,
    entity_id: item.entity_id,
    op,
    revision: item.revision ?? null,
    payload: item.patch,
    scope,
    at: item.created_at,
  };
}

/**
 * 通道一实时同步循环：主通道为 `GET /v1/events/stream`（Global Delta SSE + `Last-Event-ID`），
 * 断流或首次补偿时自动通过 `GET /v1/events/changes` 兜底追平，失败按指数退避重连，401 停止。
 */
export function watchChanges(options: WatchOptions): Watcher {
  const sleep = options.sleep ?? realSleep;
  const visibility = options.visibility ?? documentVisibility;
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

  const isAborted = () => life.signal.aborted;

  void (async () => {
    let lastSeq = options.initialSeq ?? 0;
    let failures = 0;

    const catchUpViaChanges = async (): Promise<boolean> => {
      try {
        const res = await options.client.listChanges(
          { after: lastSeq, limit: 200 },
          life.signal,
        );
        if (isAborted()) return false;
        const recovered = failures > 0;
        failures = 0;
        safeDispatch('onState', () => {
          options.onState({ kind: 'live', recovered });
        });
        if (res.resync_required || res.latest_seq < lastSeq) {
          lastSeq = res.latest_seq;
          safeDispatch('onReset', () => {
            options.onReset();
          });
        } else {
          if (res.items.length > 0) {
            const deltas = res.items.map(changeEventToDelta);
            lastSeq = Math.max(lastSeq, res.latest_seq);
            safeDispatch('onDeltas', () => {
              options.onDeltas(deltas);
            });
          } else {
            lastSeq = Math.max(lastSeq, res.latest_seq);
          }
        }
        return true;
      } catch (error) {
        if (isAbort(error) || isAborted()) return false;
        if (error instanceof ApiError && error.unauthorized) {
          safeDispatch('onState', () => {
            options.onState({ kind: 'stopped', error });
          });
          life.abort();
          return false;
        }
        return false;
      }
    };

    while (!isAborted()) {
      const streamState = { opened: false };
      const handlers: GlobalStreamHandlers = {
        onOpen: () => {
          streamState.opened = true;
          const recovered = failures > 0;
          failures = 0;
          safeDispatch('onState', () => {
            options.onState({ kind: 'live', recovered });
          });
        },
        onFrame: (frame) => {
          if (isAborted()) return;
          if (frame.kind === 'resync') {
            lastSeq = frame.data.latest_seq;
            safeDispatch('onReset', () => {
              options.onReset();
            });
            return;
          }
          if (frame.data.seq <= lastSeq) return;
          lastSeq = frame.data.seq;
          safeDispatch('onDeltas', () => {
            options.onDeltas([frame.data]);
          });
        },
      };

      try {
        await options.client.streamGlobalEvents(
          lastSeq > 0 ? lastSeq : undefined,
          handlers,
          life.signal,
        );
        if (isAborted()) return;
        // 服务端优雅断开 SSE（如超时或排水）或未正常打开即返回时，均先通过 changes 补拉防漏事件
        const ok = await catchUpViaChanges();
        if (isAborted()) return;
        if (!ok && !streamState.opened) failures += 1;
      } catch (error) {
        if (isAbort(error) || isAborted()) return;
        if (error instanceof ApiError && error.unauthorized) {
          safeDispatch('onState', () => {
            options.onState({ kind: 'stopped', error });
          });
          return;
        }
        // SSE 失败时尝试 `/v1/events/changes` 兜底（兼容非流式环境或代理中断）
        const fallbackOk = await catchUpViaChanges();
        if (isAborted()) return;
        if (!fallbackOk) {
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
      }

      if (isAborted()) return;
      const pauseMs = visibility.hidden()
        ? hiddenInterval
        : Math.min(backoff.max, backoff.initial * 2 ** Math.max(0, failures));
      await pause(pauseMs);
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
