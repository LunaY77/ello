import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  measureElement as defaultMeasureElement,
  useVirtualizer,
} from '@tanstack/react-virtual';
import { ArrowDown, ArrowUpRight, GitFork } from 'lucide-react';
import {
  memo,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { Streamdown } from 'streamdown';

import {
  indexPersistedRecordsForDrafts,
  placeDrafts,
  visibleDraftsWithIndex,
} from '../../model/drafts';
import {
  collectRenderedApprovalIds,
  placeSessionApprovals,
  selectUnrenderedSessionApprovals,
} from '../../model/live-approvals';
import { placeOutbox, type OutboxRow } from '../../model/outbox-placement';
import {
  buildDraftTimelineSegments,
  buildTurnTimelineSegments,
  isTurnLiveForRun,
  type TurnRenderSegment,
} from '../../model/process-timeline';
import { buildSteps, type Step, type StepsResult } from '../../model/steps';
import {
  observeVirtualRect,
  useStickyScroll,
} from '../../model/use-sticky-scroll';
import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { ChangedFilesCard, type ChangedFileItem } from './ChangedFilesCard';
import { DelegationStreamGroup, SessionActivityRunGroup } from './Delegation';
import { extractDeliverables } from './deliverables';
import { DraftView } from './DraftView';
import { Markdown } from './Markdown';
import { OutboxItem } from './OutboxItem';
import { PendingMessage } from './PendingMessage';
import { ProcessTimeline } from './ProcessTimeline';
import { RunErrorCard } from './RunErrorCard';
import { type TranscriptSelectionPayload } from './selection-toolbar-position';
import { SelectionActionToolbar } from './SelectionActionToolbar';
import {
  getSideChatState,
  type MergedSideChatReceipt,
  type SideChatTurn,
} from './side-chat-store';
import { ActivityLine, StepView } from './StepView';
import type { ProcessNoiseLevel, ReplyQuote } from './transcript-state';
import { TranscriptErrorBoundary } from './TranscriptErrorBoundary';
import { TurnRail, type TurnRailItem } from './TurnRail';

import { usePaneActive } from '@/components/layouts';
import { Breathing } from '@/components/status';
import {
  ApprovalCallCard,
  InSessionDecisionCard,
  approvalArgumentsOf,
  approvalIdOf,
  approvalToolOf,
  extractChoiceQuestionTitle,
  extractLinkedWorkItemId,
  openWorkItemDetailInSidebar,
  resolveChoiceSemanticState,
  useWatchApprovals,
  type DecisionSupersededItem,
} from '@/features/approvals';
import { queryKeys, useBootstrapWorktrees } from '@/features/connection';
import {
  extractBrowserHandoffAttribution,
  extractHandoffDomain,
  formatDownloadBytes,
  isDownloadHandoffEvent,
  resolveHandoffReasonLabel,
  SideQuestionFoldRow,
  type SideQuestionFoldRowData,
} from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import type {
  InboxItem,
  Session,
  SessionBranchGroup,
  WorkItemView,
  Worktree,
} from '@/lib/api';
import type { AttributedBrowserHandoffEvent } from '@/lib/desktop';
import { draftKey, getComposerDraftsActions } from '@/store/composer-drafts';
import { type Outgoing, useDeliveredClientMap } from '@/store/connection';
import {
  EMPTY_STREAM_RUN_ERRORS,
  useStreamBuffers,
  type StreamBuffer as Draft,
  type StreamRunError,
} from '@/store/stream-buffer';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

/** 带父会话分叉锚点信息的旁问折叠行（用于在对话时间线中严格原位锚定）。 */
export interface AnchoredSideQuestionFoldRowData extends SideQuestionFoldRowData {
  /** 旁问分叉自父会话的节点 ID。 */
  forkedAtNodeId?: string;
  /** 旁问分叉点在父会话中的单调序号。 */
  anchorSeq?: number;
  /** 源自父会话分叉消息的单行摘录。 */
  originSnippet?: string;
}

const NO_RUN_ERRORS: readonly StreamRunError[] = EMPTY_STREAM_RUN_ERRORS;
const NO_OUTBOX: readonly OutboxRow[] = [];
const NO_MERGED: readonly MergedSideChatReceipt[] = [];
const NO_SIDE_QUESTIONS: readonly AnchoredSideQuestionFoldRowData[] = [];
const NO_PROMOTED: readonly SideChatTurn[] = [];
const EMPTY_CHANGED_FILES: readonly ChangedFileItem[] = [];
const EMPTY_STRING_SET: ReadonlySet<string> = new Set();
const EMPTY_STRING_MAP: ReadonlyMap<string, string> = new Map();
const INITIAL_RECT = { width: 800, height: 600 };

function setsEqual(a: ReadonlySet<string>, b: ReadonlySet<string>): boolean {
  if (a === b) return true;
  if (a.size !== b.size) return false;
  for (const item of a) {
    if (!b.has(item)) return false;
  }
  return true;
}

function mapsEqual(
  a: ReadonlyMap<string, string>,
  b: ReadonlyMap<string, string>,
): boolean {
  if (a === b) return true;
  if (a.size !== b.size) return false;
  for (const [key, val] of a) {
    if (b.get(key) !== val) return false;
  }
  return true;
}

export interface TranscriptJumpHandle {
  jumpToStep: (stepKey: string) => void;
  jumpToApproval: (approvalId: string) => void;
}

export interface PendingDecisionVisibility {
  sessionId: string;
  pendingCount: number;
  scrolledAway: boolean;
  latestApprovalId: string | null;
}

interface Props {
  sessionId: string;
  transcript: TranscriptData;
  /** 可选：由父级预先计算好的步骤结果，避免重复计算。 */
  stepsResult?: StepsResult;
  /** 发往这个会话、记录里还没出现的消息，按发出顺序。 */
  outgoing: readonly Outgoing[];
  /** 会话对象上的 `running_run_id`：服务说它在跑。 */
  runningRunId: string | null;
  /** 流式输出的实时响应，接在记录后面显示；只用于显示。 */
  drafts?: readonly Draft[];
  /** 通过 SSE 收到的 Run 失败记录（用于后端未落盘 `run.ended` 时显式渲染错误卡）。 */
  runErrors?: readonly StreamRunError[];
  /** 这个会话产生的待发送队列行（主动消息、投递状态），按时间穿插进对话。 */
  outbox?: readonly OutboxRow[];
  /** 过程降噪三档（`show_all` / `hide_successful` / `zen`）；审批与报错永不隐藏。 */
  noiseLevel?: ProcessNoiseLevel;
  /** 对话顶部内联插槽（例如 Bot Home Chat 的 `Tidied memory` 回执或 Handoff 溯源提示）。 */
  topNotice?: ReactNode;
  /** 回并至主线程尾部的 `btw` 旁路结论回执（保护前缀 KV Cache）。 */
  mergedSideChats?: readonly MergedSideChatReceipt[];
  /** 当前会话尚未以持久化合并记录展示的 `/btw` 旁问折叠行（进行中/就绪/已带回结论/已转会话）。 */
  sideQuestions?: readonly AnchoredSideQuestionFoldRowData[];
  /** 点击已回并旁路回执里的“查看旁路记录”回调。 */
  onInspectSideChat?: (sideChatId: string) => void;
  /** 由 `btw` 无损转正带入的旁路轮次。 */
  promotedTurns?: readonly SideChatTurn[];
  /** 已发送用户消息的引用回复映射（用于回跳原回复）。 */
  sentReplies?: Record<string, ReplyQuote>;
  /** 请求打开安全双模式 Rewind 弹窗。 */
  onRequestRewind?: (step: Extract<Step, { kind: 'owner' }>) => void;
  /** 请求编辑并分叉（`Edit & Fork`）。 */
  onEditAndFork?: (step: Extract<Step, { kind: 'owner' }>) => void;
  /** 当失败 Run 显式声明 `retryable: true` 时触发的重试回调。 */
  onRetryRun?: () => void;
  /** 当前引擎是否支持原生任意节点回退。 */
  nativeRewindSupported?: boolean;
  /** 按 `forked_at_node_id` 索引的同源分支组映射（用于 `< 1 / 2 >` 胶囊）。 */
  branchGroupsByNodeId?: ReadonlyMap<string, SessionBranchGroup>;
  /** 切换到同源兄弟分支的回调。 */
  onSelectBranch?: (sessionId: string) => void;
  /** 点击 AI 回复上的 Reply 按钮。 */
  onReply?: (quote: ReplyQuote) => void;
  /** 暴露回跳句柄，供 ReplyQuoteBar 一键平滑定位并高亮目标消息。 */
  jumpHandleRef?: React.RefObject<TranscriptJumpHandle | null>;
  /** 可选：当前会话绑定的 Worktree ID，用于在会话底部展示 `ChangedFilesCard`。 */
  worktreeId?: string | null;
  /** 可选自定义空态内容（例如新建项目对话的负责 Bot 切换器）。 */
  emptyState?: ReactNode;
  /** 当前会话关联工作项索引（用于决策卡顶栏展示工作项标题微签，零额外查询）。 */
  workItemsById?: ReadonlyMap<string, WorkItemView>;
  /** 待决 `InSessionDecisionCard` 滚出视口状态变更回调（驱动 Composer 上方 `ScrolledAwayDecisionPill`）。 */
  onPendingDecisionVisibilityChange?: (
    state: PendingDecisionVisibility,
  ) => void;
}

interface Turn {
  key: string;
  steps: Step[];
}

type OpenBrowserCommentsTarget = {
  clientId?: string;
  inputId?: string;
  stepKey?: string;
};

function matchesOwnerCommentsTarget(
  target: OpenBrowserCommentsTarget | null,
  step: Extract<Step, { kind: 'owner' }>,
  deliveredClientByInputId: Record<string, string>,
): boolean {
  if (!target) return false;
  if (target.stepKey === step.key) return true;
  if (!step.inputId) return false;
  if (target.inputId === step.inputId) return true;
  return (
    target.clientId !== undefined &&
    deliveredClientByInputId[step.inputId] === target.clientId
  );
}

type VirtualEntry =
  | { kind: 'leading-outbox'; key: string; row: OutboxRow }
  | {
      kind: 'turn';
      key: string;
      turn: Turn;
      hasPrevTurn: boolean;
      liveDraft: Draft | null;
    }
  | { kind: 'tail-outbox'; key: string; row: OutboxRow }
  | { kind: 'merged-side-chat'; key: string; receipt: MergedSideChatReceipt }
  | {
      kind: 'side-question-fold';
      key: string;
      row: AnchoredSideQuestionFoldRowData;
    }
  | { kind: 'promoted-turns'; key: string; turns: readonly SideChatTurn[] }
  | { kind: 'draft'; key: string; draft: Draft }
  | { kind: 'live-approval'; key: string; approval: InboxItem }
  | {
      kind: 'superseded-choices';
      key: string;
      items: readonly DecisionSupersededItem[];
    }
  | {
      kind: 'browser-handoff';
      key: string;
      handoff: AttributedBrowserHandoffEvent;
    }
  | { kind: 'run-error'; key: string; error: StreamRunError }
  | { kind: 'outgoing'; key: string; item: Outgoing };

const SYNTHETIC_SEQ_NODE_RE = /^nd_seq_(\d+)$/;

interface SideAnchorLocator {
  forkedAtNodeId?: string;
  anchorSeq?: number;
}

interface SideAnchorPlacement<T> {
  afterTurn: Map<string, T[]>;
  tail: T[];
}

/**
 * 将旁问折叠条或未落盘合并回执按原发起锚点严格原地插入对应 `Turn` 之后：
 * 1. 优先用 `forkedAtNodeId` 直接命中轮次内的 `owner` / `text` 节点 ID；
 * 2. 其次通过 `transcript.records` 将任意 `node_id`（含 `run.ended` / 工具节点）映射为真实 `seq`，
 *    或使用服务端返回的 `anchorSeq` / 合成 `nd_seq_<n>` 落入对应轮次的 `[minSeq, nextMinSeq)` 区间；
 * 3. 仅当历史数据既无 `forkedAtNodeId` 也无 `anchorSeq` 时才兜底置尾。
 */
function placeAnchoredSideItems<T>(
  turns: readonly Turn[],
  recordSeqByNodeId: ReadonlyMap<string, number>,
  items: readonly T[],
  locate: (item: T) => SideAnchorLocator,
): SideAnchorPlacement<T> {
  const afterTurn = new Map<string, T[]>();
  const tail: T[] = [];
  if (items.length === 0) {
    return { afterTurn, tail };
  }
  if (turns.length === 0) {
    return { afterTurn, tail: [...items] };
  }

  const turnMeta = turns.map((turn) => {
    const nodeIds = new Set<string>();
    let minSeq: number | null = null;
    for (const step of turn.steps) {
      if ('nodeId' in step && typeof step.nodeId === 'string' && step.nodeId) {
        nodeIds.add(step.nodeId);
      }
      if (
        'seq' in step &&
        typeof step.seq === 'number' &&
        Number.isFinite(step.seq)
      ) {
        if (minSeq === null || step.seq < minSeq) {
          minSeq = step.seq;
        }
      }
    }
    return { key: turn.key, nodeIds, minSeq };
  });

  const appendToTurn = (turnKey: string, item: T) => {
    const bucket = afterTurn.get(turnKey);
    if (bucket) bucket.push(item);
    else afterTurn.set(turnKey, [item]);
  };

  for (const item of items) {
    const { forkedAtNodeId, anchorSeq } = locate(item);
    const trimmedNodeId = forkedAtNodeId?.trim() || '';

    // 1. 精确匹配轮次内步骤的 nodeId
    if (trimmedNodeId) {
      let matchedTurnKey: string | null = null;
      for (const meta of turnMeta) {
        if (meta.nodeIds.has(trimmedNodeId)) {
          matchedTurnKey = meta.key;
          break;
        }
      }
      if (matchedTurnKey !== null) {
        appendToTurn(matchedTurnKey, item);
        continue;
      }
    }

    // 2. 按记录 seq 或 anchorSeq 落入对应轮次序号区间
    let resolvedSeq: number | undefined;
    if (trimmedNodeId) {
      const fromRecord = recordSeqByNodeId.get(trimmedNodeId);
      if (fromRecord !== undefined) {
        resolvedSeq = fromRecord;
      }
    }
    if (
      resolvedSeq === undefined &&
      typeof anchorSeq === 'number' &&
      Number.isFinite(anchorSeq) &&
      anchorSeq > 0
    ) {
      resolvedSeq = anchorSeq;
    }
    if (resolvedSeq === undefined && trimmedNodeId) {
      const syntheticMatch = SYNTHETIC_SEQ_NODE_RE.exec(trimmedNodeId);
      if (syntheticMatch?.[1]) {
        const parsed = Number.parseInt(syntheticMatch[1], 10);
        if (Number.isFinite(parsed) && parsed > 0) {
          resolvedSeq = parsed;
        }
      }
    }

    if (resolvedSeq !== undefined) {
      let anchorTurnKey: string | null = null;
      for (const meta of turnMeta) {
        if (meta.minSeq !== null && meta.minSeq <= resolvedSeq) {
          anchorTurnKey = meta.key;
        }
      }
      if (anchorTurnKey === null) {
        anchorTurnKey = turnMeta[0]?.key ?? null;
      }
      if (anchorTurnKey !== null) {
        appendToTurn(anchorTurnKey, item);
        continue;
      }
    }

    // 3. 既无 nodeId 也无 anchorSeq 的历史数据兜底置尾
    tail.push(item);
  }

  return { afterTurn, tail };
}

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

/** 剥离 Markdown 围栏代码块、图表语法与行内格式符号，生成单行纯文本摘要。 */
function stripMarkdownForRail(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/::ello-visual\{[^}]*\}/g, ' ')
    .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^#{1,6}\s+/gm, '')
    .replace(/^>\s?/gm, '')
    .replace(/^\s*(?:[-*+]|\d+\.)\s+/gm, '')
    .replace(/[`*_~]+/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

/**
 * 收集单轮对话实际修改的文件快照：
 * - 优先消费该轮 `run.ended` 落盘的 `changedFiles`（按路径保序合并多次编辑）；
 * - 仅当历史旧日志缺乏 `changedFiles` 时，回退聚合该轮自身已成功的写/改文件工具调用，
 *   绝不查询全局工作区 `git/diff?scope=uncommitted`，根除跨会话脏文件串台。
 */
function collectTurnChangedFiles(turn: Turn): ChangedFileItem[] {
  const merged = new Map<string, ChangedFileItem>();
  for (const step of turn.steps) {
    if (step.kind !== 'run.ended') continue;
    for (const file of step.changedFiles) {
      const prev = merged.get(file.path);
      if (!prev) {
        merged.set(file.path, {
          path: file.path,
          changeType: file.changeType,
          added: file.added,
          deleted: file.deleted,
          patch: file.patch,
        });
      } else {
        const nextType =
          file.changeType === 'deleted'
            ? 'deleted'
            : prev.changeType === 'added' && file.changeType === 'modified'
              ? 'added'
              : file.changeType;
        merged.set(file.path, {
          path: file.path,
          changeType: nextType,
          added: (prev.added ?? 0) + file.added,
          deleted: (prev.deleted ?? 0) + file.deleted,
          patch:
            prev.patch && file.patch
              ? `${prev.patch}\n${file.patch}`
              : (file.patch ?? prev.patch ?? null),
        });
      }
    }
  }
  if (merged.size > 0) {
    return Array.from(merged.values());
  }

  // 兼容旧会话记录：仅在本轮已有 run.ended 且缺少新字段时，从本轮成功写/改工具兜底提取
  const hasEnded = turn.steps.some((step) => step.kind === 'run.ended');
  if (!hasEnded) return [];
  const turnToolCalls = turn.steps.flatMap((step) =>
    step.kind === 'tools' ? step.calls : [],
  );
  if (turnToolCalls.length === 0) return [];
  return extractDeliverables({ toolCalls: turnToolCalls }).map((item) => ({
    path: item.path,
  }));
}

/** 计算单个 Turn 的耗时（毫秒）：取首条 `run.started` 至末条 `run.ended`。 */
function turnDurationMs(turn: Turn): number | null {
  let started: number | null = null;
  let ended: number | null = null;
  for (const step of turn.steps) {
    if (step.kind === 'run.started' && started === null) {
      const parsed = Date.parse(step.at);
      if (Number.isFinite(parsed)) started = parsed;
    }
    if (step.kind === 'run.ended') {
      const parsedEnd = Date.parse(step.at);
      const parsedStart: number | null = step.startedAt
        ? Date.parse(step.startedAt)
        : started;
      if (
        parsedStart !== null &&
        Number.isFinite(parsedStart) &&
        Number.isFinite(parsedEnd)
      ) {
        started = parsedStart;
        ended = parsedEnd;
      }
    }
  }
  if (started !== null && ended !== null && ended >= started) {
    return ended - started;
  }
  return null;
}

/** 会话的对话视图：虚拟列表、无框 3 级过程展开、3 档降噪、轮次速跳轨与引用回跳。 */
export function Transcript({
  sessionId,
  transcript,
  stepsResult,
  outgoing,
  runningRunId,
  drafts: draftsProp,
  runErrors = NO_RUN_ERRORS,
  outbox = NO_OUTBOX,
  noiseLevel = 'show_all',
  topNotice,
  mergedSideChats = NO_MERGED,
  sideQuestions = NO_SIDE_QUESTIONS,
  onInspectSideChat,
  promotedTurns = NO_PROMOTED,
  sentReplies,
  onRequestRewind,
  onEditAndFork,
  onRetryRun,
  nativeRewindSupported = true,
  branchGroupsByNodeId,
  onSelectBranch,
  onReply,
  jumpHandleRef,
  worktreeId,
  emptyState,
  workItemsById,
  onPendingDecisionVisibilityChange,
}: Props) {
  // @tanstack/react-virtual 的 useVirtualizer() 返回带内部可变状态的稳定实例方法，
  // 不可由 React Compiler 自动缓存整个 Transcript 函数（子组件 TurnRow/MarkdownMessage 仍正常编译优化）。
  'use no memo';

  const { t, pick, locale } = useI18n();
  const lang = locale.startsWith('en') ? 'en' : 'zh';
  const queryClient = useQueryClient();
  // 未由调用方显式传入 drafts 时，仅在 Transcript 内部订阅流式缓冲，避免每个 Token 驱动外层 SessionPane 整树重渲染。
  const subscribedDrafts = useStreamBuffers(
    draftsProp === undefined ? sessionId : '',
  );
  const drafts = draftsProp ?? subscribedDrafts;
  const computedSteps = useMemo(
    () => stepsResult ?? buildSteps(transcript.records),
    [stepsResult, transcript.records],
  );
  const { steps, openRun } = computedSteps;
  // 只有当服务端确认当前仍在运行同一 runId 时，才将 RunStart 显示为“运行中”，避免失败后永久卡死。
  const effectiveOpenRun =
    runningRunId !== null && openRun === runningRunId ? openRun : null;
  const unpersistedRunErrors = useMemo(() => {
    if (!runErrors.length) return NO_RUN_ERRORS;
    const persistedFailedRunIds = new Set<string>();
    for (const step of steps) {
      if (step.kind === 'run.ended' && step.status === 'failed') {
        persistedFailedRunIds.add(step.runId);
      }
    }
    return runErrors.filter((err) => !persistedFailedRunIds.has(err.runId));
  }, [runErrors, steps]);
  const approvals = useWatchApprovals();
  // `useWatchApprovals()` 每次渲染都会构造新的数组引用；按内容等值复用集合/映射引用，
  // 防止流式吐字期间击穿 `MemoTurnView` 的浅比较缓存。
  const prevPendingApprovalIdsRef =
    useRef<ReadonlySet<string>>(EMPTY_STRING_SET);
  const pendingApprovalIds = useMemo(() => {
    if (approvals.pending.items.length === 0) {
      prevPendingApprovalIdsRef.current = EMPTY_STRING_SET;
      return EMPTY_STRING_SET;
    }
    const next = new Set(approvals.pending.items.map((item) => item.id));
    if (setsEqual(prevPendingApprovalIdsRef.current, next)) {
      return prevPendingApprovalIdsRef.current;
    }
    prevPendingApprovalIdsRef.current = next;
    return next;
  }, [approvals.pending.items]);

  const prevPendingChoiceApprovalIdsRef =
    useRef<ReadonlySet<string>>(EMPTY_STRING_SET);
  const pendingChoiceApprovalIds = useMemo(() => {
    const next = new Set<string>();
    for (const item of approvals.pending.items) {
      if (
        item.session_id === sessionId &&
        item.kind === 'choice' &&
        resolveChoiceSemanticState(item) === 'pending'
      ) {
        next.add(item.id);
      }
    }
    if (next.size === 0) {
      prevPendingChoiceApprovalIdsRef.current = EMPTY_STRING_SET;
      return EMPTY_STRING_SET;
    }
    if (setsEqual(prevPendingChoiceApprovalIdsRef.current, next)) {
      return prevPendingChoiceApprovalIdsRef.current;
    }
    prevPendingChoiceApprovalIdsRef.current = next;
    return next;
  }, [approvals.pending.items, sessionId]);

  const prevWorkItemTitlesRef =
    useRef<ReadonlyMap<string, string>>(EMPTY_STRING_MAP);
  const workItemTitleByApprovalId = useMemo(() => {
    if (!workItemsById || workItemsById.size === 0) {
      prevWorkItemTitlesRef.current = EMPTY_STRING_MAP;
      return EMPTY_STRING_MAP;
    }
    const next = new Map<string, string>();
    for (const wi of workItemsById.values()) {
      for (const inboxId of wi.pending_inbox_ids) {
        if (!next.has(inboxId)) next.set(inboxId, wi.title);
      }
    }
    const inspectItem = (item: InboxItem) => {
      if (item.session_id !== sessionId || item.kind !== 'choice') return;
      if (next.has(item.id)) return;
      const linkedId = extractLinkedWorkItemId(item.payload);
      if (linkedId) {
        const wi = workItemsById.get(linkedId);
        if (wi?.title) next.set(item.id, wi.title);
      }
    };
    for (const item of approvals.pending.items) inspectItem(item);
    for (const item of approvals.history.items) inspectItem(item);
    if (next.size === 0) {
      prevWorkItemTitlesRef.current = EMPTY_STRING_MAP;
      return EMPTY_STRING_MAP;
    }
    if (mapsEqual(prevWorkItemTitlesRef.current, next)) {
      return prevWorkItemTitlesRef.current;
    }
    prevWorkItemTitlesRef.current = next;
    return next;
  }, [
    approvals.history.items,
    approvals.pending.items,
    sessionId,
    workItemsById,
  ]);
  const renderedApprovalIds = useMemo(
    () => collectRenderedApprovalIds(steps),
    [steps],
  );
  const liveApprovals = useMemo(
    () =>
      selectUnrenderedSessionApprovals(
        approvals.pending.items,
        sessionId,
        renderedApprovalIds,
        approvals.history.items,
      ),
    [
      approvals.history.items,
      approvals.pending.items,
      renderedApprovalIds,
      sessionId,
    ],
  );
  const pendingLiveApprovalCount = useMemo(
    () => liveApprovals.filter((item) => item.state === 'pending').length,
    [liveApprovals],
  );
  const sseBrowserHandoffsQuery = useQuery<
    readonly AttributedBrowserHandoffEvent[]
  >({
    queryKey: ['session', sessionId, 'browser-handoffs'],
    queryFn: () =>
      queryClient.getQueryData<readonly AttributedBrowserHandoffEvent[]>([
        'session',
        sessionId,
        'browser-handoffs',
      ]) ?? [],
    initialData: () =>
      queryClient.getQueryData<readonly AttributedBrowserHandoffEvent[]>([
        'session',
        sessionId,
        'browser-handoffs',
      ]) ?? [],
    staleTime: Number.POSITIVE_INFINITY,
  });
  const liveBrowserHandoffs = useMemo<AttributedBrowserHandoffEvent[]>(() => {
    const out: AttributedBrowserHandoffEvent[] = [];
    const seen = new Set<string>();
    const pendingHandoffInboxIds = new Set<string>();
    const resolvedHandoffInboxIds = new Set<string>();
    for (const item of approvals.history.items) {
      if (item.kind === 'browser_handoff') {
        resolvedHandoffInboxIds.add(item.id);
      }
    }
    for (const item of approvals.pending.items) {
      if (
        item.state !== 'pending' ||
        item.kind !== 'browser_handoff' ||
        item.session_id !== sessionId
      ) {
        continue;
      }
      pendingHandoffInboxIds.add(item.id);
      const rawPayload =
        typeof item.payload === 'object'
          ? (item.payload as Record<string, unknown>)
          : {};
      const browserTabId =
        typeof rawPayload.browser_tab_id === 'string' &&
        rawPayload.browser_tab_id.trim().length > 0
          ? rawPayload.browser_tab_id.trim()
          : '';
      const rawReason = rawPayload.reason;
      const reason: AttributedBrowserHandoffEvent['reason'] =
        rawReason === 'passkey' ||
        rawReason === 'captcha' ||
        rawReason === 'login' ||
        rawReason === 'payment' ||
        rawReason === 'permission' ||
        rawReason === 'other'
          ? rawReason
          : 'login';
      const origin =
        typeof rawPayload.origin === 'string' ? rawPayload.origin.trim() : '';
      const message =
        typeof rawPayload.message === 'string' &&
        rawPayload.message.trim().length > 0
          ? rawPayload.message.trim()
          : item.summary.trim();
      const attribution = extractBrowserHandoffAttribution(rawPayload);
      const dedupeKey = item.id || browserTabId;
      if (!dedupeKey || seen.has(dedupeKey)) continue;
      seen.add(dedupeKey);
      if (browserTabId) seen.add(`tab:${browserTabId}`);
      out.push({
        browser_tab_id: browserTabId || item.id,
        reason,
        origin,
        inbox_item_id: item.id,
        message,
        ...attribution,
      });
    }
    for (const evt of sseBrowserHandoffsQuery.data) {
      if (
        evt.inbox_item_id &&
        resolvedHandoffInboxIds.has(evt.inbox_item_id) &&
        !pendingHandoffInboxIds.has(evt.inbox_item_id)
      ) {
        continue;
      }
      const dedupeKey = evt.inbox_item_id || evt.browser_tab_id;
      if (
        !dedupeKey ||
        seen.has(dedupeKey) ||
        seen.has(`tab:${evt.browser_tab_id}`)
      ) {
        continue;
      }
      seen.add(dedupeKey);
      seen.add(`tab:${evt.browser_tab_id}`);
      out.push(evt);
    }
    return out;
  }, [
    approvals.history.items,
    approvals.pending.items,
    sessionId,
    sseBrowserHandoffsQuery.data,
  ]);
  const persistedMergedSideChatIds = useMemo(() => {
    const ids = new Set<string>();
    for (const step of steps) {
      if (step.kind === 'side_chat.merged') {
        ids.add(step.sideChatId);
      }
    }
    return ids;
  }, [steps]);
  const unpersistedMergedSideChats = useMemo(
    () =>
      mergedSideChats.filter(
        (receipt) => !persistedMergedSideChatIds.has(receipt.sideChatId),
      ),
    [mergedSideChats, persistedMergedSideChatIds],
  );
  const visibleSideQuestionRows = useMemo(() => {
    if (sideQuestions.length === 0) return NO_SIDE_QUESTIONS;
    const mergedIds = new Set<string>(persistedMergedSideChatIds);
    for (const receipt of unpersistedMergedSideChats) {
      mergedIds.add(receipt.sideChatId);
    }
    return sideQuestions.filter(
      (row) => !mergedIds.has(row.id) && !mergedIds.has(row.tabId),
    );
  }, [persistedMergedSideChatIds, sideQuestions, unpersistedMergedSideChats]);
  const persistedDraftIndex = useMemo(
    () => indexPersistedRecordsForDrafts(transcript.records),
    [transcript.records],
  );
  const shownDrafts = useMemo(
    () => visibleDraftsWithIndex(drafts, persistedDraftIndex),
    [drafts, persistedDraftIndex],
  );
  const placement = useMemo(() => placeOutbox(steps, outbox), [steps, outbox]);
  const clockNow = useNow(outbox.length > 0, 30_000);
  const streaming = shownDrafts.some((draft) => !draft.ended);
  const running = runningRunId !== null;
  const canLoadOlder =
    transcript.hasMoreBefore &&
    !transcript.loadingOlder &&
    transcript.olderError === null;

  const deliveredClientByInputId = useDeliveredClientMap();
  const [openCommentsTarget, setOpenCommentsTarget] =
    useState<OpenBrowserCommentsTarget | null>(null);

  useEffect(() => {
    setOpenCommentsTarget(null);
  }, [sessionId]);

  const deliveredInputIds = useMemo(() => {
    const ids = new Set<string>();
    for (const line of transcript.records) {
      if (line.kind === 'item' && line.data.meta.input_id) {
        ids.add(line.data.meta.input_id);
      }
    }
    return ids;
  }, [transcript.records]);

  const bootstrapWorktrees = useBootstrapWorktrees();
  const turns = useMemo(() => groupTurns(steps), [steps]);
  const recordSeqByNodeId = useMemo(() => {
    const map = new Map<string, number>();
    for (const line of transcript.records) {
      if (line.node_id) {
        map.set(line.node_id, line.seq);
      }
    }
    return map;
  }, [transcript.records]);
  const mergedSideChatPlacement = useMemo(
    () =>
      placeAnchoredSideItems(
        turns,
        recordSeqByNodeId,
        unpersistedMergedSideChats,
        (receipt) => ({
          forkedAtNodeId: receipt.sourceNodeId,
          anchorSeq: receipt.sourceSeq,
        }),
      ),
    [recordSeqByNodeId, turns, unpersistedMergedSideChats],
  );
  const sideQuestionPlacement = useMemo(
    () =>
      placeAnchoredSideItems(
        turns,
        recordSeqByNodeId,
        visibleSideQuestionRows,
        (row) => ({
          forkedAtNodeId: row.forkedAtNodeId,
          anchorSeq: row.anchorSeq,
        }),
      ),
    [recordSeqByNodeId, turns, visibleSideQuestionRows],
  );

  // 预计算每轮专属的已修改文件快照及最后一轮含变更的 Turn Key（仅最新变更轮且 <=6 文件默认展开）
  const { turnChangedFilesByKey, latestChangedTurnKey } = useMemo(() => {
    const byKey = new Map<string, ChangedFileItem[]>();
    let latestKey: string | null = null;
    for (const turn of turns) {
      const files = collectTurnChangedFiles(turn);
      if (files.length > 0) {
        byKey.set(turn.key, files);
        latestKey = turn.key;
      }
    }
    return { turnChangedFilesByKey: byKey, latestChangedTurnKey: latestKey };
  }, [turns]);

  // 单轮 run.ended 时主动失效当前绑定 Worktree 的目录树缓存，避免文件芯片命中陈旧路径
  const completedRunsCount = useMemo(
    () => steps.filter((step) => step.kind === 'run.ended').length,
    [steps],
  );
  const prevCompletedRunsRef = useRef(completedRunsCount);
  useEffect(() => {
    if (completedRunsCount > prevCompletedRunsRef.current && worktreeId) {
      void queryClient.invalidateQueries({
        queryKey: ['worktree', worktreeId, 'tree'],
      });
    }
    prevCompletedRunsRef.current = completedRunsCount;
  }, [completedRunsCount, queryClient, worktreeId]);
  const draftPlacement = useMemo(
    () => placeDrafts(turns, shownDrafts, runningRunId),
    [turns, shownDrafts, runningRunId],
  );
  const approvalPlacement = useMemo(
    () => placeSessionApprovals(turns, liveApprovals),
    [turns, liveApprovals],
  );
  // 统一活态 Turn 查找（主路径 run.started + 兜底步骤 runId 双保险）
  const liveTurnKey = useMemo(() => {
    if (runningRunId === null) return null;
    for (let i = turns.length - 1; i >= 0; i -= 1) {
      const turn = turns[i];
      if (turn && isTurnLiveForRun(turn, runningRunId, effectiveOpenRun)) {
        return turn.key;
      }
    }
    return null;
  }, [effectiveOpenRun, runningRunId, turns]);
  // 若活态 Turn 存在同 runId 的未结束草稿（无论锚定在 afterTurn 还是 tail），合流进该 TurnView 而不再独立渲染 DraftView
  const mergedLiveDraft = useMemo<Draft | null>(() => {
    if (liveTurnKey === null || runningRunId === null) return null;
    const anchored = draftPlacement.afterTurn.get(liveTurnKey) ?? [];
    for (let i = anchored.length - 1; i >= 0; i -= 1) {
      const draft = anchored[i];
      if (draft && !draft.ended && draft.runId === runningRunId) {
        return draft;
      }
    }
    for (let i = draftPlacement.tail.length - 1; i >= 0; i -= 1) {
      const draft = draftPlacement.tail[i];
      if (draft && !draft.ended && draft.runId === runningRunId) {
        return draft;
      }
    }
    return null;
  }, [draftPlacement, liveTurnKey, runningRunId]);
  const entries = useMemo<VirtualEntry[]>(() => {
    const list: VirtualEntry[] = [];
    const pushApprovalEntries = (
      items: readonly InboxItem[],
      scopeKey: string,
    ) => {
      let supersededBuf: DecisionSupersededItem[] = [];
      const flushSuperseded = () => {
        if (supersededBuf.length === 0) return;
        const first = supersededBuf[0];
        if (first) {
          list.push({
            kind: 'superseded-choices',
            key: `superseded-choices:${scopeKey}:${first.id}`,
            items: supersededBuf,
          });
        }
        supersededBuf = [];
      };

      for (const approval of items) {
        if (approval.kind === 'choice') {
          const semState = resolveChoiceSemanticState(approval);
          if (semState === 'superseded' || semState === 'voided') {
            const payload = approval.payload as Record<string, unknown>;
            supersededBuf.push({
              id: approval.id,
              workItemId: extractLinkedWorkItemId(payload),
              question: extractChoiceQuestionTitle(approval),
              state: semState,
            });
            continue;
          }
        }
        flushSuperseded();
        list.push({
          kind: 'live-approval',
          key: `live-approval:${approval.id}`,
          approval,
        });
      }
      flushSuperseded();
    };

    for (const row of placement.leading) {
      list.push({ kind: 'leading-outbox', key: `outbox:${row.id}`, row });
    }
    turns.forEach((turn, idx) => {
      list.push({
        kind: 'turn',
        key: turn.key,
        turn,
        hasPrevTurn: idx > 0,
        liveDraft: turn.key === liveTurnKey ? mergedLiveDraft : null,
      });
      const anchoredDrafts = draftPlacement.afterTurn.get(turn.key);
      if (anchoredDrafts) {
        for (const draft of anchoredDrafts) {
          if (mergedLiveDraft && draft.id === mergedLiveDraft.id) continue;
          list.push({ kind: 'draft', key: `draft:${draft.id}`, draft });
        }
      }
      const anchoredApprovals = approvalPlacement.afterTurn.get(turn.key);
      if (anchoredApprovals) {
        pushApprovalEntries(anchoredApprovals, turn.key);
      }
      const anchoredMergedSides = mergedSideChatPlacement.afterTurn.get(
        turn.key,
      );
      if (anchoredMergedSides) {
        for (const receipt of anchoredMergedSides) {
          list.push({
            kind: 'merged-side-chat',
            key: `merged:${receipt.id}`,
            receipt,
          });
        }
      }
      const anchoredSideRows = sideQuestionPlacement.afterTurn.get(turn.key);
      if (anchoredSideRows) {
        for (const row of anchoredSideRows) {
          list.push({
            kind: 'side-question-fold',
            key: `side-question:${row.id}`,
            row,
          });
        }
      }
    });
    for (const row of placement.tail) {
      list.push({ kind: 'tail-outbox', key: `outbox:${row.id}`, row });
    }
    if (promotedTurns.length > 0) {
      list.push({
        kind: 'promoted-turns',
        key: `promoted:${sessionId}`,
        turns: promotedTurns,
      });
    }
    for (const receipt of mergedSideChatPlacement.tail) {
      list.push({
        kind: 'merged-side-chat',
        key: `merged:${receipt.id}`,
        receipt,
      });
    }
    for (const row of sideQuestionPlacement.tail) {
      list.push({
        kind: 'side-question-fold',
        key: `side-question:${row.id}`,
        row,
      });
    }
    for (const draft of draftPlacement.tail) {
      if (mergedLiveDraft && draft.id === mergedLiveDraft.id) continue;
      list.push({ kind: 'draft', key: `draft:${draft.id}`, draft });
    }
    for (const err of unpersistedRunErrors) {
      list.push({
        kind: 'run-error',
        key: `run-error:${err.runId}:${err.seq}`,
        error: err,
      });
    }
    pushApprovalEntries(approvalPlacement.tail, 'tail');
    for (const handoff of liveBrowserHandoffs) {
      list.push({
        kind: 'browser-handoff',
        key: `browser-handoff:${handoff.inbox_item_id || handoff.browser_tab_id}`,
        handoff,
      });
    }
    for (const item of outgoing) {
      if (item.inputId !== null && deliveredInputIds.has(item.inputId)) {
        continue;
      }
      list.push({ kind: 'outgoing', key: item.clientId, item });
    }
    return list;
  }, [
    placement.leading,
    placement.tail,
    turns,
    liveTurnKey,
    mergedLiveDraft,
    draftPlacement,
    approvalPlacement,
    mergedSideChatPlacement,
    sideQuestionPlacement,
    promotedTurns,
    sessionId,
    unpersistedRunErrors,
    liveBrowserHandoffs,
    outgoing,
    deliveredInputIds,
  ]);

  const turnRailItems = useMemo<TurnRailItem[]>(() => {
    const items: TurnRailItem[] = [];
    const liveDraft = shownDrafts.find((d) => !d.ended) ?? shownDrafts.at(-1);

    entries.forEach((entry, entryIndex) => {
      if (entry.kind !== 'turn') return;
      const ownerStep = entry.turn.steps.find((step) => step.kind === 'owner');
      if (!ownerStep) return;

      const rawUserPreview = stripMarkdownForRail(ownerStep.input.body);
      const preview =
        rawUserPreview.slice(0, 120) ||
        (ownerStep.images.length > 0
          ? pick({ zh: '[图片]', en: '[Image]' })
          : '…');

      // 倒序提取本轮最后一段非空助手正文（跳过围栏代码块并剥离 Markdown 符号，截断 200 字）
      let assistantSummary: string | undefined;
      for (let i = entry.turn.steps.length - 1; i >= 0; i -= 1) {
        const step = entry.turn.steps[i];
        if (step?.kind === 'text' && step.text.trim().length > 0) {
          const cleaned = stripMarkdownForRail(step.text);
          if (cleaned) {
            assistantSummary = cleaned.slice(0, 200);
            break;
          }
        }
      }

      const isLiveTurn =
        isTurnLiveForRun(entry.turn, runningRunId, effectiveOpenRun) ||
        (running && entryIndex === entries.length - 1);
      const turnLiveDraft = entry.liveDraft ?? liveDraft;

      if (!assistantSummary && turnLiveDraft && isLiveTurn) {
        for (let i = turnLiveDraft.items.length - 1; i >= 0; i -= 1) {
          const item = turnLiveDraft.items[i];
          if (item?.kind === 'text' && item.text.trim().length > 0) {
            const cleaned = stripMarkdownForRail(item.text);
            if (cleaned) {
              assistantSummary = cleaned.slice(0, 200);
              break;
            }
          }
        }
      }

      items.push({
        key: entry.key,
        entryIndex,
        turnNumber: items.length + 1,
        preview,
        assistantSummary,
        running: isLiveTurn && !assistantSummary,
      });
    });
    return items;
  }, [effectiveOpenRun, entries, pick, running, runningRunId, shownDrafts]);

  const loadOlder = useCallback(() => {
    void transcript.loadOlder();
  }, [transcript]);

  const paneActive = usePaneActive();
  const paneActiveRef = useRef(paneActive);
  paneActiveRef.current = paneActive;
  const scrollerRef = useRef<HTMLDivElement>(null);
  const virtualListRef = useRef<HTMLDivElement>(null);
  const highlightTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const approvalHighlightTimerRef = useRef<ReturnType<
    typeof setTimeout
  > | null>(null);
  const clickedTurnLockRef = useRef<{ index: number; until: number } | null>(
    null,
  );
  const lastDecisionVisibilityRef = useRef<PendingDecisionVisibility | null>(
    null,
  );
  const [activeTurnIdx, setActiveTurnIdx] = useState(0);
  const [highlightedStepKey, setHighlightedStepKey] = useState<string | null>(
    null,
  );
  const [highlightedApprovalId, setHighlightedApprovalId] = useState<
    string | null
  >(null);
  const [activeShortcutApprovalId, setActiveShortcutApprovalId] = useState<
    string | null
  >(null);

  const hasSecuritySurfaceInSession = useMemo(() => {
    if (approvals.pending.status !== 'ready') return true;
    if (liveBrowserHandoffs.length > 0) return true;
    return approvals.pending.items.some(
      (item) =>
        item.state === 'pending' &&
        item.session_id === sessionId &&
        (item.kind === 'cmd' ||
          item.kind === 'browser_write' ||
          item.kind === 'computer_foreground' ||
          item.kind === 'browser_handoff'),
    );
  }, [
    approvals.pending.items,
    approvals.pending.status,
    liveBrowserHandoffs.length,
    sessionId,
  ]);

  useEffect(() => {
    return () => {
      if (highlightTimerRef.current) clearTimeout(highlightTimerRef.current);
      if (approvalHighlightTimerRef.current) {
        clearTimeout(approvalHighlightTimerRef.current);
      }
    };
  }, []);

  const pendingDecisionOrder = useMemo(() => {
    const orderedIds: string[] = [];
    const seen = new Set<string>();
    const addIfPendingChoice = (approvalId: string) => {
      if (seen.has(approvalId)) return;
      if (!pendingChoiceApprovalIds.has(approvalId)) return;
      seen.add(approvalId);
      orderedIds.push(approvalId);
    };
    for (const entry of entries) {
      if (entry.kind === 'live-approval') {
        addIfPendingChoice(entry.approval.id);
      } else if (entry.kind === 'turn') {
        for (const step of entry.turn.steps) {
          if (step.kind !== 'tools') continue;
          for (const call of step.calls) {
            const aprId = approvalIdOf(call.metadata);
            if (aprId) addIfPendingChoice(aprId);
          }
        }
      }
    }
    return orderedIds;
  }, [entries, pendingChoiceApprovalIds]);

  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => scrollerRef.current,
    estimateSize: () => 120,
    overscan: 6,
    initialRect: INITIAL_RECT,
    observeElementRect: observeVirtualRect,
    measureElement: (element, entry, instance) => {
      if (!paneActiveRef.current) {
        const index = instance.indexFromElement(element);
        const key = instance.options.getItemKey(index);
        return (
          instance.itemSizeCache.get(key) ??
          instance.options.estimateSize(index)
        );
      }
      return defaultMeasureElement(element, entry, instance);
    },
    getItemKey: (index) => entries[index]?.key ?? index,
  });

  const handleStickToBottom = useCallback(() => {
    if (entries.length === 0) return;
    try {
      virtualizer.scrollToIndex(entries.length - 1, { align: 'end' });
    } catch {
      // jsdom 环境降级
    }
  }, [entries.length, virtualizer]);

  const handlePaneReactivated = useCallback(() => {
    try {
      virtualizer.measure();
      // 先刷新清空后的基础测量快照，避免 resizeItem 与旧 flat 缓存比对出 delta===0 而漏写 itemSizeCache
      virtualizer.getTotalSize();
      // 同步重测所有已挂载且在保活失活期间跳过的虚拟项，确保新到达的长回复拿到真实高度
      for (const node of virtualizer.elementsCache.values()) {
        if (node.isConnected) {
          virtualizer.measureElement(node);
        }
      }
    } catch {
      // jsdom 环境降级
    }
  }, [virtualizer]);

  const { showJump, toBottom, detachFollow, onScroll } = useStickyScroll({
    scrollerRef,
    contentRef: virtualListRef,
    sessionId,
    paneActive,
    ready: transcript.status === 'ready',
    itemCount: entries.length,
    firstKey: entries[0]?.key ?? null,
    contentVersion: `${virtualizer.getTotalSize()}:${running}:${liveApprovals.length}`,
    canLoadOlder,
    onLoadOlder: loadOlder,
    onStickToBottom: handleStickToBottom,
    onPaneReactivated: handlePaneReactivated,
  });

  const handleJumpToTurn = useCallback(
    (item: TurnRailItem) => {
      detachFollow();
      const targetIdx = turnRailItems.findIndex(
        (tItem) => tItem.key === item.key,
      );
      if (targetIdx >= 0) {
        // 平滑滚动期间短暂锁定点击刻度，防止底部夹逼或中间帧触发高亮回跳
        clickedTurnLockRef.current = {
          index: targetIdx,
          until: Date.now() + 650,
        };
        setActiveTurnIdx(targetIdx);
      }
      try {
        virtualizer.scrollToIndex(item.entryIndex, {
          align: 'start',
          behavior: prefersReducedMotion() ? 'auto' : 'smooth',
        });
      } catch {
        // jsdom 环境降级
      }
    },
    [detachFollow, turnRailItems, virtualizer],
  );

  const entriesRef = useRef(entries);
  entriesRef.current = entries;
  const virtualizerRef = useRef(virtualizer);
  virtualizerRef.current = virtualizer;

  const jumpToStep = useCallback(
    (stepKey: string) => {
      detachFollow();
      const entryIndex = entriesRef.current.findIndex(
        (entry) =>
          entry.kind === 'turn' &&
          entry.turn.steps.some((step) => step.key === stepKey),
      );
      if (entryIndex >= 0) {
        try {
          virtualizerRef.current.scrollToIndex(entryIndex, {
            align: 'center',
            behavior: prefersReducedMotion() ? 'auto' : 'smooth',
          });
        } catch {
          // jsdom 环境降级
        }
      }
      requestAnimationFrame(() => {
        const escaped =
          typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
            ? CSS.escape(stepKey)
            : stepKey.replaceAll('"', '\\"');
        const target = document.querySelector<HTMLElement>(
          `[data-step-key="${escaped}"]`,
        );
        if (target && typeof target.scrollIntoView === 'function') {
          try {
            target.scrollIntoView({
              behavior: prefersReducedMotion() ? 'auto' : 'smooth',
              block: 'center',
            });
          } catch {
            // jsdom
          }
        }
      });
      setHighlightedStepKey(stepKey);
      if (highlightTimerRef.current) clearTimeout(highlightTimerRef.current);
      highlightTimerRef.current = setTimeout(() => {
        setHighlightedStepKey(null);
      }, 1800);
    },
    [detachFollow],
  );

  const jumpToApproval = useCallback(
    (approvalId: string) => {
      detachFollow();
      const entryIndex = entriesRef.current.findIndex((entry) => {
        if (entry.kind === 'live-approval') {
          return entry.approval.id === approvalId;
        }
        if (entry.kind === 'turn') {
          return entry.turn.steps.some(
            (step) =>
              step.kind === 'tools' &&
              step.calls.some(
                (call) => approvalIdOf(call.metadata) === approvalId,
              ),
          );
        }
        return false;
      });
      if (entryIndex >= 0) {
        try {
          virtualizerRef.current.scrollToIndex(entryIndex, {
            align: 'center',
            behavior: prefersReducedMotion() ? 'auto' : 'smooth',
          });
        } catch {
          // jsdom 环境降级
        }
      }
      requestAnimationFrame(() => {
        const escaped =
          typeof CSS !== 'undefined' && typeof CSS.escape === 'function'
            ? CSS.escape(approvalId)
            : approvalId.replaceAll('"', '\\"');
        const target =
          scrollerRef.current?.querySelector<HTMLElement>(
            `[data-decision-anchor-id="${escaped}"]`,
          ) ??
          document.querySelector<HTMLElement>(
            `[data-decision-anchor-id="${escaped}"]`,
          );
        if (target && typeof target.scrollIntoView === 'function') {
          try {
            target.scrollIntoView({
              behavior: prefersReducedMotion() ? 'auto' : 'smooth',
              block: 'center',
            });
          } catch {
            // jsdom
          }
        }
      });
      setHighlightedApprovalId(approvalId);
      if (approvalHighlightTimerRef.current) {
        clearTimeout(approvalHighlightTimerRef.current);
      }
      approvalHighlightTimerRef.current = setTimeout(() => {
        setHighlightedApprovalId(null);
      }, 1800);
    },
    [detachFollow],
  );

  useEffect(() => {
    if (!jumpHandleRef) return;
    jumpHandleRef.current = { jumpToStep, jumpToApproval };
    return () => {
      jumpHandleRef.current = null;
    };
  }, [jumpHandleRef, jumpToApproval, jumpToStep]);

  const virtualItems = virtualizer.getVirtualItems();
  // 必须组合 `sessionId` 与稳定 `item.key`（严禁用 `item.index`），
  // 防止顶部前插历史消息或切换会话后索引未变导致 `mountedAnchors` 闭包陈旧。
  const virtualRangeKey = `${sessionId}\u0000${virtualItems.map((item) => String(item.key)).join('\u0001')}`;
  const pendingDecisionKey = `${sessionId}\u0000${pendingDecisionOrder.join('\u0001')}`;
  const pendingDecisionOrderRef = useRef(pendingDecisionOrder);
  pendingDecisionOrderRef.current = pendingDecisionOrder;

  // 通过 IntersectionObserver + 虚拟列表卸载兜底，实时监听待决 InSessionDecisionCard 视口状态：
  // 1. 上报带 `sessionId` 的滚离状态（消除父子 Effect 竞态）；
  // 2. 裁决当前会话唯一持有 `1–9` 快捷键的最新可视待决决策卡（防止 overscan 屏外旧卡抢答）。
  useEffect(() => {
    if (
      lastDecisionVisibilityRef.current &&
      lastDecisionVisibilityRef.current.sessionId !== sessionId
    ) {
      lastDecisionVisibilityRef.current = null;
    }

    const emitIfChanged = (next: PendingDecisionVisibility) => {
      if (!onPendingDecisionVisibilityChange) return;
      const prev = lastDecisionVisibilityRef.current;
      if (
        prev &&
        prev.sessionId === next.sessionId &&
        prev.pendingCount === next.pendingCount &&
        prev.scrolledAway === next.scrolledAway &&
        prev.latestApprovalId === next.latestApprovalId
      ) {
        return;
      }
      lastDecisionVisibilityRef.current = next;
      onPendingDecisionVisibilityChange(next);
    };

    const currentOrder = pendingDecisionOrderRef.current;
    const pendingCount = currentOrder.length;
    const latestApprovalId =
      pendingCount > 0 ? (currentOrder[pendingCount - 1] ?? null) : null;

    if (pendingCount === 0) {
      setActiveShortcutApprovalId(null);
      emitIfChanged({
        sessionId,
        pendingCount: 0,
        scrolledAway: false,
        latestApprovalId: null,
      });
      return;
    }

    const scroller = scrollerRef.current;
    if (!scroller) {
      setActiveShortcutApprovalId(latestApprovalId);
      emitIfChanged({
        sessionId,
        pendingCount,
        scrolledAway: false,
        latestApprovalId,
      });
      return;
    }

    const pendingSet = new Set(currentOrder);
    const mountedAnchors = Array.from(
      scroller.querySelectorAll<HTMLElement>('[data-decision-anchor-id]'),
    ).filter((node) => {
      const id = node.getAttribute('data-decision-anchor-id');
      return id !== null && pendingSet.has(id);
    });

    const intersectionByNode = new Map<Element, boolean>();

    const pickLatestFromIds = (
      visibleIds: ReadonlySet<string>,
    ): string | null => {
      for (let i = currentOrder.length - 1; i >= 0; i -= 1) {
        const id = currentOrder[i];
        if (id && visibleIds.has(id)) return id;
      }
      return null;
    };

    const evaluate = () => {
      const viewportRect = scroller.getBoundingClientRect();
      const hasRealLayout = viewportRect.height > 0;

      if (mountedAnchors.length > 0 && intersectionByNode.size > 0) {
        const visibleIds = new Set<string>();
        for (const node of mountedAnchors) {
          if (intersectionByNode.get(node) === true) {
            const id = node.getAttribute('data-decision-anchor-id');
            if (id) visibleIds.add(id);
          }
        }
        const activeVisibleId = pickLatestFromIds(visibleIds);
        setActiveShortcutApprovalId(activeVisibleId);
        emitIfChanged({
          sessionId,
          pendingCount,
          scrolledAway: activeVisibleId === null,
          latestApprovalId,
        });
        return;
      }

      if (!hasRealLayout) {
        setActiveShortcutApprovalId(latestApprovalId);
        emitIfChanged({
          sessionId,
          pendingCount,
          scrolledAway: false,
          latestApprovalId,
        });
        return;
      }

      if (mountedAnchors.length === 0) {
        setActiveShortcutApprovalId(null);
        emitIfChanged({
          sessionId,
          pendingCount,
          scrolledAway: true,
          latestApprovalId,
        });
        return;
      }

      const visibleIds = new Set<string>();
      for (const node of mountedAnchors) {
        const rect = node.getBoundingClientRect();
        if (
          rect.height > 0 &&
          rect.top < viewportRect.bottom - 12 &&
          rect.bottom > viewportRect.top + 12
        ) {
          const id = node.getAttribute('data-decision-anchor-id');
          if (id) visibleIds.add(id);
        }
      }
      const activeVisibleId = pickLatestFromIds(visibleIds);
      setActiveShortcutApprovalId(activeVisibleId);
      emitIfChanged({
        sessionId,
        pendingCount,
        scrolledAway: activeVisibleId === null,
        latestApprovalId,
      });
    };

    evaluate();

    let intersectionObserver: IntersectionObserver | null = null;
    if (
      typeof IntersectionObserver !== 'undefined' &&
      mountedAnchors.length > 0
    ) {
      intersectionObserver = new IntersectionObserver(
        (ioEntries) => {
          for (const ioEntry of ioEntries) {
            intersectionByNode.set(ioEntry.target, ioEntry.isIntersecting);
          }
          evaluate();
        },
        { root: scroller, threshold: [0, 0.15] },
      );
      for (const anchor of mountedAnchors) {
        intersectionObserver.observe(anchor);
      }
    }

    let resizeObserver: ResizeObserver | null = null;
    if (typeof ResizeObserver !== 'undefined') {
      resizeObserver = new ResizeObserver(() => {
        evaluate();
      });
      resizeObserver.observe(scroller);
    }

    scroller.addEventListener('scroll', evaluate, { passive: true });
    return () => {
      intersectionObserver?.disconnect();
      resizeObserver?.disconnect();
      scroller.removeEventListener('scroll', evaluate);
    };
  }, [
    onPendingDecisionVisibilityChange,
    pendingDecisionKey,
    sessionId,
    virtualRangeKey,
  ]);

  /**
   * 计算当前视口激活的 TurnRail 刻度索引：
   * 1. 触底优先短路（距底 `<= 16px` 时无条件点亮最末刻度，解决末轮短高度卡在上一轮的问题）；
   * 2. 非触底时过滤上方 `overscan` 屏外缓冲项，按视口阅读线 `scrollTop + min(80, 22% height)` 精确映射。
   */
  const computeActiveTurnIndex = useCallback((): number => {
    if (turnRailItems.length === 0) return 0;
    const el = scrollerRef.current;
    if (el && el.scrollHeight - el.clientHeight - el.scrollTop <= 16) {
      return turnRailItems.length - 1;
    }

    const visible = virtualizer.getVirtualItems();
    const scrollTop = el?.scrollTop ?? 0;
    const clientHeight = el?.clientHeight ?? INITIAL_RECT.height;
    const foldY = scrollTop + Math.min(80, clientHeight * 0.22);

    // 过滤掉位于视口顶边之上的 overscan 项
    const onScreen = visible.filter((item) => item.end > scrollTop);
    let anchorEntryIndex = onScreen[0]?.index ?? visible[0]?.index ?? 0;
    for (const item of onScreen) {
      if (item.start <= foldY) {
        anchorEntryIndex = item.index;
      } else {
        break;
      }
    }

    let active = 0;
    for (let i = 0; i < turnRailItems.length; i += 1) {
      const railItem = turnRailItems[i];
      if (railItem && railItem.entryIndex <= anchorEntryIndex) {
        active = i;
      }
    }
    return active;
  }, [turnRailItems, virtualizer]);

  const handleScroll = useCallback(() => {
    if (!paneActiveRef.current) return;
    onScroll();
    if (turnRailItems.length === 0) return;
    const lock = clickedTurnLockRef.current;
    if (lock && Date.now() < lock.until) {
      setActiveTurnIdx(Math.min(lock.index, turnRailItems.length - 1));
      return;
    }
    clickedTurnLockRef.current = null;
    setActiveTurnIdx(computeActiveTurnIndex());
  }, [computeActiveTurnIndex, onScroll, turnRailItems.length]);

  useEffect(() => {
    if (turnRailItems.length === 0) {
      setActiveTurnIdx(0);
      return;
    }
    const el = scrollerRef.current;
    if (el && el.scrollHeight - el.clientHeight - el.scrollTop <= 16) {
      setActiveTurnIdx(turnRailItems.length - 1);
      return;
    }
    setActiveTurnIdx((prev) => Math.min(prev, turnRailItems.length - 1));
  }, [turnRailItems.length]);

  const handleSelectionQuote = useCallback(
    (payload: TranscriptSelectionPayload) => {
      const id = `q:${Date.now().toString(36)}:${Math.random().toString(36).slice(2, 6)}`;
      getComposerDraftsActions().addQuote(draftKey(sessionId), {
        id,
        text: payload.text,
        sourceStepKey: payload.stepKey,
      });
      requestAnimationFrame(() => {
        const composer =
          document.getElementById('composer') ??
          document.querySelector<HTMLElement>(
            '[data-testid="composer-editor"]',
          );
        composer?.focus();
      });
    },
    [sessionId],
  );

  const handleSelectionSideQuestion = useCallback(
    (payload: TranscriptSelectionPayload) => {
      const matchedStep = payload.stepKey
        ? steps.find((step) => step.key === payload.stepKey)
        : undefined;
      const anchorTextStep =
        matchedStep?.kind === 'text'
          ? matchedStep
          : [...steps]
              .reverse()
              .find(
                (step): step is Extract<Step, { kind: 'text' }> =>
                  step.kind === 'text',
              );
      const resolvedSeq = anchorTextStep?.seq ?? Math.max(1, steps.length);
      const resolvedNodeId = anchorTextStep?.nodeId ?? `nd_seq_${resolvedSeq}`;
      const currentSession = queryClient.getQueryData<Session>(
        queryKeys.session(sessionId),
      );
      const forkTabId = `fork:${sessionId}:${resolvedSeq}`;
      const resolvedTitle = currentSession?.title.trim() || t('panel.tabFork');
      const resolvedBotId = currentSession?.bot_id ?? null;
      const excerpt = payload.text.slice(0, 320);

      getSideChatState().ensureThread({
        id: forkTabId,
        sourceSessionId: sessionId,
        sourceSeq: resolvedSeq,
        sourceNodeId: resolvedNodeId,
        originSnippet: excerpt,
        botId: resolvedBotId,
        title: resolvedTitle,
        excerpt,
      });

      const quoteId = `q:${Date.now().toString(36)}:${Math.random().toString(36).slice(2, 6)}`;
      getComposerDraftsActions().addQuote(`fork:${forkTabId}`, {
        id: quoteId,
        text: payload.text,
        sourceStepKey: payload.stepKey,
      });

      const forkTab = {
        id: forkTabId,
        kind: 'fork' as const,
        sourceSessionId: sessionId,
        sourceSeq: resolvedSeq,
        sourceNodeId: resolvedNodeId,
        botId: resolvedBotId ?? undefined,
        title: resolvedTitle,
        excerpt,
      };
      if (resolvedBotId) {
        getWorkbenchActions().openToolTab(
          resolvedBotId,
          {
            kind: 'fork',
            id: forkTabId,
            title: resolvedTitle,
            sessionId,
            forkTab,
          },
          'secondary',
        );
      } else {
        getWorkbenchActions().openPanelTab(forkTab);
      }
    },
    [queryClient, sessionId, steps, t],
  );

  const handleOpenBrowserHandoff = useCallback(
    (handoff: AttributedBrowserHandoffEvent) => {
      const currentSession = queryClient.getQueryData<Session>(
        queryKeys.session(sessionId),
      );
      const wb = getWorkbenchState();
      const activeSpace = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
      const fallbackBotId =
        activeSpace && activeSpace.startsWith('bot:')
          ? activeSpace.slice(4)
          : null;
      const targetBotId = currentSession?.bot_id ?? fallbackBotId;
      if (!targetBotId) {
        getWorkbenchActions().openPanelTab({
          id: `browser:${handoff.browser_tab_id}`,
          kind: 'browser',
          title: handoff.origin || 'Browser',
        });
        return;
      }
      const space = wb.spacesByKey[botSpaceKey(targetBotId)];
      const existing = selectSpaceTabsByKind(space, 'browser').find(
        (item) =>
          item.browserTabId === handoff.browser_tab_id ||
          item.id === `browser:${handoff.browser_tab_id}`,
      );
      getWorkbenchActions().openToolTab(
        targetBotId,
        {
          kind: 'browser',
          id: existing?.id ?? `browser:${handoff.browser_tab_id}`,
          browserTabId: existing?.browserTabId ?? handoff.browser_tab_id,
          title:
            existing?.title ??
            (handoff.origin || pick({ zh: '内置浏览器', en: 'Browser' })),
          url: existing?.url ?? (handoff.origin || undefined),
          sessionId,
          worktreeId: worktreeId ?? undefined,
          focus: true,
        },
        'secondary',
      );
    },
    [pick, queryClient, sessionId, worktreeId],
  );

  const handleOwnerCommentsOpenChange = useCallback(
    (step: Extract<Step, { kind: 'owner' }>, nextOpen: boolean) => {
      setOpenCommentsTarget((prev) => {
        if (nextOpen) {
          return {
            stepKey: step.key,
            inputId: step.inputId ?? undefined,
          };
        }
        return matchesOwnerCommentsTarget(prev, step, deliveredClientByInputId)
          ? null
          : prev;
      });
    },
    [deliveredClientByInputId],
  );

  const empty = entries.length === 0;
  const showTurnRail = !empty && turnRailItems.length >= 2;
  // 流式单状态行不变量：仅当活态 ProcessTimeline 确实可见（show_all，或 hide_successful 下存在可见失败/待审批）
  // 或已有终答正文输出时才隐藏底部 ActivityLine；在 zen / hide_successful 隐藏常规过程且尚无终答时保留 ActivityLine。
  const hasActiveTraceOrDraftContent = useMemo(() => {
    const standaloneDraftVisible = shownDrafts.some((draft) => {
      if (mergedLiveDraft && draft.id === mergedLiveDraft.id) return false;
      if (draft.ended || draft.items.length === 0) return false;
      if (noiseLevel === 'show_all') return true;
      const out = buildDraftTimelineSegments(draft);
      if (out.finalTexts.length > 0) return true;
      if (noiseLevel === 'hide_successful') {
        return out.segments.some(
          (seg) =>
            seg.kind === 'timeline' && seg.model.abnormalTools.length > 0,
        );
      }
      return false;
    });
    if (standaloneDraftVisible) return true;

    if (noiseLevel === 'hide_successful' && pendingLiveApprovalCount > 0) {
      return true;
    }

    return turns.some((turn) => {
      if (!isTurnLiveForRun(turn, runningRunId, effectiveOpenRun)) {
        return false;
      }
      const turnLiveDraft = turn.key === liveTurnKey ? mergedLiveDraft : null;
      const segs = buildTurnTimelineSegments(turn.steps, {
        durationMs: null,
        live: true,
        liveDraft: turnLiveDraft,
      });
      if (noiseLevel === 'show_all') {
        return segs.some(
          (seg) =>
            seg.kind === 'timeline' ||
            seg.kind === 'live-text' ||
            (seg.kind === 'step' && seg.step.kind === 'text'),
        );
      }
      if (
        segs.some(
          (seg) =>
            seg.kind === 'live-text' ||
            (seg.kind === 'step' && seg.step.kind === 'text'),
        )
      ) {
        return true;
      }
      if (noiseLevel === 'hide_successful') {
        return segs.some(
          (seg) =>
            seg.kind === 'approval' ||
            (seg.kind === 'timeline' && seg.model.abnormalTools.length > 0),
        );
      }
      return false;
    });
  }, [
    effectiveOpenRun,
    liveTurnKey,
    mergedLiveDraft,
    noiseLevel,
    pendingLiveApprovalCount,
    runningRunId,
    shownDrafts,
    turns,
  ]);
  return (
    <div className="@container relative min-h-0 flex-1">
      <div
        ref={scrollerRef}
        onScroll={handleScroll}
        role="log"
        aria-live="off"
        aria-label={pick({ zh: '对话', en: 'Transcript' })}
        className="h-full [scrollbar-width:none] overflow-y-auto [&::-webkit-scrollbar]:hidden"
      >
        <div
          data-testid="transcript-content-column"
          className="mx-auto flex w-full max-w-[calc(720rem/14+72rem/14)] flex-col px-9 pt-6 pb-8 @max-[440px]:px-3 @max-[401px]:px-2"
        >
          {transcript.hasMoreBefore && (
            <div className="pb-4 text-center text-2xs text-muted-foreground">
              {transcript.loadingOlder ? (
                pick({
                  zh: '正在加载更早的记录…',
                  en: 'Loading earlier messages…',
                })
              ) : transcript.olderError ? (
                <span className="inline-flex items-center gap-2 text-destructive">
                  <span>
                    {pick({
                      zh: `加载更早的记录失败：${transcript.olderError.text}`,
                      en: `Failed to load earlier messages: ${transcript.olderError.text}`,
                    })}
                  </span>
                  <button
                    type="button"
                    onClick={loadOlder}
                    className="underline underline-offset-2 hover:text-foreground"
                  >
                    {pick({ zh: '重试', en: 'Retry' })}
                  </button>
                </span>
              ) : (
                <button
                  type="button"
                  onClick={loadOlder}
                  className="underline underline-offset-2 hover:text-foreground"
                >
                  {pick({ zh: '加载更早的记录', en: 'Load earlier messages' })}
                </button>
              )}
            </div>
          )}

          {topNotice && (
            <div className="mb-4 flex flex-col gap-2">{topNotice}</div>
          )}

          {empty &&
            (emptyState ?? (
              <p className="py-16 text-center text-sm text-muted-foreground">
                {running
                  ? pick({ zh: 'Ello 正在处理…', en: 'Ello is working…' })
                  : pick({
                      zh: '这个会话还没有记录。',
                      en: 'No messages in this session yet.',
                    })}
              </p>
            ))}

          {!empty && (
            <div
              ref={virtualListRef}
              style={{
                height: `${virtualizer.getTotalSize()}px`,
                position: 'relative',
                width: '100%',
              }}
            >
              {virtualItems.map((virtualItem) => {
                const entry = entries[virtualItem.index];
                if (!entry) return null;
                return (
                  <div
                    key={virtualItem.key}
                    data-index={virtualItem.index}
                    ref={virtualizer.measureElement}
                    style={{
                      position: 'absolute',
                      top: 0,
                      left: 0,
                      width: '100%',
                      transform: `translateY(${virtualItem.start}px)`,
                    }}
                  >
                    <TranscriptErrorBoundary
                      resetKey={`${sessionId}:${entry.key}`}
                    >
                      {entry.kind === 'leading-outbox' && (
                        <div className="mb-3">
                          <OutboxItem row={entry.row} now={clockNow} />
                        </div>
                      )}
                      {entry.kind === 'turn' && (
                        <MemoTurnView
                          sessionId={sessionId}
                          turn={entry.turn}
                          hasPrevTurn={entry.hasPrevTurn}
                          runningRunId={runningRunId}
                          openRun={effectiveOpenRun}
                          liveDraft={entry.liveDraft}
                          noiseLevel={noiseLevel}
                          pendingApprovalIds={pendingApprovalIds}
                          pendingChoiceApprovalIds={pendingChoiceApprovalIds}
                          workItemTitleByApprovalId={workItemTitleByApprovalId}
                          highlightedApprovalId={highlightedApprovalId}
                          activeShortcutApprovalId={
                            hasSecuritySurfaceInSession
                              ? null
                              : activeShortcutApprovalId
                          }
                          highlightedStepKey={highlightedStepKey}
                          placementAfter={placement.after}
                          clockNow={clockNow}
                          sentReplies={sentReplies}
                          onRequestRewind={onRequestRewind}
                          onEditAndFork={onEditAndFork}
                          onRetryRun={onRetryRun}
                          nativeRewindSupported={nativeRewindSupported}
                          running={running}
                          branchGroupsByNodeId={branchGroupsByNodeId}
                          onSelectBranch={onSelectBranch}
                          onReply={onReply}
                          onJumpToStep={jumpToStep}
                          onInspectSideChat={onInspectSideChat}
                          openCommentsTarget={openCommentsTarget}
                          deliveredClientByInputId={deliveredClientByInputId}
                          turnChangedFiles={
                            turnChangedFilesByKey.get(entry.turn.key) ??
                            EMPTY_CHANGED_FILES
                          }
                          isLatestChangedTurn={
                            latestChangedTurnKey === entry.turn.key
                          }
                          worktrees={bootstrapWorktrees}
                          worktreeId={worktreeId}
                          onOwnerCommentsOpenChange={
                            handleOwnerCommentsOpenChange
                          }
                        />
                      )}
                      {entry.kind === 'tail-outbox' && (
                        <div className="mt-3">
                          <OutboxItem row={entry.row} now={clockNow} />
                        </div>
                      )}
                      {entry.kind === 'promoted-turns' && (
                        <div
                          data-testid="promoted-side-chat-turns"
                          className="mt-6 space-y-3 border-t border-border pt-4"
                        >
                          <div className="flex items-center gap-1.5 text-2xs text-muted-foreground">
                            <GitFork aria-hidden className="size-3" />
                            <span>
                              {t('fork.promotedHeader', {
                                n: entry.turns.length,
                              })}
                            </span>
                          </div>
                          {entry.turns.map((turn) =>
                            turn.role === 'user' ? (
                              <div key={turn.id} className="flex justify-end">
                                <div className="max-w-[80%] rounded-xl bg-muted px-3 py-2 text-sm text-foreground">
                                  {turn.text}
                                </div>
                              </div>
                            ) : (
                              <div
                                key={turn.id}
                                className="text-base leading-[1.6] text-foreground"
                              >
                                <Streamdown>{turn.text}</Streamdown>
                              </div>
                            ),
                          )}
                        </div>
                      )}
                      {entry.kind === 'merged-side-chat' && (
                        <div className="mt-4">
                          <SideQuestionFoldRow
                            data={{
                              id: entry.receipt.sideChatId,
                              tabId: entry.receipt.sideChatId,
                              question: entry.receipt.title,
                              status: 'merged',
                              conclusionSummary: entry.receipt.summary,
                              turnCount: entry.receipt.turnCount,
                            }}
                            onOpen={(row) => {
                              onInspectSideChat?.(row.id);
                            }}
                          />
                        </div>
                      )}
                      {entry.kind === 'side-question-fold' && (
                        <div className="mt-3">
                          <SideQuestionFoldRow
                            data={entry.row}
                            onOpen={(row) => {
                              onInspectSideChat?.(row.id);
                            }}
                          />
                        </div>
                      )}
                      {entry.kind === 'draft' && (
                        <div className="mt-3">
                          <DraftView
                            sessionId={sessionId}
                            draft={entry.draft}
                            startedAt={runStartedAt(steps, entry.draft.runId)}
                            noiseLevel={noiseLevel}
                          />
                        </div>
                      )}
                      {entry.kind === 'live-approval' && (
                        <div
                          data-testid="transcript-anchored-approval"
                          data-approval-id={entry.approval.id}
                          data-decision-anchor-id={
                            entry.approval.kind === 'choice'
                              ? entry.approval.id
                              : undefined
                          }
                          className="mt-3"
                        >
                          <ApprovalCallCard
                            approvalId={entry.approval.id}
                            tool={approvalToolOf(entry.approval)}
                            args={approvalArgumentsOf(entry.approval)}
                            workItemTitle={
                              workItemTitleByApprovalId.get(
                                entry.approval.id,
                              ) ?? null
                            }
                            highlighted={
                              highlightedApprovalId === entry.approval.id
                            }
                            shortcutsAllowed={
                              !hasSecuritySurfaceInSession &&
                              activeShortcutApprovalId === entry.approval.id
                            }
                          />
                        </div>
                      )}
                      {entry.kind === 'superseded-choices' &&
                        entry.items.length > 0 && (
                          <div className="mt-2">
                            {entry.items.length === 1 &&
                            entry.items[0]?.state === 'voided' ? (
                              <InSessionDecisionCard
                                question={entry.items[0].question}
                                state="voided"
                                workItemId={entry.items[0].workItemId}
                                inboxId={entry.items[0].id}
                                onOpenDeck={() => {
                                  const single = entry.items[0];
                                  if (!single) return;
                                  openWorkItemDetailInSidebar(
                                    single.workItemId,
                                    single.id,
                                  );
                                }}
                              />
                            ) : (
                              <InSessionDecisionCard
                                question={entry.items[0]?.question ?? ''}
                                state="superseded"
                                supersededItems={entry.items}
                                onOpenSupersededItem={(item) => {
                                  openWorkItemDetailInSidebar(
                                    item.workItemId,
                                    item.id,
                                  );
                                }}
                              />
                            )}
                          </div>
                        )}
                      {entry.kind === 'browser-handoff' &&
                        (() => {
                          const h = entry.handoff;
                          const isDownload = isDownloadHandoffEvent(h);
                          const domain = extractHandoffDomain(h);
                          const botName =
                            h.initiated_by_bot_name
                              ?.trim()
                              .replace(/^@+/, '') || '';
                          const triggerAction =
                            h.trigger_action?.trim() ||
                            (isDownload ? 'download' : '');
                          const reasonPhrase = resolveHandoffReasonLabel(
                            h,
                            lang,
                          );
                          const sizeLabel = formatDownloadBytes(h.size_bytes);
                          return (
                            <div
                              data-testid="transcript-browser-handoff-row"
                              data-browser-tab-id={h.browser_tab_id}
                              className="security-surface mt-3 flex min-w-0 items-center justify-between gap-2.5 px-3 py-2 text-xs"
                            >
                              <div className="flex min-w-0 flex-1 items-start gap-2">
                                <span
                                  aria-hidden
                                  className="mt-1.5 size-[7px] shrink-0 rounded-full bg-warning-dot"
                                />
                                <div className="min-w-0 flex-1 space-y-0.5">
                                  <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
                                    <span className="shrink-0 font-semibold text-foreground">
                                      {isDownload
                                        ? pick({
                                            zh: '确认下载文件',
                                            en: 'Confirm file download',
                                          })
                                        : pick({
                                            zh: '需要人工接管浏览器',
                                            en: 'Browser handoff required',
                                          })}
                                    </span>
                                    {domain ? (
                                      <span className="truncate font-mono text-[11px] text-muted-foreground">
                                        {domain}
                                      </span>
                                    ) : null}
                                  </div>
                                  <div className="flex min-w-0 flex-wrap items-center gap-x-1.5 gap-y-0.5 text-muted-foreground">
                                    {botName ? (
                                      <>
                                        <span>
                                          {pick({ zh: '由', en: 'By' })}{' '}
                                          <span className="font-medium text-foreground">
                                            {botName}
                                          </span>{' '}
                                          {pick({ zh: '发起', en: '' })}
                                        </span>
                                        <span aria-hidden>·</span>
                                      </>
                                    ) : null}
                                    {triggerAction ? (
                                      <>
                                        <span className="inline-flex items-center gap-1">
                                          <span>
                                            {pick({
                                              zh: '动作:',
                                              en: 'Action:',
                                            })}
                                          </span>
                                          <code className="rounded bg-muted px-1 py-0.25 font-mono text-[11px] text-foreground">
                                            {triggerAction}
                                          </code>
                                        </span>
                                        <span aria-hidden>·</span>
                                      </>
                                    ) : null}
                                    {isDownload && h.filename ? (
                                      <span className="truncate">
                                        <span className="font-medium text-foreground">
                                          {h.filename}
                                        </span>
                                        {sizeLabel ? ` ${sizeLabel}` : ''}
                                      </span>
                                    ) : (
                                      <span className="truncate">
                                        {pick({ zh: '原因: ', en: 'Reason: ' })}
                                        {reasonPhrase}
                                        {h.message?.trim() &&
                                        !/^[A-Z][A-Z0-9_]{2,}$/.test(
                                          h.message.trim(),
                                        ) &&
                                        h.message.trim() !== reasonPhrase
                                          ? ` · ${h.message.trim()}`
                                          : ''}
                                      </span>
                                    )}
                                  </div>
                                </div>
                              </div>
                              <button
                                type="button"
                                data-testid="transcript-browser-handoff-open-btn"
                                onClick={() => {
                                  handleOpenBrowserHandoff(h);
                                }}
                                className="inline-flex h-6 shrink-0 cursor-pointer items-center gap-1 rounded-[6px] border border-border bg-popover px-2 text-2xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                              >
                                <span>
                                  {pick({
                                    zh: '打开内置浏览器',
                                    en: 'Open browser',
                                  })}
                                </span>
                                <ArrowUpRight
                                  aria-hidden
                                  className="size-3 shrink-0"
                                />
                              </button>
                            </div>
                          );
                        })()}
                      {entry.kind === 'run-error' && (
                        <div className="mt-3">
                          <RunErrorCard
                            errorCode={entry.error.code}
                            errorMessage={entry.error.message}
                            origin={entry.error.origin}
                            retryable={entry.error.retryable}
                            retryAfterSeconds={entry.error.retryAfterSeconds}
                            hint={entry.error.hint}
                            requestId={entry.error.requestId}
                            traceId={entry.error.traceId}
                            onRetry={onRetryRun}
                            at={entry.error.at}
                          />
                        </div>
                      )}
                      {entry.kind === 'outgoing' && (
                        <div className="mt-8">
                          <PendingMessage
                            item={entry.item}
                            browserCommentsOpen={
                              openCommentsTarget?.clientId ===
                              entry.item.clientId
                            }
                            onBrowserCommentsOpenChange={(nextOpen) => {
                              setOpenCommentsTarget((prev) => {
                                if (nextOpen) {
                                  return {
                                    clientId: entry.item.clientId,
                                    inputId: entry.item.inputId ?? undefined,
                                  };
                                }
                                return prev?.clientId === entry.item.clientId
                                  ? null
                                  : prev;
                              });
                            }}
                          />
                        </div>
                      )}
                    </TranscriptErrorBoundary>
                  </div>
                );
              })}
            </div>
          )}
          {running && !hasActiveTraceOrDraftContent && (
            <ActivityLine
              startedAt={runStartedAt(steps, runningRunId)}
              waiting={
                effectiveOpenRun !== runningRunId && liveTurnKey === null
              }
              streaming={streaming}
            />
          )}
        </div>
      </div>

      <SelectionActionToolbar
        containerRef={scrollerRef}
        onQuote={handleSelectionQuote}
        onSideQuestion={handleSelectionSideQuestion}
      />

      {showTurnRail && (
        <TurnRail
          items={turnRailItems}
          activeIndex={Math.min(activeTurnIdx, turnRailItems.length - 1)}
          onJump={handleJumpToTurn}
        />
      )}

      {showJump && (
        <button
          type="button"
          aria-label={pick({
            zh: '滚动到最新内容',
            en: 'Scroll to latest',
          })}
          onClick={() => {
            toBottom(true);
          }}
          className="absolute right-8 bottom-4 flex size-8 items-center justify-center rounded-full border border-border bg-popover text-muted-foreground shadow-lg transition-colors duration-[150ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ArrowDown className="size-4" />
          {running && <Breathing className="absolute -top-0.5 -right-0.5" />}
        </button>
      )}
    </div>
  );
}

/** 单个对话轮次视图（包以 React.memo，配合稳定 props 确保历史已完成轮次在流式吐字期间零重渲染）。 */
const MemoTurnView = memo(TurnView);

function TurnView({
  sessionId,
  turn,
  hasPrevTurn,
  runningRunId,
  openRun,
  liveDraft = null,
  noiseLevel,
  pendingApprovalIds,
  pendingChoiceApprovalIds,
  workItemTitleByApprovalId,
  highlightedApprovalId,
  activeShortcutApprovalId,
  highlightedStepKey,
  placementAfter,
  clockNow,
  sentReplies,
  onRequestRewind,
  onEditAndFork,
  onRetryRun,
  nativeRewindSupported,
  running,
  branchGroupsByNodeId,
  onSelectBranch,
  onReply,
  onJumpToStep,
  onInspectSideChat,
  openCommentsTarget,
  deliveredClientByInputId,
  turnChangedFiles,
  isLatestChangedTurn,
  worktrees,
  worktreeId,
  onOwnerCommentsOpenChange,
}: {
  sessionId: string;
  turn: Turn;
  hasPrevTurn: boolean;
  runningRunId: string | null;
  openRun: string | null;
  liveDraft?: Draft | null;
  noiseLevel: ProcessNoiseLevel;
  pendingApprovalIds: ReadonlySet<string>;
  pendingChoiceApprovalIds: ReadonlySet<string>;
  workItemTitleByApprovalId: ReadonlyMap<string, string>;
  highlightedApprovalId: string | null;
  activeShortcutApprovalId: string | null;
  highlightedStepKey: string | null;
  placementAfter: Map<string, OutboxRow[]>;
  clockNow: number;
  sentReplies?: Record<string, ReplyQuote>;
  onRequestRewind?: (step: Extract<Step, { kind: 'owner' }>) => void;
  onEditAndFork?: (step: Extract<Step, { kind: 'owner' }>) => void;
  onRetryRun?: () => void;
  nativeRewindSupported: boolean;
  running: boolean;
  branchGroupsByNodeId?: ReadonlyMap<string, SessionBranchGroup>;
  onSelectBranch?: (sessionId: string) => void;
  onReply?: (quote: ReplyQuote) => void;
  onJumpToStep: (stepKey: string) => void;
  onInspectSideChat?: (sideChatId: string) => void;
  openCommentsTarget: OpenBrowserCommentsTarget | null;
  deliveredClientByInputId: Record<string, string>;
  turnChangedFiles: readonly ChangedFileItem[];
  isLatestChangedTurn: boolean;
  worktrees: readonly Pick<Worktree, 'id' | 'path'>[];
  worktreeId?: string | null;
  onOwnerCommentsOpenChange: (
    step: Extract<Step, { kind: 'owner' }>,
    open: boolean,
  ) => void;
}) {
  const { pick } = useI18n();
  const durationMs = useMemo(() => turnDurationMs(turn), [turn]);
  const isTurnLive = useMemo(
    () => isTurnLiveForRun(turn, runningRunId, openRun),
    [openRun, runningRunId, turn],
  );
  const activeLiveDraft =
    isTurnLive && liveDraft && !liveDraft.ended && liveDraft.items.length > 0
      ? liveDraft
      : null;
  const hasPendingApproval = useMemo(() => {
    for (const step of turn.steps) {
      if (step.kind !== 'tools') continue;
      for (const call of step.calls) {
        const aprId = approvalIdOf(call.metadata);
        if (aprId !== null && pendingApprovalIds.has(aprId)) return true;
      }
    }
    return false;
  }, [pendingApprovalIds, turn.steps]);
  const segments = useMemo(
    () =>
      buildTurnTimelineSegments(turn.steps, {
        durationMs,
        live: isTurnLive,
        hasPendingApproval,
        liveDraft: activeLiveDraft,
      }),
    [activeLiveDraft, durationMs, hasPendingApproval, isTurnLive, turn.steps],
  );
  const emittedOutboxKeys = new Set<string>();
  const takeOutboxRows = (keys: readonly string[]): OutboxRow[] => {
    const rows: OutboxRow[] = [];
    for (const key of keys) {
      if (emittedOutboxKeys.has(key)) continue;
      emittedOutboxKeys.add(key);
      const attached = placementAfter.get(key);
      if (attached) rows.push(...attached);
    }
    return rows;
  };

  // 整个活态 State A 周期内（isTurnLive === true）保持尾部活态助手区（活态时间线 + 流式正文）的 data-draft 包裹稳定，
  // 避免每次 tool.finished 刷空 liveDraft 时触发 ProcessTimeline 父节点切换与卸载重挂抖动；run.ended 后自动退场。
  let liveGroupStartIndex = -1;
  if (isTurnLive) {
    let liveTimelineIdx = -1;
    for (let idx = segments.length - 1; idx >= 0; idx -= 1) {
      const seg = segments[idx];
      if (seg?.kind === 'timeline' && seg.model.live) {
        liveTimelineIdx = idx;
        break;
      }
    }
    const firstLiveTextIdx = segments.findIndex(
      (seg) => seg.kind === 'live-text',
    );
    if (liveTimelineIdx >= 0 && firstLiveTextIdx >= 0) {
      liveGroupStartIndex = Math.min(liveTimelineIdx, firstLiveTextIdx);
    } else if (liveTimelineIdx >= 0) {
      liveGroupStartIndex = liveTimelineIdx;
    } else if (firstLiveTextIdx >= 0) {
      liveGroupStartIndex = firstLiveTextIdx;
    }
  }

  const renderSegment = (
    segment: TurnRenderSegment,
    isFirstInParent: boolean,
    prevSegment?: TurnRenderSegment,
  ): ReactNode => {
    const wrapSegment = (key: string, node: ReactNode): ReactNode => (
      <TranscriptErrorBoundary
        key={key}
        resetKey={`${sessionId}:${turn.key}:${key}`}
      >
        {node}
      </TranscriptErrorBoundary>
    );

    if (segment.kind === 'timeline') {
      const outboxRows = takeOutboxRows(segment.sourceStepKeys);
      return wrapSegment(
        segment.key,
        <div className={cn(!isFirstInParent && 'mt-3')}>
          <ProcessTimeline
            sessionId={sessionId}
            timelineKey={segment.timelineKey}
            model={segment.model}
            noiseLevel={noiseLevel}
          />
          {outboxRows.map((row) => (
            <div key={`outbox:${row.id}`} className="mt-3">
              <OutboxItem row={row} now={clockNow} />
            </div>
          ))}
        </div>,
      );
    }

    if (segment.kind === 'live-text') {
      return wrapSegment(
        segment.key,
        <div
          className={cn(
            !isFirstInParent && 'mt-3',
            'w-full max-w-full min-w-0 text-[14px] leading-[1.68] text-foreground',
          )}
        >
          <Markdown text={segment.text} streaming draft sessionId={sessionId} />
        </div>,
      );
    }

    if (segment.kind === 'approval') {
      const approvalId = approvalIdOf(segment.call.metadata);
      const outboxRows = takeOutboxRows([segment.sourceStepKey]);
      if (approvalId === null) return null;
      const isPendingChoice = pendingChoiceApprovalIds.has(approvalId);
      return wrapSegment(
        segment.key,
        <div
          data-decision-anchor-id={isPendingChoice ? approvalId : undefined}
          className={cn(!isFirstInParent && 'mt-3')}
        >
          <ApprovalCallCard
            approvalId={approvalId}
            tool={segment.call.name}
            args={segment.call.arguments}
            workItemTitle={workItemTitleByApprovalId.get(approvalId) ?? null}
            highlighted={highlightedApprovalId === approvalId}
            shortcutsAllowed={activeShortcutApprovalId === approvalId}
          />
          {outboxRows.map((row) => (
            <div key={`outbox:${row.id}`} className="mt-3">
              <OutboxItem row={row} now={clockNow} />
            </div>
          ))}
        </div>,
      );
    }

    if (segment.kind === 'activities') {
      const outboxRows = takeOutboxRows(segment.steps.map((step) => step.key));
      return wrapSegment(
        segment.key,
        <div className={cn(!isFirstInParent && 'mt-2.5')}>
          <SessionActivityRunGroup steps={segment.steps} />
          {outboxRows.map((row) => (
            <div key={`outbox:${row.id}`} className="mt-3">
              <OutboxItem row={row} now={clockNow} />
            </div>
          ))}
        </div>,
      );
    }

    if (segment.kind === 'delegations') {
      const outboxRows = takeOutboxRows(segment.steps.map((step) => step.key));
      return wrapSegment(
        segment.key,
        <div className={cn(!isFirstInParent && 'mt-3')}>
          <DelegationStreamGroup steps={segment.steps} />
          {outboxRows.map((row) => (
            <div key={`outbox:${row.id}`} className="mt-3">
              <OutboxItem row={row} now={clockNow} />
            </div>
          ))}
        </div>,
      );
    }

    const { step } = segment;
    const isCompactWorkItemChain =
      !isFirstInParent &&
      step.kind === 'work_item.notice' &&
      prevSegment?.kind === 'step' &&
      prevSegment.step.kind === 'work_item.notice';
    const matchedReply =
      step.kind === 'owner' && sentReplies
        ? sentReplies[step.input.body.trim()]
        : undefined;
    return wrapSegment(
      step.key,
      <div
        className={cn(
          !isFirstInParent && (isCompactWorkItemChain ? 'mt-1' : 'mt-3'),
        )}
      >
        <StepView
          step={step}
          sessionId={sessionId}
          open={step.kind === 'run.started' && step.runId === openRun}
          noiseLevel={noiseLevel}
          highlighted={highlightedStepKey === step.key}
          replyQuote={matchedReply}
          onRequestRewind={onRequestRewind}
          onEditAndFork={onEditAndFork}
          onRetryRun={onRetryRun}
          nativeRewindSupported={nativeRewindSupported}
          running={running}
          branchGroup={
            step.kind === 'owner' && branchGroupsByNodeId
              ? ((step.parentNodeId
                  ? branchGroupsByNodeId.get(step.parentNodeId)
                  : undefined) ??
                (step.nodeId
                  ? branchGroupsByNodeId.get(step.nodeId)
                  : undefined))
              : undefined
          }
          onSelectBranch={onSelectBranch}
          onReply={onReply}
          onJumpToStep={onJumpToStep}
          onInspectSideChat={onInspectSideChat}
          browserCommentsOpen={
            step.kind === 'owner'
              ? matchesOwnerCommentsTarget(
                  openCommentsTarget,
                  step,
                  deliveredClientByInputId,
                )
              : undefined
          }
          onBrowserCommentsOpenChange={
            step.kind === 'owner'
              ? (nextOpen) => {
                  onOwnerCommentsOpenChange(step, nextOpen);
                }
              : undefined
          }
        />
        {takeOutboxRows([step.key]).map((row) => (
          <div key={`outbox:${row.id}`} className="mt-3">
            <OutboxItem row={row} now={clockNow} />
          </div>
        ))}
      </div>,
    );
  };

  return (
    <div
      data-turn-key={turn.key}
      className={cn('group/turn flex flex-col', hasPrevTurn && 'mt-8')}
    >
      {liveGroupStartIndex < 0 ? (
        segments.map((segment, segIndex) =>
          renderSegment(
            segment,
            segIndex === 0,
            segIndex > 0 ? segments[segIndex - 1] : undefined,
          ),
        )
      ) : (
        <>
          {segments
            .slice(0, liveGroupStartIndex)
            .map((segment, segIndex) =>
              renderSegment(
                segment,
                segIndex === 0,
                segIndex > 0 ? segments[segIndex - 1] : undefined,
              ),
            )}
          <div
            data-draft
            aria-busy="true"
            aria-label={pick({
              zh: '正在输出的回答',
              en: 'Streaming response',
            })}
            role="group"
            className={cn('flex flex-col', liveGroupStartIndex > 0 && 'mt-3')}
          >
            {segments
              .slice(liveGroupStartIndex)
              .map((segment, offset) =>
                renderSegment(
                  segment,
                  offset === 0,
                  offset > 0
                    ? segments[liveGroupStartIndex + offset - 1]
                    : undefined,
                ),
              )}
          </div>
        </>
      )}
      {turnChangedFiles.length > 0 && (
        <ChangedFilesCard
          files={turnChangedFiles}
          defaultExpanded={isLatestChangedTurn && turnChangedFiles.length <= 6}
          worktrees={worktrees}
          worktreeId={worktreeId}
          sessionId={sessionId}
        />
      )}
    </div>
  );
}

/**
 * 把步骤归并为完整对话轮次（`Turn`）：
 * - 真实调度链路先写用户 `owner`，随后写入 `run.started` 与助手正文/工具/`run.ended`；
 * - 通过 `afterOwner` 将紧跟在单条 `owner` 后的 `run.started` 并入同一 Turn，
 *   同时兼容历史 `run.started -> owner`（`afterStart`）顺序，确保 TurnRail 灰色摘要与单轮文件快照归属同一轮。
 */
function groupTurns(steps: readonly Step[]): Turn[] {
  const turns: Turn[] = [];
  for (const step of steps) {
    const last = turns[turns.length - 1];
    const lastOnlyWorkItemNotices =
      last !== undefined &&
      last.steps.length > 0 &&
      last.steps.every((s) => s.kind === 'work_item.notice');
    const afterStart =
      last?.steps.length === 1 && last.steps[0]?.kind === 'run.started';
    const afterOwner =
      last !== undefined &&
      step.kind === 'run.started' &&
      ((last.steps.length === 1 && last.steps[0]?.kind === 'owner') ||
        lastOnlyWorkItemNotices);
    const coalesceWorkItemNotice =
      step.kind === 'work_item.notice' && lastOnlyWorkItemNotices;
    if (afterOwner || coalesceWorkItemNotice) {
      last.steps.push(step);
    } else if (step.kind === 'run.started' || (step.turn && !afterStart)) {
      turns.push({ key: step.key, steps: [step] });
    } else if (!last) {
      turns.push({ key: 'lead', steps: [step] });
    } else {
      last.steps.push(step);
    }
  }
  return turns;
}

function runStartedAt(
  steps: readonly Step[],
  runId: string | null,
): string | null {
  for (let index = steps.length - 1; index >= 0; index--) {
    const step = steps[index];
    if (step?.kind === 'run.started' && step.runId === runId) return step.at;
  }
  return null;
}
