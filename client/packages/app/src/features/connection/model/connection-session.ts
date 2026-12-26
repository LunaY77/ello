import { QueryClient } from '@tanstack/react-query';

import { ChangeSyncBridge, type ChangeListener } from './change-sync-bridge';
import { ImageCache } from './image-cache';
import type { OutgoingMessageOptions } from './outgoing-body';
import { OutgoingDeliveryService } from './outgoing-delivery-service';
import { queryKeys } from './query-keys';
import { SessionStreamService } from './session-stream-service';

import {
  ApiClient,
  ApiError,
  type ApiTarget,
  type Fetch,
  type InboxResolveRequest,
  type InboxResolveResponse,
  type MemoryTopicDetail,
  type MemoryTopicPutRequest,
  type Session,
  type SessionCreateRequest,
  type SessionPatchRequest,
  type Sleep,
  type SoulDocument,
  type StopSessionResponse,
  type Visibility,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import type { Attachment } from '@/store/composer-drafts';
import { getConnectionActions } from '@/store/connection';
import { getPrefsState } from '@/store/prefs';

export interface ConnectionSessionOptions {
  fetch?: Fetch;
  sleep?: Sleep;
  visibility?: Visibility;
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
  healthInterval?: number;
  queryClient?: QueryClient;
  /** 收到 401 / WS 4401 时触发的额外回调（用于仅清理当前失效主机 Token，保留其他已保存主机）。 */
  onUnauthorized?: () => void;
}

/**
 * 单次连接的生命周期容器：持有独立 `QueryClient`、`ApiClient` 与三通道实时子服务。
 * 断线或切服务器时整体销毁并清空 `QueryClient`，杜绝跨实例泄漏。
 */
export class ConnectionSession {
  readonly api: ApiClient;
  readonly queryClient: QueryClient;
  readonly #life = new AbortController();
  readonly #sync: ChangeSyncBridge;
  readonly #streams: SessionStreamService;
  readonly #delivery: OutgoingDeliveryService;
  readonly #images: ImageCache;
  readonly #sessionPatchChains = new Map<string, Promise<void>>();

  constructor(target: ApiTarget, options: ConnectionSessionOptions = {}) {
    const onUnauthorized = (error?: ApiError) => {
      if (this.#life.signal.aborted) return;
      this.#sync.stop();
      this.#streams.stop();
      options.onUnauthorized?.();
      getConnectionActions().markUnauthorized(
        describeError(
          error ?? new ApiError(401, 'auth.unauthenticated', 'Unauthorized'),
          getPrefsState().locale,
        ),
      );
    };

    this.api = new ApiClient(
      {
        ...target,
        onUnauthorized: () => {
          onUnauthorized();
        },
      },
      options.fetch,
    );
    this.queryClient =
      options.queryClient ??
      new QueryClient({
        defaultOptions: {
          queries: {
            retry: false,
            staleTime: Infinity,
            gcTime: 5 * 60_000,
            refetchOnWindowFocus: false,
          },
        },
      });
    this.#images = new ImageCache(this.api, this.#life.signal);
    this.#sync = new ChangeSyncBridge({
      api: this.api,
      queryClient: this.queryClient,
      signal: this.#life.signal,
      sleep: options.sleep,
      visibility: options.visibility,
      hiddenInterval: options.hiddenInterval,
      backoff: options.backoff,
      healthInterval: options.healthInterval,
      onUnauthorized,
    });
    this.#streams = new SessionStreamService({
      api: this.api,
      queryClient: this.queryClient,
      signal: this.#life.signal,
      sleep: options.sleep,
      onUnauthorized,
    });
    this.#delivery = new OutgoingDeliveryService({
      api: this.api,
      queryClient: this.queryClient,
      signal: this.#life.signal,
      onUnauthorized,
    });
  }

  get signal(): AbortSignal {
    return this.#life.signal;
  }

  start(): void {
    getConnectionActions().beginConnection();
    this.#sync.start();
  }

  stop(): void {
    this.#life.abort();
    this.#sync.stop();
    this.#streams.stop();
    this.#images.clear();
    this.#sessionPatchChains.clear();
    this.queryClient.clear();
  }

  retryNow(): void {
    this.#sync.poke();
  }

  onChanges(listener: ChangeListener): () => void {
    return this.#sync.onChanges(listener);
  }

  openStream(sessionId: string): () => void {
    return this.#streams.open(sessionId);
  }

  loadImage(sessionId: string, seq: number, index: number): Promise<string> {
    return this.#images.load(sessionId, seq, index);
  }

  imageUrl(sessionId: string, ref: string): Promise<string> {
    const [seqText, indexText] = ref.split(':');
    const seq = Number(seqText);
    const index = Number(indexText);
    if (!Number.isInteger(seq) || !Number.isInteger(index)) {
      return Promise.reject(new Error(`Invalid image reference: ${ref}`));
    }
    return this.#images.load(sessionId, seq, index);
  }

  send(
    sessionId: string,
    text: string,
    attachments: readonly Attachment[] = [],
    options: OutgoingMessageOptions = {},
  ): Promise<void> {
    return this.#delivery.send(sessionId, text, attachments, options);
  }

  sendNew(
    createInput: SessionCreateRequest,
    text: string,
    attachments: readonly Attachment[] = [],
    options: OutgoingMessageOptions = {},
  ): Promise<{ session: Session | null }> {
    return this.#delivery.sendNew(createInput, text, attachments, options);
  }

  retryOutgoing(
    clientId: string,
    defaultBotId?: string,
  ): Promise<{ session: Session | null }> {
    return this.#delivery.retry(clientId, defaultBotId);
  }

  resendDropped(clientId: string, defaultBotId?: string): Promise<void> {
    return this.#delivery.resendDropped(clientId, defaultBotId);
  }

  discardOutgoing(clientId: string): void {
    this.#delivery.discard(clientId);
  }

  patchSession(
    sid: string,
    patch: Omit<SessionPatchRequest, 'expected_revision'> & {
      expected_revision?: number;
    },
  ): Promise<Session> {
    const previous = this.#sessionPatchChains.get(sid) ?? Promise.resolve();
    const run = previous.then(() => this.#executePatchSession(sid, patch));
    const settled = run.then(
      () => undefined,
      () => undefined,
    );
    this.#sessionPatchChains.set(sid, settled);
    void settled.finally(() => {
      if (this.#sessionPatchChains.get(sid) === settled) {
        this.#sessionPatchChains.delete(sid);
      }
    });
    return run;
  }

  async #executePatchSession(
    sid: string,
    patch: Omit<SessionPatchRequest, 'expected_revision'> & {
      expected_revision?: number;
    },
  ): Promise<Session> {
    const cached = this.queryClient.getQueryData<Session>(
      queryKeys.session(sid),
    );
    const expectedRevision =
      patch.expected_revision ??
      cached?.revision ??
      (await this.api.getSession(sid, this.#life.signal)).revision;
    try {
      const updated = await this.api.patchSession(
        sid,
        { ...patch, expected_revision: expectedRevision },
        this.#life.signal,
      );
      this.queryClient.setQueryData(queryKeys.session(sid), updated);
      void this.queryClient.invalidateQueries({ queryKey: ['sessions'] });
      return updated;
    } catch (error) {
      if (error instanceof ApiError && error.conflict) {
        void this.queryClient.invalidateQueries({
          queryKey: queryKeys.session(sid),
        });
        void this.queryClient.invalidateQueries({ queryKey: ['sessions'] });
      }
      throw error;
    }
  }

  async renameSession(id: string, title: string | null): Promise<Session> {
    return this.patchSession(id, { title: title ?? '' });
  }

  async cancelSession(id: string): Promise<StopSessionResponse> {
    const result = await this.api.stopSession(id, this.#life.signal);
    void this.queryClient.invalidateQueries({
      queryKey: queryKeys.session(id),
    });
    void this.queryClient.invalidateQueries({ queryKey: ['sessions'] });
    return result;
  }

  async resolveInboxItem(
    itemId: string,
    body: InboxResolveRequest,
    idempotencyKey?: string,
  ): Promise<InboxResolveResponse> {
    const result = await this.api.resolveInboxItem(
      itemId,
      body,
      this.#life.signal,
      idempotencyKey,
    );
    this.queryClient.setQueryData(queryKeys.inboxItem(itemId), result.item);
    void this.queryClient.invalidateQueries({ queryKey: ['inbox'] });
    void this.queryClient.invalidateQueries({
      queryKey: queryKeys.bootstrap(),
    });
    void this.#sync.refreshHealth();
    return result;
  }

  async saveBotSoul(
    botId: string,
    content: string,
    expectedEtag: string,
  ): Promise<SoulDocument> {
    try {
      const updated = await this.api.putBotSoul(
        botId,
        { content, expected_etag: expectedEtag },
        this.#life.signal,
      );
      this.queryClient.setQueryData(queryKeys.botSoul(botId), updated);
      void this.queryClient.invalidateQueries({
        queryKey: queryKeys.botDetail(botId),
      });
      return updated;
    } catch (error) {
      if (error instanceof ApiError && error.conflict) {
        void this.queryClient.refetchQueries({
          queryKey: queryKeys.botSoul(botId),
        });
      }
      throw error;
    }
  }

  async saveBotMemoryTopic(
    botId: string,
    topic: string,
    body: MemoryTopicPutRequest,
  ): Promise<MemoryTopicDetail> {
    try {
      const updated = await this.api.putBotMemoryTopic(
        botId,
        topic,
        body,
        this.#life.signal,
      );
      this.queryClient.setQueryData(
        queryKeys.botMemoryTopic(botId, topic),
        updated,
      );
      void this.queryClient.invalidateQueries({
        queryKey: queryKeys.botMemory(botId),
      });
      return updated;
    } catch (error) {
      if (error instanceof ApiError && error.conflict) {
        void this.queryClient.refetchQueries({
          queryKey: queryKeys.botMemoryTopic(botId, topic),
        });
      }
      throw error;
    }
  }

  async deleteBotMemoryTopic(
    botId: string,
    topic: string,
    expectedRevision: string,
  ): Promise<void> {
    await this.api.deleteBotMemoryTopic(
      botId,
      topic,
      expectedRevision,
      this.#life.signal,
    );
    this.queryClient.removeQueries({
      queryKey: queryKeys.botMemoryTopic(botId, topic),
    });
    void this.queryClient.invalidateQueries({
      queryKey: queryKeys.botMemory(botId),
    });
  }

  async titleOf(sessionId: string): Promise<string | null> {
    const cached = this.queryClient.getQueryData<Session>(
      queryKeys.session(sessionId),
    );
    if (cached) return cached.title || null;
    try {
      const session = await this.api.getSession(sessionId, this.#life.signal);
      this.queryClient.setQueryData(queryKeys.session(sessionId), session);
      return session.title || null;
    } catch {
      return null;
    }
  }
}
