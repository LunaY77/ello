import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  ArrowRightLeft,
  ArrowUpRight,
  CornerDownRight,
  Plus,
} from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { ownerHistory } from '../model/history';
import { resolveSessionContext } from '../model/session-meta';
import { buildSteps, type Step } from '../model/steps';
import { useTranscript } from '../model/use-transcript';

import { Composer } from './composer/Composer';
import {
  LiveDelegationPill,
  mapApiDelegationToLiveItem,
  type LiveDelegationItem,
} from './delegation';
import { EmptySessionOwnerPicker } from './EmptySessionOwnerPicker';
import { SessionFrame, TranscriptSkeleton } from './SessionFrame';
import { MemoryTidyReceipt } from './transcript/MemoryTidyReceipt';
import { ReplyQuoteBar } from './transcript/ReplyQuoteBar';
import {
  ResumeBanner,
  type FallbackModelOption,
} from './transcript/ResumeBanner';
import { RewindDialog } from './transcript/RewindDialog';
import { RewindRestoreBanner } from './transcript/RewindRestoreBanner';
import {
  bindSideChatHostSignal,
  getSideChatState,
  useSideChatStore,
} from './transcript/side-chat-store';
import {
  Transcript,
  type AnchoredSideQuestionFoldRowData,
  type PendingDecisionVisibility,
  type TranscriptJumpHandle,
} from './transcript/Transcript';
import {
  countDiscardedAfter,
  detectFileChangesAfter,
  executeSafeRewind,
  restoreRewindById,
} from './transcript/transcript-rewind';
import {
  getTranscriptState,
  resolveAuthRequiredFailure,
  useTranscriptStore,
  type HandoffStrategy,
  type MemoryTidyRun as TranscriptMemoryTidyRun,
} from './transcript/transcript-state';

import { announce } from '@/components/announcer';
import { Button } from '@/components/ui/button';
import {
  ApprovalCallCard,
  ScrolledAwayDecisionPill,
  SessionTasksBar,
  approvalArgumentsOf,
  approvalToolOf,
  extractLinkedWorkItemId,
  openWorkItemDetailInSidebar,
  resolveChoiceSemanticState,
  type SessionTaskEntry,
  type SessionTaskStatus,
} from '@/features/approvals';
import {
  ConnectionBanner,
  queryKeys,
  useBotMemoryTidyRuns,
  useBots,
  useHarnesses,
  useInbox,
  usePrimaryWorktreeId,
  useProjects,
  useSession,
  useSessionDelegations,
  useShell,
  useWorkItemRealtimeSync,
  useWorkItems,
} from '@/features/connection';
import type { SideQuestionFoldRowData } from '@/features/workspace-panel';
import { useDelayed } from '@/hooks/use-delayed';
import { useI18n } from '@/hooks/use-i18n';
import type {
  MemoryTidyRun,
  Session,
  SessionBranchGroup,
  WorkItemView,
} from '@/lib/api';
import { harnessText } from '@/lib/delegation';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import {
  type ComposerDraft as UiDraft,
  draftKey,
  EMPTY_COMPOSER_DRAFT as EMPTY_DRAFT,
  getComposerDraftsActions,
  getComposerDraftsState,
} from '@/store/composer-drafts';
import { useOutgoingMap } from '@/store/connection';
import {
  evaluateDelegationVisibility,
  getDelegationVisibilityActions,
  useSessionDelegationVisibility,
} from '@/store/delegation-visibility';
import { useActiveHostProfileId } from '@/store/prefs';
import { useStreamRunErrors } from '@/store/stream-buffer';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  useActiveSpaceKey,
  useLastBotSpaceKey,
  useSpace,
} from '@/store/workbench';
import { listGroups } from '@/store/workbench-layout';
import { formatCompactAge } from '@/utils/format';

const NO_MERGED = [] as const;
const NO_PROMOTED = [] as const;
const NO_OUTBOX = [] as const;
const EMPTY_ID_SET: ReadonlySet<string> = new Set();

function firstCleanLine(raw: string, maxLen = 100): string | undefined {
  for (const line of raw.replace(/\r\n/g, '\n').split('\n')) {
    const cleaned = line
      .replace(/^[ \t]*(?:#{1,6}[ \t]+|>[ \t]*|[-*+][ \t]+|\d+\.[ \t]+)/, '')
      .replace(/[`*_~]+/g, '')
      .replace(/\s+/g, ' ')
      .trim();
    if (cleaned) {
      return cleaned.length > maxLen
        ? `${cleaned.slice(0, maxLen - 1).trimEnd()}…`
        : cleaned;
    }
  }
  return undefined;
}

const EMPTY_PENDING_DECISION_VISIBILITY: PendingDecisionVisibility = {
  sessionId: '',
  pendingCount: 0,
  scrolledAway: false,
  latestApprovalId: null,
};

function matchesSessionWorkItem(
  item: WorkItemView,
  sessionId: string,
): boolean {
  return item.session_id === sessionId || item.source?.session_id === sessionId;
}

function toSessionTaskStatus(item: WorkItemView): SessionTaskStatus {
  if (item.status === 'done' || item.status === 'cancelled') {
    return item.status;
  }
  if (item.status === 'needs_you' || item.pending_inbox_count > 0) {
    return 'needs_you';
  }
  if (item.status === 'in_progress') {
    return 'in_progress';
  }
  return 'waiting';
}

function mapServerTidyRun(run: MemoryTidyRun): TranscriptMemoryTidyRun {
  return {
    id: run.id,
    botId: run.bot_id,
    createdAt: run.created_at,
    sessionsScanned: run.sessions_scanned,
    durationMs: run.duration_ms,
    changesCount: run.changes_count,
    status: run.status === 'failed' ? 'error' : run.status,
    diffSummary: {
      adds: run.diff_summary.adds.map((uri) => ({ uri, summary: uri })),
      updates: run.diff_summary.updates.map((u) => ({
        uri: u.uri,
        before_rev: u.before_rev,
        after_rev: u.after_rev,
        summary: `${u.before_rev} → ${u.after_rev}`,
      })),
      deletes: run.diff_summary.deletes.map((uri) => ({ uri, summary: uri })),
      skipped: run.diff_summary.skipped.map((s) => ({
        uri: s.uri,
        reason_code: s.reason_code,
      })),
      memory_md_diff: run.diff_summary.memory_md_diff || undefined,
    },
  };
}

/** 单会话视图：header、连接横幅、对话时间线、会话内决策卡与输入器。 */
export function SessionView({
  sessionId,
  isSplitPane = false,
  hideDelegationOriginBar = false,
  hideTasksBar = false,
}: {
  sessionId: string;
  isSplitPane?: boolean;
  /** 由外层多格分屏 `36px` 面板头统一承载 `↳ 来自 <parent> ↗` 芯片时隐藏内部重复顶条。 */
  hideDelegationOriginBar?: boolean;
  /** 当关联工作项已并入顶栏 / 分屏 `36px` 面板头面包屑芯片时隐藏消息流顶部任务条，杜绝遮挡或双条。 */
  hideTasksBar?: boolean;
}) {
  return (
    <SessionPane
      sessionId={sessionId}
      isSplitPane={isSplitPane}
      hideDelegationOriginBar={hideDelegationOriginBar}
      hideTasksBar={hideTasksBar}
    />
  );
}

function strategyLabelKey(strategy: HandoffStrategy) {
  switch (strategy) {
    case 'recent_turns':
      return 'handoff.strategyRecent' as const;
    case 'full_transcript':
      return 'handoff.strategyFull' as const;
    default:
      return 'handoff.strategyLatest' as const;
  }
}

/** 单栏会话内容：供主面板与拆分副面板复用。 */
function SessionPane({
  sessionId,
  isSplitPane = false,
  hideDelegationOriginBar = false,
  hideTasksBar = false,
}: {
  sessionId: string;
  isSplitPane?: boolean;
  hideDelegationOriginBar?: boolean;
  hideTasksBar?: boolean;
}) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, t, pick } = useI18n();
  const { data: session } = useSession(sessionId);
  const { bots } = useBots();
  const { projects } = useProjects();
  const { harnesses } = useHarnesses();
  const transcript = useTranscript(sessionId);
  const runErrors = useStreamRunErrors(sessionId);
  const outgoingMap = useOutgoingMap();
  const outgoing = useMemo(
    () =>
      Object.values(outgoingMap)
        .filter((item) => item.sessionId === sessionId)
        .sort((a, b) => a.createdAt - b.createdAt),
    [outgoingMap, sessionId],
  );
  const history = useMemo(
    () => ownerHistory(transcript.records),
    [transcript.records],
  );
  const loading = useDelayed(transcript.status === 'loading');
  const child = session?.parent_session_id != null;
  const stepsResult = useMemo(
    () => buildSteps(transcript.records),
    [transcript.records],
  );
  const ctx = useMemo(
    () =>
      resolveSessionContext({
        session,
        bots,
        projects,
        harnesses,
        sessionId,
      }),
    [session, bots, projects, harnesses, sessionId],
  );

  const primaryWorktreeId = usePrimaryWorktreeId(ctx.project?.id ?? null);
  // 严格仅解析当前会话或所属项目绑定的 Worktree，绝不向未绑项目会话回退 bootstrapWorktrees[0] 造成错仓串台。
  const effectiveWorktreeId =
    session?.worktree_id ?? ctx.worktreeId ?? primaryWorktreeId ?? null;

  // Transcript interactive state
  const noiseLevel = useTranscriptStore((state) => state.noiseLevel);
  const rewindReceipt = useTranscriptStore(
    (state) => state.rewindReceipts[sessionId],
  );
  const dismissedRewindId = useTranscriptStore(
    (state) => state.dismissedRewindIds[sessionId],
  );
  // 服务端持久化 active_rewind 水合：切走切回或刷新窗口后绝不丢失回溯恢复入口
  const activeRewindReceipt = useMemo(() => {
    if (rewindReceipt) return rewindReceipt;
    const serverRewind = session?.active_rewind;
    if (!serverRewind?.rewind_id) return null;
    if (dismissedRewindId === serverRewind.rewind_id) return null;
    return {
      rewindId: serverRewind.rewind_id,
      sessionId,
      discardedCount: serverRewind.discarded_count,
      diskChangesKept: false,
      rewoundAt: serverRewind.created_at,
      targetExcerpt: '',
    };
  }, [dismissedRewindId, rewindReceipt, session?.active_rewind, sessionId]);
  const replyQuote = useTranscriptStore(
    (state) => state.replyQuotes[sessionId],
  );
  const sentReplies = useTranscriptStore(
    (state) => state.sentReplies[sessionId],
  );
  const handoffOrigin = useTranscriptStore(
    (state) => state.handoffOrigins[sessionId],
  );
  const resumeOverride = useTranscriptStore(
    (state) => state.resumeOverrides[sessionId],
  );
  const dismissedResumeRun = useTranscriptStore(
    (state) => state.dismissedResumeRuns[sessionId],
  );
  const botIdForTidy = ctx.isHome && ctx.bot ? ctx.bot.id : null;
  const tidyRunsQuery = useBotMemoryTidyRuns(botIdForTidy);
  const latestServerTidyRun = tidyRunsQuery.data?.items[0] ?? null;

  const mergedSideChats = useSideChatStore(
    (state) => state.mergedBySession[sessionId] ?? NO_MERGED,
  );
  const promotedTurns = useSideChatStore(
    (state) => state.promotedTurnsBySession[sessionId] ?? NO_PROMOTED,
  );
  const sideChatThreads = useSideChatStore((state) => state.threads);

  // 即使旁问面板未打开，也绑定当前宿主连接信号，切主机/断开连接时自动清空旁问模块缓存。
  useEffect(() => {
    if (shell) {
      bindSideChatHostSignal(shell.signal);
    }
  }, [shell]);

  const activeHostId = useActiveHostProfileId();
  const delegationVisibilityRecord = useSessionDelegationVisibility(
    activeHostId,
    sessionId,
  );
  const delegationsQuery = useSessionDelegations(
    sessionId,
    transcript.status === 'ready',
  );
  const liveDelegations = useMemo<LiveDelegationItem[]>(
    () => (delegationsQuery.data?.items ?? []).map(mapApiDelegationToLiveItem),
    [delegationsQuery.data?.items],
  );
  const delegationVisibilityEval = useMemo(
    () =>
      evaluateDelegationVisibility(liveDelegations, delegationVisibilityRecord),
    [delegationVisibilityRecord, liveDelegations],
  );
  const visibleDelegations = delegationVisibilityEval.visibleItems;

  useEffect(() => {
    if (delegationVisibilityEval.staleDismissedIds.length > 0) {
      getDelegationVisibilityActions().pruneStaleDismissed(
        activeHostId,
        sessionId,
        delegationVisibilityEval.staleDismissedIds,
      );
    }
    if (delegationVisibilityEval.expiredBy24h) {
      getDelegationVisibilityActions().retireCompletedOnNewTurn(
        activeHostId,
        sessionId,
        { currentItems: liveDelegations },
      );
    }
  }, [
    activeHostId,
    delegationVisibilityEval.expiredBy24h,
    delegationVisibilityEval.staleDismissedIds,
    liveDelegations,
    sessionId,
  ]);

  const activeSpaceKey = useActiveSpaceKey();
  const lastBotSpaceKey = useLastBotSpaceKey();
  const ownSpaceKey = ctx.bot
    ? botSpaceKey(ctx.bot.id)
    : session?.bot_id
      ? botSpaceKey(session.bot_id)
      : null;
  const foregroundSpaceKey = activeSpaceKey ?? lastBotSpaceKey;
  const delegationSpace = useSpace(
    isSplitPane ? foregroundSpaceKey : ownSpaceKey,
  );
  const delegationLayoutSessionKey = isSplitPane
    ? (delegationSpace?.activeSessionId ?? null)
    : sessionId;
  const openDelegationSessionIds = useMemo<ReadonlySet<string>>(() => {
    const openIds = new Set<string>();
    if (!delegationSpace || !delegationLayoutSessionKey) return openIds;
    const sessionLayout =
      delegationSpace.layoutsBySessionId[delegationLayoutSessionKey];
    if (!sessionLayout) return openIds;
    for (const group of listGroups(sessionLayout)) {
      for (const tabId of group.tabs) {
        const tab = delegationSpace.tabsById[tabId];
        if (
          tab?.kind === 'session' &&
          tab.sessionId &&
          tab.sessionId !== sessionId
        ) {
          openIds.add(tab.sessionId);
        }
      }
    }
    return openIds;
  }, [delegationLayoutSessionKey, delegationSpace, sessionId]);

  const latestBtwAnchor = useMemo(() => {
    let nodeId: string | undefined;
    let seq: number | undefined;
    // 锚点节点与序号取自 transcript.records 最新记录，避免 up_to_node_id 截断尾部工具调用/输出。
    for (let i = transcript.records.length - 1; i >= 0; i -= 1) {
      const rec = transcript.records[i];
      if (!rec) continue;
      seq ??= rec.seq;
      if (!nodeId && rec.node_id) nodeId = rec.node_id;
      if (nodeId) break;
    }

    // 溯源摘录仍取最近一条可见对话文本（text / owner），并在无 records 时兜底补齐锚点。
    let snippet: string | undefined;
    for (let i = stepsResult.steps.length - 1; i >= 0; i -= 1) {
      const step = stepsResult.steps[i];
      if (!step) continue;
      if (step.kind === 'text') {
        nodeId ??= step.nodeId;
        seq ??= step.seq;
        snippet ??= firstCleanLine(step.text);
        if (snippet) break;
      } else if (step.kind === 'owner') {
        nodeId ??= step.nodeId;
        seq ??= step.seq;
        snippet ??= firstCleanLine(step.input.body);
        if (snippet) break;
      }
    }
    if (!nodeId && seq === undefined && !snippet) return null;
    return { nodeId, seq, snippet };
  }, [stepsResult.steps, transcript.records]);

  const sideQuestionRows = useMemo<AnchoredSideQuestionFoldRowData[]>(() => {
    const rows: AnchoredSideQuestionFoldRowData[] = [];
    const seenIds = new Set<string>();
    const localThreadsForSession = Object.values(sideChatThreads).filter(
      (item) => item.sourceSessionId === sessionId,
    );
    const mergedBySideId = new Map(
      mergedSideChats.map((receipt) => [receipt.sideChatId, receipt]),
    );

    const resolveLocalStatus = (
      status: (typeof localThreadsForSession)[number]['status'],
    ): SideQuestionFoldRowData['status'] => {
      if (status === 'streaming' || status === 'awaiting_approval') {
        return 'streaming';
      }
      if (status === 'merged') return 'merged';
      if (status === 'promoted') return 'promoted';
      return 'ready';
    };

    for (const summary of session?.side_chats ?? []) {
      const local = localThreadsForSession.find(
        (item) => item.sideSessionId === summary.id || item.id === summary.id,
      );
      const receipt =
        mergedBySideId.get(summary.id) ??
        (local ? mergedBySideId.get(local.id) : undefined);
      const firstUserTurn = local?.turns.find((turn) => turn.role === 'user');
      const question =
        firstUserTurn?.text.trim() ||
        summary.title.trim() ||
        local?.title.trim() ||
        t('panel.tabFork');

      let status: SideQuestionFoldRowData['status'];
      if (summary.status === 'promoted' || local?.status === 'promoted') {
        status = 'promoted';
      } else if (summary.status === 'merged' || local?.status === 'merged') {
        status = 'merged';
      } else if (
        summary.has_active_run ||
        local?.status === 'streaming' ||
        local?.status === 'awaiting_approval'
      ) {
        status = 'streaming';
      } else {
        status = 'ready';
      }

      const tabId = local?.id ?? `fork:${sessionId}:${summary.id}`;
      seenIds.add(summary.id);
      seenIds.add(tabId);
      rows.push({
        id: summary.id,
        tabId,
        question,
        status,
        conclusionSummary: receipt?.summary,
        promotedSessionId:
          local?.promotedSessionId ??
          (status === 'promoted' ? summary.id : undefined),
        turnCount:
          receipt?.turnCount ??
          (local && local.turns.length > 0 ? local.turns.length : undefined),
        forkedAtNodeId:
          summary.forked_at_node_id ?? local?.sourceNodeId ?? undefined,
        anchorSeq: summary.fork_anchor_seq ?? local?.sourceSeq ?? undefined,
        originSnippet:
          summary.origin_snippet ??
          local?.originSnippet ??
          local?.excerpt ??
          undefined,
      });
    }

    for (const thread of localThreadsForSession) {
      if (
        seenIds.has(thread.id) ||
        (thread.sideSessionId && seenIds.has(thread.sideSessionId))
      ) {
        continue;
      }
      const firstUserTurn = thread.turns.find((turn) => turn.role === 'user');
      const question =
        firstUserTurn?.text.trim() ||
        thread.pendingPrompt?.trim() ||
        thread.title.trim() ||
        t('panel.tabFork');
      const receipt =
        mergedBySideId.get(thread.id) ??
        (thread.sideSessionId
          ? mergedBySideId.get(thread.sideSessionId)
          : undefined);
      const id = thread.sideSessionId ?? thread.id;
      seenIds.add(thread.id);
      seenIds.add(id);
      rows.push({
        id,
        tabId: thread.id,
        question,
        status: resolveLocalStatus(thread.status),
        conclusionSummary: receipt?.summary,
        promotedSessionId: thread.promotedSessionId,
        turnCount:
          receipt?.turnCount ??
          (thread.turns.length > 0 ? thread.turns.length : undefined),
        forkedAtNodeId: thread.sourceNodeId,
        anchorSeq: thread.sourceSeq,
        originSnippet: thread.originSnippet ?? thread.excerpt,
      });
    }

    return rows;
  }, [mergedSideChats, session?.side_chats, sessionId, sideChatThreads, t]);

  const handleOpenDelegationTab = useCallback(
    (item: LiveDelegationItem) => {
      const wb = getWorkbenchState();
      if (isSplitPane) {
        // 副分屏内打开二级子委派时写入当前前台工作台空间与当前激活会话布局；无法解析前台工作台时回退整页导航
        const fgSpaceKey = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
        const fgBotId =
          fgSpaceKey && fgSpaceKey.startsWith('bot:')
            ? fgSpaceKey.slice(4)
            : null;
        const fgSessionKey = fgSpaceKey
          ? (wb.spacesByKey[fgSpaceKey]?.activeSessionId ?? null)
          : null;
        if (!fgBotId || !fgSessionKey) {
          navigate(item.sessionId);
          return;
        }
        getWorkbenchActions().openSessionCompareTab(
          fgBotId,
          fgSessionKey,
          item.sessionId,
          item.title || item.botName,
          {
            botId: item.botId,
            botName: item.botName,
            botAvatar: item.botAvatar,
          },
        );
        return;
      }
      const activeSpace = wb.activeSpaceKey ?? wb.lastBotSpaceKey;
      const fallbackBotId =
        activeSpace && activeSpace.startsWith('bot:')
          ? activeSpace.slice(4)
          : null;
      const targetBotId = ctx.bot?.id ?? session?.bot_id ?? fallbackBotId;
      if (!targetBotId) {
        navigate(item.sessionId);
        return;
      }
      getWorkbenchActions().openSessionCompareTab(
        targetBotId,
        sessionId,
        item.sessionId,
        item.title || item.botName,
        {
          botId: item.botId,
          botName: item.botName,
          botAvatar: item.botAvatar,
        },
      );
    },
    [ctx.bot?.id, isSplitPane, session?.bot_id, sessionId],
  );

  const handleOpenFullDelegationSession = useCallback(
    (item: LiveDelegationItem) => {
      navigate(item.sessionId);
    },
    [],
  );

  const handleDismissDelegation = useCallback(
    (item: LiveDelegationItem) => {
      getDelegationVisibilityActions().dismissDelegation(
        activeHostId,
        sessionId,
        item,
      );
    },
    [activeHostId, sessionId],
  );

  const handleClearCompletedDelegations = useCallback(() => {
    const snapshot = getDelegationVisibilityActions().clearCompletedDelegations(
      activeHostId,
      sessionId,
      liveDelegations,
    );
    if (snapshot.clearedCount <= 0) return;
    const toastMessage =
      snapshot.clearedCount === 1
        ? t('delegation.clearedToastSingular')
        : t('delegation.clearedToastPlural', { count: snapshot.clearedCount });
    toast(toastMessage, {
      action: {
        label: t('delegation.undo'),
        onClick: () => {
          getDelegationVisibilityActions().undoClearCompletedDelegations(
            snapshot,
          );
        },
      },
    });
  }, [activeHostId, liveDelegations, sessionId, t]);

  const jumpHandleRef = useRef<TranscriptJumpHandle | null>(null);
  const [rewindTarget, setRewindTarget] = useState<Extract<
    Step,
    { kind: 'owner' }
  > | null>(null);
  const [rewinding, setRewinding] = useState(false);
  const [rewindError, setRewindError] = useState<string | null>(null);
  const [restoring, setRestoring] = useState(false);
  const [restoreError, setRestoreError] = useState<string | null>(null);
  const [resuming, setResuming] = useState(false);
  const [resumeError, setResumeError] = useState<string | null>(null);

  useEffect(() => shell?.openStream(sessionId), [shell, sessionId]);

  /** 可中止/阻断自动 markRead 的活跃运行 ID（包含 waiting_for_user）。 */
  const activeRunId =
    session?.active_run &&
    (session.active_run.status === 'running' ||
      session.active_run.status === 'waiting_for_user' ||
      session.active_run.status === 'waiting_for_peer' ||
      session.active_run.status === 'queued')
      ? session.active_run.id
      : null;

  /** 纯运行中视觉指示（严格排除 waiting_for_user，避免误显蓝色运行态）。 */
  const isRunningIndicator =
    session?.active_run !== null &&
    session?.active_run !== undefined &&
    (session.active_run.status === 'running' ||
      session.active_run.status === 'waiting_for_peer' ||
      session.active_run.status === 'queued');

  useWorkItemRealtimeSync();
  const workItemsQuery = useWorkItems(
    { limit: 100 },
    transcript.status === 'ready',
  );
  const pendingInboxQuery = useInbox(
    { state: 'pending', limit: 100 },
    transcript.status === 'ready',
  );
  const pendingCmdApprovals = useMemo(
    () =>
      pendingInboxQuery.items.filter(
        (item) =>
          item.session_id === sessionId &&
          item.kind === 'cmd' &&
          item.state === 'pending',
      ),
    [pendingInboxQuery.items, sessionId],
  );
  const dockedCmdApprovalIds = useMemo<ReadonlySet<string>>(() => {
    if (pendingCmdApprovals.length === 0) return EMPTY_ID_SET;
    return new Set(pendingCmdApprovals.map((item) => item.id));
  }, [pendingCmdApprovals]);
  const activeDockedCmdApproval = pendingCmdApprovals[0] ?? null;
  const awaitingApprovalState = useMemo(
    () =>
      activeDockedCmdApproval
        ? {
            since:
              activeDockedCmdApproval.created_at ||
              session?.active_run?.started_at ||
              null,
            count: pendingCmdApprovals.length,
          }
        : null,
    [
      activeDockedCmdApproval,
      pendingCmdApprovals.length,
      session?.active_run?.started_at,
    ],
  );

  const sessionWorkItems = useMemo(
    () =>
      workItemsQuery.items.filter((item) =>
        matchesSessionWorkItem(item, sessionId),
      ),
    [sessionId, workItemsQuery.items],
  );

  const workItemsById = useMemo(() => {
    const map = new Map<string, WorkItemView>();
    for (const item of workItemsQuery.items) {
      map.set(item.id, item);
    }
    return map;
  }, [workItemsQuery.items]);

  const sessionTasks = useMemo<SessionTaskEntry[]>(
    () =>
      sessionWorkItems.map((item) => ({
        id: item.id,
        title: item.title,
        status: toSessionTaskStatus(item),
        ageLabel:
          formatCompactAge(
            item.waiting_since ?? (item.updated_at || item.created_at),
            undefined,
            locale,
          ) || undefined,
      })),
    [locale, sessionWorkItems],
  );

  const pendingChoiceApprovalIdByTaskId = useMemo(() => {
    const map = new Map<string, string>();
    for (const entry of pendingInboxQuery.items) {
      if (
        entry.session_id !== sessionId ||
        entry.kind !== 'choice' ||
        resolveChoiceSemanticState(entry) !== 'pending'
      ) {
        continue;
      }
      const linkedId = extractLinkedWorkItemId(entry.payload);
      if (linkedId) {
        map.set(linkedId, entry.id);
      }
      for (const wi of sessionWorkItems) {
        if (wi.pending_inbox_ids.includes(entry.id)) {
          map.set(wi.id, entry.id);
        }
      }
    }
    return map;
  }, [pendingInboxQuery.items, sessionId, sessionWorkItems]);

  const [pendingDecisionVisibility, setPendingDecisionVisibility] =
    useState<PendingDecisionVisibility>(EMPTY_PENDING_DECISION_VISIBILITY);

  // 渲染期按 `sessionId` 同步派生，彻底消除切回已缓存会话时父 `useEffect` 覆写子 `Transcript` 上报的竞态
  const activePendingDecisionVisibility =
    pendingDecisionVisibility.sessionId === sessionId
      ? pendingDecisionVisibility
      : EMPTY_PENDING_DECISION_VISIBILITY;

  const handleSelectSessionTask = useCallback(
    (task: SessionTaskEntry) => {
      if (task.status === 'needs_you') {
        const targetApprovalId = pendingChoiceApprovalIdByTaskId.get(task.id);
        if (targetApprovalId && jumpHandleRef.current) {
          jumpHandleRef.current.jumpToApproval(targetApprovalId);
          return;
        }
      }
      openWorkItemDetailInSidebar(task.id, null);
    },
    [pendingChoiceApprovalIdByTaskId],
  );

  const markReadStateRef = useRef<{
    sessionId: string;
    seq: number;
    inFlight: boolean;
  }>({ sessionId, seq: 0, inFlight: false });
  const [markReadFlushTick, setMarkReadFlushTick] = useState(0);
  useEffect(() => {
    if (markReadStateRef.current.sessionId !== sessionId) {
      markReadStateRef.current = { sessionId, seq: 0, inFlight: false };
    }
    if (!shell || !session || activeRunId !== null) return;
    if (session.latest_seq <= session.last_read_seq) return;
    if (
      markReadStateRef.current.inFlight ||
      markReadStateRef.current.seq >= session.latest_seq
    ) {
      return;
    }
    const targetSeq = session.latest_seq;
    markReadStateRef.current = {
      sessionId,
      seq: targetSeq,
      inFlight: true,
    };
    void shell
      .patchSession(sessionId, { mark_read_seq: targetSeq })
      .then((updated) => {
        if (markReadStateRef.current.sessionId !== sessionId) return;
        markReadStateRef.current.inFlight = false;
        if (updated.latest_seq > updated.last_read_seq) {
          setMarkReadFlushTick((n) => n + 1);
        }
      })
      .catch(() => {
        if (markReadStateRef.current.sessionId !== sessionId) return;
        markReadStateRef.current = { sessionId, seq: 0, inFlight: false };
      });
  }, [markReadFlushTick, activeRunId, session, sessionId, shell]);

  useRunAnnouncements(session);

  const refreshSession = useCallback(async () => {
    await Promise.all([
      queryClient.invalidateQueries({ queryKey: queryKeys.session(sessionId) }),
      queryClient.invalidateQueries({ queryKey: ['sessions'] }),
      queryClient.invalidateQueries({ queryKey: queryKeys.bootstrap() }),
    ]);
  }, [queryClient, sessionId]);

  const [editingTurn, setEditingTurn] = useState<{
    turnNumber: number;
    nodeId: string;
    parentNodeId: string | null;
    mode: 'rewind' | 'edit_fork';
    previousDraft: UiDraft;
  } | null>(null);

  useEffect(() => {
    setEditingTurn(null);
  }, [sessionId]);

  const branchesQuery = useQuery({
    queryKey: ['session-branches', sessionId],
    queryFn: ({ signal }) => {
      if (!shell) {
        return Promise.resolve({
          session_id: sessionId,
          root_session_id: sessionId,
          groups: [],
        });
      }
      return shell.api.listSessionBranches(sessionId, signal);
    },
    enabled: Boolean(shell && sessionId),
    staleTime: 15_000,
    retry: false,
  });

  const branchGroupsByNodeId = useMemo(() => {
    const map = new Map<string, SessionBranchGroup>();
    for (const group of branchesQuery.data?.groups ?? []) {
      if (group.branches.length > 1) {
        map.set(group.forked_at_node_id, group);
      }
    }
    return map;
  }, [branchesQuery.data]);

  const nativeRewindSupported = useMemo(() => {
    const info = harnesses.find((h) => h.harness_id === ctx.engine);
    const caps = info?.capabilities as
      | (Record<string, unknown> & { native_rewind_any_node?: boolean })
      | undefined;
    if (caps && typeof caps.native_rewind_any_node === 'boolean') {
      return caps.native_rewind_any_node;
    }
    return true;
  }, [ctx.engine, harnesses]);

  const ownerTurnIndexByKey = useMemo(() => {
    const map = new Map<string, number>();
    let n = 0;
    for (const step of stepsResult.steps) {
      if (step.kind === 'owner') {
        n += 1;
        map.set(step.key, n);
      }
    }
    return map;
  }, [stepsResult.steps]);

  const handleSelectBranch = useCallback(
    (targetSessionId: string) => {
      if (targetSessionId && targetSessionId !== sessionId) {
        navigate(targetSessionId);
      }
    },
    [sessionId],
  );

  const handleCancelEditing = useCallback(() => {
    if (!editingTurn) return;
    const key = draftKey(sessionId);
    getComposerDraftsActions().setDraft(key, editingTurn.previousDraft);
    setEditingTurn(null);
  }, [editingTurn, sessionId]);

  const handleEditAndFork = useCallback(
    (step: Extract<Step, { kind: 'owner' }>) => {
      const key = draftKey(sessionId);
      const previousDraft = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
      const turnNumber = ownerTurnIndexByKey.get(step.key) ?? 1;
      const nodeId = step.nodeId ?? `nd_seq_${step.seq}`;
      getComposerDraftsActions().setDraft(key, {
        ...previousDraft,
        text: step.input.body,
        segments: undefined,
      });
      setEditingTurn({
        turnNumber,
        nodeId,
        parentNodeId: step.parentNodeId ?? null,
        mode: 'edit_fork',
        previousDraft,
      });
      requestAnimationFrame(() => {
        const node = document.getElementById('composer');
        if (node instanceof HTMLTextAreaElement) {
          node.focus();
          node.setSelectionRange(node.value.length, node.value.length);
        } else if (node instanceof HTMLElement) {
          node.focus();
        }
      });
    },
    [ownerTurnIndexByKey, sessionId],
  );

  const handleRequestRewind = useCallback(
    (step: Extract<Step, { kind: 'owner' }>) => {
      setRewindError(null);
      setRewindTarget(step);
    },
    [],
  );

  const handleConfirmRewind = useCallback(
    async (revertFiles: boolean) => {
      if (!shell || !rewindTarget || rewinding) return;
      setRewinding(true);
      setRewindError(null);
      try {
        const discardedCount = countDiscardedAfter(
          stepsResult.steps,
          rewindTarget.key,
        );
        const result = await executeSafeRewind(shell, {
          sessionId,
          fromSeq: rewindTarget.seq,
          beforeNodeId: rewindTarget.nodeId ?? `nd_seq_${rewindTarget.seq}`,
          revertFiles,
          prefillText: rewindTarget.input.body,
          prefillFiles: rewindTarget.input.files.map((file) => file.name),
          discardedCount,
        });

        const key = draftKey(sessionId);
        const current = getComposerDraftsState().drafts[key] ?? EMPTY_DRAFT;
        const turnNumber = ownerTurnIndexByKey.get(rewindTarget.key) ?? 1;
        const nodeId = rewindTarget.nodeId ?? `nd_seq_${rewindTarget.seq}`;
        getComposerDraftsActions().setDraft(key, {
          ...current,
          text: result.prefillText,
          attachments:
            result.prefillAttachments.length > 0
              ? result.prefillAttachments
              : current.attachments,
          segments: result.prefillSegments ?? current.segments,
        });
        setEditingTurn({
          turnNumber,
          nodeId,
          parentNodeId: rewindTarget.parentNodeId ?? null,
          mode: 'rewind',
          previousDraft: current,
        });
        for (const fileName of result.prefillFiles) {
          getComposerDraftsActions().addComposerChip(key, {
            id: `file:${fileName}`,
            type: 'file',
            label: `@${fileName}`,
          });
        }

        const fresh = await shell.api.records(sessionId, { limit: 200 });
        await queryClient.cancelQueries({
          queryKey: queryKeys.transcript(sessionId),
        });
        queryClient.setQueryData(queryKeys.transcript(sessionId), fresh);
        void queryClient.invalidateQueries({
          queryKey: queryKeys.session(sessionId),
        });
        void queryClient.invalidateQueries({ queryKey: ['sessions'] });

        getTranscriptState().setRewindReceipt(sessionId, result.receipt);
        setRestoreError(null);
        setRewindTarget(null);
        toast.success(t('msg.rewound'));

        requestAnimationFrame(() => {
          const node = document.getElementById('composer');
          if (node instanceof HTMLTextAreaElement) {
            node.focus();
            node.setSelectionRange(node.value.length, node.value.length);
          } else if (node instanceof HTMLElement) {
            node.focus();
          }
        });
      } catch (error: unknown) {
        setRewindError(describeError(error, locale).text);
      } finally {
        setRewinding(false);
      }
    },
    [
      locale,
      ownerTurnIndexByKey,
      queryClient,
      rewindTarget,
      rewinding,
      sessionId,
      shell,
      stepsResult.steps,
      t,
    ],
  );

  const handleRestoreRewind = useCallback(
    async (rewindId: string) => {
      if (!shell || restoring) return;
      setRestoring(true);
      setRestoreError(null);
      try {
        await restoreRewindById(shell, sessionId, rewindId);
        const restored = await shell.api.records(sessionId, { limit: 200 });
        await queryClient.cancelQueries({
          queryKey: queryKeys.transcript(sessionId),
        });
        queryClient.setQueryData(queryKeys.transcript(sessionId), restored);
        // 同步记录已处理并乐观清空会话缓存里的 active_rewind，杜绝失效重拉前横幅闪回
        getTranscriptState().dismissRewind(sessionId, rewindId);
        queryClient.setQueryData<Session | undefined>(
          queryKeys.session(sessionId),
          (prev) => (prev ? { ...prev, active_rewind: null } : prev),
        );
        void queryClient.invalidateQueries({
          queryKey: queryKeys.session(sessionId),
        });
        void queryClient.invalidateQueries({ queryKey: ['sessions'] });
        toast.success(t('rewind.restored'));
      } catch (error: unknown) {
        setRestoreError(describeError(error, locale).text);
      } finally {
        setRestoring(false);
      }
    },
    [locale, queryClient, restoring, sessionId, shell, t],
  );

  const handleInspectSideChat = useCallback(
    (sideChatId: string) => {
      const threads = Object.values(getSideChatState().threads);
      const thread = threads.find(
        (item) => item.id === sideChatId || item.sideSessionId === sideChatId,
      );
      const sideSummary = session?.side_chats.find(
        (item) => item.id === sideChatId,
      );
      if (thread?.status === 'promoted') {
        const promotedId =
          thread.promotedSessionId ?? thread.sideSessionId ?? sideChatId;
        if (promotedId) {
          navigate(promotedId);
          return;
        }
      }
      if (sideSummary?.status === 'promoted') {
        navigate(sideSummary.id);
        return;
      }
      const resolvedBotId = thread?.botId ?? session?.bot_id ?? null;
      const tabId = thread?.id ?? `fork:${sessionId}:${sideChatId}`;
      const resolvedSideSessionId =
        thread?.sideSessionId ??
        sideSummary?.id ??
        (!thread ? sideChatId : undefined);
      const resolvedTitle =
        thread?.title ?? sideSummary?.title ?? t('panel.tabFork');
      const forkTab = {
        id: tabId,
        kind: 'fork' as const,
        sourceSessionId: thread?.sourceSessionId ?? sessionId,
        sourceSeq:
          thread?.sourceSeq ?? sideSummary?.fork_anchor_seq ?? undefined,
        sourceNodeId:
          thread?.sourceNodeId ?? sideSummary?.forked_at_node_id ?? undefined,
        sideSessionId: resolvedSideSessionId,
        botId: resolvedBotId ?? undefined,
        title: resolvedTitle,
        excerpt:
          thread?.originSnippet ??
          thread?.excerpt ??
          sideSummary?.origin_snippet ??
          undefined,
      };
      if (resolvedBotId) {
        getWorkbenchActions().openToolTab(
          resolvedBotId,
          {
            kind: 'fork',
            id: tabId,
            title: resolvedTitle,
            sessionId,
            forkTab,
          },
          'secondary',
        );
        return;
      }
      getWorkbenchActions().openPanelTab(forkTab);
    },
    [session?.bot_id, session?.side_chats, sessionId, t],
  );

  const lastEndedStep = useMemo(() => {
    for (let i = stepsResult.steps.length - 1; i >= 0; i -= 1) {
      const step = stepsResult.steps[i];
      if (step?.kind === 'run.ended') return step;
    }
    return null;
  }, [stepsResult.steps]);

  const activeResumeState = useMemo(() => {
    if (resumeOverride) {
      if (resumeOverride.resolved) return null;
      return {
        runKey: 'override',
        kind: resumeOverride.kind,
        reason: resumeOverride.reason ?? null,
        unavailableModel: resumeOverride.unavailableModel ?? ctx.model,
        currentHarness:
          resumeOverride.currentHarness ?? harnessText(ctx.engine),
        fallbackModels: resumeOverride.fallbackModels,
      };
    }
    if (activeRunId !== null) return null;
    const authFailure = resolveAuthRequiredFailure(lastEndedStep, runErrors);
    const isAuthRequired = authFailure !== null;
    const isModelUnavailable =
      lastEndedStep?.status === 'failed' &&
      lastEndedStep.errorCode === 'harness.model_unavailable';
    const isInterrupted =
      session?.active_run?.status === 'interrupted' ||
      lastEndedStep?.status === 'interrupted';
    if (!isAuthRequired && !isModelUnavailable && !isInterrupted) return null;
    const runKey =
      authFailure?.runKey ??
      lastEndedStep?.runId ??
      session?.updated_at ??
      'interrupted';
    if (dismissedResumeRun === runKey) return null;

    if (authFailure) {
      return {
        runKey,
        kind: 'auth_required' as const,
        reason: authFailure.reason,
        unavailableModel: ctx.model,
        currentHarness: harnessText(ctx.engine),
        fallbackModels: [] as FallbackModelOption[],
      };
    }

    const fallbackModels: FallbackModelOption[] = [];
    const seen = new Set<string>([ctx.model]);
    const currentHarnessInfo = harnesses.find(
      (h) => h.harness_id === ctx.engine,
    );
    for (const model of currentHarnessInfo?.models ?? []) {
      if (model.available && !seen.has(model.model_id)) {
        seen.add(model.model_id);
        fallbackModels.push({
          model: model.model_id,
          harness: harnessText(ctx.engine),
        });
      }
    }
    for (const info of harnesses) {
      if (info.harness_id === ctx.engine) continue;
      for (const model of info.models) {
        if (model.available && !seen.has(model.model_id)) {
          seen.add(model.model_id);
          fallbackModels.push({
            model: model.model_id,
            harness: harnessText(info.harness_id),
          });
          break;
        }
      }
    }

    return {
      runKey,
      kind: isModelUnavailable
        ? ('model_unavailable' as const)
        : ('interrupted' as const),
      reason: lastEndedStep?.errorMessage ?? null,
      unavailableModel: ctx.model,
      currentHarness: harnessText(ctx.engine),
      fallbackModels,
    };
  }, [
    ctx.engine,
    ctx.model,
    dismissedResumeRun,
    harnesses,
    lastEndedStep,
    resumeOverride,
    runErrors,
    activeRunId,
    session?.active_run?.status,
    session?.updated_at,
  ]);

  const handleResumeRun = useCallback(
    async (fallback?: FallbackModelOption) => {
      if (!activeResumeState || resuming) return;
      setResuming(true);
      setResumeError(null);
      try {
        if (shell) {
          await shell.api.resumeSession(sessionId, {
            fallback_model: fallback?.model ?? null,
            allow_in_place_handoff: false,
          });
          await refreshSession();
        }
        if (resumeOverride) {
          getTranscriptState().setResumeOverride(sessionId, {
            ...resumeOverride,
            resolved: true,
          });
        } else {
          getTranscriptState().dismissResumeForRun(
            sessionId,
            activeResumeState.runKey,
          );
        }
        toast.success(t('resume.resumed'));
      } catch (error: unknown) {
        setResumeError(describeError(error, locale).text);
      } finally {
        setResuming(false);
      }
    },
    [
      activeResumeState,
      locale,
      refreshSession,
      resumeOverride,
      resuming,
      sessionId,
      shell,
      t,
    ],
  );

  const handleRetryFailedRun = useCallback(() => {
    if (!shell || resuming) return;
    setResuming(true);
    void shell.api
      .resumeSession(sessionId, {
        fallback_model: null,
        allow_in_place_handoff: false,
      })
      .then(async () => {
        await refreshSession();
        toast.success(t('resume.resumed'));
      })
      .catch((error: unknown) => {
        toast.error(describeError(error, locale).text);
      })
      .finally(() => {
        setResuming(false);
      });
  }, [locale, refreshSession, resuming, sessionId, shell, t]);

  if (transcript.status === 'missing') {
    return (
      <SessionFrame>
        <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm">
          <p className="text-muted-foreground">
            {pick({ zh: '没有这个会话', en: 'Conversation not found' })}
          </p>
          <Button
            variant="outline"
            onClick={() => {
              navigate(null);
            }}
          >
            <Plus />
            {pick({ zh: '新会话', en: 'New conversation' })}
          </Button>
        </div>
      </SessionFrame>
    );
  }
  const banner = isSplitPane ? null : <ConnectionBanner />;

  if (transcript.status !== 'ready') {
    return (
      <SessionFrame banner={banner}>
        {transcript.status === 'error' && transcript.error ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm">
            <p role="alert" className="text-destructive">
              {pick({
                zh: `读取记录失败：${transcript.error.text}`,
                en: `Failed to load transcript: ${transcript.error.text}`,
              })}
              {transcript.error.code && (
                <span className="ml-2 font-mono text-2xs text-muted-foreground">
                  {transcript.error.code}
                </span>
              )}
            </p>
            <Button
              variant="outline"
              onClick={() => {
                transcript.reload();
              }}
            >
              {pick({ zh: '重试', en: 'Retry' })}
            </Button>
          </div>
        ) : (
          <div className="flex-1">{loading && <TranscriptSkeleton />}</div>
        )}
      </SessionFrame>
    );
  }
  const running = isRunningIndicator || activeRunId !== null;

  const showOwnerPicker =
    !running &&
    !ctx.isHome &&
    !child &&
    stepsResult.steps.length === 0 &&
    outgoing.length === 0 &&
    promotedTurns.length === 0 &&
    bots.length > 0 &&
    ctx.bot !== null;

  const memoryTidyRun =
    botIdForTidy && ctx.bot?.mem_tidy_config.enabled && latestServerTidyRun
      ? mapServerTidyRun(latestServerTidyRun)
      : null;

  const hasPersistedHandoffReceipt = stepsResult.steps.some(
    (step) => step.kind === 'handoff.notice' && step.direction === 'received',
  );
  const showEphemeralHandoffOrigin =
    Boolean(handoffOrigin) && !hasPersistedHandoffReceipt;

  const topNotice =
    showEphemeralHandoffOrigin || memoryTidyRun ? (
      <>
        {showEphemeralHandoffOrigin && handoffOrigin && (
          <div
            data-testid="handoff-origin-receipt"
            className="flex flex-wrap items-center gap-1.5 text-xs text-muted-foreground"
          >
            <ArrowRightLeft aria-hidden className="size-3.5 shrink-0" />
            <span>
              {t('handoff.originReceipt', {
                source: handoffOrigin.sourceTitle,
                strategy: t(strategyLabelKey(handoffOrigin.strategy)),
              })}
            </span>
            <button
              type="button"
              onClick={() => {
                navigate(handoffOrigin.sourceSessionId);
              }}
              className="text-link underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
            >
              {handoffOrigin.sourceTitle}
            </button>
          </div>
        )}
        {memoryTidyRun && botIdForTidy && (
          <MemoryTidyReceipt
            run={memoryTidyRun}
            onUndo={async (tidyId, scope) => {
              if (!shell) return;
              const res = await shell.api.undoBotMemoryTidy(
                botIdForTidy,
                tidyId,
                scope,
              );
              await queryClient.invalidateQueries({
                queryKey: queryKeys.botMemoryTidyRuns(botIdForTidy),
              });
              if (res.skipped_modified_topics.length > 0) {
                toast.success(
                  t('tidy.undoneSkipped', {
                    n: res.skipped_modified_topics.length,
                  }),
                );
              } else {
                toast.success(t('tidy.undoneToast'));
              }
            }}
          />
        )}
      </>
    ) : undefined;

  const hasFileChangesAfter = rewindTarget
    ? (rewindTarget.hasFileChangesAfter ??
      detectFileChangesAfter(stepsResult.steps, rewindTarget.key))
    : false;
  const rewindDiscardedCount = rewindTarget
    ? countDiscardedAfter(stepsResult.steps, rewindTarget.key)
    : 0;
  const rewindAttachmentCount = rewindTarget
    ? rewindTarget.images.length + rewindTarget.input.files.length
    : 0;

  const parentSessionId = session?.parent_session_id ?? null;
  const delegationOriginBar =
    parentSessionId && !hideDelegationOriginBar ? (
      <div
        data-testid="delegation-origin-bar"
        className="flex h-7.5 shrink-0 items-center justify-between gap-2 border-b border-border-subtle px-4 text-2xs text-muted-foreground"
      >
        <span className="inline-flex min-w-0 items-center gap-1.5 truncate">
          <CornerDownRight aria-hidden className="size-3 shrink-0" />
          <span className="truncate">{t('delegation.fromParentSession')}</span>
        </span>
        {isSplitPane ? (
          <button
            type="button"
            data-testid="delegation-origin-open-full"
            onClick={() => {
              navigate(sessionId);
            }}
            className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 rounded-xs px-1.5 py-0.5 text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span>{t('delegation.openFullView')}</span>
            <ArrowUpRight aria-hidden className="size-3 shrink-0" />
          </button>
        ) : (
          <button
            type="button"
            data-testid="delegation-origin-back-parent"
            onClick={() => {
              navigate(parentSessionId);
            }}
            className="inline-flex shrink-0 cursor-pointer items-center gap-0.5 rounded-xs px-1.5 py-0.5 text-2xs font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span>{t('delegation.backToParent')}</span>
          </button>
        )}
      </div>
    ) : undefined;

  const permPolicyLabel =
    ctx.perm === 'full_access'
      ? pick({ zh: '全自动', en: 'Full auto' })
      : ctx.perm === 'smart_auto'
        ? pick({ zh: '智能自动', en: 'Smart auto' })
        : ctx.perm === 'accept_edits'
          ? pick({ zh: '编辑自动', en: 'Auto edit' })
          : pick({ zh: '命令需批准', en: 'Approval required' });

  const scrolledAwayDecisionSlot =
    activePendingDecisionVisibility.scrolledAway &&
    activePendingDecisionVisibility.pendingCount > 0 ? (
      <div data-testid="session-scrolled-away-pill-slot" className="contents">
        <ScrolledAwayDecisionPill
          count={activePendingDecisionVisibility.pendingCount}
          visible
          onJump={() => {
            if (activePendingDecisionVisibility.latestApprovalId) {
              jumpHandleRef.current?.jumpToApproval(
                activePendingDecisionVisibility.latestApprovalId,
              );
            }
          }}
        />
      </div>
    ) : undefined;

  const hasDelegationOrDecisionRim =
    visibleDelegations.length > 0 || Boolean(scrolledAwayDecisionSlot);

  const composerDockedTopSlot =
    activeDockedCmdApproval || hasDelegationOrDecisionRim ? (
      <>
        {activeDockedCmdApproval && (
          <div data-testid="composer-docked-approval-slot">
            <ApprovalCallCard
              key={activeDockedCmdApproval.id}
              variant="docked"
              approvalId={activeDockedCmdApproval.id}
              tool={approvalToolOf(activeDockedCmdApproval)}
              args={approvalArgumentsOf(activeDockedCmdApproval)}
              botName={ctx.bot?.name ?? null}
              permissionPolicyLabel={permPolicyLabel}
              queuePosition={
                pendingCmdApprovals.length > 1
                  ? { index: 1, total: pendingCmdApprovals.length }
                  : null
              }
            />
          </div>
        )}
        {hasDelegationOrDecisionRim && (
          <div data-testid="session-live-delegation-pill-slot">
            <LiveDelegationPill
              variant="docked"
              className={
                activeDockedCmdApproval ? 'rounded-none' : 'rounded-t-xl'
              }
              delegations={visibleDelegations}
              openSessionIds={openDelegationSessionIds}
              onSelectDelegation={handleOpenDelegationTab}
              onReviewDecision={handleOpenDelegationTab}
              onOpenFullSession={handleOpenFullDelegationSession}
              onDismissDelegation={handleDismissDelegation}
              onClearCompleted={handleClearCompletedDelegations}
              leadingSlot={scrolledAwayDecisionSlot}
            />
          </div>
        )}
      </>
    ) : undefined;

  return (
    <SessionFrame header={delegationOriginBar} banner={banner}>
      {!hideTasksBar ? (
        <SessionTasksBar
          tasks={sessionTasks}
          onSelectTask={handleSelectSessionTask}
        />
      ) : null}

      <Transcript
        sessionId={sessionId}
        transcript={transcript}
        stepsResult={stepsResult}
        outgoing={outgoing}
        runningRunId={activeRunId}
        runErrors={runErrors}
        outbox={NO_OUTBOX}
        noiseLevel={noiseLevel}
        topNotice={topNotice}
        mergedSideChats={mergedSideChats}
        sideQuestions={sideQuestionRows}
        onInspectSideChat={handleInspectSideChat}
        promotedTurns={promotedTurns}
        sentReplies={sentReplies}
        onRequestRewind={shell ? handleRequestRewind : undefined}
        onEditAndFork={shell ? handleEditAndFork : undefined}
        onRetryRun={
          shell && activeRunId === null ? handleRetryFailedRun : undefined
        }
        nativeRewindSupported={nativeRewindSupported}
        branchGroupsByNodeId={branchGroupsByNodeId}
        onSelectBranch={handleSelectBranch}
        jumpHandleRef={jumpHandleRef}
        worktreeId={effectiveWorktreeId}
        workItemsById={workItemsById}
        onPendingDecisionVisibilityChange={setPendingDecisionVisibility}
        awaitingApproval={awaitingApprovalState}
        dockedCmdApprovalIds={dockedCmdApprovalIds}
        bottomSlot={
          activeRewindReceipt ? (
            <RewindRestoreBanner
              inline
              receipt={activeRewindReceipt}
              restoring={restoring}
              error={restoreError}
              onRestore={(rewindId) => {
                void handleRestoreRewind(rewindId);
              }}
              onDismiss={() => {
                getTranscriptState().dismissRewind(
                  sessionId,
                  activeRewindReceipt.rewindId,
                );
                getTranscriptState().setRewindReceipt(sessionId, null);
              }}
            />
          ) : undefined
        }
        emptyState={
          showOwnerPicker && ctx.bot ? (
            <EmptySessionOwnerPicker
              sessionId={sessionId}
              sessionRevision={session?.revision}
              bot={ctx.bot}
              bots={bots}
              onUpdated={refreshSession}
            />
          ) : undefined
        }
      />

      {activeResumeState && (
        <ResumeBanner
          kind={activeResumeState.kind}
          reason={activeResumeState.reason}
          unavailableModel={activeResumeState.unavailableModel}
          currentHarness={activeResumeState.currentHarness}
          fallbackModels={activeResumeState.fallbackModels}
          resuming={resuming}
          error={resumeError}
          onResume={handleResumeRun}
        />
      )}

      {replyQuote && (
        <ReplyQuoteBar
          quote={replyQuote}
          onJumpToSource={(stepKey) => {
            jumpHandleRef.current?.jumpToStep(stepKey);
          }}
          onClear={() => {
            getTranscriptState().setReplyQuote(sessionId, null);
          }}
        />
      )}

      <Composer
        sessionId={sessionId}
        history={history}
        running={running}
        isSplitPane={isSplitPane}
        btwAnchor={latestBtwAnchor}
        dockedTopSlot={composerDockedTopSlot}
        editingBanner={
          editingTurn
            ? {
                turnNumber: editingTurn.turnNumber,
                mode: editingTurn.mode,
                onCancel: handleCancelEditing,
              }
            : null
        }
        onSubmit={(text, attachments, meta) => {
          const activeEditing = editingTurn;
          if (activeEditing) {
            setEditingTurn(null);
          }
          if (activeEditing?.mode === 'edit_fork' && shell) {
            void (async () => {
              try {
                // Edit & Fork 必须基于被编辑消息的父节点 parentNodeId 分叉，绝不保留旧用户消息
                const forked = await shell.api.forkSession(sessionId, {
                  mode: 'edit_fork',
                  up_to_node_id: activeEditing.parentNodeId ?? null,
                });
                void queryClient.invalidateQueries({ queryKey: ['sessions'] });
                void queryClient.invalidateQueries({
                  queryKey: ['session-branches', sessionId],
                });
                void queryClient.invalidateQueries({
                  queryKey: ['session-branches', forked.session.id],
                });
                navigate(forked.session.id);
                await shell.send(forked.session.id, text, attachments, {
                  deliveryMode: meta?.deliveryMode,
                  segments: meta?.apiSegments,
                  codeCommentIds: meta?.codeCommentIds,
                });
                if (meta?.codeCommentIds?.length) {
                  void queryClient.invalidateQueries({
                    queryKey: queryKeys.codeCommentsRoot(),
                  });
                }
                void queryClient.invalidateQueries({
                  queryKey: ['session-branches', forked.session.id],
                });
              } catch (error: unknown) {
                toast.error(describeError(error, locale).text);
              }
            })();
            return;
          }
          // 空闲态向原会话发起新一轮对话时推进已完成委派翻篇水位线（运行中插队 steer 与 edit_fork 分叉均不触发翻篇）
          if (!running && meta?.deliveryMode !== 'steer') {
            getDelegationVisibilityActions().retireCompletedOnNewTurn(
              activeHostId,
              sessionId,
              { currentItems: liveDelegations },
            );
          }
          const activeQuote = getTranscriptState().replyQuotes[sessionId];
          if (activeQuote) {
            getTranscriptState().recordSentReply(sessionId, text, activeQuote);
            getTranscriptState().setReplyQuote(sessionId, null);
          }
          void shell
            ?.send(sessionId, text, attachments, {
              deliveryMode: meta?.deliveryMode,
              segments: meta?.apiSegments,
              replyToNodeId: activeQuote?.nodeId ?? null,
              codeCommentIds: meta?.codeCommentIds,
            })
            .then(() => {
              if (meta?.codeCommentIds?.length) {
                void queryClient.invalidateQueries({
                  queryKey: queryKeys.codeCommentsRoot(),
                });
              }
            });
        }}
      />

      <RewindDialog
        open={rewindTarget !== null}
        onOpenChange={(open) => {
          if (!open && !rewinding) {
            setRewindTarget(null);
            setRewindError(null);
          }
        }}
        messageText={rewindTarget?.input.body ?? ''}
        attachmentCount={rewindAttachmentCount}
        discardedCount={rewindDiscardedCount}
        hasFileChangesAfter={hasFileChangesAfter}
        running={running}
        submitting={rewinding}
        error={rewindError}
        onConfirm={(revertFiles) => {
          void handleConfirmRewind(revertFiles);
        }}
      />
    </SessionFrame>
  );
}

/** 运行切入等待确认或结束时给读屏播报一次结果。 */
function useRunAnnouncements(session: Session | undefined) {
  const { pick } = useI18n();
  const lastRunId = useRef<string | null>(null);
  const lastStatus = useRef<string | null>(null);
  const runId =
    session?.active_run &&
    (session.active_run.status === 'running' ||
      session.active_run.status === 'waiting_for_user' ||
      session.active_run.status === 'waiting_for_peer')
      ? session.active_run.id
      : null;
  const status = session?.active_run?.status ?? null;
  useEffect(() => {
    const previousRunId = lastRunId.current;
    const previousStatus = lastStatus.current;
    lastRunId.current = runId;
    lastStatus.current = status;
    if (
      status === 'waiting_for_user' &&
      previousStatus !== 'waiting_for_user'
    ) {
      announce(pick({ zh: '需要你的确认', en: 'Your confirmation is needed' }));
      return;
    }
    if (previousRunId === null || runId !== null) return;
    if (status === 'completed') {
      announce(pick({ zh: '回复已完成', en: 'Response completed' }));
    } else if (status === 'failed') {
      announce(pick({ zh: '任务失败', en: 'Task failed' }));
    } else if (status === 'cancelled') {
      announce(pick({ zh: '任务已取消', en: 'Task cancelled' }));
    } else if (status === 'interrupted') {
      announce(pick({ zh: '任务被打断', en: 'Task interrupted' }));
    }
  }, [pick, runId, status]);
}
