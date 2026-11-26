import type { QueryClient } from '@tanstack/react-query';

import { messageBody } from './outgoing-body';
import { queryKeys } from './query-keys';

import {
  ApiError,
  isAbort,
  type ApiClient,
  type RecordsPage,
  type Session,
} from '@/lib/api';
import { describeCode, describeError } from '@/lib/errors';
import { getShellState, type Outgoing } from '@/store/shell';
import type { Attachment } from '@/store/types';

export interface OutgoingDeliveryOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  onUnauthorized: (error: ApiError) => void;
}

const REJECTED_STATUSES = new Set([400, 403, 413]);

/**
 * 负责主人发送与重发消息、写入待发队列（`outgoing`），并在 202 / 失败时推进状态。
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
    existingClientId?: string,
  ): Promise<void> {
    const isAborted = () => this.#opts.signal.aborted;
    if (isAborted()) return;
    const clientId = existingClientId ?? crypto.randomUUID();
    const store = getShellState();
    store.putOutgoing(createOutgoing(clientId, sessionId, text, attachments));

    try {
      const body = await messageBody(clientId, text, attachments);
      const result = await this.#opts.api.sendMessage(
        sessionId,
        body,
        this.#opts.signal,
      );
      if (isAborted()) return;
      const page = this.#opts.queryClient.getQueryData<RecordsPage>(
        queryKeys.transcript(sessionId),
      );
      getShellState().outgoingAccepted(
        clientId,
        result.event_id,
        sessionId,
        page?.records,
      );
      void this.#opts.queryClient.invalidateQueries({
        queryKey: queryKeys.transcript(sessionId),
      });
      void this.#opts.queryClient.invalidateQueries({
        queryKey: queryKeys.session(sessionId),
      });
    } catch (error) {
      this.#handleFailure(clientId, error);
    }
  }

  async sendNew(
    text: string,
    attachments: readonly Attachment[] = [],
    existingClientId?: string,
  ): Promise<{ session: Session | null }> {
    const isAborted = () => this.#opts.signal.aborted;
    if (isAborted()) return { session: null };
    const clientId = existingClientId ?? crypto.randomUUID();
    const store = getShellState();
    store.putOutgoing(createOutgoing(clientId, null, text, attachments));

    try {
      const body = await messageBody(clientId, text, attachments);
      const result = await this.#opts.api.newMessage(body, this.#opts.signal);
      if (isAborted()) return { session: null };
      this.#opts.queryClient.setQueryData(
        queryKeys.session(result.session.id),
        result.session,
      );
      void this.#opts.queryClient.invalidateQueries({ queryKey: ['sessions'] });
      getShellState().outgoingAccepted(
        clientId,
        result.event_id,
        result.session.id,
      );
      return { session: result.session };
    } catch (error) {
      this.#handleFailure(clientId, error);
      return { session: null };
    }
  }

  async retry(clientId: string): Promise<{ session: Session | null }> {
    const item = getShellState().outgoing[clientId];
    if (!item || item.status !== 'failed') return { session: null };
    if (item.sessionId) {
      await this.send(
        item.sessionId,
        item.text,
        item.attachments,
        item.clientId,
      );
      return { session: null };
    }
    return this.sendNew(item.text, item.attachments, item.clientId);
  }

  async resendDropped(clientId: string): Promise<void> {
    const item = getShellState().outgoing[clientId];
    if (!item || item.status !== 'dropped') return;
    getShellState().discardOutgoing(clientId);
    if (item.sessionId) {
      await this.send(item.sessionId, item.text, item.attachments);
    } else {
      await this.sendNew(item.text, item.attachments);
    }
  }

  discard(clientId: string): void {
    getShellState().discardOutgoing(clientId);
  }

  async reconcileQueued(): Promise<void> {
    const isAborted = () => this.#opts.signal.aborted;
    if (isAborted()) return;
    const queued = Object.values(getShellState().outgoing).filter(
      (item) => item.status === 'queued' && item.eventId !== null,
    );
    for (const item of queued) {
      if (item.eventId === null || isAborted()) continue;
      try {
        const status = await this.#opts.api.event(
          item.eventId,
          this.#opts.signal,
        );
        if (status.status === 'failed') {
          getShellState().outgoingDropped(
            item.clientId,
            describeCode(status.error ?? 'A0001'),
          );
        }
      } catch (error) {
        if (isAbort(error) || isAborted()) return;
      }
    }
  }

  #handleFailure(clientId: string, error: unknown): void {
    if (isAbort(error) || this.#opts.signal.aborted) return;
    if (error instanceof ApiError && error.unauthorized) {
      this.#opts.onUnauthorized(error);
      return;
    }
    const rejected =
      error instanceof ApiError && REJECTED_STATUSES.has(error.status);
    getShellState().outgoingFailed(clientId, describeError(error), rejected);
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
    eventId: null,
    error: null,
    createdAt: Date.now(),
  };
}
