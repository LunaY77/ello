import { QueryClient } from '@tanstack/react-query';

import { ChangeSyncBridge, type ChangeListener } from './change-sync-bridge';
import { ImageCache } from './image-cache';
import { OutgoingDeliveryService } from './outgoing-delivery-service';
import { queryKeys } from './query-keys';
import { SessionStreamService } from './session-stream-service';

import {
  ApiClient,
  ApiError,
  type ApiTarget,
  type Approval,
  type ApprovalDecision,
  type Fetch,
  type InstructionFile,
  type InstructionKey,
  type Instructions,
  type MemoryContent,
  type MemoryTopic,
  type OutboxRow,
  type ResolveAction,
  type Session,
  type Sleep,
  type Timer,
  type TimerStatus,
  type Visibility,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { getShellState } from '@/store/shell';
import type { Attachment } from '@/store/types';

export interface ConnectionSessionOptions {
  fetch?: Fetch;
  sleep?: Sleep;
  visibility?: Visibility;
  wait?: number;
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
  healthInterval?: number;
  queryClient?: QueryClient;
}

/**
 * 单次连接的生命周期容器：持有独立 `QueryClient`、传输客户端与 3 个子服务。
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

  constructor(target: ApiTarget, options: ConnectionSessionOptions = {}) {
    const onUnauthorized = (error?: ApiError) => {
      if (this.#life.signal.aborted) return;
      this.#sync.stop();
      this.#streams.stop();
      getShellState().markUnauthorized(
        describeError(error ?? new ApiError(401, 'A0005', '未授权')),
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
      wait: options.wait,
      hiddenInterval: options.hiddenInterval,
      backoff: options.backoff,
      healthInterval: options.healthInterval,
      onUnauthorized,
    });
    this.#sync.onChanges((changes) => {
      if (
        changes === 'reset' ||
        changes.some((c) => c.entity === 'run' || c.entity === 'session')
      ) {
        void this.#delivery.reconcileQueued();
      }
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
    getShellState().beginConnection();
    this.#sync.start();
  }

  stop(): void {
    this.#life.abort();
    this.#sync.stop();
    this.#streams.stop();
    this.#images.clear();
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
      return Promise.reject(new Error(`无效的图片引用: ${ref}`));
    }
    return this.#images.load(sessionId, seq, index);
  }

  send(
    sessionId: string,
    text: string,
    attachments: readonly Attachment[] = [],
  ): Promise<void> {
    return this.#delivery.send(sessionId, text, attachments);
  }

  sendNew(
    text: string,
    attachments: readonly Attachment[] = [],
  ): Promise<{ session: Session | null }> {
    return this.#delivery.sendNew(text, attachments);
  }

  retryOutgoing(clientId: string): Promise<{ session: Session | null }> {
    return this.#delivery.retry(clientId);
  }

  resendDropped(clientId: string): Promise<void> {
    return this.#delivery.resendDropped(clientId);
  }

  discardOutgoing(clientId: string): void {
    this.#delivery.discard(clientId);
  }

  async renameSession(id: string, title: string | null): Promise<Session> {
    const updated = await this.api.renameSession(id, title, this.#life.signal);
    this.queryClient.setQueryData(queryKeys.session(id), updated);
    void this.queryClient.invalidateQueries({ queryKey: ['sessions'] });
    return updated;
  }

  async cancelSession(id: string): Promise<{ cancelled: boolean }> {
    const result = await this.api.cancelSession(id, this.#life.signal);
    void this.queryClient.invalidateQueries({
      queryKey: queryKeys.session(id),
    });
    void this.queryClient.invalidateQueries({ queryKey: ['sessions'] });
    return result;
  }

  async cancelRun(id: string): Promise<{ cancelled: boolean }> {
    const result = await this.api.cancelRun(id, this.#life.signal);
    void this.queryClient.invalidateQueries({ queryKey: ['runs'] });
    return result;
  }

  async setTimerStatus(
    id: number,
    status: Extract<TimerStatus, 'active' | 'paused'>,
  ): Promise<Timer> {
    const updated = await this.api.setTimerStatus(
      id,
      status,
      this.#life.signal,
    );
    void this.queryClient.invalidateQueries({ queryKey: ['timers'] });
    return updated;
  }

  async deleteTimer(id: number): Promise<void> {
    await this.api.deleteTimer(id, this.#life.signal);
    void this.queryClient.invalidateQueries({ queryKey: ['timers'] });
  }

  async resolveOutbox(id: number, action: ResolveAction): Promise<OutboxRow> {
    const updated = await this.api.resolveOutbox(id, action, this.#life.signal);
    void this.queryClient.invalidateQueries({ queryKey: ['outbox'] });
    void this.queryClient.invalidateQueries({ queryKey: ['sessionOutbox'] });
    void this.#sync.refreshHealth();
    return updated;
  }

  async answerApproval(
    id: number,
    decision: ApprovalDecision,
  ): Promise<Approval> {
    const updated = await this.api.answerApproval(
      id,
      decision,
      this.#life.signal,
    );
    this.queryClient.setQueryData(queryKeys.approvalById(id), updated);
    void this.queryClient.invalidateQueries({ queryKey: ['approvals'] });
    void this.#sync.refreshHealth();
    return updated;
  }

  async saveMemory(
    name: string,
    content: MemoryContent,
    expectedRevision: string | null,
  ): Promise<MemoryTopic> {
    try {
      const updated = await this.api.saveMemory(
        name,
        content,
        expectedRevision,
        this.#life.signal,
      );
      this.queryClient.setQueryData(queryKeys.memoryTopic(name), updated);
      void this.queryClient.invalidateQueries({
        queryKey: queryKeys.memoryList(),
      });
      return updated;
    } catch (error) {
      if (error instanceof ApiError && error.code === 'B2302') {
        await this.queryClient.refetchQueries({
          queryKey: queryKeys.memoryTopic(name),
        });
      }
      throw error;
    }
  }

  async deleteMemory(name: string, expectedRevision: string): Promise<void> {
    await this.api.deleteMemory(name, expectedRevision, this.#life.signal);
    this.queryClient.removeQueries({ queryKey: queryKeys.memoryTopic(name) });
    void this.queryClient.invalidateQueries({
      queryKey: queryKeys.memoryList(),
    });
  }

  async saveInstruction(
    key: InstructionKey,
    text: string,
    expectedRevision: string | null,
  ): Promise<InstructionFile> {
    try {
      const updated = await this.api.saveInstruction(
        key,
        text,
        expectedRevision,
        this.#life.signal,
      );
      this.queryClient.setQueryData<Instructions>(
        queryKeys.instructions(),
        (prev) => (prev ? { ...prev, [key]: updated } : prev),
      );
      void this.queryClient.invalidateQueries({
        queryKey: queryKeys.instructions(),
      });
      return updated;
    } catch (error) {
      if (error instanceof ApiError && error.code === 'B2302') {
        await this.queryClient.refetchQueries({
          queryKey: queryKeys.instructions(),
        });
      }
      throw error;
    }
  }

  async latestOutboxId(): Promise<number> {
    const page = await this.api.listOutbox({ limit: 1 }, this.#life.signal);
    return page.items[0]?.id ?? 0;
  }

  async outboxAfter(afterId: number): Promise<OutboxRow[]> {
    const collected: OutboxRow[] = [];
    let cursor: string | null = null;
    for (let pageIndex = 0; pageIndex < 3; pageIndex += 1) {
      const page = await this.api.listOutbox(
        { cursor, limit: 50 },
        this.#life.signal,
      );
      for (const row of page.items) {
        if (row.id <= afterId) return collected.reverse();
        collected.push(row);
      }
      if (!page.next_cursor || page.next_cursor === cursor) break;
      cursor = page.next_cursor;
    }
    return collected.reverse();
  }

  async titleOf(sessionId: string): Promise<string | null> {
    const cached = this.queryClient.getQueryData<Session>(
      queryKeys.session(sessionId),
    );
    if (cached) return cached.title ?? null;
    try {
      const session = await this.api.getSession(sessionId, this.#life.signal);
      this.queryClient.setQueryData(queryKeys.session(sessionId), session);
      return session.title ?? null;
    } catch {
      return null;
    }
  }
}
