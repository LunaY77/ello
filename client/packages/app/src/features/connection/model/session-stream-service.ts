import type { QueryClient } from '@tanstack/react-query';

import { queryKeys } from './query-keys';

import {
  ApiError,
  isAbort,
  realSleep,
  type ApiClient,
  type RecordsPage,
  type Sleep,
} from '@/lib/api';
import { logger } from '@/lib/logger';
import { getShellState } from '@/store/shell';

export interface SessionStreamOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  sleep?: Sleep;
  onUnauthorized: (error: ApiError) => void;
}

const BACKOFF = { initial: 1000, max: 30_000 };

/**
 * 管理每个活跃会话的 SSE 流式输出：仅在收到有效帧后复位退避，并在 `finally` 清理连接槽位。
 */
export class SessionStreamService {
  readonly #opts: SessionStreamOptions;
  readonly #sleep: Sleep;
  readonly #streams = new Map<string, AbortController>();

  constructor(options: SessionStreamOptions) {
    this.#opts = options;
    this.#sleep = options.sleep ?? realSleep;
  }

  open(sessionId: string): () => void {
    if (this.#opts.signal.aborted || this.#streams.has(sessionId)) {
      return () => {
        this.close(sessionId);
      };
    }
    const controller = new AbortController();
    this.#streams.set(sessionId, controller);
    void this.#run(sessionId, controller);
    return () => {
      this.close(sessionId);
    };
  }

  close(sessionId: string): void {
    const controller = this.#streams.get(sessionId);
    if (!controller) return;
    controller.abort();
    this.#streams.delete(sessionId);
  }

  stop(): void {
    for (const controller of this.#streams.values()) {
      controller.abort();
    }
    this.#streams.clear();
  }

  async #run(sessionId: string, controller: AbortController): Promise<void> {
    const combined = AbortSignal.any([this.#opts.signal, controller.signal]);
    let failures = 0;

    const isAborted = () => combined.aborted;
    try {
      while (!isAborted()) {
        const frame = { received: false };
        getShellState().dropOpenDraft(sessionId);
        try {
          await this.#opts.api.stream(
            sessionId,
            {
              onEvent: (event) => {
                frame.received = true;
                failures = 0;
                const page = this.#opts.queryClient.getQueryData<RecordsPage>(
                  queryKeys.transcript(sessionId),
                );
                const baseline = page ? (page.last_seq ?? -1) : null;
                getShellState().applyStreamEvent(sessionId, event, baseline);
                if (event.event === 'end') {
                  void this.#opts.queryClient.invalidateQueries({
                    queryKey: queryKeys.transcript(sessionId),
                  });
                  void this.#opts.queryClient.invalidateQueries({
                    queryKey: queryKeys.session(sessionId),
                  });
                }
              },
            },
            combined,
          );
          // 正常 EOF（例如 200 空流）：未收到有效帧时仍按退避计数，避免 1s 重连风暴。
          if (!frame.received) failures += 1;
        } catch (error) {
          if (isAbort(error) || isAborted()) return;
          if (error instanceof ApiError && error.unauthorized) {
            this.#opts.onUnauthorized(error);
            return;
          }
          if (error instanceof ApiError && error.status === 404) {
            return;
          }
          failures += 1;
          logger.warn('SSE 流式输出异常断开', {
            sessionId,
            attempt: failures,
            error: error instanceof Error ? error.message : String(error),
          });
        }

        if (isAborted()) return;
        const delay = Math.min(
          BACKOFF.max,
          BACKOFF.initial * 2 ** Math.max(0, failures - 1),
        );
        await this.#sleep(delay, combined);
      }
    } finally {
      if (this.#streams.get(sessionId) === controller) {
        this.#streams.delete(sessionId);
      }
    }
  }
}
