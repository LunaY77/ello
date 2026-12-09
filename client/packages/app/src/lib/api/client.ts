import createClient, { type Client } from 'openapi-fetch';

import {
  errorFromResponse,
  isAbort,
  NetworkError,
  RequestTimeoutError,
} from './errors';
import type { components, paths } from './schema';
import { decodeGlobalEvent, decodeSessionStreamEvent, SseParser } from './sse';
import type {
  AdapterProbeResult,
  AppSettings,
  AppSettingsPatch,
  BatchSendCodeCommentsInput,
  BatchSendCodeCommentsResponse,
  Bootstrap,
  Bot,
  BotAclEntry,
  BotAclListResponse,
  BotDetail,
  BotGroupListResponse,
  BotGroupMessageListResponse,
  BotGroupMessagesQuery,
  BotGroupView,
  BotMemoryList,
  BotPage,
  BotProjectGrant,
  ChangeEventsResponse,
  CloneJob,
  CodeComment,
  CodeCommentListResponse,
  CompactSessionRequest,
  CompactSessionResponse,
  Connector,
  ConnectorListResponse,
  CreateBotGroupInput,
  CreateBotInput,
  CreateCodeCommentInput,
  CreateConnectorInput,
  CreateTerminalRequest,
  CreateWorkflowInput,
  DeleteBotOptions,
  DeleteBotResult,
  DeleteTerminalResponse,
  DirectoryListing,
  FileContentResponse,
  ForkResponse,
  ForkSessionInput,
  GitCheckpointRestoreResult,
  GitCheckpointResult,
  GitCommitRequest,
  GitCommitResult,
  GitDiffResult,
  GitMergeRequest,
  GitMergeResult,
  GitPushRequest,
  GitPushResult,
  GitStageRequest,
  GitStatusResult,
  GlobalStreamFrame,
  HandoverRequest,
  HandoverResponse,
  HarnessId,
  HarnessListResponse,
  Health,
  HomeSessionResetRequest,
  HomeSessionResetResponse,
  HostListResponse,
  InboxItem,
  InboxListResponse,
  InboxQuery,
  InboxResolveRequest,
  InboxResolveResponse,
  ListeningPortListResponse,
  MarkBotGroupReadInput,
  MemoryTidyRun,
  MemoryTidyRunPage,
  MemoryTidyTriggerResponse,
  MemoryTopicDetail,
  MemoryTopicPutRequest,
  MergeSideChatRequest,
  MergeSideChatResponse,
  MessageIngressRequest,
  MessageIngressResponse,
  ObservabilityStatus,
  PrListResult,
  Project,
  ProjectCloneRequest,
  ProjectCreateRequest,
  ProjectInitRequest,
  ProjectInitResponse,
  ProjectListResponse,
  ProjectPatchRequest,
  ProjectReposResponse,
  PromoteSessionRequest,
  QueueItem,
  QueueItemPatchRequest,
  QueueListResponse,
  RecordItem,
  RecordLine,
  RecordsPage,
  RecordsQuery,
  ResizeTerminalRequest,
  RestoreRequest,
  RestoreResponse,
  ResumeSessionRequest,
  ResumeSessionResponse,
  RewindRequest,
  RewindResponse,
  RunScoreRequest,
  RunScoreResponse,
  SearchMode,
  SearchResponse,
  SendBotGroupMessageInput,
  SendBotGroupMessageResponse,
  Session,
  SessionBranchesResponse,
  SessionCreateRequest,
  SessionListResponse,
  SessionPatchRequest,
  SessionQuery,
  SessionRecordsResponse,
  SessionStreamFrame,
  SignalTerminalRequest,
  SignalTerminalResponse,
  SkillListResponse,
  SoulDocument,
  SoulPutRequest,
  StopSessionResponse,
  StreamTicket,
  SwarmMessageListResponse,
  SwarmTaskListResponse,
  TerminalListResponse,
  TerminalSnapshot,
  TreeResponse,
  TriggerWorkflowRequest,
  TriggerWorkflowResponse,
  UndoScope,
  UndoTidyResult,
  UpdateBotGroupInput,
  UpdateBotInput,
  UpdateCodeCommentInput,
  UpdateConnectorInput,
  UpdateWorkflowInput,
  UpdateWorkItemInput,
  UsageQuery,
  UsageReport,
  WhitelistListResponse,
  WhitelistMember,
  WhitelistMemberInput,
  Workflow,
  WorkflowPage,
  WorkflowRunPage,
  WorkItemCommentListResponse,
  WorkItemCommentQuery,
  WorkItemCommentView,
  WorkItemDependencyView,
  WorkItemDetailView,
  WorkItemLinkView,
  WorkItemListResponse,
  WorkItemQuery,
  WorkItemView,
  Worktree,
  CreateWorkItemCommentInput,
  CreateWorkItemDependencyInput,
  CreateWorkItemInput,
  CreateWorkItemLinkInput,
  WorktreeCreateRequest,
  WorktreeCreateResponse,
  WorktreeHandoverRequest,
  WorktreeHandoverResult,
  WorktreeListResponse,
  WorktreePatchRequest,
  WriteFileContentRequest,
} from './types';
import type { GitDiscardRequest } from './work-items';

export type Fetch = typeof fetch;

export interface ApiTarget {
  /** 服务地址，例如 `http://127.0.0.1:8765`；不带 `/v1`。 */
  baseUrl: string;
  token: string;
  /** 全局 401 回调。 */
  onUnauthorized?: () => void;
  /** 默认请求超时（毫秒）；传 0 关闭默认超时。 */
  timeoutMs?: number;
}

export interface GlobalStreamHandlers {
  onOpen?(): void;
  onData?(): void;
  onFrame(frame: GlobalStreamFrame): void;
}

export interface SessionStreamHandlers {
  onOpen?(): void;
  onData?(): void;
  onFrame(frame: SessionStreamFrame): void;
}

export const DEFAULT_TIMEOUT_MS = 20_000;

/** 生成唯一幂等键（用于 `Idempotency-Key` Header）。 */
export function createIdempotencyKey(): string {
  if (
    typeof crypto !== 'undefined' &&
    typeof crypto.randomUUID === 'function'
  ) {
    return crypto.randomUUID();
  }
  return `idem_${Date.now().toString(36)}_${Math.random().toString(36).slice(2, 10)}`;
}

/** 规范化用户填的地址：去掉末尾的 `/` 和误填的 `/v1`（保留反代子路径）。 */
export function normalizeBaseUrl(raw: string): string {
  const trimmed = raw.trim().replace(/\/+$/, '');
  if (!trimmed) return '';
  try {
    const url = new URL(trimmed);
    const pathname = url.pathname.replace(/\/+$/, '').replace(/\/v1$/, '');
    return `${url.origin}${pathname}`;
  } catch {
    return trimmed.replace(/\/v1$/, '');
  }
}

function parseHttpUrl(raw: string): URL | null {
  try {
    const url = new URL(raw);
    if (url.username || url.password || url.search || url.hash) return null;
    return url;
  } catch {
    return null;
  }
}

/** 本机服务的地址：`http://127.0.0.1`、`http://localhost` 或 `http://[::1]`，端口任意。 */
export function isLoopbackUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url || url.protocol !== 'http:') return false;
  return (
    url.hostname === '127.0.0.1' ||
    url.hostname === 'localhost' ||
    url.hostname === '[::1]' ||
    url.hostname === '::1'
  );
}

/** App 能连的地址：本机的 http 或任意 https（支持 IPv6 与反代子路径）。 */
export function isAllowedBaseUrl(raw: string): boolean {
  const url = parseHttpUrl(raw.trim());
  if (!url) return false;
  return isLoopbackUrl(raw) || url.protocol === 'https:';
}

function recordItemToLine(item: RecordItem): RecordLine {
  return {
    seq: item.seq,
    node_id: item.node_id,
    parent_node_id: item.parent_node_id ?? null,
    created_at: item.created_at,
    has_file_changes: item.has_file_changes,
    has_file_changes_after: item.has_file_changes_after,
    reply_to_node_id: item.reply_to_node_id ?? null,
    uri: item.uri,
    kind: item.kind,
    data: item.data,
  } as RecordLine;
}

export function normalizeRecordsPage(
  response: SessionRecordsResponse,
  query: RecordsQuery = {},
): RecordsPage {
  const records = response.items.map(recordItemToLine);
  const first = records.length > 0 ? (records[0]?.seq ?? null) : null;
  const last =
    records.length > 0 ? (records[records.length - 1]?.seq ?? null) : null;
  const hasMore = response.has_more;
  return {
    records,
    items: response.items,
    first_seq: first,
    last_seq: last,
    has_more_before: query.after_seq === undefined ? hasMore : false,
    has_more_after: query.after_seq !== undefined ? hasMore : false,
    next_cursor: response.next_cursor ?? null,
  };
}

/**
 * 基于 `openapi-fetch` 的 Ello 控制面强类型 HTTP/SSE/WS 客户端。
 * 统一注入 Bearer token、默认超时、幂等键、401 全局回调与 Abort 透传。
 */
export class ApiClient {
  readonly baseUrl: string;
  readonly #token: string;
  readonly #fetch: Fetch;
  readonly #client: Client<paths>;
  readonly #onUnauthorized?: () => void;
  readonly #defaultTimeoutMs: number;

  constructor(target: ApiTarget, fetchImpl: Fetch = fetch) {
    this.baseUrl = normalizeBaseUrl(target.baseUrl);
    this.#token = target.token;
    this.#onUnauthorized = target.onUnauthorized;
    this.#defaultTimeoutMs = target.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    const baseFetch: Fetch =
      fetchImpl === fetch ? fetch.bind(globalThis) : fetchImpl;
    this.#fetch = baseFetch;
    this.#client = createClient<paths>({
      baseUrl: this.baseUrl,
      fetch: (input: Request) => this.#transport(input),
    });
  }

  // ---- A. 系统引导、健康、设置、引擎、技能、用量与可观测性 ----

  health(signal?: AbortSignal): Promise<Health> {
    return this.#unwrap(this.#client.GET('/v1/health', { signal }));
  }

  bootstrap(signal?: AbortSignal): Promise<Bootstrap> {
    return this.#unwrap(this.#client.GET('/v1/bootstrap', { signal }));
  }

  issueStreamTicket(signal?: AbortSignal): Promise<StreamTicket> {
    return this.#unwrap(
      this.#client.POST('/v1/auth/stream-ticket', { signal }),
    );
  }

  getSettings(signal?: AbortSignal): Promise<AppSettings> {
    return this.#unwrap(this.#client.GET('/v1/settings', { signal }));
  }

  patchSettings(
    body: AppSettingsPatch,
    signal?: AbortSignal,
  ): Promise<AppSettings> {
    return this.#unwrap(this.#client.PATCH('/v1/settings', { body, signal }));
  }

  listHarnesses(
    query: { refresh?: boolean } = {},
    signal?: AbortSignal,
  ): Promise<HarnessListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/harnesses', { params: { query }, signal }),
    );
  }

  probeHarnesses(
    harnessIds?: HarnessId[],
    signal?: AbortSignal,
  ): Promise<HarnessListResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/harnesses/probe', {
        body: { harness_ids: harnessIds ?? null },
        signal,
      }),
    );
  }

  listSkills(
    query: {
      harness_id?: HarnessId;
      bot_id?: string;
      project_id?: string;
      q?: string;
    } = {},
    signal?: AbortSignal,
  ): Promise<SkillListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/skills', { params: { query }, signal }),
    );
  }

  getUsage(query: UsageQuery = {}, signal?: AbortSignal): Promise<UsageReport> {
    return this.#unwrap(
      this.#client.GET('/v1/usage', { params: { query }, signal }),
    );
  }

  getObservabilityStatus(signal?: AbortSignal): Promise<ObservabilityStatus> {
    return this.#unwrap(
      this.#client.GET('/v1/observability/status', { signal }),
    );
  }

  scoreRun(
    runId: string,
    body: RunScoreRequest,
    signal?: AbortSignal,
  ): Promise<RunScoreResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/runs/{run_id}/score', {
        params: { path: { run_id: runId } },
        body,
        signal,
      }),
    );
  }

  listHosts(signal?: AbortSignal): Promise<HostListResponse> {
    return this.#unwrap(this.#client.GET('/v1/hosts', { signal }));
  }

  listChanges(
    query: { after?: number; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<ChangeEventsResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/events/changes', { params: { query }, signal }),
    );
  }

  // ---- B. Bots、人格与记忆 ----

  listBots(
    query: {
      include_archived?: boolean;
      include_paused?: boolean;
      cursor?: string | null;
      limit?: number;
    } = {},
    signal?: AbortSignal,
  ): Promise<BotPage> {
    return this.#unwrap(
      this.#client.GET('/v1/bots', { params: { query }, signal }),
    );
  }

  createBot(
    body: CreateBotInput,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<Bot> {
    return this.#unwrap(
      this.#client.POST('/v1/bots', {
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  getBot(botId: string, signal?: AbortSignal): Promise<BotDetail> {
    return this.#unwrap(
      this.#client.GET('/v1/bots/{bot_id}', {
        params: { path: { bot_id: botId } },
        signal,
      }),
    );
  }

  updateBot(
    botId: string,
    body: UpdateBotInput,
    signal?: AbortSignal,
  ): Promise<Bot> {
    return this.#unwrap(
      this.#client.PATCH('/v1/bots/{bot_id}', {
        params: { path: { bot_id: botId } },
        body,
        signal,
      }),
    );
  }

  deleteBot(
    botId: string,
    options: DeleteBotOptions = {},
    signal?: AbortSignal,
  ): Promise<DeleteBotResult> {
    return this.#unwrap(
      this.#client.DELETE('/v1/bots/{bot_id}', {
        params: {
          path: { bot_id: botId },
          query: {
            mode: options.mode ?? 'archive',
            reassign_to_bot_id: options.reassign_to_bot_id ?? undefined,
            force_orphan_sessions: options.force_orphan_sessions ?? undefined,
          },
        },
        signal,
      }),
    );
  }

  pauseBot(
    botId: string,
    expectedRevision?: number,
    signal?: AbortSignal,
  ): Promise<Bot> {
    return this.#unwrap(
      this.#client.POST('/v1/bots/{bot_id}/pause', {
        params: { path: { bot_id: botId } },
        body:
          expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : undefined,
        signal,
      }),
    );
  }

  resumeBot(
    botId: string,
    expectedRevision?: number,
    signal?: AbortSignal,
  ): Promise<Bot> {
    return this.#unwrap(
      this.#client.POST('/v1/bots/{bot_id}/resume', {
        params: { path: { bot_id: botId } },
        body:
          expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : undefined,
        signal,
      }),
    );
  }

  muteBot(
    botId: string,
    expectedRevision?: number,
    signal?: AbortSignal,
  ): Promise<Bot> {
    return this.#unwrap(
      this.#client.POST('/v1/bots/{bot_id}/mute', {
        params: { path: { bot_id: botId } },
        body:
          expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : undefined,
        signal,
      }),
    );
  }

  unmuteBot(
    botId: string,
    expectedRevision?: number,
    signal?: AbortSignal,
  ): Promise<Bot> {
    return this.#unwrap(
      this.#client.POST('/v1/bots/{bot_id}/unmute', {
        params: { path: { bot_id: botId } },
        body:
          expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : undefined,
        signal,
      }),
    );
  }

  grantBotProject(
    botId: string,
    projectId: string,
    accessRole: 'readonly' | 'member' = 'member',
    signal?: AbortSignal,
  ): Promise<BotProjectGrant> {
    return this.#unwrap(
      this.#client.PUT('/v1/bots/{bot_id}/projects/{project_id}', {
        params: { path: { bot_id: botId, project_id: projectId } },
        body: { access_role: accessRole },
        signal,
      }),
    );
  }

  revokeBotProject(
    botId: string,
    projectId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/bots/{bot_id}/projects/{project_id}', {
        params: { path: { bot_id: botId, project_id: projectId } },
        signal,
      }),
    );
  }

  getBotSoul(botId: string, signal?: AbortSignal): Promise<SoulDocument> {
    return this.#unwrap(
      this.#client.GET('/v1/bots/{bot_id}/soul', {
        params: { path: { bot_id: botId } },
        signal,
      }),
    );
  }

  putBotSoul(
    botId: string,
    body: SoulPutRequest,
    signal?: AbortSignal,
  ): Promise<SoulDocument> {
    return this.#unwrap(
      this.#client.PUT('/v1/bots/{bot_id}/soul', {
        params: { path: { bot_id: botId } },
        body,
        signal,
      }),
    );
  }

  listBotMemory(
    botId: string,
    query: { cursor?: string | null; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<BotMemoryList> {
    return this.#unwrap(
      this.#client.GET('/v1/bots/{bot_id}/memory', {
        params: { path: { bot_id: botId }, query },
        signal,
      }),
    );
  }

  getBotMemoryTopic(
    botId: string,
    topic: string,
    signal?: AbortSignal,
  ): Promise<MemoryTopicDetail> {
    return this.#unwrap(
      this.#client.GET('/v1/bots/{bot_id}/memory/{topic}', {
        params: { path: { bot_id: botId, topic } },
        signal,
      }),
    );
  }

  putBotMemoryTopic(
    botId: string,
    topic: string,
    body: MemoryTopicPutRequest,
    signal?: AbortSignal,
  ): Promise<MemoryTopicDetail> {
    return this.#unwrap(
      this.#client.PUT('/v1/bots/{bot_id}/memory/{topic}', {
        params: { path: { bot_id: botId, topic } },
        body,
        signal,
      }),
    );
  }

  deleteBotMemoryTopic(
    botId: string,
    topic: string,
    expectedRevision: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/bots/{bot_id}/memory/{topic}', {
        params: {
          path: { bot_id: botId, topic },
          query: { expected_revision: expectedRevision },
        },
        signal,
      }),
    );
  }

  listBotMemoryTidyRuns(
    botId: string,
    query: { cursor?: string | null; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<MemoryTidyRunPage> {
    return this.#unwrap(
      this.#client.GET('/v1/bots/{bot_id}/memory/tidy-runs', {
        params: { path: { bot_id: botId }, query },
        signal,
      }),
    );
  }

  getBotMemoryTidyRun(
    botId: string,
    runId: string,
    signal?: AbortSignal,
  ): Promise<MemoryTidyRun> {
    return this.#unwrap(
      this.#client.GET('/v1/bots/{bot_id}/memory/tidy-runs/{run_id}', {
        params: { path: { bot_id: botId, run_id: runId } },
        signal,
      }),
    );
  }

  triggerBotMemoryTidy(
    botId: string,
    signal?: AbortSignal,
  ): Promise<MemoryTidyTriggerResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/bots/{bot_id}/memory/tidy', {
        params: { path: { bot_id: botId } },
        body: {},
        signal,
      }),
    );
  }

  undoBotMemoryTidy(
    botId: string,
    runId: string,
    scope: UndoScope = 'index_only',
    signal?: AbortSignal,
  ): Promise<UndoTidyResult> {
    return this.#unwrap(
      this.#client.POST('/v1/bots/{bot_id}/memory/tidy-runs/{run_id}/undo', {
        params: { path: { bot_id: botId, run_id: runId } },
        body: { scope },
        signal,
      }),
    );
  }

  // ---- C. 目录浏览、Projects 与 Worktrees ----

  listDirs(path?: string, signal?: AbortSignal): Promise<DirectoryListing> {
    return this.#unwrap(
      this.#client.GET('/v1/fs/dirs', {
        params: { query: path ? { path } : {} },
        signal,
      }),
    );
  }

  listProjects(
    query: {
      include_archived?: boolean;
      cursor?: string | null;
      limit?: number;
    } = {},
    signal?: AbortSignal,
  ): Promise<ProjectListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/projects', { params: { query }, signal }),
    );
  }

  createProject(
    body: ProjectCreateRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<Project> {
    return this.#unwrap(
      this.#client.POST('/v1/projects', {
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  getProject(pid: string, signal?: AbortSignal): Promise<Project> {
    return this.#unwrap(
      this.#client.GET('/v1/projects/{pid}', {
        params: { path: { pid } },
        signal,
      }),
    );
  }

  updateProject(
    pid: string,
    body: ProjectPatchRequest,
    signal?: AbortSignal,
  ): Promise<Project> {
    return this.#unwrap(
      this.#client.PATCH('/v1/projects/{pid}', {
        params: { path: { pid } },
        body,
        signal,
      }),
    );
  }

  deleteProject(pid: string, signal?: AbortSignal): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/projects/{pid}', {
        params: { path: { pid } },
        signal,
      }),
    );
  }

  listProjectRepos(
    pid: string,
    signal?: AbortSignal,
  ): Promise<ProjectReposResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/projects/{pid}/repos', {
        params: { path: { pid } },
        signal,
      }),
    );
  }

  rescanProjectRepos(
    pid: string,
    signal?: AbortSignal,
  ): Promise<ProjectReposResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/projects/{pid}/repos/rescan', {
        params: { path: { pid } },
        signal,
      }),
    );
  }

  cloneProject(
    body: ProjectCloneRequest,
    signal?: AbortSignal,
  ): Promise<CloneJob> {
    return this.#unwrap(
      this.#client.POST('/v1/projects/clone', { body, signal }),
    );
  }

  getCloneJob(jobId: string, signal?: AbortSignal): Promise<CloneJob> {
    return this.#unwrap(
      this.#client.GET('/v1/projects/clone/{job_id}', {
        params: { path: { job_id: jobId } },
        signal,
      }),
    );
  }

  initProject(
    body: ProjectInitRequest,
    signal?: AbortSignal,
  ): Promise<ProjectInitResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/projects/init', { body, signal }),
    );
  }

  listWorktrees(
    pid: string,
    query: { cursor?: string | null; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<WorktreeListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/projects/{pid}/worktrees', {
        params: { path: { pid }, query },
        signal,
      }),
    );
  }

  createWorktree(
    pid: string,
    body: WorktreeCreateRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<WorktreeCreateResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/projects/{pid}/worktrees', {
        params: { path: { pid } },
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  getWorktree(wid: string, signal?: AbortSignal): Promise<Worktree> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{wid}', {
        params: { path: { wid } },
        signal,
      }),
    );
  }

  updateWorktree(
    wid: string,
    body: WorktreePatchRequest,
    signal?: AbortSignal,
  ): Promise<Worktree> {
    return this.#unwrap(
      this.#client.PATCH('/v1/worktrees/{wid}', {
        params: { path: { wid } },
        body,
        signal,
      }),
    );
  }

  deleteWorktree(
    wid: string,
    options: { force?: boolean } = {},
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/worktrees/{wid}', {
        params: { path: { wid }, query: options },
        signal,
      }),
    );
  }

  sleepWorktree(
    wid: string,
    expectedRevision?: number,
    signal?: AbortSignal,
  ): Promise<Worktree> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/sleep', {
        params: { path: { wid } },
        body:
          expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : undefined,
        signal,
      }),
    );
  }

  wakeWorktree(
    wid: string,
    expectedRevision?: number,
    signal?: AbortSignal,
  ): Promise<Worktree> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/wake', {
        params: { path: { wid } },
        body:
          expectedRevision !== undefined
            ? { expected_revision: expectedRevision }
            : undefined,
        signal,
      }),
    );
  }

  handoverWorktree(
    wid: string,
    body: WorktreeHandoverRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<WorktreeHandoverResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/handover', {
        params: { path: { wid } },
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  listWorktreePorts(
    wid: string,
    refresh = false,
    signal?: AbortSignal,
  ): Promise<ListeningPortListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{wid}/ports', {
        params: { path: { wid }, query: { refresh } },
        signal,
      }),
    );
  }

  // ---- D. 工作区研发工具（按 worktree_id 懒加载） ----

  getWorktreeTree(
    worktreeId: string,
    query: { path?: string; depth?: number; include_ignored?: boolean } = {},
    signal?: AbortSignal,
  ): Promise<TreeResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{worktree_id}/tree', {
        params: { path: { worktree_id: worktreeId }, query },
        signal,
      }),
    );
  }

  getWorktreeFile(
    worktreeId: string,
    path: string,
    signal?: AbortSignal,
  ): Promise<FileContentResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{worktree_id}/files/content', {
        params: { path: { worktree_id: worktreeId }, query: { path } },
        signal,
      }),
    );
  }

  putWorktreeFile(
    worktreeId: string,
    body: WriteFileContentRequest,
    signal?: AbortSignal,
  ): Promise<FileContentResponse> {
    return this.#unwrap(
      this.#client.PUT('/v1/worktrees/{worktree_id}/files/content', {
        params: { path: { worktree_id: worktreeId } },
        body,
        signal,
      }),
    );
  }

  searchWorktree(
    worktreeId: string,
    query: {
      mode?: SearchMode;
      q: string;
      case_sensitive?: boolean;
      whole_word?: boolean;
      limit?: number;
    },
    signal?: AbortSignal,
  ): Promise<SearchResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{worktree_id}/search', {
        params: { path: { worktree_id: worktreeId }, query },
        signal,
      }),
    );
  }

  getWorktreeGitStatus(
    wid: string,
    repoPath?: string,
    signal?: AbortSignal,
  ): Promise<GitStatusResult> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{wid}/git/status', {
        params: {
          path: { wid },
          query: repoPath ? { repo_path: repoPath } : {},
        },
        signal,
      }),
    );
  }

  getWorktreeGitDiff(
    wid: string,
    query: {
      scope?: string;
      repo_path?: string;
      base_ref?: string;
      exclude_tests?: boolean;
      path?: string;
      include_hunks?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<GitDiffResult> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{wid}/git/diff', {
        params: { path: { wid }, query },
        signal,
      }),
    );
  }

  stageWorktreeFiles(
    wid: string,
    body: GitStageRequest,
    signal?: AbortSignal,
  ): Promise<GitStatusResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/stage', {
        params: { path: { wid } },
        body,
        signal,
      }),
    );
  }

  unstageWorktreeFiles(
    wid: string,
    body: GitStageRequest,
    signal?: AbortSignal,
  ): Promise<GitStatusResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/unstage', {
        params: { path: { wid } },
        body,
        signal,
      }),
    );
  }

  discardWorktreeFiles(
    wid: string,
    body: GitDiscardRequest,
    signal?: AbortSignal,
  ): Promise<GitStatusResult> {
    return this.#requestJson<GitStatusResult>(
      'POST',
      `/v1/worktrees/${encodeURIComponent(wid)}/git/discard`,
      { body, signal },
    );
  }

  commitWorktree(
    wid: string,
    body: GitCommitRequest,
    signal?: AbortSignal,
  ): Promise<GitCommitResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/commit', {
        params: { path: { wid } },
        body,
        signal,
      }),
    );
  }

  mergeWorktree(
    wid: string,
    body: GitMergeRequest,
    signal?: AbortSignal,
  ): Promise<GitMergeResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/merge', {
        params: { path: { wid } },
        body,
        signal,
      }),
    );
  }

  pushWorktree(
    wid: string,
    body: Partial<GitPushRequest> = {},
    signal?: AbortSignal,
  ): Promise<GitPushResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/push', {
        params: { path: { wid } },
        body: {
          remote: body.remote ?? 'origin',
          branch: body.branch ?? null,
          set_upstream: body.set_upstream ?? false,
          force_with_lease: body.force_with_lease ?? false,
          repo_path: body.repo_path ?? null,
        },
        signal,
      }),
    );
  }

  createWorktreeCheckpoint(
    wid: string,
    message = 'checkpoint',
    repoPath?: string,
    signal?: AbortSignal,
  ): Promise<GitCheckpointResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/checkpoints', {
        params: { path: { wid } },
        body: { message, repo_path: repoPath ?? null },
        signal,
      }),
    );
  }

  restoreWorktreeCheckpoint(
    wid: string,
    checkpointRef: string,
    options: {
      repoPath?: string;
      cleanUntracked?: boolean;
      createBackup?: boolean;
    } = {},
    signal?: AbortSignal,
  ): Promise<GitCheckpointRestoreResult> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/git/restore', {
        params: { path: { wid } },
        body: {
          checkpoint_ref: checkpointRef,
          clean_untracked: options.cleanUntracked ?? false,
          create_backup: options.createBackup ?? true,
          repo_path: options.repoPath ?? null,
        },
        signal,
      }),
    );
  }

  listWorktreePrs(
    wid: string,
    refresh = false,
    signal?: AbortSignal,
  ): Promise<PrListResult> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{wid}/prs', {
        params: { path: { wid }, query: { refresh } },
        signal,
      }),
    );
  }

  listCodeComments(
    query: {
      session_id?: string;
      worktree_id?: string;
      status?: 'open' | 'sent' | 'resolved';
      cursor?: string | null;
      limit?: number;
    } = {},
    signal?: AbortSignal,
  ): Promise<CodeCommentListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/code-comments', { params: { query }, signal }),
    );
  }

  createCodeComment(
    body: CreateCodeCommentInput,
    signal?: AbortSignal,
  ): Promise<CodeComment> {
    return this.#unwrap(
      this.#client.POST('/v1/code-comments', { body, signal }),
    );
  }

  updateCodeComment(
    commentId: string,
    body: UpdateCodeCommentInput,
    signal?: AbortSignal,
  ): Promise<CodeComment> {
    return this.#unwrap(
      this.#client.PATCH('/v1/code-comments/{comment_id}', {
        params: { path: { comment_id: commentId } },
        body,
        signal,
      }),
    );
  }

  deleteCodeComment(commentId: string, signal?: AbortSignal): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/code-comments/{comment_id}', {
        params: { path: { comment_id: commentId } },
        signal,
      }),
    );
  }

  batchSendCodeComments(
    body: BatchSendCodeCommentsInput,
    signal?: AbortSignal,
  ): Promise<BatchSendCodeCommentsResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/code-comments/batch-send', { body, signal }),
    );
  }

  // ---- PTY Terminals ----

  listWorktreeTerminals(
    wid: string,
    includeExited = false,
    signal?: AbortSignal,
  ): Promise<TerminalListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/worktrees/{wid}/terminals', {
        params: { path: { wid }, query: { include_exited: includeExited } },
        signal,
      }),
    );
  }

  createWorktreeTerminal(
    wid: string,
    body: Partial<CreateTerminalRequest> = {},
    signal?: AbortSignal,
  ): Promise<TerminalSnapshot> {
    return this.#unwrap(
      this.#client.POST('/v1/worktrees/{wid}/terminals', {
        params: { path: { wid } },
        body: {
          cols: body.cols ?? 100,
          rows: body.rows ?? 28,
          cwd: body.cwd ?? null,
          shell: body.shell ?? null,
          title: body.title ?? null,
        },
        signal,
      }),
    );
  }

  deleteTerminal(
    tid: string,
    signal?: AbortSignal,
  ): Promise<DeleteTerminalResponse> {
    return this.#unwrap(
      this.#client.DELETE('/v1/terminals/{tid}', {
        params: { path: { tid } },
        signal,
      }),
    );
  }

  resizeTerminal(
    tid: string,
    body: ResizeTerminalRequest,
    signal?: AbortSignal,
  ): Promise<TerminalSnapshot> {
    return this.#unwrap(
      this.#client.POST('/v1/terminals/{tid}/resize', {
        params: { path: { tid } },
        body,
        signal,
      }),
    );
  }

  signalTerminal(
    tid: string,
    body: SignalTerminalRequest,
    signal?: AbortSignal,
  ): Promise<SignalTerminalResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/terminals/{tid}/signal', {
        params: { path: { tid } },
        body,
        signal,
      }),
    );
  }

  /** 签发 30s 一次性短票据并构造真 PTY WebSocket 地址（绝不在 URL 暴露长期 Bearer Token）。 */
  async buildTerminalWsUrl(tid: string, signal?: AbortSignal): Promise<string> {
    const { ticket } = await this.issueStreamTicket(signal);
    const wsBase = this.baseUrl
      .replace(/^http:/i, 'ws:')
      .replace(/^https:/i, 'wss:');
    return `${wsBase}/v1/terminals/${encodeURIComponent(tid)}/ws?ticket=${encodeURIComponent(ticket)}`;
  }

  async resetBotHomeSession(
    botId: string,
    body: HomeSessionResetRequest = { force_stop: false },
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<HomeSessionResetResponse> {
    const request = new Request(
      `${this.baseUrl}/v1/bots/${encodeURIComponent(botId)}/home-session/reset`,
      {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Idempotency-Key': idempotencyKey,
        },
        body: JSON.stringify(body),
        signal,
      },
    );
    const response = await this.#transport(request);
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response, signal);
    }
    return (await response.json()) as HomeSessionResetResponse;
  }

  // ---- E. 统一 Session、记录、队列、Rewind/Fork/Handover ----

  async listSessions(
    query: SessionQuery = {},
    signal?: AbortSignal,
  ): Promise<SessionListResponse> {
    const params = new URLSearchParams();
    if (query.bot_id !== undefined) params.set('bot_id', query.bot_id);
    if (query.project_id !== undefined)
      params.set('project_id', query.project_id);
    if (query.worktree_id !== undefined)
      params.set('worktree_id', query.worktree_id);
    if (query.session_kind !== undefined)
      params.set('session_kind', query.session_kind);
    if (query.include_ephemeral !== undefined)
      params.set('include_ephemeral', String(query.include_ephemeral));
    if (query.include_archived !== undefined)
      params.set('include_archived', String(query.include_archived));
    if (query.include_home !== undefined)
      params.set('include_home', String(query.include_home));
    if (query.unread_only !== undefined)
      params.set('unread_only', String(query.unread_only));
    if (query.q !== undefined) params.set('q', query.q);
    if (query.cursor !== undefined && query.cursor !== null)
      params.set('cursor', query.cursor);
    if (query.limit !== undefined) params.set('limit', String(query.limit));
    const qs = params.toString();
    const url = `${this.baseUrl}/v1/sessions${qs ? `?${qs}` : ''}`;
    const response = await this.#transport(
      new Request(url, { method: 'GET', signal }),
    );
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response, signal);
    }
    return (await response.json()) as SessionListResponse;
  }

  createSession(
    body: SessionCreateRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<Session> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions', {
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  getSession(sid: string, signal?: AbortSignal): Promise<Session> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}', {
        params: { path: { sid } },
        signal,
      }),
    );
  }

  patchSession(
    sid: string,
    body: SessionPatchRequest,
    signal?: AbortSignal,
  ): Promise<Session> {
    return this.#unwrap(
      this.#client.PATCH('/v1/sessions/{sid}', {
        params: { path: { sid } },
        body,
        signal,
      }),
    );
  }

  deleteSession(sid: string, signal?: AbortSignal): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/sessions/{sid}', {
        params: { path: { sid } },
        signal,
      }),
    );
  }

  async records(
    sid: string,
    query: RecordsQuery = {},
    signal?: AbortSignal,
  ): Promise<RecordsPage> {
    const res = await this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}/records', {
        params: { path: { sid }, query },
        signal,
      }),
    );
    return normalizeRecordsPage(res, query);
  }

  sendMessage(
    sid: string,
    body: MessageIngressRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<MessageIngressResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/messages', {
        params: { path: { sid } },
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  listQueue(sid: string, signal?: AbortSignal): Promise<QueueListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/sessions/{sid}/queue', {
        params: { path: { sid } },
        signal,
      }),
    );
  }

  patchQueueItem(
    sid: string,
    qid: string,
    body: QueueItemPatchRequest,
    signal?: AbortSignal,
  ): Promise<QueueItem> {
    return this.#unwrap(
      this.#client.PATCH('/v1/sessions/{sid}/queue/{qid}', {
        params: { path: { sid, qid } },
        body,
        signal,
      }),
    );
  }

  deleteQueueItem(
    sid: string,
    qid: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/sessions/{sid}/queue/{qid}', {
        params: { path: { sid, qid } },
        signal,
      }),
    );
  }

  promoteQueueItem(
    sid: string,
    qid: string,
    signal?: AbortSignal,
  ): Promise<QueueItem> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/queue/{qid}/promote', {
        params: { path: { sid, qid } },
        signal,
      }),
    );
  }

  stopSession(sid: string, signal?: AbortSignal): Promise<StopSessionResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/stop', {
        params: { path: { sid } },
        signal,
      }),
    );
  }

  cancelSession(
    sid: string,
    signal?: AbortSignal,
  ): Promise<StopSessionResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/cancel', {
        params: { path: { sid } },
        signal,
      }),
    );
  }

  resumeSession(
    sid: string,
    body: Partial<ResumeSessionRequest> = {},
    signal?: AbortSignal,
  ): Promise<ResumeSessionResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/resume', {
        params: { path: { sid } },
        body: {
          allow_in_place_handoff: body.allow_in_place_handoff ?? false,
          fallback_model: body.fallback_model ?? null,
        },
        signal,
      }),
    );
  }

  compactSession(
    sid: string,
    body: CompactSessionRequest = {},
    signal?: AbortSignal,
  ): Promise<CompactSessionResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/compact', {
        params: { path: { sid } },
        body,
        signal,
      }),
    );
  }

  async rewindSession(
    sid: string,
    body: RewindRequest,
    signal?: AbortSignal,
  ): Promise<RewindResponse> {
    const raw = await this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/rewind', {
        params: { path: { sid } },
        body,
        signal,
      }),
    );
    return {
      ...raw,
      prefill_segments: Array.isArray(raw.prefill_segments)
        ? (raw.prefill_segments as unknown as RewindResponse['prefill_segments'])
        : null,
    };
  }

  restoreRewind(
    sid: string,
    body: RestoreRequest,
    signal?: AbortSignal,
  ): Promise<RestoreResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/restore', {
        params: { path: { sid } },
        body,
        signal,
      }),
    );
  }

  forkSession(
    sid: string,
    body: ForkSessionInput = {},
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<ForkResponse> {
    const requestBody = {
      mode: body.mode ?? 'standalone',
      handoff_strategy: body.handoff_strategy ?? 'recent_turns',
      up_to_node_id: body.up_to_node_id ?? null,
      target_bot_id: body.target_bot_id ?? null,
      target_harness: body.target_harness ?? null,
      title: body.title ?? null,
    } as unknown as components['schemas']['ForkRequest'];
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/fork', {
        params: { path: { sid } },
        body: requestBody,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  async listSessionBranches(
    sid: string,
    signal?: AbortSignal,
  ): Promise<SessionBranchesResponse> {
    const url = `${this.baseUrl}/v1/sessions/${encodeURIComponent(sid)}/branches`;
    const response = await this.#transport(
      new Request(url, { method: 'GET', signal }),
    );
    if (!response.ok) {
      throw await errorFromResponse(response);
    }
    return (await response.json()) as SessionBranchesResponse;
  }

  promoteSession(
    sid: string,
    body: PromoteSessionRequest = {},
    signal?: AbortSignal,
  ): Promise<Session> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/promote', {
        params: { path: { sid } },
        body,
        signal,
      }),
    );
  }

  mergeSideChat(
    sid: string,
    sideId: string,
    body: Partial<MergeSideChatRequest> = {},
    signal?: AbortSignal,
  ): Promise<MergeSideChatResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/side-chats/{side_id}/merge', {
        params: { path: { sid, side_id: sideId } },
        body: {
          mode: body.mode ?? 'summary',
          conclusion: body.conclusion ?? null,
        },
        signal,
      }),
    );
  }

  handoverSession(
    sid: string,
    body: HandoverRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<HandoverResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/sessions/{sid}/handover', {
        params: { path: { sid } },
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  // ---- F. 统一 Inbox、Workflows、Connectors 与 Swarms ----

  listInbox(
    query: InboxQuery = {},
    signal?: AbortSignal,
  ): Promise<InboxListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/inbox', { params: { query }, signal }),
    );
  }

  getInboxItem(itemId: string, signal?: AbortSignal): Promise<InboxItem> {
    return this.#unwrap(
      this.#client.GET('/v1/inbox/{item_id}', {
        params: { path: { item_id: itemId } },
        signal,
      }),
    );
  }

  resolveInboxItem(
    itemId: string,
    body: InboxResolveRequest,
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<InboxResolveResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/inbox/{item_id}/resolve', {
        params: { path: { item_id: itemId } },
        body: body as components['schemas']['CmdResolveRequest'],
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  // ---- F2. Work Items 控制面（C26 / C27） ----

  async listWorkItems(
    query: WorkItemQuery = {},
    signal?: AbortSignal,
  ): Promise<WorkItemListResponse> {
    const res = await this.#unwrap(
      this.#client.GET('/v1/items', { params: { query }, signal }),
    );
    return {
      ...res,
      next_cursor: res.next_cursor ?? null,
    };
  }

  createWorkItem(
    body: CreateWorkItemInput,
    signalOrOptions?: AbortSignal | { idempotencyKey?: string },
    idempotencyKeyOrSignal?: string | AbortSignal,
  ): Promise<WorkItemView> {
    const isOpts =
      signalOrOptions !== undefined &&
      !(signalOrOptions instanceof AbortSignal);
    const signal = isOpts
      ? idempotencyKeyOrSignal instanceof AbortSignal
        ? idempotencyKeyOrSignal
        : undefined
      : signalOrOptions;
    const idempotencyKey = isOpts
      ? (signalOrOptions.idempotencyKey ?? createIdempotencyKey())
      : typeof idempotencyKeyOrSignal === 'string'
        ? idempotencyKeyOrSignal
        : createIdempotencyKey();
    return this.#unwrap(
      this.#client.POST('/v1/items', {
        body: {
          description: '',
          done_means: '',
          status: 'planned',
          priority: 'p2',
          depends_on_item_ids: [],
          ...body,
        },
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  getWorkItem(
    itemId: string,
    signal?: AbortSignal,
  ): Promise<WorkItemDetailView> {
    return this.#unwrap(
      this.#client.GET('/v1/items/{item_id}', {
        params: { path: { item_id: itemId } },
        signal,
      }),
    );
  }

  updateWorkItem(
    itemId: string,
    body: UpdateWorkItemInput,
    signal?: AbortSignal,
  ): Promise<WorkItemView> {
    return this.#unwrap(
      this.#client.PATCH('/v1/items/{item_id}', {
        params: { path: { item_id: itemId } },
        body,
        signal,
      }),
    );
  }

  patchWorkItem(
    itemId: string,
    body: UpdateWorkItemInput,
    signal?: AbortSignal,
  ): Promise<WorkItemView> {
    return this.updateWorkItem(itemId, body, signal);
  }

  deleteWorkItem(
    itemId: string,
    force = false,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/items/{item_id}', {
        params: { path: { item_id: itemId }, query: { force } },
        signal,
      }),
    );
  }

  async listWorkItemComments(
    itemId: string,
    query: WorkItemCommentQuery = {},
    signal?: AbortSignal,
  ): Promise<WorkItemCommentListResponse> {
    const res = await this.#unwrap(
      this.#client.GET('/v1/items/{item_id}/comments', {
        params: { path: { item_id: itemId }, query },
        signal,
      }),
    );
    return {
      ...res,
      next_cursor: res.next_cursor ?? null,
    };
  }

  createWorkItemComment(
    itemId: string,
    body: CreateWorkItemCommentInput,
    signalOrOptions?: AbortSignal | { idempotencyKey?: string },
    idempotencyKeyOrSignal?: string | AbortSignal,
  ): Promise<WorkItemCommentView> {
    const isOpts =
      signalOrOptions !== undefined &&
      !(signalOrOptions instanceof AbortSignal);
    const signal = isOpts
      ? idempotencyKeyOrSignal instanceof AbortSignal
        ? idempotencyKeyOrSignal
        : undefined
      : signalOrOptions;
    const idempotencyKey = isOpts
      ? (signalOrOptions.idempotencyKey ?? createIdempotencyKey())
      : typeof idempotencyKeyOrSignal === 'string'
        ? idempotencyKeyOrSignal
        : createIdempotencyKey();
    return this.#unwrap(
      this.#client.POST('/v1/items/{item_id}/comments', {
        params: { path: { item_id: itemId } },
        body: {
          author_kind: 'user',
          attachments: [],
          ...body,
        },
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  createWorkItemLink(
    itemId: string,
    body: CreateWorkItemLinkInput,
    signal?: AbortSignal,
  ): Promise<WorkItemLinkView> {
    return this.#unwrap(
      this.#client.POST('/v1/items/{item_id}/links', {
        params: { path: { item_id: itemId } },
        body,
        signal,
      }),
    );
  }

  deleteWorkItemLink(
    itemId: string,
    linkId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/items/{item_id}/links/{link_id}', {
        params: { path: { item_id: itemId, link_id: linkId } },
        signal,
      }),
    );
  }

  createWorkItemDependency(
    itemId: string,
    body: CreateWorkItemDependencyInput,
    signal?: AbortSignal,
  ): Promise<WorkItemDependencyView> {
    return this.#unwrap(
      this.#client.POST('/v1/items/{item_id}/dependencies', {
        params: { path: { item_id: itemId } },
        body,
        signal,
      }),
    );
  }

  deleteWorkItemDependency(
    itemId: string,
    dependsOnItemId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE(
        '/v1/items/{item_id}/dependencies/{depends_on_item_id}',
        {
          params: {
            path: { item_id: itemId, depends_on_item_id: dependsOnItemId },
          },
          signal,
        },
      ),
    );
  }

  listWorkflows(
    query: {
      bot_id?: string;
      project_id?: string;
      enabled?: boolean;
      cursor?: string | null;
      limit?: number;
    } = {},
    signal?: AbortSignal,
  ): Promise<WorkflowPage> {
    return this.#unwrap(
      this.#client.GET('/v1/workflows', { params: { query }, signal }),
    );
  }

  createWorkflow(
    body: CreateWorkflowInput,
    signal?: AbortSignal,
  ): Promise<Workflow> {
    return this.#unwrap(this.#client.POST('/v1/workflows', { body, signal }));
  }

  getWorkflow(wfId: string, signal?: AbortSignal): Promise<Workflow> {
    return this.#unwrap(
      this.#client.GET('/v1/workflows/{wf_id}', {
        params: { path: { wf_id: wfId } },
        signal,
      }),
    );
  }

  updateWorkflow(
    wfId: string,
    body: UpdateWorkflowInput,
    signal?: AbortSignal,
  ): Promise<Workflow> {
    return this.#unwrap(
      this.#client.PATCH('/v1/workflows/{wf_id}', {
        params: { path: { wf_id: wfId } },
        body,
        signal,
      }),
    );
  }

  deleteWorkflow(wfId: string, signal?: AbortSignal): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/workflows/{wf_id}', {
        params: { path: { wf_id: wfId } },
        signal,
      }),
    );
  }

  triggerWorkflow(
    wfId: string,
    body: TriggerWorkflowRequest = {},
    signal?: AbortSignal,
    idempotencyKey = createIdempotencyKey(),
  ): Promise<TriggerWorkflowResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/workflows/{wf_id}/run', {
        params: { path: { wf_id: wfId } },
        body,
        headers: { 'Idempotency-Key': idempotencyKey },
        signal,
      }),
    );
  }

  listWorkflowRuns(
    wfId: string,
    query: { cursor?: string | null; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<WorkflowRunPage> {
    return this.#unwrap(
      this.#client.GET('/v1/workflows/{wf_id}/runs', {
        params: { path: { wf_id: wfId }, query },
        signal,
      }),
    );
  }

  listConnectors(
    query: { kind?: string; cursor?: string | null; limit?: number } = {},
    signal?: AbortSignal,
  ): Promise<ConnectorListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/connectors', { params: { query }, signal }),
    );
  }

  createConnector(
    body: CreateConnectorInput,
    signal?: AbortSignal,
  ): Promise<Connector> {
    return this.#unwrap(this.#client.POST('/v1/connectors', { body, signal }));
  }

  getConnector(cid: string, signal?: AbortSignal): Promise<Connector> {
    return this.#unwrap(
      this.#client.GET('/v1/connectors/{cid}', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  updateConnector(
    cid: string,
    body: UpdateConnectorInput,
    signal?: AbortSignal,
  ): Promise<Connector> {
    return this.#unwrap(
      this.#client.PATCH('/v1/connectors/{cid}', {
        params: { path: { cid } },
        body,
        signal,
      }),
    );
  }

  deleteConnector(cid: string, signal?: AbortSignal): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/connectors/{cid}', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  startConnector(cid: string, signal?: AbortSignal): Promise<Connector> {
    return this.#unwrap(
      this.#client.POST('/v1/connectors/{cid}/start', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  stopConnector(cid: string, signal?: AbortSignal): Promise<Connector> {
    return this.#unwrap(
      this.#client.POST('/v1/connectors/{cid}/stop', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  reconnectConnector(cid: string, signal?: AbortSignal): Promise<Connector> {
    return this.#unwrap(
      this.#client.POST('/v1/connectors/{cid}/reconnect', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  probeConnector(
    cid: string,
    signal?: AbortSignal,
  ): Promise<AdapterProbeResult> {
    return this.#unwrap(
      this.#client.POST('/v1/connectors/{cid}/probe', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  listConnectorWhitelist(
    cid: string,
    signal?: AbortSignal,
  ): Promise<WhitelistListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/connectors/{cid}/whitelist', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  addConnectorWhitelist(
    cid: string,
    body: WhitelistMemberInput,
    signal?: AbortSignal,
  ): Promise<WhitelistMember> {
    return this.#unwrap(
      this.#client.POST('/v1/connectors/{cid}/whitelist', {
        params: { path: { cid } },
        body,
        signal,
      }),
    );
  }

  removeConnectorWhitelist(
    cid: string,
    peerId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/connectors/{cid}/whitelist/{peer_id}', {
        params: { path: { cid, peer_id: peerId } },
        signal,
      }),
    );
  }

  listConnectorBotAcl(
    cid: string,
    signal?: AbortSignal,
  ): Promise<BotAclListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/connectors/{cid}/bot-acl', {
        params: { path: { cid } },
        signal,
      }),
    );
  }

  grantConnectorBotAcl(
    cid: string,
    botId: string,
    signal?: AbortSignal,
  ): Promise<BotAclEntry> {
    return this.#unwrap(
      this.#client.PUT('/v1/connectors/{cid}/bot-acl/{bot_id}', {
        params: { path: { cid, bot_id: botId } },
        signal,
      }),
    );
  }

  revokeConnectorBotAcl(
    cid: string,
    botId: string,
    signal?: AbortSignal,
  ): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/connectors/{cid}/bot-acl/{bot_id}', {
        params: { path: { cid, bot_id: botId } },
        signal,
      }),
    );
  }

  listSwarmTasks(
    swarmId: string,
    signal?: AbortSignal,
  ): Promise<SwarmTaskListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/swarms/{swarm_id}/tasks', {
        params: { path: { swarm_id: swarmId } },
        signal,
      }),
    );
  }

  listSwarmMessages(
    swarmId: string,
    signal?: AbortSignal,
  ): Promise<SwarmMessageListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/swarms/{swarm_id}/messages', {
        params: { path: { swarm_id: swarmId } },
        signal,
      }),
    );
  }

  // ---- J. 多 Bot 群聊控制面（/v1/bot-groups） ----

  listBotGroups(signal?: AbortSignal): Promise<BotGroupListResponse> {
    return this.#unwrap(this.#client.GET('/v1/bot-groups', { signal }));
  }

  createBotGroup(
    body: CreateBotGroupInput,
    signal?: AbortSignal,
  ): Promise<BotGroupView> {
    return this.#unwrap(
      this.#client.POST('/v1/bot-groups', {
        body: {
          muted: false,
          ...body,
        },
        signal,
      }),
    );
  }

  getBotGroup(groupId: string, signal?: AbortSignal): Promise<BotGroupView> {
    return this.#unwrap(
      this.#client.GET('/v1/bot-groups/{group_id}', {
        params: { path: { group_id: groupId } },
        signal,
      }),
    );
  }

  updateBotGroup(
    groupId: string,
    body: UpdateBotGroupInput,
    signal?: AbortSignal,
  ): Promise<BotGroupView> {
    return this.#unwrap(
      this.#client.PATCH('/v1/bot-groups/{group_id}', {
        params: { path: { group_id: groupId } },
        body,
        signal,
      }),
    );
  }

  deleteBotGroup(groupId: string, signal?: AbortSignal): Promise<void> {
    return this.#unwrapVoid(
      this.#client.DELETE('/v1/bot-groups/{group_id}', {
        params: { path: { group_id: groupId } },
        signal,
      }),
    );
  }

  listBotGroupMessages(
    groupId: string,
    query: BotGroupMessagesQuery = {},
    signal?: AbortSignal,
  ): Promise<BotGroupMessageListResponse> {
    return this.#unwrap(
      this.#client.GET('/v1/bot-groups/{group_id}/messages', {
        params: { path: { group_id: groupId }, query },
        signal,
      }),
    );
  }

  sendBotGroupMessage(
    groupId: string,
    body: SendBotGroupMessageInput,
    signal?: AbortSignal,
  ): Promise<SendBotGroupMessageResponse> {
    return this.#unwrap(
      this.#client.POST('/v1/bot-groups/{group_id}/messages', {
        params: { path: { group_id: groupId } },
        body: {
          mentioned_bot_ids: [],
          sender_name: 'You',
          ...body,
        },
        signal,
      }),
    );
  }

  markBotGroupRead(
    groupId: string,
    body: Partial<MarkBotGroupReadInput> = {},
    signal?: AbortSignal,
  ): Promise<BotGroupView> {
    return this.#unwrap(
      this.#client.POST('/v1/bot-groups/{group_id}/read', {
        params: { path: { group_id: groupId } },
        body: { unread: body.unread ?? false },
        signal,
      }),
    );
  }

  // ---- 附件与 SSE 通道（通道一：Global Delta SSE，通道二：Per-Session Multiplexed SSE） ----

  async image(
    sessionId: string,
    seq: number,
    index: number,
    signal?: AbortSignal,
  ): Promise<Blob> {
    const request = new Request(
      `${this.baseUrl}/v1/sessions/${encodeURIComponent(sessionId)}/images/${seq}/${index}`,
      { method: 'GET', signal },
    );
    const response = await this.#transport(request);
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response, signal);
    }
    try {
      return await response.blob();
    } catch (error) {
      if (signal?.aborted || isAbort(error)) throw abortError(error);
      throw new NetworkError(
        error instanceof Error ? error.message : String(error),
        { cause: error },
      );
    }
  }

  /** 通道一：订阅全局控制面增量流（`GET /v1/events/stream`），支持 `Last-Event-ID` 断点续传。 */
  async streamGlobalEvents(
    lastEventId: number | undefined,
    handlers: GlobalStreamHandlers,
    signal: AbortSignal,
  ): Promise<void> {
    const headers: Record<string, string> = { Accept: 'text/event-stream' };
    if (lastEventId !== undefined && lastEventId > 0) {
      headers['Last-Event-ID'] = String(lastEventId);
    }
    const url =
      lastEventId !== undefined && lastEventId > 0
        ? `${this.baseUrl}/v1/events/stream?after=${lastEventId}`
        : `${this.baseUrl}/v1/events/stream`;
    await this.#consumeSse(
      url,
      headers,
      signal,
      () => {
        handlers.onOpen?.();
      },
      () => {
        handlers.onData?.();
      },
      (frame) => {
        const decoded = decodeGlobalEvent(frame);
        if (decoded) handlers.onFrame(decoded);
      },
    );
  }

  /** 通道二：订阅单会话多类型复用流（`GET /v1/sessions/{sid}/stream`），统一支持四大 Harness 与 `btw`。 */
  async streamSession(
    sessionId: string,
    handlers: SessionStreamHandlers,
    signal: AbortSignal,
    lastEventId?: number,
  ): Promise<void> {
    const headers: Record<string, string> = { Accept: 'text/event-stream' };
    if (lastEventId !== undefined && lastEventId > 0) {
      headers['Last-Event-ID'] = String(lastEventId);
    }
    const base = `${this.baseUrl}/v1/sessions/${encodeURIComponent(sessionId)}/stream`;
    const url =
      lastEventId !== undefined && lastEventId > 0
        ? `${base}?last_event_id=${lastEventId}`
        : base;
    await this.#consumeSse(
      url,
      headers,
      signal,
      () => {
        handlers.onOpen?.();
      },
      () => {
        handlers.onData?.();
      },
      (frame) => {
        const decoded = decodeSessionStreamEvent(frame);
        if (decoded) handlers.onFrame(decoded);
      },
    );
  }

  async #consumeSse(
    url: string,
    headers: Record<string, string>,
    signal: AbortSignal,
    onOpen: (() => void) | undefined,
    onData: (() => void) | undefined,
    onRawFrame: (frame: { id?: string; event: string; data: string }) => void,
  ): Promise<void> {
    const request = new Request(url, {
      method: 'GET',
      headers,
      signal: this.#withNoDefaultTimeout(signal),
    });
    const response = await this.#transport(request, true);
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response, signal);
    }
    if (!response.body) throw new NetworkError('流式输出没有响应体');
    const reader = response.body.getReader();
    const decoder = new TextDecoder();
    const parser = new SseParser();
    onOpen?.();
    try {
      for (;;) {
        let chunk: ReadableStreamReadResult<Uint8Array>;
        try {
          chunk = await reader.read();
        } catch (error) {
          if (isAbort(error) || signal.aborted) throw abortError(error);
          throw new NetworkError(
            error instanceof Error ? error.message : String(error),
            { cause: error },
          );
        }
        if (signal.aborted) throw abortError(signal.reason);
        const text = chunk.done
          ? decoder.decode()
          : decoder.decode(chunk.value, { stream: true });
        if (!chunk.done) onData?.();
        const isSignalAborted = () => signal.aborted;
        for (const frame of parser.push(text)) {
          onRawFrame(frame);
          if (isSignalAborted()) throw abortError(signal.reason);
        }
        if (chunk.done) return;
      }
    } finally {
      reader.cancel().catch(() => undefined);
    }
  }

  async #requestJson<T>(
    method: 'GET' | 'POST' | 'PATCH' | 'DELETE',
    path: string,
    options: {
      body?: unknown;
      headers?: Record<string, string>;
      signal?: AbortSignal;
    } = {},
  ): Promise<T> {
    const headers = new Headers(options.headers);
    if (options.body !== undefined) {
      headers.set('Content-Type', 'application/json');
    }
    const request = new Request(`${this.baseUrl}${path}`, {
      method,
      headers,
      body:
        options.body !== undefined ? JSON.stringify(options.body) : undefined,
      signal: options.signal,
    });
    const response = await this.#transport(request);
    if (!response.ok) {
      if (response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(response);
    }
    return (await response.json()) as T;
  }

  #withNoDefaultTimeout(signal?: AbortSignal): AbortSignal | undefined {
    if (!signal) return undefined;
    noTimeoutSignals.add(signal);
    return signal;
  }

  async #unwrap<T>(
    promise: Promise<{
      data?: T;
      error?: unknown;
      response: Response;
    }>,
  ): Promise<T> {
    const result = await promise;
    if (!result.response.ok) {
      if (result.response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(result.response, undefined, result.error);
    }
    return result.data as T;
  }

  async #unwrapVoid(
    promise: Promise<{
      error?: unknown;
      response: Response;
    }>,
  ): Promise<void> {
    const result = await promise;
    if (!result.response.ok) {
      if (result.response.status === 401) this.#onUnauthorized?.();
      throw await errorFromResponse(result.response, undefined, result.error);
    }
  }

  async #transport(
    request: Request,
    skipDefaultTimeout = false,
  ): Promise<Response> {
    const callerSignal = request.signal;
    if (callerSignal.aborted) {
      throw abortError(callerSignal.reason);
    }
    const headers = new Headers(request.headers);
    headers.set('Authorization', `Bearer ${this.#token}`);

    const useTimeout =
      !skipDefaultTimeout &&
      this.#defaultTimeoutMs > 0 &&
      !noTimeoutSignals.has(callerSignal);

    const timeoutController = useTimeout ? new AbortController() : null;
    const timeoutState = { timedOut: false };
    const timer = timeoutController
      ? setTimeout(() => {
          timeoutState.timedOut = true;
          timeoutController.abort();
        }, this.#defaultTimeoutMs)
      : null;

    const combinedSignal = timeoutController
      ? AbortSignal.any([callerSignal, timeoutController.signal])
      : callerSignal;

    const isCallerAborted = () => callerSignal.aborted;
    try {
      const hasBody =
        request.method !== 'GET' &&
        request.method !== 'HEAD' &&
        request.body !== null;
      const body = hasBody ? await request.text() : undefined;
      return await this.#fetch(request.url, {
        method: request.method,
        headers,
        body,
        signal: combinedSignal,
      });
    } catch (error) {
      if (timeoutState.timedOut) {
        throw new RequestTimeoutError('请求超时', { cause: error });
      }
      if (isCallerAborted() || isAbort(error)) {
        throw abortError(error);
      }
      throw new NetworkError(
        error instanceof Error ? error.message : String(error),
        { cause: error },
      );
    } finally {
      if (timer !== null) clearTimeout(timer);
    }
  }
}

const noTimeoutSignals = new WeakSet<AbortSignal>();

/** 读流或请求被取消：统一成 `AbortError`，调用方用 `isAbort` 判断。 */
function abortError(cause: unknown): DOMException {
  if (cause instanceof DOMException && cause.name === 'AbortError')
    return cause;
  return new DOMException('The operation was aborted.', 'AbortError');
}
