import type { InfiniteData, QueryClient } from '@tanstack/react-query';

import { queryKeys } from './query-keys';
import { markTranscriptFullResync } from './transcript-resync';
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
import type {
  AttributedBrowserHandoffEvent,
  BrowserHandoffReason,
} from '@/lib/desktop';
import { logger } from '@/lib/logger';
import { getStreamBufferActions } from '@/store/stream-buffer';

export interface LiveSessionBrowserHandoff extends AttributedBrowserHandoffEvent {
  inbox_item_id?: string | null;
  run_id?: string | null;
  at: string;
}

function readOptionalAttributionString(
  payload: Record<string, unknown>,
  key: string,
): string | undefined {
  const value = payload[key];
  if (typeof value !== 'string') return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed : undefined;
}

function readOptionalAttributionBytes(
  payload: Record<string, unknown>,
  key: string,
): number | undefined {
  const value = payload[key];
  return typeof value === 'number' && Number.isFinite(value) && value >= 0
    ? value
    : undefined;
}

const VALID_HANDOFF_REASONS = new Set<BrowserHandoffReason>([
  'passkey',
  'captcha',
  'login',
  'payment',
  'permission',
  'other',
]);

function parseHandoffReason(raw: unknown): BrowserHandoffReason {
  if (typeof raw === 'string') {
    const lower = raw.trim().toLowerCase();
    if (VALID_HANDOFF_REASONS.has(lower as BrowserHandoffReason)) {
      return lower as BrowserHandoffReason;
    }
    if (lower.includes('captcha') || lower.includes('turnstile')) {
      return 'captcha';
    }
    if (lower.includes('passkey') || lower.includes('webauthn')) {
      return 'passkey';
    }
    if (
      lower.includes('login') ||
      lower.includes('auth') ||
      lower.includes('2fa') ||
      lower.includes('otp') ||
      lower.includes('mfa')
    ) {
      return 'login';
    }
    if (lower.includes('pay') || lower.includes('checkout')) {
      return 'payment';
    }
    if (lower.includes('permission') || lower.includes('consent')) {
      return 'permission';
    }
  }
  return 'other';
}

export function sessionBrowserHandoffsQueryKey(sessionId: string) {
  return ['session', sessionId, 'browser-handoffs'] as const;
}

export function browserTabHandoffQueryKey(browserTabId: string) {
  return ['browser-handoff-by-tab', browserTabId] as const;
}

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
                  markTranscriptFullResync(this.#opts.queryClient, sessionId);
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
          logger.warn('Session SSE disconnected unexpectedly', {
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
        this.#handleTerminalRunEvent(sessionId, event, true);
        break;
      }
      case 'tool.finished': {
        // 流式运行期间草稿与工具执行结果已由 stream-buffer 实时消费，待终态/通知事件统一拉取落盘记录，
        // 避免单轮连续多工具调用触发 N 次 `records` 重拉风暴。
        break;
      }
      case 'system.notice': {
        const noticeCode =
          typeof event.payload.code === 'string' ? event.payload.code : '';
        void qc.invalidateQueries({
          queryKey: queryKeys.transcript(sessionId),
        });
        void qc.invalidateQueries({
          queryKey: queryKeys.session(sessionId),
        });
        if (
          noticeCode === 'bot.create_offer.resolved' ||
          noticeCode === 'bot.soul_proposal' ||
          noticeCode === 'bot.soul_proposal.resolved'
        ) {
          void qc.invalidateQueries({ queryKey: ['inbox'] });
          void qc.invalidateQueries({ queryKey: queryKeys.bots() });
          void qc.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        }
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
        const browserTabId =
          typeof event.payload.browser_tab_id === 'string'
            ? event.payload.browser_tab_id.trim()
            : '';
        if (browserTabId) {
          const reason = parseHandoffReason(
            event.payload.reason ?? event.payload.category,
          );
          const origin =
            typeof event.payload.origin === 'string'
              ? event.payload.origin.trim()
              : '';
          const message =
            typeof event.payload.message === 'string'
              ? event.payload.message.trim()
              : undefined;
          const inboxItemId =
            typeof event.payload.inbox_item_id === 'string' &&
            event.payload.inbox_item_id.trim()
              ? event.payload.inbox_item_id.trim()
              : null;
          const category = readOptionalAttributionString(
            event.payload,
            'category',
          );
          const reasonLabel = readOptionalAttributionString(
            event.payload,
            'reason_label',
          );
          const triggerAction = readOptionalAttributionString(
            event.payload,
            'trigger_action',
          );
          const triggerSelector = readOptionalAttributionString(
            event.payload,
            'trigger_selector',
          );
          const initiatedByBotId = readOptionalAttributionString(
            event.payload,
            'initiated_by_bot_id',
          );
          const rawBotName = readOptionalAttributionString(
            event.payload,
            'initiated_by_bot_name',
          );
          const initiatedByBotName = rawBotName
            ? rawBotName.replace(/^@+/, '')
            : undefined;
          const domain = readOptionalAttributionString(event.payload, 'domain');
          const filename = readOptionalAttributionString(
            event.payload,
            'filename',
          );
          const sizeBytes = readOptionalAttributionBytes(
            event.payload,
            'size_bytes',
          );
          const attribution = {
            ...(category ? { category } : {}),
            ...(reasonLabel ? { reason_label: reasonLabel } : {}),
            ...(triggerAction ? { trigger_action: triggerAction } : {}),
            ...(triggerSelector ? { trigger_selector: triggerSelector } : {}),
            ...(initiatedByBotId
              ? { initiated_by_bot_id: initiatedByBotId }
              : {}),
            ...(initiatedByBotName
              ? { initiated_by_bot_name: initiatedByBotName }
              : {}),
            ...(domain ? { domain } : {}),
            ...(filename ? { filename } : {}),
            ...(sizeBytes !== undefined ? { size_bytes: sizeBytes } : {}),
          };
          const item: LiveSessionBrowserHandoff = {
            browser_tab_id: browserTabId,
            reason,
            origin,
            ...(message ? { message } : {}),
            ...attribution,
            inbox_item_id: inboxItemId,
            run_id: event.run_id ?? null,
            at: event.at,
          };
          qc.setQueryData<LiveSessionBrowserHandoff[]>(
            sessionBrowserHandoffsQueryKey(sessionId),
            (prev) => {
              const list = prev ? [...prev] : [];
              const existingIdx = list.findIndex(
                (entry) =>
                  (inboxItemId && entry.inbox_item_id === inboxItemId) ||
                  entry.browser_tab_id === browserTabId,
              );
              if (existingIdx >= 0) {
                list[existingIdx] = item;
                return list;
              }
              return [...list, item];
            },
          );
          qc.setQueryData<AttributedBrowserHandoffEvent>(
            browserTabHandoffQueryKey(browserTabId),
            {
              browser_tab_id: browserTabId,
              reason,
              origin,
              ...(message ? { message } : {}),
              ...attribution,
            },
          );
        }
        void qc.invalidateQueries({ queryKey: ['inbox'] });
        void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
        break;
      }
      case 'workbench.command': {
        const cachedSession = qc.getQueryData<Session>(
          queryKeys.session(sessionId),
        );
        const normalizedPayload: Record<string, unknown> =
          event.payload.session_id === undefined
            ? { ...event.payload, session_id: sessionId }
            : event.payload;
        const result = dispatchWorkbenchCommand(normalizedPayload, {
          fallbackBotId: cachedSession?.bot_id ?? null,
          fallbackBotName: cachedSession?.bot_name ?? null,
          fallbackSessionId: sessionId,
        });
        const commandId =
          typeof event.payload.command_id === 'string'
            ? event.payload.command_id.trim()
            : '';
        if (commandId && !result.deduped) {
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
        const cachedSession = qc.getQueryData<Session>(
          queryKeys.session(sessionId),
        );
        const clearOnError = (prev: Session): Session => {
          if (!prev.active_run) return prev;
          if (event.run_id && prev.active_run.id !== event.run_id) {
            return prev;
          }
          return { ...prev, active_run: null };
        };
        qc.setQueryData<Session>(queryKeys.session(sessionId), (prev) =>
          prev ? clearOnError(prev) : prev,
        );
        this.#patchSessionLists(sessionId, clearOnError);
        void qc.invalidateQueries({
          queryKey: queryKeys.transcript(sessionId),
        });
        void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
        void qc.invalidateQueries({ queryKey: ['sessions'] });
        void qc.invalidateQueries({ queryKey: ['bots'] });
        void qc.invalidateQueries({ queryKey: queryKeys.bootstrap() });
        if (cachedSession?.bot_id) {
          void qc.invalidateQueries({
            queryKey: queryKeys.botDetail(cachedSession.bot_id),
          });
        }
        break;
      }
      default: {
        if ((event.event as string) === 'run.activity') {
          this.#handleTerminalRunEvent(sessionId, event, false);
        }
        break;
      }
    }
  }

  #handleTerminalRunEvent(
    sessionId: string,
    event: SessionStreamEvent,
    preserveInterruptedStatus: boolean,
  ): void {
    const qc = this.#opts.queryClient;
    const status =
      typeof event.payload.status === 'string'
        ? event.payload.status.trim()
        : typeof event.payload.state === 'string'
          ? event.payload.state.trim()
          : '';
    if (!TERMINAL_RUN_STATES.has(status)) {
      return;
    }
    const cachedSession = qc.getQueryData<Session>(
      queryKeys.session(sessionId),
    );
    const clearActiveRun = (prev: Session): Session => {
      if (!prev.active_run) return prev;
      if (event.run_id && prev.active_run.id !== event.run_id) {
        return prev;
      }
      if (preserveInterruptedStatus && status === 'interrupted') {
        return {
          ...prev,
          active_run: { ...prev.active_run, status: 'interrupted' },
        };
      }
      return { ...prev, active_run: null };
    };
    // 立即收敛本地会话及会话列表缓存的 active_run，并刷新 ['bots']，避免侧栏残留“运行中”。
    qc.setQueryData<Session>(queryKeys.session(sessionId), (prev) =>
      prev ? clearActiveRun(prev) : prev,
    );
    this.#patchSessionLists(sessionId, clearActiveRun);
    void qc.invalidateQueries({
      queryKey: queryKeys.transcript(sessionId),
    });
    void qc.invalidateQueries({ queryKey: queryKeys.session(sessionId) });
    void qc.invalidateQueries({ queryKey: ['sessions'] });
    void qc.invalidateQueries({ queryKey: ['bots'] });
    void qc.invalidateQueries({ queryKey: queryKeys.bootstrap() });
    if (cachedSession?.bot_id) {
      void qc.invalidateQueries({
        queryKey: queryKeys.botDetail(cachedSession.bot_id),
      });
    }
  }

  #patchSessionLists(
    sessionId: string,
    updater: (session: Session) => Session,
  ): void {
    type PageShape = { items: Session[] };
    this.#opts.queryClient.setQueriesData<unknown>(
      { queryKey: ['sessions'] },
      (prev: unknown) => {
        if (!prev || typeof prev !== 'object') return prev;
        if (
          'pages' in prev &&
          Array.isArray((prev as InfiniteData<PageShape>).pages)
        ) {
          const inf = prev as InfiniteData<PageShape>;
          return {
            ...inf,
            pages: inf.pages.map((p) => ({
              ...p,
              items: p.items.map((s) => (s.id === sessionId ? updater(s) : s)),
            })),
          };
        }
        if ('items' in prev && Array.isArray((prev as PageShape).items)) {
          const page = prev as PageShape;
          return {
            ...page,
            items: page.items.map((s) => (s.id === sessionId ? updater(s) : s)),
          };
        }
        return prev;
      },
    );
  }
}
