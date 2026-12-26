import type { InfiniteData, QueryClient } from '@tanstack/react-query';

import { queryKeys } from './query-keys';
import { workItemQueryKeys } from './work-item-queries';
import {
  dispatchUINavigate,
  dispatchWorkbenchCommand,
} from './workbench-command-dispatcher';

import {
  ApiError,
  isAbort,
  watchChanges,
  type ApiClient,
  type Automation,
  type Bootstrap,
  type Bot,
  type Connector,
  type DelegationStatusApi,
  type GlobalDeltaEvent,
  type Session,
  type SessionDelegationsResponse,
  type Sleep,
  type Visibility,
  type Watcher,
} from '@/lib/api';
import { closeDesktopBrowserTab, isElectronDesktop } from '@/lib/desktop';
import { describeError } from '@/lib/errors';
import { logger } from '@/lib/logger';
import {
  getConnectionActions,
  getConnectionState,
  type OfflineReason,
} from '@/store/connection';
import { getPrefsState } from '@/store/prefs';
import {
  extractBotIdFromSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  type SpaceKey,
} from '@/store/workbench';

export type ChangeListener = (deltas: GlobalDeltaEvent[] | 'reset') => void;

export interface ChangeSyncOptions {
  api: ApiClient;
  queryClient: QueryClient;
  signal: AbortSignal;
  /** 可选初始全局变更游标；缺省读取 `queryClient` 中已缓存的 `bootstrap.latest_change_seq`。 */
  initialSeq?: number;
  sleep?: Sleep;
  visibility?: Visibility;
  hiddenInterval?: number;
  backoff?: { initial: number; max: number };
  healthInterval?: number;
  onUnauthorized: (error: ApiError) => void;
}

const DEFAULT_HEALTH_INTERVAL = 15_000;

const TERMINAL_RUN_ACTIVITY_STATES = new Set([
  'completed',
  'failed',
  'cancelled',
  'interrupted',
]);

function mapRunActivityStatusToDelegationStatus(
  rawStatus: string,
): DelegationStatusApi | null {
  switch (rawStatus) {
    case 'running':
    case 'queued':
    case 'waiting_for_peer':
      return 'running';
    case 'waiting_for_user':
    case 'needs_you':
      return 'needs_you';
    case 'failed':
      return 'failed';
    case 'completed':
    case 'cancelled':
    case 'interrupted':
      return 'completed';
    default:
      return null;
  }
}

function patchSessionRecord(
  session: Session,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): Session {
  if (
    typeof revision === 'number' &&
    typeof session.revision === 'number' &&
    revision < session.revision
  ) {
    return session;
  }
  const next: Session = { ...session };
  if (typeof patch.title === 'string') next.title = patch.title;
  if (typeof patch.pinned === 'boolean') next.pinned = patch.pinned;
  if (typeof patch.muted === 'boolean') next.muted = patch.muted;
  if (typeof patch.unread_count === 'number')
    next.unread_count = patch.unread_count;
  if (typeof patch.latest_seq === 'number') next.latest_seq = patch.latest_seq;
  if (typeof patch.last_read_seq === 'number')
    next.last_read_seq = patch.last_read_seq;
  if (typeof patch.mark_read_seq === 'number') {
    next.last_read_seq = Math.max(next.last_read_seq, patch.mark_read_seq);
  }
  if (
    typeof patch.unread_count !== 'number' &&
    (typeof patch.last_read_seq === 'number' ||
      typeof patch.mark_read_seq === 'number' ||
      typeof patch.latest_seq === 'number')
  ) {
    next.unread_count =
      next.last_read_seq >= next.latest_seq
        ? 0
        : Math.max(0, next.latest_seq - next.last_read_seq);
  }
  if (typeof patch.queued_count === 'number')
    next.queued_count = patch.queued_count;
  if (typeof patch.bot_id === 'string') next.bot_id = patch.bot_id;
  if (typeof patch.bot_name === 'string') next.bot_name = patch.bot_name;
  if (typeof patch.project_id === 'string' || patch.project_id === null) {
    next.project_id = patch.project_id;
  }
  if (typeof patch.worktree_id === 'string' || patch.worktree_id === null) {
    next.worktree_id = patch.worktree_id;
  }
  if (
    patch.harness_id === 'native' ||
    patch.harness_id === 'claude' ||
    patch.harness_id === 'codex' ||
    patch.harness_id === 'agy'
  ) {
    next.harness_id = patch.harness_id;
  }
  if (typeof patch.last_message_preview === 'string') {
    next.last_message_preview = patch.last_message_preview;
  }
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
  if (
    typeof revision === 'number' &&
    typeof bot.revision === 'number' &&
    revision < bot.revision
  ) {
    return bot;
  }
  const next: Bot = { ...bot };
  if (typeof patch.name === 'string') next.name = patch.name;
  if (typeof patch.role === 'string') next.role = patch.role;
  if (typeof patch.enabled === 'boolean') next.enabled = patch.enabled;
  if (typeof patch.paused === 'boolean') next.paused = patch.paused;
  if (typeof patch.muted === 'boolean') next.muted = patch.muted;
  if (typeof patch.default_harness_id === 'string')
    next.default_harness_id = patch.default_harness_id;
  if (typeof patch.default_model === 'string' || patch.default_model === null) {
    next.default_model = patch.default_model;
  }
  if (typeof patch.folder_id === 'string' || patch.folder_id === null) {
    next.folder_id = patch.folder_id;
  }
  if (typeof patch.folder_position === 'number') {
    next.folder_position = patch.folder_position;
  }
  if (typeof revision === 'number') next.revision = revision;
  return next;
}

function patchAutomationRecord(
  automation: Automation,
  patch: Record<string, unknown>,
  revision: number | null | undefined,
): Automation {
  if (
    typeof revision === 'number' &&
    typeof automation.revision === 'number' &&
    revision < automation.revision
  ) {
    return automation;
  }
  const next: Automation = { ...automation };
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
  if (
    typeof revision === 'number' &&
    typeof conn.revision === 'number' &&
    revision < conn.revision
  ) {
    return conn;
  }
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
    const readBootstrapSeq = (): number | undefined => {
      const cached = this.#opts.queryClient.getQueryData<Bootstrap>(
        queryKeys.bootstrap(),
      );
      return typeof cached?.latest_change_seq === 'number' &&
        cached.latest_change_seq >= 0
        ? cached.latest_change_seq
        : undefined;
    };
    const initialSeq = this.#opts.initialSeq ?? readBootstrapSeq();
    const watchClient: Pick<ApiClient, 'streamGlobalEvents' | 'listChanges'> = {
      streamGlobalEvents: (after, handlers, signal) =>
        this.#opts.api.streamGlobalEvents(
          after ?? readBootstrapSeq(),
          handlers,
          signal,
        ),
      listChanges: (query, signal) => {
        const currentAfter = query?.after ?? 0;
        const resolvedAfter =
          currentAfter > 0 ? currentAfter : (readBootstrapSeq() ?? 0);
        return this.#opts.api.listChanges(
          { ...query, after: resolvedAfter },
          signal,
        );
      },
    };
    this.#watcher = watchChanges({
      client: watchClient,
      initialSeq,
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
            describeError(state.error, getPrefsState().locale),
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
    let needsBots = false;
    const dirtyWorktreeFs = new Set<string>();
    const dirtyWorktreeGit = new Set<string>();

    for (const delta of deltas) {
      const { entity, entity_id: id, op, payload, scope, revision } = delta;
      const isUpdateOp = op === 'updated' || op === 'state_changed';

      if (
        delta.event === 'run.activity' ||
        delta.event === 'run.state' ||
        (entity === 'run' && op === 'activity')
      ) {
        const sid =
          (typeof payload.session_id === 'string' &&
            payload.session_id.trim()) ||
          scope.session_id ||
          '';
        const botId =
          (typeof payload.bot_id === 'string' && payload.bot_id.trim()) ||
          scope.bot_id ||
          '';
        const parentSid =
          (typeof payload.parent_session_id === 'string' &&
            payload.parent_session_id.trim()) ||
          scope.parent_session_id ||
          '';
        const runId =
          (typeof payload.run_id === 'string' && payload.run_id.trim()) ||
          scope.run_id ||
          id;
        const rawStatus =
          typeof payload.status === 'string'
            ? payload.status.trim()
            : typeof payload.state === 'string'
              ? payload.state.trim()
              : '';
        const currentActivity =
          typeof payload.current_activity === 'string'
            ? payload.current_activity
            : '';
        const isTerminal = TERMINAL_RUN_ACTIVITY_STATES.has(rawStatus);

        if (isTerminal) {
          needsBots = true;
          needsBootstrap = true;
          if (botId) {
            void qc.invalidateQueries({
              queryKey: queryKeys.botDetail(botId),
            });
          }
        }

        if (sid) {
          qc.setQueryData<Session>(queryKeys.session(sid), (prev) => {
            if (!prev) return prev;
            if (isTerminal) {
              if (!prev.active_run) return prev;
              if (runId && prev.active_run.id !== runId) return prev;
              return { ...prev, active_run: null };
            }
            const nextStatus =
              rawStatus === 'running' ||
              rawStatus === 'queued' ||
              rawStatus === 'waiting_for_user' ||
              rawStatus === 'waiting_for_peer' ||
              rawStatus === 'interrupted'
                ? rawStatus
                : (prev.active_run?.status ?? 'running');
            const isNewRun = Boolean(runId && prev.active_run?.id !== runId);
            return {
              ...prev,
              active_run: {
                id: runId || prev.active_run?.id || '',
                status: nextStatus,
                started_at: isNewRun
                  ? delta.at
                  : (prev.active_run?.started_at ?? delta.at),
                current_activity:
                  currentActivity ||
                  (isNewRun
                    ? null
                    : (prev.active_run?.current_activity ?? null)),
              },
            };
          });

          if (isTerminal) {
            this.#patchPagedLists<Session>(['sessions'], (s) => {
              if (s.id !== sid || !s.active_run) return s;
              if (runId && s.active_run.id !== runId) return s;
              return { ...s, active_run: null };
            });
            void qc.invalidateQueries({ queryKey: queryKeys.session(sid) });
            void qc.invalidateQueries({ queryKey: ['sessions'] });
          }

          const nextDelegationStatus =
            mapRunActivityStatusToDelegationStatus(rawStatus);
          const patchDelegationList = (
            prev: SessionDelegationsResponse | undefined,
          ): SessionDelegationsResponse | undefined => {
            if (!prev?.items.length) return prev;
            let changed = false;
            const nextItems: SessionDelegationsResponse['items'] = [];
            for (const item of prev.items) {
              if (item.session_id !== sid) {
                nextItems.push(item);
                continue;
              }
              const resolvedStatus = nextDelegationStatus ?? item.status;
              const resolvedActivity = currentActivity || item.current_activity;
              if (
                item.status === resolvedStatus &&
                item.current_activity === resolvedActivity
              ) {
                nextItems.push(item);
                continue;
              }
              changed = true;
              nextItems.push({
                ...item,
                status: resolvedStatus,
                current_activity: resolvedActivity,
                ...(resolvedStatus !== 'needs_you'
                  ? { pending_decision: null }
                  : {}),
              });
            }
            return changed ? { ...prev, items: nextItems } : prev;
          };

          if (parentSid) {
            const existingParentList =
              qc.getQueryData<SessionDelegationsResponse>(
                queryKeys.sessionDelegations(parentSid),
              );
            const hasEntry = existingParentList?.items.some(
              (item) => item.session_id === sid,
            );
            qc.setQueryData<SessionDelegationsResponse>(
              queryKeys.sessionDelegations(parentSid),
              patchDelegationList,
            );
            if (
              !hasEntry ||
              nextDelegationStatus === 'needs_you' ||
              isTerminal
            ) {
              void qc.invalidateQueries({
                queryKey: queryKeys.sessionDelegations(parentSid),
              });
            }
          } else {
            qc.setQueriesData<SessionDelegationsResponse>(
              {
                predicate: (q) =>
                  q.queryKey[0] === 'session' &&
                  q.queryKey[2] === 'delegations',
              },
              patchDelegationList,
            );
            if (nextDelegationStatus === 'needs_you' || isTerminal) {
              void qc.invalidateQueries({
                predicate: (q) =>
                  q.queryKey[0] === 'session' &&
                  q.queryKey[2] === 'delegations',
                refetchType: 'active',
              });
            }
          }
        } else if (isTerminal) {
          void qc.invalidateQueries({ queryKey: ['sessions'] });
        }
        continue;
      }

      if (
        delta.event === 'ui.navigate' ||
        (entity === 'workbench' && op === 'navigate')
      ) {
        const sid =
          (typeof payload.session_id === 'string' &&
            payload.session_id.trim()) ||
          scope.session_id ||
          undefined;
        const cachedSession = sid
          ? qc.getQueryData<Session>(queryKeys.session(sid))
          : undefined;
        const fallbackBotId =
          (typeof payload.bot_id === 'string' && payload.bot_id.trim()) ||
          scope.bot_id ||
          cachedSession?.bot_id ||
          null;
        const botsPage = qc.getQueryData<{ items?: Bot[] }>(['bots']);
        const matchedBot = fallbackBotId
          ? botsPage?.items?.find((b) => b.id === fallbackBotId)
          : undefined;
        const requestId =
          (typeof payload.request_id === 'string' &&
            payload.request_id.trim()) ||
          id;
        const navPayload: Record<string, unknown> = {
          ...payload,
          ...(payload.request_id === undefined && requestId
            ? { request_id: requestId }
            : {}),
        };
        const result = dispatchUINavigate(navPayload, {
          fallbackBotId,
          fallbackBotName: matchedBot?.name ?? cachedSession?.bot_name ?? null,
          fallbackSessionId: sid ?? null,
          eventAt: delta.at,
        });
        if (
          requestId &&
          !result.deduped &&
          typeof this.#opts.api.ackWorkbenchCommand === 'function'
        ) {
          void this.#opts.api
            .ackWorkbenchCommand({
              command_id: requestId,
              status: result.ackStatus,
            })
            .catch(() => {
              // 后端已超时或未等待回执时静默降级，不阻塞全局同步流。
            });
        }
        continue;
      }

      if (
        delta.event === 'workbench.command' ||
        entity === 'workbench' ||
        entity === 'workbench_command' ||
        entity === 'workbench.command' ||
        (entity === 'lease' &&
          (op === 'revoked' ||
            op === 'deleted' ||
            payload.action === 'cleanup_lease'))
      ) {
        const sid = scope.session_id;
        const cachedSession = sid
          ? qc.getQueryData<Session>(queryKeys.session(sid))
          : undefined;
        const fallbackBotId = scope.bot_id ?? cachedSession?.bot_id ?? null;
        const botsPage = qc.getQueryData<{ items?: Bot[] }>(['bots']);
        const matchedBot = fallbackBotId
          ? botsPage?.items?.find((b) => b.id === fallbackBotId)
          : undefined;
        const normalizedPayload: Record<string, unknown> =
          entity === 'lease' && !payload.action
            ? {
                ...payload,
                ...(payload.session_id === undefined && sid
                  ? { session_id: sid }
                  : {}),
                action: 'cleanup_lease',
                lease_id: payload.lease_id ?? scope.lease_id ?? id,
              }
            : {
                ...payload,
                ...(payload.session_id === undefined && sid
                  ? { session_id: sid }
                  : {}),
                ...(payload.command_id === undefined && id.startsWith('cmd_')
                  ? { command_id: id }
                  : {}),
                ...(payload.lease_id === undefined && scope.lease_id
                  ? { lease_id: scope.lease_id }
                  : {}),
              };
        const result = dispatchWorkbenchCommand(normalizedPayload, {
          fallbackBotId,
          fallbackBotName: matchedBot?.name ?? cachedSession?.bot_name ?? null,
          fallbackSessionId: sid ?? null,
        });
        const commandId =
          typeof normalizedPayload.command_id === 'string'
            ? normalizedPayload.command_id.trim()
            : '';
        if (
          commandId &&
          !result.deduped &&
          typeof this.#opts.api.ackWorkbenchCommand === 'function'
        ) {
          void this.#opts.api
            .ackWorkbenchCommand({
              command_id: commandId,
              status: result.applied ? 'layout_applied' : 'ignored',
            })
            .catch(() => {
              // 后端未开启或已超时的回执静默降级，不阻塞全局同步流。
            });
        }
        continue;
      }

      switch (entity) {
        case 'session': {
          if (isUpdateOp && Object.keys(payload).length > 0) {
            qc.setQueryData<Session>(queryKeys.session(id), (prev) =>
              prev ? patchSessionRecord(prev, payload, revision) : prev,
            );
            this.#patchPagedLists<Session>(['sessions'], (s) =>
              s.id === id ? patchSessionRecord(s, payload, revision) : s,
            );
            const noticeCode =
              typeof payload.code === 'string' ? payload.code : '';
            if (
              typeof payload.latest_seq === 'number' ||
              typeof payload.seq === 'number' ||
              noticeCode === 'bot.create_offer' ||
              noticeCode === 'bot.create_offer.resolved'
            ) {
              void qc.invalidateQueries({ queryKey: queryKeys.transcript(id) });
            }
            if (noticeCode === 'bot.create_offer.resolved') {
              needsBots = true;
              needsBootstrap = true;
            }
            const affectsUnreadOrRun =
              op === 'state_changed' ||
              typeof payload.unread_count === 'number' ||
              typeof payload.last_read_seq === 'number' ||
              typeof payload.mark_read_seq === 'number' ||
              typeof payload.latest_seq === 'number' ||
              'archived_at' in payload ||
              typeof payload.muted === 'boolean';
            if (affectsUnreadOrRun) {
              // 会话状态/未读/已读/归档/静音变更会影响 Bot.runtime_summary（unread_session_count / active_run_count）
              needsBots = true;
              if (scope.bot_id) {
                void qc.invalidateQueries({
                  queryKey: queryKeys.botDetail(scope.bot_id),
                });
              }
            }
            if (op === 'state_changed') {
              void qc.invalidateQueries({ queryKey: queryKeys.session(id) });
              void qc.invalidateQueries({ queryKey: ['sessions'] });
            }
          } else if (op === 'deleted') {
            qc.removeQueries({ queryKey: queryKeys.session(id) });
            this.#filterPagedLists(['sessions'], (s) => s.id !== id);
            void qc.invalidateQueries({ queryKey: ['session-branches'] });
            needsBots = true;
            needsBootstrap = true;
          } else {
            void qc.invalidateQueries({ queryKey: ['sessions'] });
            void qc.invalidateQueries({ queryKey: queryKeys.session(id) });
            void qc.invalidateQueries({ queryKey: queryKeys.transcript(id) });
            void qc.invalidateQueries({ queryKey: ['session-branches'] });
            needsBots = true;
            needsBootstrap = true;
          }
          break;
        }
        case 'run': {
          needsHealth = true;
          needsBots = true;
          needsBootstrap = true;
          const sid = scope.session_id;
          if (sid) {
            void qc.invalidateQueries({ queryKey: queryKeys.session(sid) });
            void qc.invalidateQueries({ queryKey: queryKeys.transcript(sid) });
            void qc.invalidateQueries({
              queryKey: queryKeys.sessionDelegations(sid),
            });
          }
          if (scope.parent_session_id) {
            void qc.invalidateQueries({
              queryKey: queryKeys.sessionDelegations(scope.parent_session_id),
            });
          }
          if (scope.bot_id) {
            void qc.invalidateQueries({
              queryKey: queryKeys.botDetail(scope.bot_id),
            });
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
          if (op === 'deleted') {
            void qc.cancelQueries({ queryKey: queryKeys.botDetail(id) });
            qc.removeQueries({
              queryKey: queryKeys.botDetail(id),
              type: 'inactive',
            });
            this.#filterPagedLists(['bots'], (b) => b.id !== id);
            void qc.invalidateQueries({ queryKey: ['bots'] });
            void qc.invalidateQueries({ queryKey: queryKeys.botFolders() });
            void qc.invalidateQueries({ queryKey: ['sessions'] });
            break;
          }
          if (isUpdateOp && Object.keys(payload).length > 0) {
            this.#patchPagedLists<Bot>(['bots'], (b) =>
              b.id === id ? patchBotRecord(b, payload, revision) : b,
            );
            void qc.invalidateQueries({ queryKey: queryKeys.botDetail(id) });
          } else {
            void qc.invalidateQueries({ queryKey: ['bots'] });
            void qc.invalidateQueries({ queryKey: queryKeys.botDetail(id) });
          }
          void qc.invalidateQueries({ queryKey: queryKeys.botSoul(id) });
          void qc.invalidateQueries({ queryKey: queryKeys.botMemoryIndex(id) });
          void qc.invalidateQueries({
            queryKey: queryKeys.botPromptPreview(id),
          });
          void qc.invalidateQueries({
            predicate: (q) =>
              q.queryKey[0] === 'session' && q.queryKey[2] === 'prompt-preview',
          });
          void qc.invalidateQueries({ queryKey: queryKeys.botFolders() });
          break;
        }
        case 'bot_folder': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: queryKeys.botFolders() });
          if (
            op === 'deleted' ||
            typeof payload.marked_session_count === 'number'
          ) {
            needsBots = true;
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
          needsBots = true;
          void qc.invalidateQueries({ queryKey: ['inbox'] });
          void qc.invalidateQueries({ queryKey: workItemQueryKeys.all() });
          void qc.invalidateQueries({ queryKey: ['browser-handoff-by-tab'] });
          void qc.invalidateQueries({
            predicate: (q) =>
              q.queryKey[0] === 'session' &&
              (q.queryKey[2] === 'delegations' ||
                q.queryKey[2] === 'browser-handoffs'),
          });
          if (payload.kind === 'soul_edit' && scope.bot_id) {
            void qc.invalidateQueries({
              queryKey: queryKeys.botSoul(scope.bot_id),
            });
          }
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
        case 'automation':
        case 'once_wait':
        case 'event_wait': {
          if (
            entity === 'automation' &&
            isUpdateOp &&
            Object.keys(payload).length > 0
          ) {
            this.#patchPagedLists<Automation>(['automations'], (a) =>
              a.id === id ? patchAutomationRecord(a, payload, revision) : a,
            );
          } else {
            void qc.invalidateQueries({ queryKey: ['automations'] });
          }
          if (entity === 'event_wait' || entity === 'once_wait') {
            needsBootstrap = true;
          }
          break;
        }
        case 'automation_run': {
          const automationId = scope.automation_id;
          if (automationId) {
            void qc.invalidateQueries({
              queryKey: queryKeys.automationRuns(automationId),
            });
          }
          void qc.invalidateQueries({ queryKey: ['automations'] });
          break;
        }
        case 'connector': {
          needsHealth = true;
          if (isUpdateOp && Object.keys(payload).length > 0) {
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
        case 'terminal': {
          const wid = scope.worktree_id;
          if (wid) {
            void qc.invalidateQueries({
              queryKey: queryKeys.worktreeTerminals(wid),
            });
            void qc.invalidateQueries({
              queryKey: queryKeys.worktreePorts(wid),
            });
          } else {
            void qc.invalidateQueries({
              predicate: (q) =>
                q.queryKey[0] === 'worktree' &&
                (q.queryKey[2] === 'terminals' || q.queryKey[2] === 'ports'),
            });
          }
          break;
        }
        case 'github_snapshot': {
          void qc.invalidateQueries({ queryKey: workItemQueryKeys.all() });
          const wid = scope.worktree_id;
          if (wid) {
            void qc.invalidateQueries({ queryKey: queryKeys.worktreePrs(wid) });
          } else {
            void qc.invalidateQueries({
              predicate: (q) =>
                q.queryKey[0] === 'worktree' && q.queryKey[2] === 'prs',
            });
          }
          break;
        }
        case 'memory':
        case 'memory_tidy': {
          const botId = scope.bot_id;
          const projectId = scope.project_id;
          if (botId) {
            void qc.invalidateQueries({ queryKey: queryKeys.botMemory(botId) });
            void qc.invalidateQueries({
              queryKey: queryKeys.botMemoryIndex(botId),
            });
            void qc.invalidateQueries({
              queryKey: queryKeys.botMemoryTidyRuns(botId),
            });
            void qc.invalidateQueries({ queryKey: queryKeys.botSoul(botId) });
            void qc.invalidateQueries({
              queryKey: queryKeys.botPromptPreview(botId),
            });
          }
          if (projectId) {
            void qc.invalidateQueries({
              queryKey: ['project', projectId, 'memory'],
            });
          }
          if (!botId && !projectId) {
            void qc.invalidateQueries({ queryKey: ['bot'] });
            void qc.invalidateQueries({
              predicate: (q) =>
                q.queryKey[0] === 'project' && q.queryKey[2] === 'memory',
            });
          }
          void qc.invalidateQueries({
            predicate: (q) =>
              q.queryKey[0] === 'session' && q.queryKey[2] === 'prompt-preview',
          });
          break;
        }
        case 'settings': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: queryKeys.settings() });
          void qc.invalidateQueries({ queryKey: queryKeys.globalRules() });
          void qc.invalidateQueries({
            predicate: (q) =>
              (q.queryKey[0] === 'session' || q.queryKey[0] === 'bot') &&
              q.queryKey[2] === 'prompt-preview',
          });
          break;
        }
        case 'harness':
        case 'models': {
          needsBootstrap = true;
          void qc.invalidateQueries({ queryKey: queryKeys.harnesses() });
          if (entity === 'harness' && (!id || id === 'agy')) {
            void qc.invalidateQueries({ queryKey: queryKeys.agyAuth() });
            void qc.invalidateQueries({ queryKey: queryKeys.agyQuota() });
            void qc.invalidateQueries({ queryKey: ['usage'] });
          }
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
          if (entity === 'bot_message' && scope.session_id) {
            void qc.invalidateQueries({
              queryKey: queryKeys.session(scope.session_id),
            });
            void qc.invalidateQueries({ queryKey: ['sessions'] });
          }
          void qc.invalidateQueries({
            predicate: (q) =>
              q.queryKey[0] === 'session' && q.queryKey[2] === 'delegations',
          });
          if (entity === 'swarm_task' || entity === 'swarm_dispatch') {
            const rawTaskStatus =
              typeof payload.status === 'string'
                ? payload.status.trim()
                : typeof payload.state === 'string'
                  ? payload.state.trim()
                  : '';
            const opName: string = op;
            const isCancelledOrTerminal =
              opName === 'cancelled' ||
              op === 'deleted' ||
              payload.cancelled === true ||
              TERMINAL_RUN_ACTIVITY_STATES.has(rawTaskStatus);
            if (isCancelledOrTerminal) {
              needsBots = true;
              needsBootstrap = true;
              void qc.invalidateQueries({ queryKey: ['sessions'] });
              const affectedSessionIds = new Set<string>();
              for (const cand of [
                scope.session_id,
                typeof payload.session_id === 'string'
                  ? payload.session_id
                  : undefined,
                typeof payload.assigned_session_id === 'string'
                  ? payload.assigned_session_id
                  : undefined,
                typeof payload.worker_session_id === 'string'
                  ? payload.worker_session_id
                  : undefined,
              ]) {
                const trimmedSid = cand?.trim();
                if (trimmedSid) affectedSessionIds.add(trimmedSid);
              }
              for (const affectedSid of affectedSessionIds) {
                qc.setQueryData<Session>(
                  queryKeys.session(affectedSid),
                  (prev) =>
                    prev?.active_run ? { ...prev, active_run: null } : prev,
                );
                this.#patchPagedLists<Session>(['sessions'], (s) =>
                  s.id === affectedSid && s.active_run
                    ? { ...s, active_run: null }
                    : s,
                );
                void qc.invalidateQueries({
                  queryKey: queryKeys.session(affectedSid),
                });
              }
              for (const candBotId of [
                scope.bot_id,
                typeof payload.bot_id === 'string' ? payload.bot_id : undefined,
                typeof payload.assigned_bot_id === 'string'
                  ? payload.assigned_bot_id
                  : undefined,
                typeof payload.worker_bot_id === 'string'
                  ? payload.worker_bot_id
                  : undefined,
              ]) {
                const trimmedBotId = candBotId?.trim();
                if (trimmedBotId) {
                  void qc.invalidateQueries({
                    queryKey: queryKeys.botDetail(trimmedBotId),
                  });
                }
              }
            }
          }
          break;
        }
        case 'device': {
          void qc.invalidateQueries({ queryKey: queryKeys.devices() });
          void qc.invalidateQueries({ queryKey: queryKeys.hosts() });
          break;
        }
        case 'host_bridge': {
          needsHealth = true;
          void qc.invalidateQueries({ queryKey: queryKeys.hosts() });
          void qc.invalidateQueries({ queryKey: queryKeys.devices() });
          break;
        }
        case 'browser': {
          const browserTabId =
            typeof payload.browser_tab_id === 'string' &&
            payload.browser_tab_id.startsWith('btab_')
              ? payload.browser_tab_id
              : id.startsWith('btab_')
                ? id
                : '';
          if (browserTabId) {
            void qc.invalidateQueries({
              queryKey: ['browser-handoff-by-tab', browserTabId],
            });
          } else {
            void qc.invalidateQueries({ queryKey: ['browser-handoff-by-tab'] });
          }
          if (scope.session_id) {
            void qc.invalidateQueries({
              queryKey: ['session', scope.session_id, 'browser-handoffs'],
            });
          }
          if (!browserTabId) break;
          const wbState = getWorkbenchState();
          const wbActions = getWorkbenchActions();

          if (op === 'deleted') {
            if (isElectronDesktop()) {
              void closeDesktopBrowserTab(browserTabId).catch(() => undefined);
            }
            for (const spaceKey of Object.keys(
              wbState.spacesByKey,
            ) as SpaceKey[]) {
              const layout = wbState.spacesByKey[spaceKey];
              if (!layout) continue;
              for (const tab of layout.primary.tabs) {
                if (
                  tab.kind === 'browser' &&
                  tab.browserTabId === browserTabId
                ) {
                  wbActions.closeSpaceTab(spaceKey, 'primary', tab.id);
                }
              }
              for (const tab of layout.secondary?.tabs ?? []) {
                if (
                  tab.kind === 'browser' &&
                  tab.browserTabId === browserTabId
                ) {
                  wbActions.closeSpaceTab(spaceKey, 'secondary', tab.id);
                }
              }
            }
            break;
          }

          const rawUrl =
            typeof payload.url === 'string' ? payload.url.trim() : '';
          const effectiveUrl =
            rawUrl && rawUrl.toLowerCase() !== 'about:blank' ? rawUrl : '';
          const rawTitle =
            typeof payload.title === 'string' ? payload.title.trim() : '';

          let updatedExisting = false;
          for (const spaceKey of Object.keys(
            wbState.spacesByKey,
          ) as SpaceKey[]) {
            const layout = wbState.spacesByKey[spaceKey];
            if (!layout) continue;
            const existingTab = [
              ...layout.primary.tabs,
              ...(layout.secondary?.tabs ?? []),
            ].find(
              (tab) =>
                tab.kind === 'browser' && tab.browserTabId === browserTabId,
            );
            if (existingTab) {
              wbActions.updateSpaceTab(spaceKey, existingTab.id, {
                ...(effectiveUrl ? { url: effectiveUrl } : {}),
                ...(rawTitle ? { title: rawTitle } : {}),
              });
              updatedExisting = true;
            }
          }

          if (!updatedExisting && (op === 'created' || Boolean(effectiveUrl))) {
            const sid = scope.session_id;
            const cachedSession = sid
              ? qc.getQueryData<Session>(queryKeys.session(sid))
              : undefined;
            const cachedBootstrap = qc.getQueryData<Bootstrap>(
              queryKeys.bootstrap(),
            );
            const fallbackBotId =
              scope.bot_id ??
              cachedSession?.bot_id ??
              extractBotIdFromSpaceKey(wbState.activeSpaceKey) ??
              extractBotIdFromSpaceKey(wbState.lastBotSpaceKey) ??
              cachedBootstrap?.bots[0]?.id ??
              null;
            if (fallbackBotId) {
              const botsPage = qc.getQueryData<{ items?: Bot[] }>(['bots']);
              const matchedBot = botsPage?.items?.find(
                (b) => b.id === fallbackBotId,
              );
              dispatchWorkbenchCommand(
                {
                  action: 'open_tab',
                  bot_id: fallbackBotId,
                  ...(sid ? { session_id: sid } : {}),
                  tab_kind: 'browser',
                  browser_tab_id: browserTabId,
                  ...(effectiveUrl ? { url: effectiveUrl } : {}),
                  ...(rawTitle ? { title: rawTitle } : {}),
                  pane: 'secondary',
                  focus: true,
                },
                {
                  fallbackBotId,
                  fallbackBotName:
                    matchedBot?.name ?? cachedSession?.bot_name ?? null,
                  fallbackSessionId: sid ?? null,
                },
              );
            }
          }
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
    if (needsBots) {
      void qc.invalidateQueries({ queryKey: ['bots'] });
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
        logger.error('ChangeSyncBridge listener callback failed', {
          error: error instanceof Error ? error.message : String(error),
        });
      }
    }
  }
}
