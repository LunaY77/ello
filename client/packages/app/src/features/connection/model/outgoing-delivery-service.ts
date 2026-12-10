import type { QueryClient } from '@tanstack/react-query';

import { messageBody, type OutgoingMessageOptions } from './outgoing-body';
import { queryKeys } from './query-keys';

import {
  ApiError,
  isAbort,
  type ApiClient,
  type RecordsPage,
  type Session,
  type SessionCreateRequest,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import type { Attachment } from '@/store/composer-drafts';
import {
  getConnectionActions,
  getConnectionState,
  type Outgoing,
} from '@/store/connection';

export interface OutgoingDeliveryOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  onUnauthorized: (error: ApiError) => void;
}

const REJECTED_STATUSES = new Set([400, 403, 413, 422]);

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
      const session = await this.#opts.api.createSession(
        createInput,
        this.#opts.signal,
        `sess_${clientId}`,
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
      describeError(error),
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
