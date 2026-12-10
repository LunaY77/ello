import type { InfiniteData, QueryClient } from '@tanstack/react-query';

import { queryKeys } from './query-keys';
import { workItemQueryKeys } from './work-item-queries';

import {
  ApiError,
  isAbort,
  watchChanges,
  type ApiClient,
  type Bot,
  type BotGroupLastMessagePreview,
  type BotGroupListResponse,
  type BotGroupMessageListResponse,
  type BotGroupMessageView,
  type BotGroupReplyPolicy,
  type BotGroupView,
  type Connector,
  type GlobalDeltaEvent,
  type Session,
  type Sleep,
  type Visibility,
  type Watcher,
  type Workflow,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { logger } from '@/lib/logger';
import {
  getConnectionActions,
  getConnectionState,
  type OfflineReason,
} from '@/store/connection';

export type ChangeListener = (deltas: GlobalDeltaEvent[] | 'reset') => void;

export interface ChangeSyncOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  sleep?: Sleep;
  visibility?: Visibility;
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
  healthInterval?: number;
  onUnauthorized: (error: ApiError) => void;
}

const DEFAULT_HEALTH_INTERVAL = 15_000;

function patchSessionRecord(
  session: Session,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): Session {
  const next: Session = { ...session };
  if (typeof patch.title === 'string') next.title = patch.title;
  if (typeof patch.pinned === 'boolean') next.pinned = patch.pinned;
  if (typeof patch.muted === 'boolean') next.muted = patch.muted;
  if (typeof patch.unread_count === 'number')
    next.unread_count = patch.unread_count;
  if (typeof patch.latest_seq === 'number') next.latest_seq = patch.latest_seq;
  if (typeof patch.last_read_seq === 'number')
    next.last_read_seq = patch.last_read_seq;
  if (typeof patch.queued_count === 'number')
    next.queued_count = patch.queued_count;
  if (typeof patch.bot_id === 'string') next.bot_id = patch.bot_id;
  if (typeof patch.bot_handle === 'string') next.bot_handle = patch.bot_handle;
  if (typeof patch.harness_id === 'string') next.harness_id = patch.harness_id;
  if (typeof patch.ephemeral === 'boolean') next.ephemeral = patch.ephemeral;
  if (typeof patch.archived_at === 'string' || patch.archived_at === null) {
    next.archived_at = patch.archived_at;
  }
  if (typeof patch.updated_at === 'string') next.updated_at = patch.updated_at;
  if (typeof revision === 'number') next.revision = revision;
  return next;
}

function patchBotRecord(
  bot: Bot,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): Bot {
  const next: Bot = { ...bot };
  if (typeof patch.handle === 'string') next.handle = patch.handle;
  if (typeof patch.display_name === 'string')
    next.display_name = patch.display_name;
  if (typeof patch.role === 'string') next.role = patch.role;
  if (typeof patch.enabled === 'boolean') next.enabled = patch.enabled;
  if (typeof patch.paused === 'boolean') next.paused = patch.paused;
  if (typeof patch.muted === 'boolean') next.muted = patch.muted;
  if (typeof patch.default_harness_id === 'string')
    next.default_harness_id = patch.default_harness_id;
  if (typeof patch.default_model === 'string' || patch.default_model === null) {
    next.default_model = patch.default_model;
  }
  if (typeof revision === 'number') next.revision = revision;
  return next;
}

function patchWorkflowRecord(
  wf: Workflow,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): Workflow {
  const next: Workflow = { ...wf };
  if (typeof patch.name === 'string') next.name = patch.name;
  if (typeof patch.enabled === 'boolean') next.enabled = patch.enabled;
  if (
    patch.last_status === 'idle' ||
    patch.last_status === 'running' ||
    patch.last_status === 'completed' ||
    patch.last_status === 'failed' ||
    patch.last_status === 'skipped_precheck'
  ) {
    next.last_status = patch.last_status;
  }
  if (typeof revision === 'number') next.revision = revision;
  return next;
}

function patchConnectorRecord(
  conn: Connector,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): Connector {
  const next: Connector = { ...conn };
  if (typeof patch.name === 'string') next.name = patch.name;
  if (typeof patch.enabled === 'boolean') next.enabled = patch.enabled;
  if (
    patch.connection_state === 'connected' ||
    patch.connection_state === 'connecting' ||
    patch.connection_state === 'disconnected' ||
    patch.connection_state === 'error'
  ) {
    next.connection_state = patch.connection_state;
  }
  if (typeof patch.last_error === 'string' || patch.last_error === null) {
    next.last_error = patch.last_error;
  }
  if (typeof patch.whitelist_count === 'number') {
    next.whitelist_count = patch.whitelist_count;
  }
  if (typeof revision === 'number') next.revision = revision;
  return next;
}

function parseBotGroupReplyPolicy(raw: unknown): BotGroupReplyPolicy | null {
  if (!raw || typeof raw !== 'object') return null;
  const rec = raw as Record<string, unknown>;
  if (rec.kind === 'all') return { kind: 'all' };
  if (rec.kind === 'mentioned_only') return { kind: 'mentioned_only' };
  if (rec.kind === 'bot' && typeof rec.bot_id === 'string') {
    return { kind: 'bot', bot_id: rec.bot_id };
  }
  return null;
}

function parseBotGroupLastMessage(
  raw: unknown,
): BotGroupLastMessagePreview | null | undefined {
  if (raw === null) return null;
  if (!raw || typeof raw !== 'object') return undefined;
  const rec = raw as Record<string, unknown>;
  if (
    typeof rec.id !== 'string' ||
    (rec.sender_kind !== 'user' && rec.sender_kind !== 'bot') ||
    typeof rec.sender_name !== 'string' ||
    typeof rec.content !== 'string' ||
    (rec.status !== 'pending' &&
      rec.status !== 'streaming' &&
      rec.status !== 'completed' &&
      rec.status !== 'failed') ||
    typeof rec.created_at !== 'string'
  ) {
    return undefined;
  }
  return {
    id: rec.id,
    sender_kind: rec.sender_kind,
    sender_bot_id:
      typeof rec.sender_bot_id === 'string' ? rec.sender_bot_id : null,
    sender_name: rec.sender_name,
    content: rec.content,
    status: rec.status,
    created_at: rec.created_at,
  };
}

function parseBotGroupView(raw: Record<string, unknown>): BotGroupView | null {
  const policy = parseBotGroupReplyPolicy(raw.reply_policy);
  if (
    typeof raw.id !== 'string' ||
    typeof raw.name !== 'string' ||
    !Array.isArray(raw.member_bot_ids) ||
    !raw.member_bot_ids.every(
      (item): item is string => typeof item === 'string',
    ) ||
    !policy ||
    typeof raw.muted !== 'boolean' ||
    typeof raw.unread !== 'boolean' ||
    typeof raw.revision !== 'number' ||
    typeof raw.created_at !== 'string' ||
    typeof raw.updated_at !== 'string'
  ) {
    return null;
  }
  const lastMessage = parseBotGroupLastMessage(raw.last_message);
  return {
    id: raw.id,
    name: raw.name,
    member_bot_ids: [...raw.member_bot_ids],
    reply_policy: policy,
    muted: raw.muted,
    unread: raw.unread,
    last_message: lastMessage ?? null,
    last_message_at:
      typeof raw.last_message_at === 'string' ? raw.last_message_at : null,
    revision: raw.revision,
    created_at: raw.created_at,
    updated_at: raw.updated_at,
  };
}

function patchBotGroupRecord(
  group: BotGroupView,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): BotGroupView {
  const next: BotGroupView = { ...group };
  if (typeof patch.name === 'string') next.name = patch.name;
  if (
    Array.isArray(patch.member_bot_ids) &&
    patch.member_bot_ids.every(
      (item): item is string => typeof item === 'string',
    )
  ) {
    next.member_bot_ids = [...patch.member_bot_ids];
  }
  const nextPolicy = parseBotGroupReplyPolicy(patch.reply_policy);
  if (nextPolicy) next.reply_policy = nextPolicy;
  if (typeof patch.muted === 'boolean') next.muted = patch.muted;
  if (typeof patch.unread === 'boolean') next.unread = patch.unread;
  const nextLastMessage = parseBotGroupLastMessage(patch.last_message);
  if (nextLastMessage !== undefined) next.last_message = nextLastMessage;
  if (
    typeof patch.last_message_at === 'string' ||
    patch.last_message_at === null
  ) {
    next.last_message_at = patch.last_message_at;
  }
  if (typeof patch.updated_at === 'string') next.updated_at = patch.updated_at;
  if (typeof revision === 'number') next.revision = revision;
  return next;
}

function parseBotGroupMessageView(
  raw: Record<string, unknown>,
): BotGroupMessageView | null {
  if (
    typeof raw.id !== 'string' ||
    typeof raw.group_id !== 'string' ||
    (raw.sender_kind !== 'user' && raw.sender_kind !== 'bot') ||
    typeof raw.sender_name !== 'string' ||
    typeof raw.content !== 'string' ||
    (raw.status !== 'pending' &&
      raw.status !== 'streaming' &&
      raw.status !== 'completed' &&
      raw.status !== 'failed') ||
    typeof raw.created_at !== 'string'
  ) {
    return null;
  }
  const mentioned = Array.isArray(raw.mentioned_bot_ids)
    ? raw.mentioned_bot_ids.filter((id): id is string => typeof id === 'string')
    : [];
  return {
    id: raw.id,
    group_id: raw.group_id,
    sender_kind: raw.sender_kind,
    sender_bot_id:
      typeof raw.sender_bot_id === 'string' ? raw.sender_bot_id : null,
    sender_name: raw.sender_name,
    content: raw.content,
    reply_policy: parseBotGroupReplyPolicy(raw.reply_policy),
    mentioned_bot_ids: mentioned,
    status: raw.status,
    error_message:
      typeof raw.error_message === 'string' ? raw.error_message : null,
    created_at: raw.created_at,
  };
}

function sortBotGroupsByActivity(
  groups: readonly BotGroupView[],
): BotGroupView[] {
  return [...groups].sort((a, b) => {
    const ta = a.last_message_at ?? a.updated_at;
    const tb = b.last_message_at ?? b.updated_at;
    if (ta !== tb) return ta < tb ? 1 : -1;
    return b.id.localeCompare(a.id);
  });
}

function upsertBotGroupMessage(
  existing: readonly BotGroupMessageView[],
  incoming: BotGroupMessageView,
): BotGroupMessageView[] {
  const idx = existing.findIndex((m) => m.id === incoming.id);
  if (idx >= 0) {
    const next = [...existing];
    next[idx] = incoming;
    return next;
  }
  const next = [...existing, incoming];
  next.sort((a, b) => {
    if (a.created_at !== b.created_at) {
      return a.created_at < b.created_at ? -1 : 1;
    }
    return a.id.localeCompare(b.id);
  });
  return next;
}

/**
 * 通道一全局增量同步桥：消费 `GET /v1/events/stream`（断流自动兜底 `/v1/events/changes`），
 * 对 React Query 缓存执行精准 Delta 更新而非全量 `invalidateQueries` 雪崩。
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
      hiddenInterval: this.#opts.hiddenInterval,
      backoff: this.#opts.backoff,
      onState: (state) => {
        if (this.#opts.signal.aborted) return;
        const connection = getConnectionState().connection;
        const connectionActions = getConnectionActions();
        if (state.kind === 'live') {
          const firstOrRecovered = !connection.everLive || state.recovered;
          connectionActions.markLive();
          if (firstOrRecovered) {
            void this.refreshHealth();
            void this.#opts.queryClient.invalidateQueries({
              queryKey: queryKeys.bootstrap(),
            });
            if (state.recovered) {
              void this.#opts.queryClient.refetchQueries({ type: 'active' });
            }
          }
          return;
        }
        if (state.kind === 'retrying') {
          const reason: OfflineReason =
            state.error instanceof ApiError && state.error.unavailable
              ? 'unavailable'
              : 'network';
          connectionActions.markOffline(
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
        // 仅在服务端明确发出 resync_required 时定向刷新活跃查询，并失效共享 WorkItem 缓存防失步
        void this.#opts.queryClient.invalidateQueries({
          queryKey: workItemQueryKeys.all(),
        });
        void this.#opts.queryClient.refetchQueries({ type: 'active' });
        void this.refreshHealth();
        this.#notify('reset');
      },
      onDeltas: (deltas) => {
        if (this.#opts.signal.aborted) return;
        this.#applyDeltas(deltas);
        this.#notify(deltas);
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
      getConnectionActions().setHealth(health);
      this.#opts.queryClient.setQueryData(queryKeys.health(), health);
    } catch (error) {
      if (isAbort(error) || isAborted()) return;
      if (error instanceof ApiError && error.unauthorized) {
        this.#opts.onUnauthorized(error);
      }
    }
  }

  #applyDeltas(deltas: GlobalDeltaEvent[]): void {
    const qc = this.#opts.queryClient;
    let needsHealth = false;
    let needsBootstrap = false;
    const dirtyWorktreeFs = new Set<string>();
    const dirtyWorktreeGit = new Set<string>();

    for (const delta of deltas) {
      const { entity, entity_id: id, op, payload, scope, revision } = delta;

      switch (entity) {
        case 'session': {
          if (op === 'updated' && Object.keys(payload).length > 0) {
            qc.setQueryData<Session>(queryKeys.session(id), (prev) =>
              prev ? patchSessionRecord(prev, payload, revision) : prev,
            );
            this.#patchPagedLists<Session>(['sessions'], (s) =>
              s.id === id ? patchSessionRecord(s, payload, revision) : s,
            );
            if (typeof payload.latest_seq === 'number') {
              void qc.invalidateQueries({ queryKey: queryKeys.transcript(id) });
            }
          } else if (op === 'deleted') {
            qc.removeQueries({ queryKey: queryKeys.session(id) });
            this.#filterPagedLists(['sessions'], (s) => s.id !== id);
          } else {
            void qc.invalidateQueries({ queryKey: ['sessions'] });
            void qc.invalidateQueries({ queryKey: queryKeys.session(id) });
            void qc.invalidateQueries({ queryKey: queryKeys.transcript(id) });
          }
          break;
        }
        case 'run': {
          needsHealth = true;
          const sid = scope.session_id;
          if (sid) {
            void qc.invalidateQueries({ queryKey: queryKeys.session(sid) });
            void qc.invalidateQueries({ queryKey: queryKeys.transcript(sid) });
          }
          void qc.invalidateQueries({ queryKey: ['sessions'] });
          break;
        }
        case 'run_queue': {
          const sid = scope.session_id ?? id;
          void qc.invalidateQueries({ queryKey: queryKeys.sessionQueue(sid) });
          void qc.invalidateQueries({ queryKey: queryKeys.session(sid) });
          break;
        }
        case 'bot': {
          needsBootstrap = true;
          if (op === 'updated' && Object.keys(payload).length > 0) {
            this.#patchPagedLists<Bot>(['bots'], (b) =>
              b.id === id ? patchBotRecord(b, payload, revision) : b,
            );
            void qc.invalidateQueries({ queryKey: queryKeys.botDetail(id) });
          } else {
            void qc.invalidateQueries({ queryKey: ['bots'] });
            void qc.invalidateQueries({ queryKey: queryKeys.botDetail(id) });
          }
          void qc.invalidateQueries({ queryKey: queryKeys.botGroups() });
          break;
        }
        case 'bot_group': {
          if (op === 'deleted') {
            qc.removeQueries({ queryKey: queryKeys.botGroup(id) });
            qc.removeQueries({ queryKey: queryKeys.botGroupMessages(id) });
            qc.setQueryData<BotGroupListResponse>(
              queryKeys.botGroups(),
              (prev) =>
                prev
                  ? {
                      ...prev,
                      items: prev.items.filter((g) => g.id !== id),
                    }
                  : prev,
            );
          } else if (op === 'created') {
            const parsed = parseBotGroupView(payload);
            if (parsed) {
              qc.setQueryData<BotGroupView>(queryKeys.botGroup(id), parsed);
              qc.setQueryData<BotGroupListResponse>(
                queryKeys.botGroups(),
                (prev) => {
                  const items = prev?.items ?? [];
                  const exists = items.some((g) => g.id === parsed.id);
                  const merged = exists
                    ? items.map((g) => (g.id === parsed.id ? parsed : g))
                    : [parsed, ...items];
                  return { items: sortBotGroupsByActivity(merged) };
                },
              );
            } else {
              void qc.invalidateQueries({ queryKey: queryKeys.botGroups() });
            }
          } else {
            const hasPayload = Object.keys(payload).length > 0;
            const parsedFull = hasPayload ? parseBotGroupView(payload) : null;
            const currentList = qc.getQueryData<BotGroupListResponse>(
              queryKeys.botGroups(),
            );
            const hasInList = Boolean(
              currentList?.items.some((g) => g.id === id),
            );
            const canPatchInPlace =
              hasPayload && (hasInList || parsedFull !== null);
            if (hasPayload) {
              qc.setQueryData<BotGroupView>(queryKeys.botGroup(id), (prev) => {
                if (prev) return patchBotGroupRecord(prev, payload, revision);
                return parsedFull ?? prev;
              });
              qc.setQueryData<BotGroupListResponse>(
                queryKeys.botGroups(),
                (prev) => {
                  if (!prev) return prev;
                  const idx = prev.items.findIndex((g) => g.id === id);
                  if (idx === -1) {
                    if (!parsedFull) return prev;
                    return {
                      items: sortBotGroupsByActivity([
                        parsedFull,
                        ...prev.items,
                      ]),
                    };
                  }
                  const nextItems = prev.items.map((g) =>
                    g.id === id ? patchBotGroupRecord(g, payload, revision) : g,
                  );
                  return { items: sortBotGroupsByActivity(nextItems) };
                },
              );
            }
            if (!canPatchInPlace) {
              void qc.invalidateQueries({ queryKey: queryKeys.botGroups() });
              void qc.invalidateQueries({ queryKey: queryKeys.botGroup(id) });
            }
          }
          break;
        }
        case 'bot_group_message': {
          const groupId =
            scope.group_id ??
            (typeof payload.group_id === 'string' ? payload.group_id : null);
          if (!groupId) break;
          const parsedMsg = parseBotGroupMessageView(payload);
          if (parsedMsg) {
            qc.setQueryData<BotGroupMessageListResponse>(
              queryKeys.botGroupMessages(groupId),
              (prev) => {
                // 未打开过的群聊不凭空写入残缺单条缓存页，交由进入群聊时完整拉取历史消息
                if (!prev) return prev;
                return {
                  ...prev,
                  items: upsertBotGroupMessage(prev.items, parsedMsg),
                };
              },
            );
          } else {
            void qc.invalidateQueries({
              queryKey: queryKeys.botGroupMessages(groupId),
            });
          }
          break;
        }
        case 'project': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: ['projects'] });
          void qc.invalidateQueries({ queryKey: queryKeys.project(id) });
          break;
        }
        case 'worktree': {
          needsBootstrap = true;
          const pid = scope.project_id;
          if (pid) {
            void qc.invalidateQueries({ queryKey: queryKeys.worktrees(pid) });
          } else {
            void qc.invalidateQueries({ queryKey: ['project'] });
          }
          void qc.invalidateQueries({ queryKey: queryKeys.worktree(id) });
          break;
        }
        case 'inbox': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: ['inbox'] });
          void qc.invalidateQueries({ queryKey: workItemQueryKeys.all() });
          break;
        }
        case 'work_item': {
          needsBootstrap = true;
          if (op === 'deleted') {
            qc.removeQueries({ queryKey: workItemQueryKeys.detail(id) });
            qc.removeQueries({ queryKey: workItemQueryKeys.comments(id) });
          }
          void qc.invalidateQueries({ queryKey: workItemQueryKeys.all() });
          break;
        }
        case 'work_item_comment':
        case 'work_item_link':
        case 'work_item_dependency': {
          void qc.invalidateQueries({ queryKey: workItemQueryKeys.all() });
          break;
        }
        case 'workflow': {
          if (op === 'updated' && Object.keys(payload).length > 0) {
            this.#patchPagedLists<Workflow>(['workflows'], (w) =>
              w.id === id ? patchWorkflowRecord(w, payload, revision) : w,
            );
          } else {
            void qc.invalidateQueries({ queryKey: ['workflows'] });
          }
          break;
        }
        case 'workflow_run': {
          const wfId = scope.workflow_id;
          if (wfId) {
            void qc.invalidateQueries({
              queryKey: queryKeys.workflowRuns(wfId),
            });
          }
          void qc.invalidateQueries({ queryKey: ['workflows'] });
          break;
        }
        case 'connector': {
          needsHealth = true;
          if (op === 'updated' && Object.keys(payload).length > 0) {
            this.#patchPagedLists<Connector>(['connectors'], (c) =>
              c.id === id ? patchConnectorRecord(c, payload, revision) : c,
            );
          } else {
            void qc.invalidateQueries({ queryKey: ['connectors'] });
          }
          void qc.invalidateQueries({
            queryKey: queryKeys.connectorWhitelist(id),
          });
          break;
        }
        case 'code_comment': {
          void qc.invalidateQueries({ queryKey: ['code-comments'] });
          break;
        }
        case 'memory':
        case 'memory_tidy': {
          const botId = scope.bot_id;
          if (botId) {
            void qc.invalidateQueries({ queryKey: queryKeys.botMemory(botId) });
            void qc.invalidateQueries({
              queryKey: queryKeys.botMemoryTidyRuns(botId),
            });
            void qc.invalidateQueries({ queryKey: queryKeys.botSoul(botId) });
          } else {
            void qc.invalidateQueries({ queryKey: ['bot'] });
          }
          break;
        }
        case 'settings': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: queryKeys.settings() });
          break;
        }
        case 'harness':
        case 'models': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: queryKeys.harnesses() });
          break;
        }
        case 'fs': {
          const wid = scope.worktree_id ?? id;
          if (wid) dirtyWorktreeFs.add(wid);
          break;
        }
        case 'git': {
          const wid = scope.worktree_id ?? id;
          if (wid) dirtyWorktreeGit.add(wid);
          break;
        }
        case 'swarm_task':
        case 'swarm_dispatch':
        case 'bot_message': {
          const swarmId = scope.swarm_id;
          if (swarmId) {
            void qc.invalidateQueries({
              queryKey: queryKeys.swarmTasks(swarmId),
            });
            void qc.invalidateQueries({
              queryKey: queryKeys.swarmMessages(swarmId),
            });
          }
          break;
        }
        case 'host_bridge': {
          needsHealth = true;
          void qc.invalidateQueries({ queryKey: queryKeys.hosts() });
          break;
        }
        default:
          break;
      }
    }

    for (const wid of dirtyWorktreeFs) {
      void qc.invalidateQueries({ queryKey: ['worktree', wid, 'tree'] });
      void qc.invalidateQueries({ queryKey: ['worktree', wid, 'file'] });
    }
    for (const wid of dirtyWorktreeGit) {
      void qc.invalidateQueries({ queryKey: ['worktree', wid, 'git'] });
    }
    if (needsBootstrap) {
      void qc.invalidateQueries({ queryKey: queryKeys.bootstrap() });
    }
    if (needsHealth) {
      void this.refreshHealth();
    }
  }

  #patchPagedLists<T>(
    prefix: readonly unknown[],
    updater: (item: T) => T,
  ): void {
    type PageShape = { items: T[] };
    const qc = this.#opts.queryClient;
    qc.setQueriesData<unknown>({ queryKey: prefix }, (prev: unknown) => {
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
            items: p.items.map(updater),
          })),
        };
      }
      if ('items' in prev && Array.isArray((prev as PageShape).items)) {
        const page = prev as PageShape;
        return { ...page, items: page.items.map(updater) };
      }
      return prev;
    });
  }

  #filterPagedLists(
    prefix: readonly unknown[],
    predicate: (item: { id: string }) => boolean,
  ): void {
    type PageShape = { items: { id: string }[] };
    const qc = this.#opts.queryClient;
    qc.setQueriesData<unknown>({ queryKey: prefix }, (prev: unknown) => {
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
            items: p.items.filter(predicate),
          })),
        };
      }
      if ('items' in prev && Array.isArray((prev as PageShape).items)) {
        const page = prev as PageShape;
        return { ...page, items: page.items.filter(predicate) };
      }
      return prev;
    });
  }

  #notify(payload: GlobalDeltaEvent[] | 'reset'): void {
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
