import type { QueryClient } from '@tanstack/react-query';

import { queryKeys } from './query-keys';
import { dispatchWorkbenchCommand } from './workbench-command-dispatcher';

import {
  ApiError,
  isAbort,
  realSleep,
  type ApiClient,
  type RecordsPage,
  type Session,
  type SessionContextStats,
  type SessionStreamEvent,
  type Sleep,
} from '@/lib/api';
import { recordPendingBrowserHandoff } from '@/lib/desktop';
import { logger } from '@/lib/logger';
import { getStreamBufferActions } from '@/store/stream-buffer';

export interface SessionStreamOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  sleep?: Sleep;
  onUnauthorized: (error: ApiError) => void;
}

const BACKOFF = { initial: 1000, max: 30_000 };

const TERMINAL_RUN_STATES = new Set([
  'completed',
  'failed',
  'cancelled',
  'interrupted',
]);

/**
 * 通道二单会话多类型复用 SSE 服务：统一支持 `native`/`claude`/`codex`/`agy` 与 `btw`，
 * 支持 `Last-Event-ID` 断点续传与上下文/队列/建议/审批实时增量更新。
 */
export class SessionStreamService {
  readonly #opts: SessionStreamOptions;
  readonly #sleep: Sleep;
  readonly #streams = new Map<string, AbortController>();
  readonly #cursors = new Map<string, number>();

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
    this.#cursors.clear();
  }

  async #run(sessionId: string, controller: AbortController): Promise<void> {
    const combined = AbortSignal.any([this.#opts.signal, controller.signal]);
    let failures = 0;

    const isAborted = () => combined.aborted;
    try {
      while (!isAborted()) {
        const frameState = { received: false };
        const lastEventId = this.#cursors.get(sessionId);
        try {
          await this.#opts.api.streamSession(
            sessionId,
            {
              onFrame: (frame) => {
                frameState.received = true;
                failures = 0;
                if (frame.kind === 'resync') {
                  this.#cursors.set(sessionId, frame.data.latest_seq);
                  getStreamBufferActions().dropOpenBuffer(sessionId);
                  void this.#opts.queryClient.invalidateQueries({
                    queryKey: queryKeys.transcript(sessionId),
                  });
                  void this.#opts.queryClient.invalidateQueries({
                    queryKey: queryKeys.session(sessionId),
                  });
                  return;
                }
                const event = frame.data;
                this.#cursors.set(sessionId, event.seq);
                this.#handleEvent(sessionId, event);
              },
            },
            combined,
            lastEventId,
          );
          if (!frameState.received) failures += 1;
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
          logger.warn('Session SSE 异常断开', {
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

  #handleEvent(sessionId: string, event: SessionStreamEvent): void {
    const qc = this.#opts.queryClient;
    const page = qc.getQueryData<RecordsPage>(queryKeys.transcript(sessionId));
    const baseline = page ? (page.last_seq ?? -1) : null;
    getStreamBufferActions().applyStreamEvent(sessionId, event, baseline);

    switch (event.event) {
      case 'run.state': {
        const status =
          typeof event.payload.status === 'string'
            ? event.payload.status
            : typeof event.payload.state === 'string'
              ? event.payload.state
              : '';
        if (TERMINAL_RUN_STATES.has(status)) {
          // 立即收敛本地会话缓存的 active_run，避免等待 refetch 期间左侧仍卡在“运行中”。
          qc.setQueryData<Session>(queryKeys.session(sessionId), (prev) => {
            if (!prev?.active_run) return prev;
            if (event.run_id && prev.active_run.id !== event.run_id) {
              return prev;
            }
            if (status === 'interrupted') {
              return {
                ...prev,
                active_run: { ...prev.active_run, status: 'interrupted' },
              };
            }
            return { ...prev, active_run: null };
          });
          void qc.invalidateQueries({
            queryKey: queryKeys.transcript(sessionId),
          });
          void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
          void qc.invalidateQueries({ queryKey: ['sessions'] });
        }
        break;
      }
      case 'tool.finished':
      case 'system.notice': {
        void qc.invalidateQueries({
          queryKey: queryKeys.transcript(sessionId),
        });
        break;
      }
      case 'context.updated': {
        const tokens =
          typeof event.payload.tokens === 'number'
            ? event.payload.tokens
            : typeof event.payload.total_tokens === 'number'
              ? event.payload.total_tokens
              : null;
        const windowSize =
          typeof event.payload.window === 'number'
            ? event.payload.window
            : typeof event.payload.context_window === 'number'
              ? event.payload.context_window
              : null;
        const breakdown =
          event.payload.breakdown && typeof event.payload.breakdown === 'object'
            ? (event.payload.breakdown as SessionContextStats['breakdown'])
            : undefined;
        if (tokens !== null) {
          qc.setQueryData<Session>(queryKeys.session(sessionId), (prev) => {
            if (!prev) return prev;
            const nextContext: SessionContextStats = {
              ...prev.context,
              prev_tokens: prev.context.tokens,
              tokens,
              window: windowSize ?? prev.context.window,
              ...(breakdown !== undefined ? { breakdown } : {}),
            };
            return { ...prev, context: nextContext };
          });
        }
        break;
      }
      case 'queue.updated': {
        void qc.invalidateQueries({
          queryKey: queryKeys.sessionQueue(sessionId),
        });
        void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
        break;
      }
      case 'suggestion.generated': {
        const suggestion =
          typeof event.payload.suggestion === 'string'
            ? event.payload.suggestion
            : typeof event.payload.text === 'string'
              ? event.payload.text
              : null;
        if (suggestion !== null) {
          qc.setQueryData<Session>(queryKeys.session(sessionId), (prev) =>
            prev ? { ...prev, last_suggestion: suggestion } : prev,
          );
        }
        break;
      }
      case 'approval.requested':
      case 'approval.resolved': {
        void qc.invalidateQueries({ queryKey: ['inbox'] });
        void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
        break;
      }
      case 'browser.handoff_required': {
        void qc.invalidateQueries({ queryKey: ['inbox'] });
        const rawTabId =
          typeof event.payload.browser_tab_id === 'string'
            ? event.payload.browser_tab_id.trim()
            : '';
        const rawOrigin =
          typeof event.payload.origin === 'string'
            ? event.payload.origin.trim()
            : '';
        if (rawTabId.startsWith('btab_')) {
          const rawReason =
            typeof event.payload.reason === 'string'
              ? event.payload.reason
              : 'other';
          const validReason =
            rawReason === 'passkey' ||
            rawReason === 'captcha' ||
            rawReason === 'login' ||
            rawReason === 'payment' ||
            rawReason === 'permission'
              ? rawReason
              : 'other';
          recordPendingBrowserHandoff({
            browser_tab_id: rawTabId,
            reason: validReason,
            origin: rawOrigin || 'unknown',
            inbox_item_id:
              typeof event.payload.inbox_item_id === 'string'
                ? event.payload.inbox_item_id
                : null,
            message:
              typeof event.payload.message === 'string'
                ? event.payload.message
                : null,
          });
          const cachedSession = qc.getQueryData<Session>(
            queryKeys.session(sessionId),
          );
          dispatchWorkbenchCommand(
            {
              action: 'open_tab',
              tab_kind: 'browser',
              browser_tab_id: rawTabId,
              pane: 'secondary',
              focus: true,
            },
            { fallbackBotId: cachedSession?.bot_id ?? null },
          );
        }
        if (typeof window !== 'undefined') {
          window.dispatchEvent(
            new CustomEvent('ello:browser-handoff-required', {
              detail: event.payload,
            }),
          );
        }
        break;
      }
      case 'browser.agent_cursor': {
        if (typeof window !== 'undefined') {
          window.dispatchEvent(
            new CustomEvent('ello:browser-agent-cursor', {
              detail: event.payload,
            }),
          );
        }
        break;
      }
      case 'workbench.command': {
        const cachedSession = qc.getQueryData<Session>(
          queryKeys.session(sessionId),
        );
        const result = dispatchWorkbenchCommand(event.payload, {
          fallbackBotId: cachedSession?.bot_id ?? null,
        });
        const commandId =
          typeof event.payload.command_id === 'string'
            ? event.payload.command_id.trim()
            : '';
        if (commandId) {
          void this.#opts.api
            .ackWorkbenchCommand({
              command_id: commandId,
              status: result.applied ? 'layout_applied' : 'ignored',
            })
            .catch(() => {
              // 后端未开启或已超时的回执静默降级，不阻塞会话流。
            });
        }
        break;
      }
      case 'error': {
        qc.setQueryData<Session>(queryKeys.session(sessionId), (prev) => {
          if (!prev?.active_run) return prev;
          if (event.run_id && prev.active_run.id !== event.run_id) {
            return prev;
          }
          return { ...prev, active_run: null };
        });
        void qc.invalidateQueries({
          queryKey: queryKeys.transcript(sessionId),
        });
        void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
        void qc.invalidateQueries({ queryKey: ['sessions'] });
        break;
      }
      default:
        break;
    }
  }
}
