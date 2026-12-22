import type { InfiniteData, QueryClient } from '@tanstack/react-query';

import { messageBody, type OutgoingMessageOptions } from './outgoing-body';
import { queryKeys } from './query-keys';

import {
  ApiError,
  isAbort,
  type ApiClient,
  type Bot,
  type BotDetail,
  type BotPage,
  type RecordsPage,
  type Session,
  type SessionCreateRequest,
  type SessionListResponse,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import type { Attachment } from '@/store/composer-drafts';
import {
  getConnectionActions,
  getConnectionState,
  type Outgoing,
} from '@/store/connection';
import { getPrefsState } from '@/store/prefs';

export interface OutgoingDeliveryOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  onUnauthorized: (error: ApiError) => void;
}

const REJECTED_STATUSES = new Set([400, 403, 413, 422]);
const HOME_SESSION_ID_FROM_MSG_RE = /home session ['"]([^'"]+)['"]/i;

function extractHomeSessionIdFromError(error: ApiError): string | null {
  if (error.details && typeof error.details === 'object') {
    const rec = error.details as Record<string, unknown>;
    if (typeof rec.session_id === 'string' && rec.session_id.trim()) {
      return rec.session_id.trim();
    }
    if (typeof rec.home_session_id === 'string' && rec.home_session_id.trim()) {
      return rec.home_session_id.trim();
    }
  }
  const match = HOME_SESSION_ID_FROM_MSG_RE.exec(error.message);
  return match?.[1]?.trim() || null;
}

function findCachedHomeSessionId(
  queryClient: QueryClient,
  botId: string,
): string | null {
  const detail = queryClient.getQueryData<BotDetail>(
    queryKeys.botDetail(botId),
  );
  if (detail?.home_session_id) return detail.home_session_id;

  const botQueries = queryClient.getQueriesData<
    InfiniteData<BotPage> | { items?: Bot[] }
  >({ queryKey: queryKeys.botsRoot() });
  for (const [, data] of botQueries) {
    if (!data) continue;
    if ('pages' in data && Array.isArray(data.pages)) {
      for (const page of data.pages) {
        const matched = page.items.find((b) => b.id === botId);
        if (matched?.home_session_id) return matched.home_session_id;
      }
    } else if ('items' in data && Array.isArray(data.items)) {
      const matched = data.items.find((b) => b.id === botId);
      if (matched?.home_session_id) return matched.home_session_id;
    }
  }

  const sessionQueries = queryClient.getQueriesData<
    InfiniteData<SessionListResponse> | SessionListResponse
  >({ queryKey: queryKeys.sessionsRoot() });
  for (const [, data] of sessionQueries) {
    if (!data) continue;
    const items =
      'pages' in data && Array.isArray(data.pages)
        ? data.pages.flatMap((page) => page.items)
        : 'items' in data && Array.isArray(data.items)
          ? data.items
          : [];
    const found = items.find(
      (s) => s.bot_id === botId && s.session_kind === 'home' && !s.archived_at,
    );
    if (found) return found.id;
  }

  return null;
}

/**
 * 负责发送与重发消息（`POST /v1/sessions/{sid}/messages` + `Idempotency-Key`），
 * 维护待发队列（`outgoing`）并在 202 / 失败时推进状态。
 */
export class OutgoingDeliveryService {
  readonly #opts: OutgoingDeliveryOptions;

  constructor(options: OutgoingDeliveryOptions) {
    this.#opts = options;
  }

  async send(
    sessionId: string,
    text: string,
    attachments: readonly Attachment[] = [],
    options: OutgoingMessageOptions = {},
    existingClientId?: string,
  ): Promise<void> {
    const isAborted = () => this.#opts.signal.aborted;
    if (isAborted()) return;
    const clientId = existingClientId ?? crypto.randomUUID();
    const isQueuedSend = options.deliveryMode === 'queue';
    if (!isQueuedSend) {
      getConnectionActions().putOutgoing(
        createOutgoing(clientId, sessionId, text, attachments),
      );
    }

    try {
      const body = await messageBody(text, attachments, options);
      const result = await this.#opts.api.sendMessage(
        sessionId,
        body,
        this.#opts.signal,
        clientId,
      );
      if (isAborted()) return;
      if (
        result.delivery_mode === 'queue' ||
        Boolean(result.queue_item_id) ||
        isQueuedSend
      ) {
        getConnectionActions().discardOutgoing(clientId);
      } else {
        const page = this.#opts.queryClient.getQueryData<RecordsPage>(
          queryKeys.transcript(sessionId),
        );
        getConnectionActions().outgoingAccepted(
          clientId,
          result.input_id,
          sessionId,
          page?.records,
        );
      }
      void this.#opts.queryClient.invalidateQueries({
        queryKey: queryKeys.transcript(sessionId),
      });
      void this.#opts.queryClient.invalidateQueries({
        queryKey: queryKeys.session(sessionId),
      });
      void this.#opts.queryClient.invalidateQueries({
        queryKey: queryKeys.sessionQueue(sessionId),
      });
    } catch (error) {
      this.#handleFailure(clientId, error);
    }
  }

  async sendNew(
    createInput: SessionCreateRequest,
    text: string,
    attachments: readonly Attachment[] = [],
    options: OutgoingMessageOptions = {},
    existingClientId?: string,
  ): Promise<{ session: Session | null }> {
    const isAborted = () => this.#opts.signal.aborted;
    if (isAborted()) return { session: null };
    const clientId = existingClientId ?? crypto.randomUUID();
    const store = getConnectionActions();
    store.putOutgoing(createOutgoing(clientId, null, text, attachments));

    try {
      const session = await this.#ensureSessionForSendNew(
        createInput,
        clientId,
      );
      if (isAborted()) return { session: null };
      this.#opts.queryClient.setQueryData(
        queryKeys.session(session.id),
        session,
      );
      void this.#opts.queryClient.invalidateQueries({ queryKey: ['sessions'] });
      const body = await messageBody(text, attachments, options);
      const result = await this.#opts.api.sendMessage(
        session.id,
        body,
        this.#opts.signal,
        clientId,
      );
      if (isAborted()) return { session };
      getConnectionActions().outgoingAccepted(
        clientId,
        result.input_id,
        session.id,
      );
      void this.#opts.queryClient.invalidateQueries({
        queryKey: queryKeys.transcript(session.id),
      });
      return { session };
    } catch (error) {
      this.#handleFailure(clientId, error);
      return { session: null };
    }
  }

  async #ensureSessionForSendNew(
    createInput: SessionCreateRequest,
    clientId: string,
  ): Promise<Session> {
    const isHomeRequest =
      createInput.session_kind === 'home' && Boolean(createInput.bot_id);

    // 1. 源头阻断：Home Session 已存在于缓存时直接复用，避免盲调 POST /v1/sessions 撞 409 HOME_SESSION_EXISTS
    if (isHomeRequest && createInput.bot_id) {
      const cachedHomeId = findCachedHomeSessionId(
        this.#opts.queryClient,
        createInput.bot_id,
      );
      if (cachedHomeId) {
        const resolved = await this.#fetchSessionById(cachedHomeId);
        if (resolved && !resolved.archived_at) {
          return resolved;
        }
      }
    }

    const sanitizedInput: SessionCreateRequest = isHomeRequest
      ? {
          ...createInput,
          project_id: null,
          worktree_id: null,
        }
      : createInput;

    try {
      return await this.#opts.api.createSession(
        sanitizedInput,
        this.#opts.signal,
        `sess_${clientId}`,
      );
    } catch (error) {
      // 2. 并发/陈旧缓存防御性恢复：收到 409 HOME_SESSION_EXISTS 时解析既有主会话并透明续发
      if (
        isHomeRequest &&
        createInput.bot_id &&
        error instanceof ApiError &&
        error.status === 409 &&
        error.code === 'HOME_SESSION_EXISTS'
      ) {
        const recovered = await this.#recoverExistingHomeSession(
          createInput.bot_id,
          error,
        );
        if (recovered) {
          void this.#opts.queryClient.invalidateQueries({
            queryKey: queryKeys.botsRoot(),
          });
          void this.#opts.queryClient.invalidateQueries({
            queryKey: queryKeys.botDetail(createInput.bot_id),
          });
          return recovered;
        }
      }
      throw error;
    }
  }

  async #fetchSessionById(sessionId: string): Promise<Session | null> {
    const cached = this.#opts.queryClient.getQueryData<Session>(
      queryKeys.session(sessionId),
    );
    if (cached) return cached;
    try {
      return await this.#opts.api.getSession(sessionId, this.#opts.signal);
    } catch {
      return null;
    }
  }

  async #recoverExistingHomeSession(
    botId: string,
    error: ApiError,
  ): Promise<Session | null> {
    const idFromError = extractHomeSessionIdFromError(error);
    if (idFromError) {
      const session = await this.#fetchSessionById(idFromError);
      if (session) return session;
    }
    try {
      const bot = await this.#opts.api.getBot(botId, this.#opts.signal);
      if (bot.home_session_id) {
        const session = await this.#fetchSessionById(bot.home_session_id);
        if (session) return session;
      }
    } catch {
      // Fall through to sessions list lookup.
    }
    try {
      const page = await this.#opts.api.listSessions(
        { bot_id: botId, session_kind: 'home', include_home: true, limit: 5 },
        this.#opts.signal,
      );
      const activeHome = page.items.find(
        (s) =>
          s.bot_id === botId && s.session_kind === 'home' && !s.archived_at,
      );
      if (activeHome) return activeHome;
    } catch {
      // Return null to let caller rethrow original 409.
    }
    return null;
  }

  async retry(
    clientId: string,
    defaultBotId?: string,
  ): Promise<{ session: Session | null }> {
    const item = getConnectionState().outgoing[clientId];
    if (!item || item.status !== 'failed') return { session: null };
    if (item.sessionId) {
      await this.send(
        item.sessionId,
        item.text,
        item.attachments,
        {},
        item.clientId,
      );
      return { session: null };
    }
    if (!defaultBotId) return { session: null };
    return this.sendNew(
      { bot_id: defaultBotId, session_kind: 'project', title: '' },
      item.text,
      item.attachments,
      {},
      item.clientId,
    );
  }

  async resendDropped(clientId: string, defaultBotId?: string): Promise<void> {
    const item = getConnectionState().outgoing[clientId];
    if (!item || item.status !== 'dropped') return;
    getConnectionActions().discardOutgoing(clientId);
    if (item.sessionId) {
      await this.send(item.sessionId, item.text, item.attachments);
    } else if (defaultBotId) {
      await this.sendNew(
        { bot_id: defaultBotId, session_kind: 'project', title: '' },
        item.text,
        item.attachments,
      );
    }
  }

  discard(clientId: string): void {
    getConnectionActions().discardOutgoing(clientId);
  }

  #handleFailure(clientId: string, error: unknown): void {
    if (isAbort(error) || this.#opts.signal.aborted) return;
    if (error instanceof ApiError && error.unauthorized) {
      this.#opts.onUnauthorized(error);
      return;
    }
    const rejected =
      error instanceof ApiError && REJECTED_STATUSES.has(error.status);
    getConnectionActions().outgoingFailed(
      clientId,
      describeError(error, getPrefsState().locale),
      rejected,
    );
  }
}

function createOutgoing(
  clientId: string,
  sessionId: string | null,
  text: string,
  attachments: readonly Attachment[],
): Outgoing {
  return {
    clientId,
    sessionId,
    text,
    attachments,
    status: 'sending',
    inputId: null,
    error: null,
    createdAt: Date.now(),
  };
}
