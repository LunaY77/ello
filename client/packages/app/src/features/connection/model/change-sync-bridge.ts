import type { QueryClient } from '@tanstack/react-query';

import { queryKeys } from './query-keys';

import {
  ApiError,
  isAbort,
  watchChanges,
  type ApiClient,
  type Change,
  type Sleep,
  type Visibility,
  type Watcher,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { logger } from '@/lib/logger';
import { getShellState, type OfflineReason } from '@/store/shell';

export type ChangeListener = (changes: Change[] | 'reset') => void;

export interface ChangeSyncOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  sleep?: Sleep;
  visibility?: Visibility;
  wait?: number;
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
  healthInterval?: number;
  onUnauthorized: (error: ApiError) => void;
}

const DEFAULT_HEALTH_INTERVAL = 15_000;

/**
 * 负责 `/v1/changes` 长轮询与 TanStack Query 精准失效；隔离下游监听异常。
 */
export class ChangeSyncBridge {
  readonly #opts: ChangeSyncOptions;
  readonly #listeners = new Set<ChangeListener>();
  #watcher: Watcher | null = null;
  #healthTimer: ReturnType<typeof setInterval> | null = null;

  constructor(options: ChangeSyncOptions) {
    this.#opts = options;
  }

  start(): void {
    if (this.#watcher) return;
    this.#watcher = watchChanges({
      client: this.#opts.api,
      sleep: this.#opts.sleep,
      visibility: this.#opts.visibility,
      wait: this.#opts.wait,
      hiddenInterval: this.#opts.hiddenInterval,
      backoff: this.#opts.backoff,
      onState: (state) => {
        if (this.#opts.signal.aborted) return;
        const store = getShellState();
        if (state.kind === 'live') {
          const firstOrRecovered =
            !store.connection.everLive || state.recovered;
          store.markLive();
          if (firstOrRecovered) void this.refreshHealth();
          return;
        }
        if (state.kind === 'retrying') {
          const reason: OfflineReason =
            state.error instanceof ApiError && state.error.unavailable
              ? 'unavailable'
              : 'network';
          store.markOffline(
            reason,
            describeError(state.error),
            state.attempt,
            state.delay,
            Date.now() + state.delay,
          );
          return;
        }
        this.#opts.onUnauthorized(state.error);
      },
      onReset: () => {
        if (this.#opts.signal.aborted) return;
        void this.#opts.queryClient.invalidateQueries();
        void this.refreshHealth();
        this.#notify('reset');
      },
      onChanges: (changes) => {
        if (this.#opts.signal.aborted) return;
        this.#invalidateForChanges(changes);
        this.#notify(changes);
      },
    });

    const interval = this.#opts.healthInterval ?? DEFAULT_HEALTH_INTERVAL;
    if (interval > 0) {
      this.#healthTimer = setInterval(() => {
        if (!this.#opts.signal.aborted) void this.refreshHealth();
      }, interval);
    }
  }

  stop(): void {
    this.#watcher?.stop();
    this.#watcher = null;
    if (this.#healthTimer !== null) {
      clearInterval(this.#healthTimer);
      this.#healthTimer = null;
    }
    this.#listeners.clear();
  }

  poke(): void {
    this.#watcher?.poke();
  }

  onChanges(listener: ChangeListener): () => void {
    this.#listeners.add(listener);
    return () => {
      this.#listeners.delete(listener);
    };
  }

  async refreshHealth(): Promise<void> {
    const isAborted = () => this.#opts.signal.aborted;
    if (isAborted()) return;
    try {
      const health = await this.#opts.api.health(this.#opts.signal);
      if (isAborted()) return;
      getShellState().setHealth(health);
      this.#opts.queryClient.setQueryData(queryKeys.health(), health);
    } catch (error) {
      if (isAbort(error) || isAborted()) return;
      if (error instanceof ApiError && error.unauthorized) {
        this.#opts.onUnauthorized(error);
      }
    }
  }

  #invalidateForChanges(changes: Change[]): void {
    const qc = this.#opts.queryClient;
    const entities = new Set(changes.map((c) => c.entity));
    const sessionIds = new Set<string>();
    let needsHealth = false;

    for (const change of changes) {
      if (change.entity === 'session') {
        sessionIds.add(change.entity_id);
      } else if (change.entity === 'run') {
        needsHealth = true;
        if (change.session_id) sessionIds.add(change.session_id);
      } else if (change.entity === 'memory') {
        void qc.invalidateQueries({
          queryKey: queryKeys.memoryTopic(change.entity_id),
        });
      }
    }

    if (entities.has('session') || entities.has('run')) {
      void qc.invalidateQueries({ queryKey: ['sessions'] });
      void qc.invalidateQueries({ queryKey: ['runs'] });
      void qc.invalidateQueries({ queryKey: queryKeys.dreamRuns() });
      for (const sid of sessionIds) {
        void qc.invalidateQueries({ queryKey: queryKeys.session(sid) });
        void qc.invalidateQueries({ queryKey: queryKeys.transcript(sid) });
        void qc.invalidateQueries({ queryKey: queryKeys.raw(sid) });
      }
    }
    if (entities.has('timer')) {
      void qc.invalidateQueries({ queryKey: ['timers'] });
    }
    if (entities.has('outbox')) {
      needsHealth = true;
      void qc.invalidateQueries({ queryKey: ['outbox'] });
      void qc.invalidateQueries({ queryKey: ['sessionOutbox'] });
    }
    if (entities.has('approval')) {
      needsHealth = true;
      void qc.invalidateQueries({ queryKey: ['approvals'] });
      void qc.invalidateQueries({ queryKey: ['approval'] });
    }
    if (entities.has('memory')) {
      void qc.invalidateQueries({ queryKey: queryKeys.memoryList() });
      void qc.invalidateQueries({ queryKey: queryKeys.instructions() });
      void qc.invalidateQueries({ queryKey: queryKeys.dreamRuns() });
    }
    if (entities.has('models')) {
      needsHealth = true;
      void qc.invalidateQueries({ queryKey: queryKeys.models() });
    }
    if (entities.has('workbench') || entities.has('session')) {
      void qc.invalidateQueries({ queryKey: queryKeys.workbench() });
    }
    if (needsHealth) {
      void this.refreshHealth();
    }
  }

  #notify(payload: Change[] | 'reset'): void {
    for (const listener of this.#listeners) {
      try {
        listener(payload);
      } catch (error) {
        logger.error('ChangeSyncBridge 监听者回调异常', {
          error: error instanceof Error ? error.message : String(error),
        });
      }
    }
  }
}
