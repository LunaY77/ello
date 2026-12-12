import { useQueryClient } from '@tanstack/react-query';
import { useVirtualizer } from '@tanstack/react-virtual';
import { ArrowDown, GitFork } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { Streamdown } from 'streamdown';

import { visibleDrafts } from '../../model/drafts';
import {
  collectRenderedApprovalIds,
  selectUnrenderedSessionApprovals,
} from '../../model/live-approvals';
import { placeOutbox, type OutboxRow } from '../../model/outbox-placement';
import {
  buildSteps,
  type DelegationStep,
  type Step,
  type StepsResult,
} from '../../model/steps';
import {
  observeVirtualRect,
  useStickyScroll,
} from '../../model/use-sticky-scroll';
import type { TranscriptState as TranscriptData } from '../../model/use-transcript';

import { ChangedFilesCard, type ChangedFileItem } from './ChangedFilesCard';
import { DelegationStreamGroup } from './Delegation';
import { extractDeliverables } from './deliverables';
import { DraftView } from './DraftView';
import { MergedSideChatNotice } from './MergedSideChatNotice';
import { OutboxItem } from './OutboxItem';
import { PendingMessage } from './PendingMessage';
import { ProcessTrace, type ProcessStep } from './ProcessTrace';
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
import { TurnRail, type TurnRailItem } from './TurnRail';

import { Breathing } from '@/components/status';
import {
  ApprovalCallCard,
  approvalArgumentsOf,
  approvalToolOf,
  useWatchApprovals,
} from '@/features/approvals';
import { queryKeys, useWorktreeGitDiff } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { useNow } from '@/hooks/use-now';
import type { Session, SessionBranchGroup } from '@/lib/api';
import { draftKey, getComposerDraftsActions } from '@/store/composer-drafts';
import { type Outgoing, useDeliveredClientMap } from '@/store/connection';
import { getPrefsActions } from '@/store/prefs';
import {
  EMPTY_STREAM_RUN_ERRORS,
  type StreamBuffer as Draft,
  type StreamRunError,
} from '@/store/stream-buffer';
import { getWorkbenchActions } from '@/store/workbench';
import { cn } from '@/utils/cn';

const NO_DRAFTS: readonly Draft[] = [];
const NO_RUN_ERRORS: readonly StreamRunError[] = EMPTY_STREAM_RUN_ERRORS;
const NO_OUTBOX: readonly OutboxRow[] = [];
const NO_MERGED: readonly MergedSideChatReceipt[] = [];
const NO_PROMOTED: readonly SideChatTurn[] = [];
const INITIAL_RECT = { width: 800, height: 600 };

export interface TranscriptJumpHandle {
  jumpToStep: (stepKey: string) => void;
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
}

interface Turn {
  key: string;
  steps: Step[];
}

type TurnSegment =
  | { kind: 'step'; step: Step; index: number }
  | {
      kind: 'process';
      key: string;
      steps: ProcessStep[];
      firstIndex: number;
    }
  | {
      kind: 'delegations';
      key: string;
      steps: DelegationStep[];
      firstIndex: number;
    };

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
  | { kind: 'turn'; key: string; turn: Turn; hasPrevTurn: boolean }
  | { kind: 'tail-outbox'; key: string; row: OutboxRow }
  | { kind: 'merged-side-chat'; key: string; receipt: MergedSideChatReceipt }
  | { kind: 'promoted-turns'; key: string; turns: readonly SideChatTurn[] }
  | { kind: 'draft'; key: string; draft: Draft }
  | { kind: 'run-error'; key: string; error: StreamRunError }
  | { kind: 'outgoing'; key: string; item: Outgoing };

function prefersReducedMotion(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-reduced-motion: reduce)').matches
  );
}

/** 将同一轮次内连续的 `reasoning`/`tools` 归并为 `ProcessTrace`，连续 `delegation` 归并为无框流式派发轨。 */
function segmentTurnSteps(steps: readonly Step[]): TurnSegment[] {
  const segments: TurnSegment[] = [];
  let i = 0;
  while (i < steps.length) {
    const step = steps[i];
    if (!step) {
      i += 1;
      continue;
    }
    if (step.kind === 'reasoning' || step.kind === 'tools') {
      const grouped: ProcessStep[] = [step];
      const firstIndex = i;
      let j = i + 1;
      while (j < steps.length) {
        const next = steps[j];
        if (next && (next.kind === 'reasoning' || next.kind === 'tools')) {
          grouped.push(next);
          j += 1;
        } else {
          break;
        }
      }
      segments.push({
        kind: 'process',
        key: `${step.key}:proc`,
        steps: grouped,
        firstIndex,
      });
      i = j;
    } else if (step.kind === 'delegation') {
      const grouped: DelegationStep[] = [step];
      const firstIndex = i;
      let j = i + 1;
      while (j < steps.length) {
        const next = steps[j];
        if (next && next.kind === 'delegation') {
          grouped.push(next);
          j += 1;
        } else {
          break;
        }
      }
      segments.push({
        kind: 'delegations',
        key: `${step.key}:del`,
        steps: grouped,
        firstIndex,
      });
      i = j;
    } else {
      segments.push({ kind: 'step', step, index: i });
      i += 1;
    }
  }
  return segments;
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
  drafts = NO_DRAFTS,
  runErrors = NO_RUN_ERRORS,
  outbox = NO_OUTBOX,
  noiseLevel = 'show_all',
  topNotice,
  mergedSideChats = NO_MERGED,
  onInspectSideChat,
  promotedTurns = NO_PROMOTED,
  sentReplies,
  onRequestRewind,
  onEditAndFork,
  nativeRewindSupported = true,
  branchGroupsByNodeId,
  onSelectBranch,
  onReply,
  jumpHandleRef,
  worktreeId,
  emptyState,
}: Props) {
  const { t, pick } = useI18n();
  const queryClient = useQueryClient();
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
      ),
    [approvals.pending.items, renderedApprovalIds, sessionId],
  );
  const shownDrafts = useMemo(
    () => visibleDrafts(drafts, transcript.records),
    [drafts, transcript.records],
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

  const turns = useMemo(() => groupTurns(steps), [steps]);

  // 会话底部 ChangedFilesCard：优先读绑定 Worktree 的真实 git diff（uncommitted），无绑定时回退聚合写文件工具调用
  const gitDiffQuery = useWorktreeGitDiff(
    worktreeId ?? null,
    { scope: 'uncommitted', include_hunks: false },
    Boolean(worktreeId && !running && turns.length > 0),
  );
  const completedRunsCount = useMemo(
    () => steps.filter((step) => step.kind === 'run.ended').length,
    [steps],
  );
  const prevRunningRef = useRef(running);
  const prevCompletedRunsRef = useRef(completedRunsCount);
  useEffect(() => {
    const runJustFinished = prevRunningRef.current && !running;
    const newRunEnded =
      completedRunsCount > prevCompletedRunsRef.current && !running;
    if ((runJustFinished || newRunEnded) && worktreeId) {
      void gitDiffQuery.refetch();
    }
    prevRunningRef.current = running;
    prevCompletedRunsRef.current = completedRunsCount;
  }, [completedRunsCount, gitDiffQuery, running, worktreeId]);

  const changedFiles = useMemo<ChangedFileItem[]>(() => {
    if (turns.length === 0) return [];
    const diffFiles = gitDiffQuery.data?.files;
    if (worktreeId && diffFiles && diffFiles.length > 0) {
      return diffFiles.map((entry) => ({
        path: entry.path,
        added: entry.added,
        deleted: entry.deleted,
      }));
    }
    if (worktreeId && gitDiffQuery.isSuccess) {
      return [];
    }
    // 无绑定 Git Worktree 或离线场景：仅聚合已成功的写文件工具调用，绝不混入 read 或正文提及路径
    const allToolCalls = steps.flatMap((step) =>
      step.kind === 'tools' ? step.calls : [],
    );
    if (allToolCalls.length === 0) return [];
    return extractDeliverables({ toolCalls: allToolCalls }).map((item) => ({
      path: item.path,
    }));
  }, [
    gitDiffQuery.data?.files,
    gitDiffQuery.isSuccess,
    steps,
    turns.length,
    worktreeId,
  ]);
  const entries = useMemo<VirtualEntry[]>(() => {
    const list: VirtualEntry[] = [];
    for (const row of placement.leading) {
      list.push({ kind: 'leading-outbox', key: `outbox:${row.id}`, row });
    }
    turns.forEach((turn, idx) => {
      list.push({
        kind: 'turn',
        key: turn.key,
        turn,
        hasPrevTurn: idx > 0,
      });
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
    for (const receipt of mergedSideChats) {
      list.push({
        kind: 'merged-side-chat',
        key: `merged:${receipt.id}`,
        receipt,
      });
    }
    for (const draft of shownDrafts) {
      list.push({ kind: 'draft', key: `draft:${draft.id}`, draft });
    }
    for (const err of unpersistedRunErrors) {
      list.push({
        kind: 'run-error',
        key: `run-error:${err.runId}:${err.seq}`,
        error: err,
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
    promotedTurns,
    sessionId,
    mergedSideChats,
    shownDrafts,
    unpersistedRunErrors,
    outgoing,
    deliveredInputIds,
  ]);

  const turnRailItems = useMemo<TurnRailItem[]>(() => {
    const stripMd = (raw: string): string =>
      raw
        .replace(/```[\s\S]*?```/g, ' ')
        .replace(/::ello-visual\{[^}]*\}/g, ' ')
        .replace(/!\[([^\]]*)\]\([^)]*\)/g, '$1')
        .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
        .replace(/^#{1,6}\s+/gm, '')
        .replace(/^>\s?/gm, '')
        .replace(/[`*_~]+/g, '')
        .replace(/\s+/g, ' ')
        .trim();

    const items: TurnRailItem[] = [];
    entries.forEach((entry, entryIndex) => {
      if (entry.kind !== 'turn') return;
      const ownerStep = entry.turn.steps.find((step) => step.kind === 'owner');
      if (!ownerStep) return;
      const preview = stripMd(ownerStep.input.body).slice(0, 120) || '…';
      const assistantTexts = entry.turn.steps
        .filter(
          (step): step is Extract<Step, { kind: 'text' }> =>
            step.kind === 'text' && step.text.trim().length > 0,
        )
        .map((step) => stripMd(step.text))
        .filter(Boolean);
      const assistantSummary = assistantTexts.length
        ? assistantTexts.join(' ').slice(0, 240)
        : undefined;
      items.push({
        key: entry.key,
        entryIndex,
        turnNumber: items.length + 1,
        preview,
        assistantSummary,
      });
    });
    return items;
  }, [entries]);

  const loadOlder = useCallback(() => {
    void transcript.loadOlder();
  }, [transcript]);

  const scrollerRef = useRef<HTMLDivElement>(null);
  const highlightTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const [activeTurnIdx, setActiveTurnIdx] = useState(0);
  const [highlightedStepKey, setHighlightedStepKey] = useState<string | null>(
    null,
  );

  useEffect(() => {
    return () => {
      if (highlightTimerRef.current) clearTimeout(highlightTimerRef.current);
    };
  }, []);

  const virtualizer = useVirtualizer({
    count: entries.length,
    getScrollElement: () => scrollerRef.current,
    estimateSize: () => 120,
    overscan: 6,
    initialRect: INITIAL_RECT,
    observeElementRect: observeVirtualRect,
    getItemKey: (index) => entries[index]?.key ?? index,
  });

  const { showJump, toBottom, onScroll } = useStickyScroll({
    scrollerRef,
    sessionId,
    itemCount: entries.length + liveApprovals.length,
    firstKey: entries[0]?.key ?? null,
    contentVersion: `${virtualizer.getTotalSize()}:${running}:${liveApprovals.length}`,
    canLoadOlder,
    onLoadOlder: loadOlder,
  });

  const handleJumpToTurn = useCallback(
    (item: TurnRailItem) => {
      const targetIdx = turnRailItems.findIndex(
        (tItem) => tItem.key === item.key,
      );
      if (targetIdx >= 0) setActiveTurnIdx(targetIdx);
      try {
        virtualizer.scrollToIndex(item.entryIndex, {
          align: 'start',
          behavior: prefersReducedMotion() ? 'auto' : 'smooth',
        });
      } catch {
        // jsdom 环境降级
      }
    },
    [turnRailItems, virtualizer],
  );

  const jumpToStep = useCallback(
    (stepKey: string) => {
      const entryIndex = entries.findIndex(
        (entry) =>
          entry.kind === 'turn' &&
          entry.turn.steps.some((step) => step.key === stepKey),
      );
      if (entryIndex >= 0) {
        try {
          virtualizer.scrollToIndex(entryIndex, {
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
    [entries, virtualizer],
  );

  useEffect(() => {
    if (!jumpHandleRef) return;
    jumpHandleRef.current = { jumpToStep };
    return () => {
      jumpHandleRef.current = null;
    };
  }, [jumpHandleRef, jumpToStep]);

  const handleScroll = useCallback(() => {
    onScroll();
    if (turnRailItems.length === 0) return;
    const visible = virtualizer.getVirtualItems();
    const firstVisibleIndex = visible[0]?.index ?? 0;
    let active = 0;
    for (let i = 0; i < turnRailItems.length; i += 1) {
      const railItem = turnRailItems[i];
      if (railItem && railItem.entryIndex <= firstVisibleIndex) {
        active = i;
      }
    }
    setActiveTurnIdx(active);
  }, [onScroll, turnRailItems, virtualizer]);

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

      getPrefsActions().setRightPanelOpen(true);
      getWorkbenchActions().openPanelTab({
        id: forkTabId,
        kind: 'fork',
        sourceSessionId: sessionId,
        sourceSeq: resolvedSeq,
        sourceNodeId: resolvedNodeId,
        botId: resolvedBotId ?? undefined,
        title: resolvedTitle,
        excerpt,
      });
    },
    [queryClient, sessionId, steps, t],
  );

  const empty = entries.length === 0 && liveApprovals.length === 0;
  const showTurnRail = !empty && turnRailItems.length > 0;
  return (
    <div className="@container relative min-h-0 flex-1">
      <div
        ref={scrollerRef}
        onScroll={handleScroll}
        role="log"
        aria-live="off"
        aria-label={pick({ zh: '对话', en: 'Transcript' })}
        className="h-full overflow-y-auto"
      >
        <div
          data-testid="transcript-content-column"
          className={cn(
            'mx-auto flex max-w-[calc(720rem/14+48rem/14)] flex-col px-6 pt-6 pb-8',
            showTurnRail && '@[440px]:pr-11',
          )}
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
              style={{
                height: `${virtualizer.getTotalSize()}px`,
                position: 'relative',
                width: '100%',
              }}
            >
              {virtualizer.getVirtualItems().map((virtualItem) => {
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
                    {entry.kind === 'leading-outbox' && (
                      <div className="mb-3">
                        <OutboxItem row={entry.row} now={clockNow} />
                      </div>
                    )}
                    {entry.kind === 'turn' && (
                      <TurnView
                        sessionId={sessionId}
                        turn={entry.turn}
                        hasPrevTurn={entry.hasPrevTurn}
                        openRun={effectiveOpenRun}
                        noiseLevel={noiseLevel}
                        highlightedStepKey={highlightedStepKey}
                        placementAfter={placement.after}
                        clockNow={clockNow}
                        sentReplies={sentReplies}
                        onRequestRewind={onRequestRewind}
                        onEditAndFork={onEditAndFork}
                        nativeRewindSupported={nativeRewindSupported}
                        running={running}
                        branchGroupsByNodeId={branchGroupsByNodeId}
                        onSelectBranch={onSelectBranch}
                        onReply={onReply}
                        onJumpToStep={jumpToStep}
                        openCommentsTarget={openCommentsTarget}
                        deliveredClientByInputId={deliveredClientByInputId}
                        onOwnerCommentsOpenChange={(step, nextOpen) => {
                          setOpenCommentsTarget((prev) => {
                            if (nextOpen) {
                              return {
                                stepKey: step.key,
                                inputId: step.inputId ?? undefined,
                              };
                            }
                            return matchesOwnerCommentsTarget(
                              prev,
                              step,
                              deliveredClientByInputId,
                            )
                              ? null
                              : prev;
                          });
                        }}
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
                        <MergedSideChatNotice
                          receipt={entry.receipt}
                          onInspectSideChat={onInspectSideChat}
                        />
                      </div>
                    )}
                    {entry.kind === 'draft' && (
                      <div className="mt-3">
                        <DraftView sessionId={sessionId} draft={entry.draft} />
                      </div>
                    )}
                    {entry.kind === 'run-error' && (
                      <div className="mt-3">
                        <RunErrorCard
                          errorCode={entry.error.code}
                          errorMessage={entry.error.message}
                          at={entry.error.at}
                        />
                      </div>
                    )}
                    {entry.kind === 'outgoing' && (
                      <div className="mt-8">
                        <PendingMessage
                          item={entry.item}
                          browserCommentsOpen={
                            openCommentsTarget?.clientId === entry.item.clientId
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
                  </div>
                );
              })}
            </div>
          )}
          {liveApprovals.length > 0 && (
            <div
              data-testid="transcript-live-approvals"
              className="mt-4 flex flex-col gap-3"
            >
              {liveApprovals.map((item) => (
                <ApprovalCallCard
                  key={item.id}
                  approvalId={item.id}
                  tool={approvalToolOf(item)}
                  args={approvalArgumentsOf(item)}
                />
              ))}
            </div>
          )}
          {!running && changedFiles.length > 0 && (
            <ChangedFilesCard files={changedFiles} />
          )}
          {running && (
            <ActivityLine
              startedAt={runStartedAt(steps, runningRunId)}
              waiting={effectiveOpenRun !== runningRunId}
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

function TurnView({
  sessionId,
  turn,
  hasPrevTurn,
  openRun,
  noiseLevel,
  highlightedStepKey,
  placementAfter,
  clockNow,
  sentReplies,
  onRequestRewind,
  onEditAndFork,
  nativeRewindSupported,
  running,
  branchGroupsByNodeId,
  onSelectBranch,
  onReply,
  onJumpToStep,
  openCommentsTarget,
  deliveredClientByInputId,
  onOwnerCommentsOpenChange,
}: {
  sessionId: string;
  turn: Turn;
  hasPrevTurn: boolean;
  openRun: string | null;
  noiseLevel: ProcessNoiseLevel;
  highlightedStepKey: string | null;
  placementAfter: Map<string, OutboxRow[]>;
  clockNow: number;
  sentReplies?: Record<string, ReplyQuote>;
  onRequestRewind?: (step: Extract<Step, { kind: 'owner' }>) => void;
  onEditAndFork?: (step: Extract<Step, { kind: 'owner' }>) => void;
  nativeRewindSupported: boolean;
  running: boolean;
  branchGroupsByNodeId?: ReadonlyMap<string, SessionBranchGroup>;
  onSelectBranch?: (sessionId: string) => void;
  onReply?: (quote: ReplyQuote) => void;
  onJumpToStep: (stepKey: string) => void;
  openCommentsTarget: OpenBrowserCommentsTarget | null;
  deliveredClientByInputId: Record<string, string>;
  onOwnerCommentsOpenChange: (
    step: Extract<Step, { kind: 'owner' }>,
    open: boolean,
  ) => void;
}) {
  const segments = useMemo(() => segmentTurnSteps(turn.steps), [turn.steps]);
  const durationMs = useMemo(() => turnDurationMs(turn), [turn]);
  const isTurnLive = turn.steps.some(
    (step) => step.kind === 'run.started' && step.runId === openRun,
  );

  return (
    <div
      data-turn-key={turn.key}
      className={cn('group/turn flex flex-col', hasPrevTurn && 'mt-8')}
    >
      {segments.map((segment, segIndex) => {
        if (segment.kind === 'process') {
          const outboxRows = segment.steps.flatMap(
            (step) => placementAfter.get(step.key) ?? [],
          );
          return (
            <div key={segment.key} className={cn(segIndex > 0 && 'mt-3')}>
              <ProcessTrace
                sessionId={sessionId}
                traceKey={segment.key}
                steps={segment.steps}
                noiseLevel={noiseLevel}
                durationMs={durationMs}
                live={isTurnLive}
              />
              {outboxRows.map((row) => (
                <div key={`outbox:${row.id}`} className="mt-3">
                  <OutboxItem row={row} now={clockNow} />
                </div>
              ))}
            </div>
          );
        }

        if (segment.kind === 'delegations') {
          const outboxRows = segment.steps.flatMap(
            (step) => placementAfter.get(step.key) ?? [],
          );
          return (
            <div key={segment.key} className={cn(segIndex > 0 && 'mt-3')}>
              <DelegationStreamGroup steps={segment.steps} />
              {outboxRows.map((row) => (
                <div key={`outbox:${row.id}`} className="mt-3">
                  <OutboxItem row={row} now={clockNow} />
                </div>
              ))}
            </div>
          );
        }

        const { step } = segment;
        const matchedReply =
          step.kind === 'owner' && sentReplies
            ? sentReplies[step.input.body.trim()]
            : undefined;
        return (
          <div key={step.key} className={cn(segIndex > 0 && 'mt-3')}>
            <StepView
              step={step}
              sessionId={sessionId}
              open={step.kind === 'run.started' && step.runId === openRun}
              noiseLevel={noiseLevel}
              highlighted={highlightedStepKey === step.key}
              replyQuote={matchedReply}
              onRequestRewind={onRequestRewind}
              onEditAndFork={onEditAndFork}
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
            {placementAfter.get(step.key)?.map((row) => (
              <div key={`outbox:${row.id}`} className="mt-3">
                <OutboxItem row={row} now={clockNow} />
              </div>
            ))}
          </div>
        );
      })}
    </div>
  );
}

/**
 * 把步骤切成段：任务开始，以及你的话、别的事件、续跑这类输入，各开始一段；紧跟在任务开始后面的输入
 * 留在那一段里，让“运行 · 开始”一行出现在它触发的输入上方。
 */
function groupTurns(steps: readonly Step[]): Turn[] {
  const turns: Turn[] = [];
  for (const step of steps) {
    const last = turns[turns.length - 1];
    const afterStart =
      last?.steps.length === 1 && last.steps[0]?.kind === 'run.started';
    if (step.kind === 'run.started' || (step.turn && !afterStart))
      turns.push({ key: step.key, steps: [step] });
    else if (!last) turns.push({ key: 'lead', steps: [step] });
    else last.steps.push(step);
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
