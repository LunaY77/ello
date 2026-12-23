import { useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowRightLeft, Plus, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';

import { childRuns } from '../model/child';
import { ownerHistory } from '../model/history';
import { resolveSessionContext } from '../model/session-meta';
import { buildSteps, type Step } from '../model/steps';
import { useTranscript } from '../model/use-transcript';

import { ChildHeader } from './ChildHeader';
import { Composer } from './composer/Composer';
import {
  LiveDelegationPill,
  mapApiDelegationToLiveItem,
  type LiveDelegationItem,
} from './delegation';
import { EmptySessionOwnerPicker } from './EmptySessionOwnerPicker';
import { SessionFrame, TranscriptSkeleton } from './SessionFrame';
import { PlainHeader, SessionHeader } from './SessionHeader';
import { MemoryTidyReceipt } from './transcript/MemoryTidyReceipt';
import { ReplyQuoteBar } from './transcript/ReplyQuoteBar';
import {
  ResumeBanner,
  type FallbackModelOption,
} from './transcript/ResumeBanner';
import { RewindDialog } from './transcript/RewindDialog';
import { RewindRestoreBanner } from './transcript/RewindRestoreBanner';
import {
  getSideChatState,
  useSideChatStore,
} from './transcript/side-chat-store';
import {
  Transcript,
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
import { BotAvatar } from '@/components/bot-avatar';
import { Button } from '@/components/ui/button';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import {
  ScrolledAwayDecisionPill,
  SessionTasksBar,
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
import { useStreamBuffers, useStreamRunErrors } from '@/store/stream-buffer';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  useSpaceV3,
  useSplitView,
  useWorkbenchActions,
} from '@/store/workbench';
import { listGroups } from '@/store/workbench-layout';
import { cn } from '@/utils/cn';
import { formatCompactAge } from '@/utils/format';

const NO_MERGED = [] as const;
const NO_PROMOTED = [] as const;
const NO_OUTBOX = [] as const;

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

/** 一个会话（支持左右/上下双栏拆分视图）：header、连接横幅、对话视图与输入框。 */
export function SessionView({ sessionId }: { sessionId: string }) {
  const split = useSplitView();
  const setSplit = useWorkbenchActions().setSplit;
  const hasSplit = Boolean(split && split.sessionId !== sessionId);

  if (!hasSplit || !split) {
    return <SessionPane sessionId={sessionId} />;
  }

  return (
    <div
      data-testid="split-view"
      className={cn(
        'flex h-full min-h-0 min-w-0 flex-1',
        split.direction === 'down'
          ? 'flex-col divide-y divide-border'
          : 'flex-row divide-x divide-border',
      )}
    >
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <SessionPane sessionId={sessionId} />
      </div>
      <div className="flex min-h-0 min-w-0 flex-1 flex-col">
        <SplitPaneHeader
          sessionId={split.sessionId}
          onClose={() => {
            setSplit(null);
          }}
        />
        <SessionPane
          key={split.sessionId}
          sessionId={split.sessionId}
          isSplitPane
        />
      </div>
    </div>
  );
}

/** 拆分视图副面板顶栏：Bot 头像、会话标题、@botHandle 与关闭按钮。 */
function SplitPaneHeader({
  sessionId,
  onClose,
}: {
  sessionId: string;
  onClose: () => void;
}) {
  const { t, pick } = useI18n();
  const { data: session } = useSession(sessionId);
  const { bots } = useBots();
  const { projects } = useProjects();
  const { harnesses } = useHarnesses();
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
  const title =
    session?.title.trim() || pick({ zh: '新会话', en: 'New conversation' });

  return (
    <div className="flex h-11 shrink-0 items-center gap-2 border-b border-border bg-muted/30 px-3 text-sm">
      {ctx.bot && (
        <BotAvatar
          botId={ctx.bot.id}
          icon={ctx.bot.icon}
          color={ctx.bot.color}
          avatar={ctx.bot.avatar_ref}
          name={ctx.bot.name}
          size="xs"
        />
      )}
      <span className="min-w-0 truncate font-medium text-foreground">
        {title}
      </span>
      {ctx.bot && (
        <span className="shrink-0 text-xs text-muted-foreground">
          {ctx.bot.name}
        </span>
      )}
      <span className="flex-1" />
      <Tooltip>
        <TooltipTrigger asChild>
          <button
            type="button"
            aria-label={t('session.closeSplit')}
            onClick={onClose}
            className="flex size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <X aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent>{t('session.closeSplit')}</TooltipContent>
      </Tooltip>
    </div>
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
}: {
  sessionId: string;
  isSplitPane?: boolean;
}) {
  const shell = useShell();
  const queryClient = useQueryClient();
  const { locale, t, pick } = useI18n();
  const { data: session } = useSession(sessionId);
  const { bots } = useBots();
  const { projects } = useProjects();
  const { harnesses } = useHarnesses();
  const transcript = useTranscript(sessionId);
  const drafts = useStreamBuffers(sessionId);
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
  const runs = useMemo(
    () => (child ? childRuns(stepsResult.steps) : null),
    [child, stepsResult.steps],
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
  const storedTidyRun = useTranscriptStore((state) =>
    botIdForTidy ? state.memoryTidyByBot[botIdForTidy] : undefined,
  );
  const tidyRunsQuery = useBotMemoryTidyRuns(botIdForTidy);
  const latestServerTidyRun = tidyRunsQuery.data?.items[0] ?? null;

  const mergedSideChats = useSideChatStore(
    (state) => state.mergedBySession[sessionId] ?? NO_MERGED,
  );
  const promotedTurns = useSideChatStore(
    (state) => state.promotedTurnsBySession[sessionId] ?? NO_PROMOTED,
  );
  const sideChatThreads = useSideChatStore((state) => state.threads);

  const delegationsQuery = useSessionDelegations(
    sessionId,
    transcript.status === 'ready',
  );
  const liveDelegations = useMemo<LiveDelegationItem[]>(
    () => (delegationsQuery.data?.items ?? []).map(mapApiDelegationToLiveItem),
    [delegationsQuery.data?.items],
  );
  const spaceV3 = useSpaceV3(ctx.bot ? botSpaceKey(ctx.bot.id) : null);
  const activePeekDelegationId = useMemo(() => {
    if (!spaceV3) return null;
    const sessionLayout = spaceV3.layoutsBySessionId[sessionId];
    if (!sessionLayout) return null;
    for (const group of listGroups(sessionLayout)) {
      const activeTab = spaceV3.tabsById[group.active];
      if (activeTab?.kind === 'delegation_peek') {
        if (activeTab.delegationId) return activeTab.delegationId;
        const matched = liveDelegations.find(
          (item) => item.sessionId === activeTab.delegationSessionId,
        );
        if (matched) return matched.id;
      }
    }
    return null;
  }, [liveDelegations, sessionId, spaceV3]);

  const sideQuestionRows = useMemo<SideQuestionFoldRowData[]>(() => {
    const rows: SideQuestionFoldRowData[] = [];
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
      });
    }

    return rows;
  }, [mergedSideChats, session?.side_chats, sessionId, sideChatThreads, t]);

  const handlePeekDelegation = useCallback(
    (item: LiveDelegationItem) => {
      const wb = getWorkbenchState();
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
      getWorkbenchActions().openSessionDelegationPeekTab(
        targetBotId,
        sessionId,
        {
          delegationId: item.id,
          childSessionId: item.sessionId,
          title: item.title || item.botName,
          botName: item.botName,
          botAvatar: item.botAvatar,
        },
      );
    },
    [ctx.bot?.id, session?.bot_id, sessionId],
  );

  const handleOpenFullDelegationSession = useCallback(
    (item: LiveDelegationItem) => {
      navigate(item.sessionId);
    },
    [],
  );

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
          ) || undefined,
      })),
    [sessionWorkItems],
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
        void queryClient.invalidateQueries({
          queryKey: queryKeys.session(sessionId),
        });
        void queryClient.invalidateQueries({ queryKey: ['sessions'] });
        getTranscriptState().setRewindReceipt(sessionId, null);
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
        sourceSeq: thread?.sourceSeq,
        sourceNodeId:
          thread?.sourceNodeId ?? sideSummary?.forked_at_node_id ?? undefined,
        sideSessionId: resolvedSideSessionId,
        botId: resolvedBotId ?? undefined,
        title: resolvedTitle,
        excerpt: thread?.excerpt,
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
      lastEndedStep.errorCode === 'MODEL_UNAVAILABLE';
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

  if (transcript.status === 'missing') {
    return (
      <SessionFrame
        header={
          isSplitPane ? null : (
            <PlainHeader title={pick({ zh: '会话', en: 'Conversation' })} />
          )
        }
      >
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
  const header = isSplitPane ? null : session ? (
    child ? (
      <ChildHeader
        session={session}
        startedAt={runs?.startedAt ?? null}
        endedAt={runs?.endedAt ?? null}
      />
    ) : (
      <SessionHeader session={session} />
    )
  ) : (
    <PlainHeader title={pick({ zh: '会话', en: 'Conversation' })} />
  );
  const banner = isSplitPane ? null : <ConnectionBanner />;

  if (transcript.status !== 'ready') {
    return (
      <SessionFrame header={header} banner={banner}>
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
    botIdForTidy && ctx.bot?.mem_tidy_config.enabled
      ? (storedTidyRun ??
        (latestServerTidyRun ? mapServerTidyRun(latestServerTidyRun) : null))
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
              if (shell && latestServerTidyRun?.id === tidyId) {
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
                return;
              }
              const res = await getTranscriptState().undoMemoryTidy(
                botIdForTidy,
                tidyId,
                scope,
                locale,
              );
              if (res.skippedModifiedTopics.length > 0) {
                toast.success(
                  t('tidy.undoneSkipped', {
                    n: res.skippedModifiedTopics.length,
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

  return (
    <SessionFrame header={header} banner={banner}>
      {rewindReceipt && (
        <RewindRestoreBanner
          receipt={rewindReceipt}
          restoring={restoring}
          error={restoreError}
          onRestore={(rewindId) => {
            void handleRestoreRewind(rewindId);
          }}
          onDismiss={() => {
            getTranscriptState().setRewindReceipt(sessionId, null);
          }}
        />
      )}

      <SessionTasksBar
        tasks={sessionTasks}
        onSelectTask={handleSelectSessionTask}
      />

      <Transcript
        sessionId={sessionId}
        transcript={transcript}
        stepsResult={stepsResult}
        outgoing={outgoing}
        runningRunId={activeRunId}
        drafts={drafts}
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
        nativeRewindSupported={nativeRewindSupported}
        branchGroupsByNodeId={branchGroupsByNodeId}
        onSelectBranch={handleSelectBranch}
        jumpHandleRef={jumpHandleRef}
        worktreeId={effectiveWorktreeId}
        workItemsById={workItemsById}
        onPendingDecisionVisibilityChange={setPendingDecisionVisibility}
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

      {liveDelegations.length > 0 ? (
        <div
          data-testid="session-live-delegation-pill-slot"
          className="mx-auto flex w-full max-w-[calc(720rem/14+72rem/14)] shrink-0 justify-center px-9 pb-2 @max-[440px]:px-3 @max-[401px]:px-2"
        >
          <LiveDelegationPill
            delegations={liveDelegations}
            activePeekId={activePeekDelegationId}
            onPeekDelegation={handlePeekDelegation}
            onReviewDecision={handlePeekDelegation}
            onOpenFullSession={handleOpenFullDelegationSession}
            leadingSlot={
              activePendingDecisionVisibility.scrolledAway &&
              activePendingDecisionVisibility.pendingCount > 0 ? (
                <div
                  data-testid="session-scrolled-away-pill-slot"
                  className="contents"
                >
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
              ) : undefined
            }
          />
        </div>
      ) : (
        activePendingDecisionVisibility.scrolledAway &&
        activePendingDecisionVisibility.pendingCount > 0 && (
          <div
            data-testid="session-scrolled-away-pill-slot"
            className="mx-auto flex w-full max-w-[calc(720rem/14+72rem/14)] shrink-0 justify-center px-9 pb-2 @max-[440px]:px-3 @max-[401px]:px-2"
          >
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
        )
      )}

      <Composer
        sessionId={sessionId}
        history={history}
        running={running}
        isSplitPane={isSplitPane}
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
