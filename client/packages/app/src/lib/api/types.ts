import type { components } from './schema';

export type Timestamp = string;

export type ApiErrorBody = components['schemas']['ErrorResponse'];

export interface Page<T> {
  items: T[];
  next_cursor?: string | null;
  has_more?: boolean;
}

// ---- UI 视觉辅助枚举（纯展示样式，非后端业务实体） ----

export type BotColorToken = 'indigo' | 'cerulean' | 'jade' | 'iris';
export type BotIconName =
  'code' | 'news' | 'telescope' | 'shield' | 'spark' | 'cube';

// ---- 核心枚举（直接派生自 OpenAPI Schema） ----

export type HarnessId = components['schemas']['HarnessId'];
export type BotPermissionMode = components['schemas']['BotPermissionMode'];
export type SessionPermissionMode =
  components['schemas']['SessionPermissionMode'];
export type ReasoningEffort = components['schemas']['ReasoningEffortLevel'];
export type ComputerTarget = components['schemas']['ComputerTarget'];
export type WhoCanAskMode = components['schemas']['WhoCanAskMode'];
export type BotDeleteMode = components['schemas']['BotDeleteMode'];
export type RunStatus = components['schemas']['RunStatus'];
export type SessionKind = components['schemas']['SessionKind'];
export type DeliveryMode = components['schemas']['DeliveryMode'];
export type QueueDeliveryMode = components['schemas']['QueueDeliveryMode'];
export type QueueItemStatus = components['schemas']['QueueItemStatus'];
export type ForkMode = components['schemas']['ForkMode'];
export type HandoffStrategy = components['schemas']['HandoffStrategy'];
export type HandoverHarnessPolicy =
  components['schemas']['HandoverHarnessPolicy'];
export type SideChatMergeMode = components['schemas']['SideChatMergeMode'];
export type KanbanStatus = components['schemas']['KanbanStatus'];
export type SleepState = components['schemas']['SleepState'];
export type InboxKind = components['schemas']['InboxKind'];
export type InboxState = components['schemas']['InboxState'];
export type InboxResolutionOutcome =
  components['schemas']['InboxResolutionOutcome'];
export type AutomationTriggerKind =
  components['schemas']['AutomationTriggerKind'];
export type AutomationLastStatus =
  components['schemas']['AutomationLastStatus'];
export type AutomationDeliveryPolicy =
  components['schemas']['AutomationDeliveryPolicy'];
export type AutomationOverlapPolicy =
  components['schemas']['AutomationOverlapPolicy'];
export type AutomationRunStatus = components['schemas']['AutomationRunStatus'];
export type ConnectorConnectionState =
  components['schemas']['ConnectorConnectionState'];
export type ConnectorTransportMode =
  components['schemas']['ConnectorTransportMode'];
export type SecretSource = components['schemas']['SecretSource'];
export type PeerKind = components['schemas']['PeerKind'];
export type PrStatus = components['schemas']['PrStatus'];
export type PrCheckStatus = components['schemas']['PrCheckStatus'];
export type PrUnavailableReason = components['schemas']['PrUnavailableReason'];

export type GitHubAccountBinding =
  components['schemas']['GitHubAccountBinding'];
export type GitHubLinkSnapshotView =
  components['schemas']['GitHubLinkSnapshotView'];
export type GitHubConnectorStatusView =
  components['schemas']['GitHubConnectorStatusView'];
export type GhAccountInfo = components['schemas']['ConnectorGhAccountInfo'];
export type GhScopeCheck = components['schemas']['ConnectorGhScopeCheck'];
export type RateLimitSnapshot =
  components['schemas']['ConnectorRateLimitSnapshot'];
export type GitHubRepoMappingView =
  components['schemas']['ConnectorGitHubRepoMappingView'];

// ---- Work Items（C26 / C27 全局工作项控制面） ----

export type WorkItemStatus = components['schemas']['WorkItemStatus'];
export type WorkItemPriority = components['schemas']['WorkItemPriority'];
export type WorkItemLinkKind =
  components['schemas']['WorkItemLinkKind'] | 'worktree';
export type WorkItemCommentAuthorKind =
  components['schemas']['WorkItemCommentAuthorKind'];
export type WorkItemProgressSummary =
  components['schemas']['WorkItemProgressSummary'];
export type WorkItemLinkView = Omit<
  components['schemas']['WorkItemLinkView'],
  'link_kind'
> & {
  link_kind: WorkItemLinkKind;
};
export type WorkItemView = components['schemas']['WorkItemView'] & {
  /** 可选前端投影：父项标题（用于子项返回面包屑与协作链展示）。 */
  parent_title?: string | null;
  /** 可选前端投影：关联资源列表（详情页/Seed 夹具可直接附带）。 */
  links?: WorkItemLinkView[];
};
export type WorkItemDetailView = Omit<
  components['schemas']['WorkItemDetailView'],
  'links'
> & {
  parent_title?: string | null;
  links: WorkItemLinkView[];
};
export type WorkItemListResponse = Omit<
  components['schemas']['WorkItemListResponse'],
  'next_cursor'
> & {
  next_cursor: string | null;
};
export type WorkItemCommentView = Omit<
  components['schemas']['WorkItemCommentView'],
  'attachments'
> & {
  attachments?: string[];
  attachments_json?: string;
  author_handle?: string | null;
};
export type WorkItemCommentListResponse = Omit<
  components['schemas']['WorkItemCommentListResponse'],
  'items' | 'next_cursor'
> & {
  items: WorkItemCommentView[];
  next_cursor: string | null;
};
export type CreateWorkItemInput = Partial<
  Pick<
    components['schemas']['CreateWorkItemRequest'],
    'description' | 'done_means' | 'status' | 'priority'
  >
> &
  Omit<
    components['schemas']['CreateWorkItemRequest'],
    'description' | 'done_means' | 'status' | 'priority'
  >;
export type UpdateWorkItemInput =
  components['schemas']['UpdateWorkItemRequest'];
export type CreateWorkItemCommentInput = Omit<
  components['schemas']['AddWorkItemCommentRequest'],
  'attachments' | 'author_kind'
> & {
  attachments?: string[];
  author_kind?: WorkItemCommentAuthorKind;
};
export type CreateWorkItemLinkInput =
  components['schemas']['AddWorkItemLinkRequest'];

export interface WorkItemQuery {
  status?: WorkItemStatus | null;
  owner_bot_id?: string | null;
  origin_bot_id?: string | null;
  project_id?: string | null;
  q?: string | null;
  cursor?: string | null;
  limit?: number;
}

export interface WorkItemCommentQuery {
  cursor?: string | null;
  limit?: number;
}
export type CodeCommentSide = components['schemas']['CodeCommentSide'];
export type CodeCommentStatus = components['schemas']['CodeCommentStatus'];
export type UsageWindow = components['schemas']['UsageWindow'];
export type HeatmapLevel = components['schemas']['HeatmapLevel'];
export type MemoryType = components['schemas']['MemoryType'];
export type MemoryMaintenance = components['schemas']['MemoryMaintenance'];
export type UndoScope = components['schemas']['UndoScope'];
export type SearchMode = components['schemas']['SearchMode'];
export type TerminalSignalName = components['schemas']['TerminalSignalName'];
export type DefaultDeliveryMode = components['schemas']['DefaultDeliveryMode'];
export type NoiseReductionMode = components['schemas']['NoiseReductionMode'];

export const HARNESS_ORDER: readonly HarnessId[] = [
  'claude',
  'agy',
  'codex',
  'native',
];

export const REASONING_EFFORTS: readonly ReasoningEffort[] = [
  'none',
  'minimal',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
  'ultra',
];

export const EFFORT_SHORT: Record<ReasoningEffort, string> = {
  none: 'None',
  minimal: 'Min',
  low: 'Low',
  medium: 'Med',
  high: 'High',
  xhigh: 'XHigh',
  max: 'Max',
  ultra: 'Ultra',
};

export function isHarnessId(value: string): value is HarnessId {
  return (
    value === 'native' ||
    value === 'claude' ||
    value === 'codex' ||
    value === 'agy'
  );
}

export function isBotColorToken(value: string): value is BotColorToken {
  return (
    value === 'indigo' ||
    value === 'cerulean' ||
    value === 'jade' ||
    value === 'iris'
  );
}

export function isBotIconName(value: string): value is BotIconName {
  return (
    value === 'code' ||
    value === 'news' ||
    value === 'telescope' ||
    value === 'shield' ||
    value === 'spark' ||
    value === 'cube'
  );
}

export function isReasoningEffort(value: string): value is ReasoningEffort {
  return value in EFFORT_SHORT;
}

// ---- A. 系统引导、健康、设置、引擎与技能 ----

export type Health = components['schemas']['HealthResponse'];
export type Bootstrap = components['schemas']['BootstrapResponse'];
export type BootstrapBotSummary = components['schemas']['BootstrapBotSummary'];
export type BootstrapProjectSummary =
  components['schemas']['BootstrapProjectSummary'];
export type BootstrapWorktreeSummary =
  components['schemas']['BootstrapWorktreeSummary'];
export type BootstrapHarnessSummary =
  components['schemas']['BootstrapHarnessSummary'];
export type BootstrapObservabilitySummary =
  components['schemas']['BootstrapObservabilitySummary'];
export type StreamTicket = components['schemas']['StreamTicketResponse'];
export type AppSettings = components['schemas']['AppSettingsView'];
export type AppSettingsPatch = components['schemas']['AppSettingsPatchRequest'];

export type HarnessInfo = components['schemas']['HarnessProbeResultView'];
export type HarnessListResponse = components['schemas']['HarnessListResponse'];
export type HarnessCapabilities =
  components['schemas']['HarnessCapabilitiesView'];
export type ModelCapability =
  components['schemas']['ModelCapabilitySchemaView'];
export type SlashCommandSpec = components['schemas']['SlashCommandSpecView'];

// ---- Antigravity (AGY) Google 登录流与实时分组额度池契约 ----
export type AgySignInIntent = components['schemas']['AgySignInIntent'];
export type AgySignInPhase = components['schemas']['AgySignInPhase'];
export type AgyAuthFlowStatus = components['schemas']['AgyAuthFlowStatusView'];
export type AgyAuthLoginRequest = components['schemas']['AgyAuthLoginRequest'];
export type AgyAuthCompleteRequest =
  components['schemas']['AgyAuthCompleteRequest'];
export type AgyAuthCancelRequest =
  components['schemas']['AgyAuthCancelRequest'];
export type AgyAuthStatusResponse =
  components['schemas']['AgyAuthStatusResponse'];
export type AgyQuotaWindow = components['schemas']['AgyQuotaWindow'];
export type AgyQuotaStatus = components['schemas']['AgyQuotaStatus'];
export type AgyQuotaBucket = components['schemas']['AgyQuotaBucketView'];
export type AgyQuotaSnapshot = components['schemas']['AgyQuotaSnapshotView'];

export type SkillDescriptor = components['schemas']['SkillDescriptorView'];
export type SkillListResponse = components['schemas']['SkillListResponse'];

export type UsageReport = components['schemas']['UsageReportResponse'];
export type UsageDailyPoint = components['schemas']['UsageDailyPointView'];
export type UsageHeatmapDay = components['schemas']['UsageHeatmapDayView'];
export type UsageByHarnessItem =
  components['schemas']['UsageByHarnessItemView'];
export type UsageByBotItem = components['schemas']['UsageByBotItemView'];
export type UsageLimitItem = components['schemas']['UsageLimitItemView'];

export type ObservabilityStatus =
  components['schemas']['ObservabilityStatusResponse'];
export type RunScoreRequest = components['schemas']['CreateRunScoreRequest'];
export type RunScoreResponse = components['schemas']['RunScoreResponse'];

export type DesktopHostInfo = components['schemas']['HostInfo'];
export type HostListResponse = components['schemas']['HostListResponse'];

// ---- 配对协议与设备管理 ----
export type DeviceRole = components['schemas']['DeviceRole'];
export type DevicePlatform = components['schemas']['DevicePlatform'];
export type PairingTransportHint =
  components['schemas']['PairingTransportHint'];
export type DeviceView = components['schemas']['DeviceView'];
export type DeviceListResponse = components['schemas']['DeviceListResponse'];
export type DevicePatchRequest = components['schemas']['RenameDeviceRequest'];
export type CreatePairingCodeRequest =
  components['schemas']['CreatePairingCodeRequest'];
export type PairingCodeResponse = components['schemas']['PairingCodeResponse'];
export type PairingExchangeRequest =
  components['schemas']['PairingExchangeRequest'];
export type PairingExchangeResponse =
  components['schemas']['PairingExchangeResponse'];

export interface UsageQuery {
  window?: UsageWindow;
  harness?: HarnessId;
  bot_id?: string;
}

// ---- B. Bots、人格与记忆 ----

export type Bot = components['schemas']['BotView'];
export type BotDetail = components['schemas']['BotDetailView'];
export type BotPage = components['schemas']['BotPage'];
export type BotRuntimeSummary = components['schemas']['BotRuntimeSummary'];
export type BotMemoryTidyConfig = components['schemas']['BotMemoryTidyConfig'];
export type BotNotifyPrefs = components['schemas']['BotNotifyPrefs'];
export type BotProjectGrant = components['schemas']['BotProjectGrant'];
export type CreateBotInput = Omit<
  components['schemas']['CreateBotRequest'],
  'folder_position'
> & {
  folder_position?: number;
};
export type UpdateBotInput = components['schemas']['UpdateBotRequest'];
export type DeleteBotResult = components['schemas']['DeleteBotResult'];

export interface DeleteBotOptions {
  mode?: BotDeleteMode;
  reassign_to_bot_id?: string | null;
  force_orphan_sessions?: boolean;
}

export type SoulDocument = components['schemas']['SoulDocument'];
export type SoulPutRequest = components['schemas']['PutBotSoulRequest'];
export type BotMemoryIndexDocument =
  components['schemas']['BotMemoryIndexDocument'];
export type BotMemoryList = components['schemas']['BotMemoryListView'];
export type ProjectMemoryList = components['schemas']['ProjectMemoryListView'];
export type MemoryTopicItem = components['schemas']['MemoryTopicItem'];
export type MemoryTopicDetail = components['schemas']['MemoryTopicDetail'];
export type MemoryTopicPutRequest =
  components['schemas']['PutBotMemoryTopicRequest'];
export type MemoryTopicPatchRequest =
  components['schemas']['PatchBotMemoryTopicRequest'];
export type MemoryTopicArchiveRequest =
  components['schemas']['ArchiveBotMemoryTopicRequest'];
export type MemoryTopicRestoreRequest =
  components['schemas']['RestoreBotMemoryTopicRequest'];
export type ProjectMemoryTopicPutRequest =
  components['schemas']['PutProjectMemoryTopicRequest'];
export type ProjectMemoryTopicPatchRequest =
  components['schemas']['PatchProjectMemoryTopicRequest'];
export type ProjectMemoryTopicArchiveRequest =
  components['schemas']['ArchiveProjectMemoryTopicRequest'];
export type MemoryRebuildResponse =
  components['schemas']['MemoryRebuildResponse'];
export type PublicMemorySearchRequest =
  components['schemas']['PublicMemorySearchRequest'];
export type PublicMemorySearchResponse =
  components['schemas']['PublicMemorySearchResponse'];
export type MemoryProblem = components['schemas']['MemoryProblemItem'];
export type MemoryTidyRun = components['schemas']['MemoryTidyRunView'];
export type MemoryTidyRunPage = components['schemas']['MemoryTidyRunPage'];
export type MemoryTidyTriggerResponse =
  components['schemas']['MemoryTidyTriggerResponse'];
export type UndoTidyResult = components['schemas']['UndoTidyResult'];

// ---- C. 目录浏览、Projects 与 Worktrees ----

export type DirectoryEntry = components['schemas']['DirectoryEntry'];
export type DirectoryListing = components['schemas']['DirectoryListing'];
export type Project = components['schemas']['ProjectInfo'];
export type ProjectListResponse = components['schemas']['ProjectListResponse'];
export type ProjectCreateRequest =
  components['schemas']['ProjectCreateRequest'];
export type ProjectPatchRequest = components['schemas']['ProjectPatchRequest'];
export type ProjectReposResponse =
  components['schemas']['ProjectReposResponse'];
export type NestedRepoInfo = components['schemas']['NestedRepoInfo'];
export type CloneJob = components['schemas']['CloneJob'];
export type ProjectCloneRequest = components['schemas']['ProjectCloneRequest'];
export type ProjectInitRequest = components['schemas']['ProjectInitRequest'];
export type ProjectInitResponse = components['schemas']['ProjectInitResponse'];

export type Worktree = components['schemas']['WorktreeInfo'];
export type WorktreeListResponse =
  components['schemas']['WorktreeListResponse'];
export type WorktreeCreateRequest =
  components['schemas']['WorktreeCreateRequest'];
export type WorktreeCreateResponse =
  components['schemas']['WorktreeCreateResponse'];
export type WorktreePatchRequest =
  components['schemas']['WorktreePatchRequest'];
export type WorktreeHandoverRequest =
  components['schemas']['WorktreeHandoverRequest'];
export type WorktreeHandoverResult =
  components['schemas']['WorktreeHandoverResult'];
export type LinkedRef = components['schemas']['LinkedRef'];

// ---- D. 工作区研发工具（按 worktree_id 懒加载） ----

export type TreeNode = components['schemas']['TreeNodeView'];
export type TreeResponse = components['schemas']['TreeResponse'];
export type FileContentResponse = components['schemas']['FileContentResponse'];
export type WriteFileContentRequest =
  components['schemas']['WriteWorktreeFileRequest'];
export type SearchMatchItem = components['schemas']['SearchMatchItemView'];
export type SearchResponse = components['schemas']['SearchResponse'];

export type GitStatusResult = components['schemas']['GitStatusResult'];
export type GitStatusEntry = components['schemas']['GitStatusEntry'];
export type GitDiffResult = components['schemas']['GitDiffResult'];
export type DiffFileEntry = components['schemas']['DiffFileEntry'];
export type DiffHunk = components['schemas']['DiffHunk'];
export type DiffLine = components['schemas']['DiffLine'];
export type GitStageRequest = components['schemas']['GitStageRequest'];
export type GitHunkPatchRequest = components['schemas']['GitHunkPatchRequest'];
export type GitDiscardResult = components['schemas']['GitDiscardResult'];
export type GitCommitRequest = components['schemas']['GitCommitRequest'];
export type GitCommitResult = components['schemas']['GitCommitResult'];
export type GitMergeRequest = components['schemas']['GitMergeRequest'];
export type GitMergeResult = components['schemas']['GitMergeResult'];
export type GitPushRequest = components['schemas']['GitPushRequest'];
export type GitPushResult = components['schemas']['GitPushResult'];
export type GitCheckpointResult = components['schemas']['GitCheckpointResult'];
export type GitCheckpointRestoreResult =
  components['schemas']['GitCheckpointRestoreResult'];

export type PrListResult = components['schemas']['PrListResult'];
export type PrItem = components['schemas']['PrItem'];
export type PrCheckItem = components['schemas']['PrCheckItem'];

export type CodeComment = components['schemas']['CodeCommentView'];
export type CodeCommentListResponse =
  components['schemas']['CodeCommentListResponse'];
export type CreateCodeCommentInput =
  components['schemas']['CreateCodeCommentRequest'];
export type UpdateCodeCommentInput =
  components['schemas']['UpdateCodeCommentRequest'];
export type BatchSendCodeCommentsInput =
  components['schemas']['BatchSendCodeCommentsRequest'];
export type BatchSendCodeCommentsResponse =
  components['schemas']['BatchSendCodeCommentsResponse'];

export type TerminalSnapshot = components['schemas']['TerminalSnapshotView'];
export type TerminalListResponse =
  components['schemas']['TerminalListResponse'];
export type CreateTerminalRequest =
  components['schemas']['CreateTerminalRequest'];
export type DeleteTerminalResponse =
  components['schemas']['DeleteTerminalResponse'];
export type ResizeTerminalRequest =
  components['schemas']['ResizeTerminalRequest'];
export type SignalTerminalRequest =
  components['schemas']['SignalTerminalRequest'];
export type SignalTerminalResponse =
  components['schemas']['SignalTerminalResponse'];
export type ListeningPort = components['schemas']['ListeningPortView'];
export type ListeningPortListResponse =
  components['schemas']['ListeningPortListResponse'];

// ---- E. 统一 Session、记录、队列、Rewind/Fork/Handover ----

export type Session = components['schemas']['SessionView'];
export type SessionListResponse = components['schemas']['SessionListResponse'];
export type SessionCreateRequest =
  components['schemas']['CreateSessionRequest'];
export type SessionPatchRequest =
  components['schemas']['PatchSessionRequest'] & {
    project_id?: string | null;
    worktree_id?: string | null;
  };
export type SessionContextStats = components['schemas']['ContextStatsView'];
export type ContextBreakdown = components['schemas']['ContextBreakdownView'];
export type SideChatSummary = components['schemas']['SideChatSummaryView'];
export type ActiveRunSummary = components['schemas']['ActiveRunSummaryView'];
export type SessionEffectiveConfig =
  components['schemas']['EffectiveConfigView'];
export type SessionOverrides = components['schemas']['SessionOverridesView'];

export interface SessionQuery {
  bot_id?: string;
  origin_bot_id?: string;
  project_id?: string;
  worktree_id?: string;
  session_kind?: SessionKind;
  include_ephemeral?: boolean;
  include_archived?: boolean;
  include_home?: boolean;
  unread_only?: boolean;
  live?: boolean;
  q?: string;
  cursor?: string | null;
  limit?: number;
}

/** `POST /v1/bots/{bot_id}/home-session/reset` 请求体。 */
export interface HomeSessionResetRequest {
  expected_revision?: number | null;
  force_stop?: boolean;
}

/** `POST /v1/bots/{bot_id}/home-session/reset` 响应体。 */
export interface HomeSessionResetResponse {
  session: Session;
  archived_session_id: string;
}

/** `409 common.resource_busy` 主会话忙碌错误详情载荷。 */
export interface HomeSessionBusyDetails {
  session_id: string;
  active_run_id: string | null;
  pending_inbox_ids: string[];
}

export type RecordItem = components['schemas']['RecordItemView'];
export type SessionRecordsResponse =
  components['schemas']['SessionRecordsResponse'];

export interface RecordsQuery {
  after_seq?: number;
  before_seq?: number;
  around_seq?: number;
  before_limit?: number;
  after_limit?: number;
  cursor?: string | null;
  limit?: number;
  branch?: 'active' | 'all';
}

export type ImageRefMessageSegment = {
  type: 'image_ref';
  index: number;
  attachment_id: string;
};

export type MessageSegment =
  | { type: 'text'; text: string }
  | { type: 'bot'; bot_id?: string | null; name?: string | null }
  | {
      type: 'file';
      path: string;
      project_id?: string | null;
      start_line?: number | null;
      end_line?: number | null;
    }
  | {
      type: 'chat';
      session_id: string;
      node_id?: string | null;
      title?: string | null;
    }
  | {
      type: 'skill';
      name: string;
      source?: components['schemas']['SkillSourceKind'] | null;
    }
  | { type: 'cmd'; name: string; args: string }
  | ImageRefMessageSegment;
export type MessageIngressRequest = Omit<
  components['schemas']['SendSessionMessageRequest'],
  'segments'
> & {
  segments?: MessageSegment[] | null;
};
export type MessageIngressResponse =
  components['schemas']['MessageIngressResponse'];
export type QueueItem = components['schemas']['QueueItemView'];
export type QueueListResponse =
  components['schemas']['SessionQueueListResponse'];
export type QueueItemPatchRequest =
  components['schemas']['PatchSessionQueueItemRequest'];

export type RewindRequest = components['schemas']['RewindSessionRequest'];
export type RewindResponse = Omit<
  components['schemas']['RewindSessionView'],
  'prefill_segments'
> & {
  prefill_segments?: MessageSegment[] | null;
};
export type RestoreRequest = components['schemas']['RestoreSessionRequest'];
export type RestoreResponse = components['schemas']['RestoreSessionView'];
export type ForkRequest = components['schemas']['ForkSessionRequest'];
export type ForkRequestMode = ForkRequest['mode'] | 'edit_fork';
export type ForkSessionInput = Omit<Partial<ForkRequest>, 'mode'> & {
  mode?: ForkRequestMode;
};
export type ForkResponse = components['schemas']['ForkSessionView'];

/** 同源分叉分支摘要（对接 `GET /v1/sessions/{sid}/branches`）。 */
export interface SessionBranchSummary {
  session_id: string;
  title: string;
  forked_at_node_id?: string | null;
  forked_from_session_id?: string | null;
  is_current: boolean;
  latest_seq: number;
  created_at: string;
  updated_at: string;
}

/** 按 `forked_at_node_id` 聚合的同源分支组。 */
export interface SessionBranchGroup {
  forked_at_node_id: string;
  branches: SessionBranchSummary[];
  current_index: number;
  total: number;
}

/** `GET /v1/sessions/{sid}/branches` 分支聚合查询响应。 */
export interface SessionBranchesResponse {
  session_id: string;
  root_session_id: string;
  groups: SessionBranchGroup[];
}
export type DelegationStatusApi = components['schemas']['DelegationStatus'];
export type DelegationPendingDecisionView =
  components['schemas']['DelegationPendingDecisionView'];
export type SessionDelegationView =
  components['schemas']['SessionDelegationView'];
export type SessionDelegationsResponse =
  components['schemas']['SessionDelegationsResponse'];
export type PromoteSessionRequest =
  components['schemas']['PromoteSessionRequest'];
export type MergeSideChatRequest =
  components['schemas']['MergeSideChatRequest'];
export type MergeSideChatResponse =
  components['schemas']['MergeSideChatResponse'];
export type HandoverRequest = components['schemas']['HandoverSessionRequest'];
export type HandoverResponse = components['schemas']['HandoverSessionView'];
export type CompactSessionRequest =
  components['schemas']['CompactSessionRequest'];
export type CompactSessionResponse =
  components['schemas']['CompactSessionView'];
export type ResumeSessionRequest =
  components['schemas']['ResumeSessionRequest'];
export type ResumeSessionResponse = components['schemas']['ResumeSessionView'];
export type StopSessionResponse = components['schemas']['StopSessionView'];

// ---- F. 统一 Inbox、Automations、Connectors 与 Swarms ----

export type InboxItem = components['schemas']['InboxItemView'] & {
  args_hash?: string | null;
};
export type InboxListResponse = components['schemas']['InboxListResponse'];
export type InboxResolveResponse =
  components['schemas']['InboxResolveResponse'];
export type InboxResolveRequest =
  components['schemas']['ResolveInboxItemRequest'];

export interface InboxQuery {
  state?: InboxState;
  kind?: InboxKind;
  bot_id?: string;
  session_id?: string;
  cursor?: string | null;
  limit?: number;
}

export type Automation = components['schemas']['AutomationView'];
export type AutomationPage = components['schemas']['AutomationPage'];
export type CreateAutomationInput =
  components['schemas']['CreateAutomationRequest'];
export type UpdateAutomationInput =
  components['schemas']['UpdateAutomationRequest'];
export type TriggerAutomationRequest =
  components['schemas']['RunAutomationRequest'];
export type TriggerAutomationResponse =
  components['schemas']['TriggerAutomationResponse'];
export type AutomationRun = components['schemas']['AutomationRunView'];
export type AutomationRunPage = components['schemas']['AutomationRunPage'];

export type Connector = components['schemas']['ConnectorView'];
export type ConnectorListResponse =
  components['schemas']['ConnectorListResponse'];
export type CreateConnectorInput =
  components['schemas']['CreateConnectorRequest'];
export type UpdateConnectorInput =
  components['schemas']['UpdateConnectorRequest'];
export type WhitelistMember =
  components['schemas']['ConnectorWhitelistMemberView'];
export type WhitelistMemberInput =
  components['schemas']['UpsertConnectorWhitelistRequest'];
export type WhitelistListResponse =
  components['schemas']['ConnectorWhitelistListResponse'];
export type BotAclEntry = components['schemas']['ConnectorBotACLEntryView'];
export type BotAclListResponse =
  components['schemas']['ConnectorBotACLListResponse'];
export type AdapterProbeResult = components['schemas']['ConnectorProbeResult'];

export type SwarmTask = components['schemas']['SwarmTaskView'];
export type SwarmTaskListResponse =
  components['schemas']['SwarmTaskListResponse'];
export type BotMessage = components['schemas']['BotMessageView'];
export type SwarmMessageListResponse =
  components['schemas']['SwarmMessageListResponse'];

// ---- G. 三通道实时同步协议（Global SSE / Changes / Session SSE） ----

export type ChangeEntity =
  | 'bot'
  | 'bot_folder'
  | 'project'
  | 'worktree'
  | 'session'
  | 'run'
  | 'run_queue'
  | 'inbox'
  | 'work_item'
  | 'work_item_comment'
  | 'work_item_link'
  | 'work_item_dependency'
  | 'swarm_task'
  | 'swarm_dispatch'
  | 'bot_message'
  | 'automation'
  | 'automation_run'
  | 'once_wait'
  | 'event_wait'
  | 'connector'
  | 'outbox'
  | 'outbox_item'
  | 'code_comment'
  | 'terminal'
  | 'memory'
  | 'memory_tidy'
  | 'models'
  | 'harness'
  | 'fs'
  | 'git'
  | 'github_snapshot'
  | 'browser'
  | 'workbench'
  | 'design'
  | 'device'
  | 'host_bridge'
  | 'settings'
  | (string & {});

export type ChangeEvent = components['schemas']['ChangeEventItem'];
export type ChangeEventsResponse =
  components['schemas']['ChangeEventsResponse'];

export type DeltaOp =
  | 'created'
  | 'updated'
  | 'deleted'
  | 'revoked'
  | 'state_changed'
  | 'activity'
  | 'command'
  | 'navigate';

export type UINavigateTargetType =
  | 'session'
  | 'bot'
  | 'work_item'
  | 'diff'
  | 'terminal'
  | 'file'
  | 'browser'
  | 'url'
  | 'mission_control'
  | 'automations'
  | 'settings';

export interface UINavigatePayload {
  request_id?: string;
  target_type?: UINavigateTargetType | (string & {});
  target_id?: string;
  bot_id?: string;
  session_id?: string;
  worktree_id?: string;
  file_path?: string;
  line?: number;
  url?: string;
  tab?: string;
  focus?: boolean;
  at?: Timestamp;
}

export interface GlobalDeltaEvent {
  seq: number;
  event: string;
  entity: ChangeEntity;
  entity_id: string;
  op: DeltaOp;
  revision?: number | null;
  payload: Record<string, unknown>;
  scope: Record<string, string>;
  at: Timestamp;
}

export interface GlobalResyncEvent {
  event: 'resync_required';
  reason: string;
  requested_seq?: number | null;
  oldest_available_seq?: number | null;
  latest_seq: number;
  at: Timestamp;
}

export type GlobalStreamFrame =
  | { kind: 'delta'; data: GlobalDeltaEvent }
  | { kind: 'resync'; data: GlobalResyncEvent };

export type SessionEventType =
  | 'run.state'
  | 'text.delta'
  | 'thinking.delta'
  | 'tool.started'
  | 'tool.delta'
  | 'tool.finished'
  | 'approval.requested'
  | 'approval.resolved'
  | 'context.updated'
  | 'queue.updated'
  | 'browser.agent_cursor'
  | 'browser.handoff_required'
  | 'suggestion.generated'
  | 'system.notice'
  | 'workbench.command'
  | 'error';

export interface SessionStreamEvent {
  seq: number;
  event: SessionEventType;
  session_id: string;
  harness: HarnessId;
  run_id?: string | null;
  payload: Record<string, unknown>;
  at: Timestamp;
}

export interface SessionResyncEvent {
  event: 'resync_required';
  session_id: string;
  reason: string;
  requested_seq?: number | null;
  oldest_available_seq?: number | null;
  latest_seq: number;
  at: Timestamp;
}

export type SessionStreamFrame =
  | { kind: 'event'; data: SessionStreamEvent }
  | { kind: 'resync'; data: SessionResyncEvent };

export type BotOfferStatus = components['schemas']['BotOfferStatus'];

/** `ello bot create --offer` 提案数据结构（与 `CreateBotInput` 1:1 对齐）。 */
export interface BotCreateOfferProposal {
  name: string;
  role?: string;
  avatar_ref?: string | null;
  initial_soul?: string;
  default_harness_id?: HarnessId;
  default_model?: string | null;
  default_effort?: ReasoningEffort;
  default_fast?: boolean;
  default_permission_mode?: BotPermissionMode;
  project_ids?: string[];
  connector_ids?: string[];
}

export type ResolveBotOfferRequest =
  components['schemas']['ResolveBotOfferRequest'];
export type ResolveBotOfferResponse =
  components['schemas']['ResolveBotOfferResponse'];

// ---- H. 会话记录 DAG v4 数据载体（供 Transcript 解析与测试复用） ----

export interface Usage {
  input_tokens?: number;
  output_tokens?: number;
  cached_tokens?: number;
  reasoning_tokens?: number;
}

export type InputContent =
  | { type: 'input_text'; text: string }
  | { type: 'input_image'; image_ref?: string; image_url?: string }
  | { type: string; [key: string]: unknown };

export interface UserMessageItem {
  type: 'message';
  role: 'user';
  content: string | InputContent[];
}

export type OutputContent =
  { type: 'output_text'; text: string } | { type: 'refusal'; refusal: string };

export interface AssistantMessageItem {
  type: 'message';
  role: 'assistant';
  id?: string;
  content: OutputContent[];
}

export interface ReasoningItem {
  type: 'reasoning';
  id?: string;
  summary: { type: 'summary_text'; text: string }[];
  encrypted_content?: string | null;
}

export interface FunctionCallItem {
  type: 'function_call';
  call_id: string;
  name: string;
  arguments: string;
}

export interface FunctionCallOutputItem {
  type: 'function_call_output';
  call_id: string;
  output: string | InputContent[];
}

export type ResponseItem =
  | UserMessageItem
  | AssistantMessageItem
  | ReasoningItem
  | FunctionCallItem
  | FunctionCallOutputItem;

export type ToolOutcome = 'success' | 'failed' | 'retry';

export interface EventOrigin {
  id: number | string;
  kind: string;
  source: string;
  external_id: string;
  payload: Record<string, unknown>;
}

export interface ItemMeta {
  at: Timestamp;
  run_id: string;
  input_id?: string;
  event?: EventOrigin;
  response_id?: string;
  model?: string;
  usage?: Usage;
  outcome?: ToolOutcome;
  metadata?: unknown;
}

export type RunEndStatus = 'completed' | 'failed' | 'cancelled' | 'interrupted';

export interface RecordLineBase<K extends string, D> {
  seq: number;
  node_id?: string;
  parent_node_id?: string | null;
  run_id?: string | null;
  created_at?: Timestamp;
  has_file_changes?: boolean;
  has_file_changes_after?: boolean;
  reply_to_node_id?: string | null;
  source_kind?: string | null;
  uri?: string;
  kind: K;
  data: D;
}

export type RecordLine =
  | RecordLineBase<
      'session.created',
      {
        v?: number;
        id: string;
        created_at: Timestamp;
        cwd?: string;
        agent?: string;
        bot_id?: string;
        model?: string | null;
        harness?: string;
      }
    >
  | RecordLineBase<'item', { item: ResponseItem; meta: ItemMeta }>
  | RecordLineBase<'run.started', { run_id: string; at: Timestamp }>
  | RecordLineBase<
      'run.ended',
      {
        run_id: string;
        at: Timestamp;
        status: RunEndStatus;
        usage?: unknown;
        error_code?: string | null;
        error_message?: string | null;
        error?: components['schemas']['ProblemDetail'] | null;
        aborted_usage?: unknown;
      }
    >
  | RecordLineBase<
      'compaction',
      {
        summary: string;
        first_kept?: number;
        first_kept_node_id?: string;
        read_files?: string[];
        modified_files?: string[];
        tokens_before?: number;
        usage?: unknown;
      }
    >
  | RecordLineBase<'prune', { before?: number; before_node_id?: string }>
  | RecordLineBase<
      'session.updated',
      { model?: string | null; model_settings?: unknown; title?: string | null }
    >
  | RecordLineBase<
      'system.notice',
      {
        code?: string;
        text?: string;
        metadata?: Record<string, unknown>;
        notice_kind?: string;
        title?: string;
        body?: string;
        tidy_run_id?: string;
        side_chat_id?: string;
        [key: string]: unknown;
      }
    >;

export type RecordKind = RecordLine['kind'];

export interface RecordsPage {
  records: RecordLine[];
  items: RecordItem[];
  first_seq: number | null;
  last_seq: number | null;
  has_more_before: boolean;
  has_more_after: boolean;
  next_cursor: string | null;
}

export type StreamKind = 'text' | 'reasoning';

export interface StreamItem {
  kind: StreamKind;
  item_index: number;
  text: string;
}

export const CLAUDE_CODE_FORMAT = 'claude-code/stream-json';
export const ANTIGRAVITY_FORMAT = 'antigravity/stream-json';

// ---- Bot Folders（左侧栏轻量单层文件夹分类） ----

export type BotFolderView = components['schemas']['BotFolderItem'];
export type BotFolderListResponse =
  components['schemas']['BotFolderListResponse'];
export type CreateBotFolderInput = Omit<
  components['schemas']['CreateBotFolderInput'],
  'bot_ids'
> & {
  bot_ids?: string[];
};
export type UpdateBotFolderInput =
  components['schemas']['UpdateBotFolderRequest'];
export type ReorderBotFoldersInput =
  components['schemas']['ReorderBotFoldersInput'];
export type MarkBotFolderReadResponse =
  components['schemas']['MarkBotFolderReadResponse'];
