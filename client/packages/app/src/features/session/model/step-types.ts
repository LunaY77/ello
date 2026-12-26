import type { EventInput } from './event-input';
import type { ToolCall } from './tool-view';

import type { SoulEditProposalData } from '@/features/approvals';
import type {
  BotCreateOfferProposal,
  BotOfferStatus,
  ErrorOrigin,
  RunEndStatus,
  Timestamp,
} from '@/lib/api';
import { pickText, type Locale, type LocalizedText } from '@/lib/i18n';

/** 助手消息底部自动采集的交付产物胶囊条目（与后端 `RunArtifactCollector` 契约对齐）。 */
export interface StepDeliverableItem {
  path: string;
  label?: string;
  category: 'html' | 'markdown' | 'image' | 'data' | 'code';
  /** 若已被正文 `::ello-visual` 内嵌渲染，点击胶囊时直接聚焦内嵌视觉卡而非走 `file://`。 */
  embeddedVisual?: boolean;
  /** 产物采集来源（`tool` / `scratch` / `text`）。 */
  source?: 'tool' | 'scratch' | 'text';
}

/** 自动清场回执中的单进程停止裁决条目（与后端 `ProcessStopVerdict` 对齐）。 */
export interface CleanupProcessVerdict {
  label: string;
  terminalId?: string;
  ports?: number[];
  stopped: boolean;
  detail?: string;
}

/** 单轮 `run.ended` 落盘的已修改文件快照条目（与后端 `ChangedFileEntry` 一一对应）。 */
export interface TurnChangedFile {
  path: string;
  changeType: 'added' | 'modified' | 'deleted' | 'renamed';
  added: number;
  deleted: number;
  patch: string | null;
}

/** 交付的一条输入里的图片：`image_ref` 是 `<seq>:<下标>`，从图片接口取。 */
export interface InputImage {
  ref: string | null;
  /** 记录里仍是内联 data URL 时（API 没有换成 ref）直接用。 */
  url: string | null;
}

/**
 * 对话视图里的一步。`turn` 为 true 的步骤开始新的一段（之前留出段间距）：
 * 用户的话、别的事件、进程重启后的续跑都开始新的一段。
 */
export type Step =
  | {
      kind: 'owner';
      key: string;
      turn: true;
      seq: number;
      nodeId?: string;
      parentNodeId?: string | null;
      hasFileChangesAfter?: boolean;
      at: Timestamp;
      eventId: number | null;
      inputId?: string | null;
      input: EventInput;
      images: InputImage[];
    }
  | {
      kind: 'event';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      input: EventInput;
      images: InputImage[];
    }
  | {
      kind: 'resume';
      key: string;
      turn: true;
      seq: number;
      at: Timestamp;
      text: string;
    }
  | {
      kind: 'reasoning';
      key: string;
      turn: false;
      text: string;
      at?: Timestamp;
      runId?: string;
    }
  | {
      kind: 'text';
      key: string;
      turn: false;
      seq: number;
      nodeId?: string;
      at: Timestamp;
      text: string;
      refusal: boolean;
      /** 助手本轮自动采集的交付产物列表（来自 `meta.metadata.deliverables`）。 */
      deliverables?: readonly StepDeliverableItem[];
      runId?: string;
    }
  | {
      kind: 'tools';
      key: string;
      turn: false;
      calls: ToolCall[];
      at?: Timestamp;
      runId?: string;
    }
  | {
      kind: 'run.started';
      key: string;
      turn: false;
      runId: string;
      at: Timestamp;
    }
  | {
      kind: 'run.ended';
      key: string;
      turn: false;
      runId: string;
      at: Timestamp;
      startedAt: Timestamp | null;
      status: RunEndStatus;
      errorCode: string | null;
      errorMessage: string | null;
      errorOrigin?: ErrorOrigin | null;
      errorRetryable?: boolean | null;
      errorRetryAfterSeconds?: number | null;
      errorHint?: string | null;
      errorRequestId?: string | null;
      errorTraceId?: string | null;
      errorDetails?: Record<string, string> | null;
      /** 这次运行里 Agent 说的全部文字，供“复制回答”。 */
      text: string;
      /** 本轮实际成功修改的文件快照列表（由四引擎在 Run 终态落盘）。 */
      changedFiles: readonly TurnChangedFile[];
    }
  | {
      kind: 'compaction';
      key: string;
      turn: false;
      tokensBefore: number;
      summary: string;
    }
  | { kind: 'prune'; key: string; turn: false }
  | { kind: 'title'; key: string; turn: false; title: string }
  | HandoffNoticeStep
  | SideChatMergedStep
  | BotCreateOfferStep
  | SoulEditProposalStep
  | CleanupReceiptStep
  | SessionActivityStep
  | WorkItemNoticeStep
  | DelegationStep
  | {
      /** 追加指令：同一个子会话再追加一件事。卡片在第一次分派那里，这里只留一行指向它。 */
      kind: 'delegation.more';
      key: string;
      turn: false;
      agent: string;
      task: string;
      childSessionId: string | null;
      /** 合并进的那张卡片的 key；卡片不在已加载的记录里时为 null。 */
      cardKey: string | null;
      /** 服务拒绝了这次追加指令（子会话不对、目录不在边界内……）时的原因。 */
      error: string | null;
      /** 这次追加指令被权限校验拦下、等待你审批时的审批；没被拦下时为 null。 */
      approval: HeldApproval | null;
      /** 调用的原始参数（审批卡片显示用）。 */
      args: string;
    }
  | {
      /** Ello 用 `delegate` 的 `cancel` 停止了一个子会话。 */
      kind: 'delegation.cancel';
      key: string;
      turn: false;
      childSessionId: string | null;
      /** 服务给出的停止前状态；历史记录缺少该字段或结果还没写入时为 null。 */
      was: CancelWas | null;
      /** 服务说真的停下了；结果还没写入时为 null。 */
      cancelled: boolean | null;
      /**
       * 要停止的任务还在排队：新记录由 `was === 'queued'` 直接确定；历史记录无 `was` 字段时，
       * 由 `cancelled: false` 搭配父会话的已取消回执推断。
       */
      withdrawn: boolean;
      /** 这次停止之后，父会话收到了这个子会话已取消的回执（仅在结果缺少 `was` 时作兜底）。 */
      receiptCancelled: boolean;
      /** 服务没有执行这次停止（参数不对、审批允许后执行失败……）时的原因；任务可能还在跑。 */
      error: string | null;
      /** 这次停止被权限校验拦下、等待你审批时的审批；没被拦下时为 null。 */
      approval: HeldApproval | null;
      /** 调用的原始参数（审批卡片显示用）。 */
      args: string;
    };

/** 持久化在 `.v4.jsonl` 里的双向会话交接回执（刷新不丢失）。 */
export interface HandoffNoticeStep {
  kind: 'handoff.notice';
  key: string;
  turn: false;
  direction: 'sent' | 'received';
  peerSessionId: string | null;
  peerSessionTitle: string | null;
  peerBotId: string | null;
  peerBotName: string | null;
  strategy: string | null;
  note: string | null;
  summary: string;
}

/** 持久化在 `.v4.jsonl` 里的 `btw` 旁路结论回并主会话回执（`system.notice` `code="side_chat.merged"`，刷新不丢失）。 */
export interface SideChatMergedStep {
  kind: 'side_chat.merged';
  key: string;
  turn: false;
  sideChatId: string;
  title: string;
  mode: 'summary' | 'verbatim_tail';
  summary: string;
  turnCount: number;
}

/** 持久化在 `.v4.jsonl` 中的对话内 Bot 创建提议卡片步骤（关联 `inbox_items` 聚合最新状态）。 */
export interface BotCreateOfferStep {
  kind: 'bot.create_offer';
  key: string;
  turn: false;
  offerId: string;
  inboxItemId?: string | null;
  proposerBotId: string;
  proposerBotName: string;
  proposal: BotCreateOfferProposal;
  status: BotOfferStatus;
  createdBotId: string | null;
  createdBotName: string | null;
  createdBotAvatarRef: string | null;
  offeredAt: string;
}

/** 持久化在 `.v4.jsonl` 中的 `SOUL.md` 人设变更提议 Diff 审批步骤（按 `inboxItemId` 聚合最新态）。 */
export interface SoulEditProposalStep {
  kind: 'bot.soul_proposal';
  key: string;
  turn: false;
  proposal: SoulEditProposalData;
}

/** 持久化在 `.v4.jsonl` 中的工作台 PGID 租约自动清场回执步骤（`workbench.lease_reclaimed`）。 */
export interface CleanupReceiptStep {
  kind: 'cleanup.receipt';
  key: string;
  turn: false;
  reason: string;
  summary: string;
  processes: CleanupProcessVerdict[];
}

/** 统一会话结构化活动流的业务域枚举（对接后端 `system.notice` `code="session.activity"`）。 */
export type SessionActivityDomain =
  'work_item' | 'mail' | 'swarm' | 'watch' | 'bot_offer' | 'handoff';

/** 统一会话结构化活动流的动词枚举。 */
export type SessionActivityVerb =
  | 'item_updated'
  | 'asked'
  | 'commented'
  | 'handed'
  | 'spawned'
  | 'watch_armed'
  | 'watch_over'
  | 'watch_cancelled';

/** 持久化在 `.v4.jsonl` 中的统一会话活动事件（单条直显无框单行，连续 >= 2 条折叠为 `N updates`）。 */
export interface SessionActivityStep {
  kind: 'session.activity';
  key: string;
  turn: false;
  activityId: string;
  domain: SessionActivityDomain;
  verb: SessionActivityVerb;
  entityId: string;
  state: string | null;
  subjectLabel: string;
  summary: string;
  targetKind: 'work_item' | 'session' | 'url' | null;
  targetId: string | null;
  callId: string | null;
  detailBody: string | null;
  at: string | null;
}

/**
 * 持久化在 `.v4.jsonl` 中的工作项答复 / 工作项留言会话唤醒单行回执
 *（`source_kind === 'work_item_ask_answered' | 'work_item_comment'` 或匹配历史报文头），
 * 以无框弱化单行替代裸协议用户气泡。
 */
export interface WorkItemNoticeStep {
  kind: 'work_item.notice';
  key: string;
  turn: true;
  seq: number;
  at: Timestamp;
  runId?: string;
  variant: 'ask_answered' | 'comment';
  workItemId: string | null;
  workItemTitle: string | null;
  commentId: string | null;
  question: string | null;
  answerSummary: string | null;
  commentBody: string | null;
  attachments: readonly string[];
}

/** `delegate(action="cancel")` 结果里的 `was` 字段。 */
export type CancelWas = 'running' | 'queued' | 'already_ended';

/** 解析 `delegate(action="cancel")` 的 `was` 字段；不认识或缺失时返回 null。 */
export function parseCancelWas(value: unknown): CancelWas | null {
  return value === 'running' || value === 'queued' || value === 'already_ended'
    ? value
    : null;
}

/** 一次交给子会话的任务（`delegate` 的 `start`），续接的任务合并在 `rounds` 里。 */
export interface DelegationStep {
  kind: 'delegation';
  key: string;
  turn: false;
  agent: string;
  /** 第一次和之后续接的任务，按时间。 */
  rounds: DelegationRound[];
  /** 工具结果里的 `child_session_id`；结果还没写入、或分派失败时为 null。 */
  childSessionId: string | null;
  /** 工具调用失败（Agent 不存在、目录不在边界内……）时的原因。 */
  error: string | null;
  /** 派发方向：incoming（别的 Bot 派发给我）或 outgoing（我派发给别的 Bot，默认）。 */
  direction?: 'incoming' | 'outgoing';
  /** Outgoing 语义动词映射：question → Asked；handoff/task → Handed to。 */
  purpose?: 'handoff' | 'task' | 'question';
  /** Incoming 发起方原对话 ID（点击发起者名直跳）。 */
  originSessionId?: string | null;
  /** Incoming 发起方 Bot ID（用于统一头像回退哈希与精准 Bot 跳转）。 */
  originBotId?: string | null;
  /** 发送时间（ISO 字符串或已格式化的时间文本）。 */
  at?: string | null;
  /** 展开后的完整详情正文（缺省回退至 rounds[0].task）。 */
  detailBody?: string | null;
  /** 展开卡顶部独立短标题（为 null 时省略粗体标题行，避免与下方正文重复）。 */
  drawerTitle?: string | null;
  /** 水合字段：发起派发的 Coordinator handle（如 `lead`）。 */
  originBotHandle?: string | null;
  /** 水合字段：承接执行的 Executor handle（如 `backend-dev`）。 */
  assignedBotHandle?: string | null;
  /** 子执行器再派发的子任务数量（扁平二层铁律：仅以纯文本轻示，严禁套娃卡片）。 */
  subDelegationCount?: number;
  /** 可选覆盖展示状态（用于 Storybook/测试矩阵）。 */
  statusOverride?:
    | 'queued'
    | 'running'
    | 'waiting_for_user'
    | 'completed'
    | 'failed'
    | 'cancelled';
}

export interface DelegationRound {
  callId: string;
  task: string;
  /** 交出时在它前面排队的会话数（`queued_behind`）；结果还没写入时为 null。 */
  queuedBehind: number | null;
  /** 父会话收到的这一轮的回执（`delegation.done`）。 */
  done: { status: string; text: string } | null;
  /**
   * 服务拒绝了这一轮（工具结果是错误，或审批允许后执行时被拒绝）时的原因；这一轮分派失败，
   * 不会有回执。
   */
  error: string | null;
  /** 这一轮被权限校验拦下、等待你审批时的审批；没被拦下时为 null。 */
  approval: HeldApproval | null;
  /** 调用的原始参数（审批卡片显示用）。 */
  args: string;
}

/**
 * 被权限校验拦下的一次 `delegate`（契约 §2.7、§8.5）：工具结果只是“等待你审批（#id）”，
 * 审批终结时父会话收到 `approval.answered`（§3.3）。`state` 来自已加载的记录：
 * - `waiting`：还没有终结（待批复、已同意、执行中），实时状态看审批请求；
 * - `executed`：允许并分派出去了，卡片拿到子会话 ID，之后和没被拦下的一样；
 * - `failed`：允许后执行失败，原因记在那一轮的 `error`；
 * - `denied`：你没有批准，分派失败；
 * - `uncertain`：执行时服务重启，不知道是否已分派。
 * 历史记录中执行失败仍标为 `executed` 时，正文解析不了 JSON 同样落到 `error`。
 */
export interface HeldApproval {
  id: string;
  state: 'waiting' | 'executed' | 'failed' | 'denied' | 'uncertain';
}

export interface StepsResult {
  steps: Step[];
  /** 已加载的记录里开始了、还没有结束的运行。 */
  openRun: string | null;
}

export function parseObject(text: string): Record<string, unknown> | null {
  try {
    const value: unknown = JSON.parse(text || '{}');
    return value && typeof value === 'object' && !Array.isArray(value)
      ? (value as Record<string, unknown>)
      : null;
  } catch {
    return null;
  }
}

export const EXECUTION_FAILED_FALLBACK: LocalizedText = {
  zh: '执行失败',
  en: 'Execution failed',
};

export const DELEGATION_FAILED_FALLBACK: LocalizedText = {
  zh: '分派失败',
  en: 'Delegation failed',
};

/** 审批允许后执行器的失败（`执行失败（common.validation_error）：<原因>`、`Error (common.validation_error): <原因>` 或 `执行失败：<原因>`），去掉前缀。 */
export function executionFailure(
  raw: string,
  locale: Locale = 'zh-CN',
): string {
  const line = raw.trim().split('\n', 1)[0]?.trim() ?? '';
  return (
    line
      .replace(/^执行失败(（[^）]*）)?：\s*/, '')
      .replace(/^Error \([a-z]+\.[a-z0-9_]+\):\s*/, '') ||
    line ||
    pickText(locale, EXECUTION_FAILED_FALLBACK)
  );
}
