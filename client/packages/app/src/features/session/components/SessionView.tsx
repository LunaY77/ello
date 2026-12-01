import { useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowRightLeft, Plus, X } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { toast } from 'sonner';
import { useShallow } from 'zustand/react/shallow';

import { childRuns } from '../model/child';
import { ownerHistory } from '../model/history';
import { resolveSessionContext } from '../model/session-meta';
import { buildSteps, type Step } from '../model/steps';
import { useTranscript } from '../model/use-transcript';

import { ChildHeader } from './ChildHeader';
import { Composer } from './composer/Composer';
import { EmptySessionOwnerPicker } from './EmptySessionOwnerPicker';
import { RawTranscript } from './raw/RawTranscript';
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
import { Transcript, type TranscriptJumpHandle } from './transcript/Transcript';
import {
  countDiscardedAfter,
  detectFileChangesAfter,
  executeSafeRewind,
  restoreRewindById,
} from './transcript/transcript-rewind';
import {
  defaultMemoryTidyForBot,
  getTranscriptV2State,
  useTranscriptV2Store,
  type HandoffStrategy,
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
  ConnectionBanner,
  queryKeys,
  useShell,
  useWorkbench,
} from '@/features/connection';
import { useDelayed } from '@/hooks/use-delayed';
import { useI18n } from '@/hooks/use-i18n';
import {
  ANTIGRAVITY_FORMAT,
  CLAUDE_CODE_FORMAT,
  HARNESSES,
  type Session,
} from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate } from '@/lib/navigation';
import { usePrefsStore } from '@/store/prefs';
import { shellSelectors, useShellStore } from '@/store/shell';
import { draftKey, EMPTY_DRAFT, getUiState, useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

const NO_MERGED = [] as const;
const NO_PROMOTED = [] as const;

/** 一个会话（支持左右/上下双栏拆分视图）：header、连接横幅、对话视图与输入框。 */
export function SessionView({ sessionId }: { sessionId: string }) {
  const split = useUiStore((state) => state.split);
  const setSplit = useUiStore((state) => state.setSplit);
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

/** 拆分视图副面板顶栏：Bot 头像、会话标题、@botId 与关闭按钮。 */
function SplitPaneHeader({
  sessionId,
  onClose,
}: {
  sessionId: string;
  onClose: () => void;
}) {
  const shell = useShell();
  const { t } = useI18n();
  const { data: workbench } = useWorkbench();
  const sessionQuery = useQuery({
    queryKey: queryKeys.session(sessionId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.getSession(sessionId, signal);
    },
    enabled: shell !== null,
  });
  const ctx = useMemo(
    () => resolveSessionContext(workbench, sessionId),
    [workbench, sessionId],
  );
  const title = sessionQuery.data?.title?.trim() || '新会话';

  return (
    <div className="flex h-11 shrink-0 items-center gap-2 border-b border-border bg-muted/30 px-3 text-sm">
      {ctx.bot && (
        <BotAvatar
          icon={ctx.bot.icon}
          color={ctx.bot.color}
          avatar={ctx.bot.avatar}
          size="xs"
        />
      )}
      <span className="min-w-0 truncate font-medium text-foreground">
        {title}
      </span>
      {ctx.bot && (
        <span className="shrink-0 text-xs text-muted-foreground">
          @{ctx.bot.id}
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
  const { data: workbench, refresh: refreshWorkbench } = useWorkbench();
  const sessionQuery = useQuery({
    queryKey: queryKeys.session(sessionId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.getSession(sessionId, signal);
    },
    enabled: shell !== null,
  });
  const session = sessionQuery.data;
  const transcript = useTranscript(sessionId);
  const drafts = useShellStore(shellSelectors.drafts(sessionId));
  const outboxQuery = useQuery({
    queryKey: queryKeys.sessionOutbox(sessionId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.sessionOutbox(sessionId, signal);
    },
    enabled: shell !== null,
  });
  const outbox = outboxQuery.data ?? { items: [] };
  const outgoing = useShellStore(
    useShallow((state) =>
      Object.values(state.outgoing)
        .filter((item) => item.sessionId === sessionId)
        .sort((a, b) => a.createdAt - b.createdAt),
    ),
  );
  const history = useMemo(
    () => ownerHistory(transcript.records),
    [transcript.records],
  );
  const loading = useDelayed(transcript.status === 'loading');
  const child = session?.parent_id != null;
  const stepsResult = useMemo(
    () => buildSteps(transcript.records),
    [transcript.records],
  );
  const runs = useMemo(
    () => (child ? childRuns(stepsResult.steps) : null),
    [child, stepsResult.steps],
  );
  const ctx = useMemo(
    () => resolveSessionContext(workbench, sessionId),
    [workbench, sessionId],
  );

  // Transcript v2 interactive state
  const noiseLevel = useTranscriptV2Store((state) => state.noiseLevel);
  const rewindReceipt = useTranscriptV2Store(
    (state) => state.rewindReceipts[sessionId],
  );
  const replyQuote = useTranscriptV2Store(
    (state) => state.replyQuotes[sessionId],
  );
  const sentReplies = useTranscriptV2Store(
    (state) => state.sentReplies[sessionId],
  );
  const handoffOrigin = useTranscriptV2Store(
    (state) => state.handoffOrigins[sessionId],
  );
  const resumeOverride = useTranscriptV2Store(
    (state) => state.resumeOverrides[sessionId],
  );
  const dismissedResumeRun = useTranscriptV2Store(
    (state) => state.dismissedResumeRuns[sessionId],
  );
  const botIdForTidy = ctx.isHome && ctx.bot ? ctx.bot.id : null;
  const storedTidyRun = useTranscriptV2Store((state) =>
    botIdForTidy ? state.memoryTidyByBot[botIdForTidy] : undefined,
  );
  const mergedSideChats = useSideChatStore(
    (state) => state.mergedBySession[sessionId] ?? NO_MERGED,
  );
  const promotedTurns = useSideChatStore(
    (state) => state.promotedTurnsBySession[sessionId] ?? NO_PROMOTED,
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
  useEffect(() => {
    if (!shell || !ctx.meta?.unread) return;
    void shell.api
      .updateSessionMeta(sessionId, { unread: false })
      .then(() => refreshWorkbench());
  }, [shell, sessionId, ctx.meta?.unread, refreshWorkbench]);
  useRunAnnouncements(session);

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
          beforeNodeId: `nd_seq_${rewindTarget.seq}`,
          revertFiles,
          prefillText: rewindTarget.input.body,
          prefillFiles: rewindTarget.input.files.map((file) => file.name),
          discardedCount,
        });

        const key = draftKey(sessionId);
        const current = getUiState().drafts[key] ?? EMPTY_DRAFT;
        getUiState().setDraft(key, {
          ...current,
          text: result.prefillText,
        });
        for (const fileName of result.prefillFiles) {
          getUiState().addComposerChip(key, {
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
        void queryClient.invalidateQueries({ queryKey: queryKeys.workbench() });
        void queryClient.invalidateQueries({
          queryKey: queryKeys.session(sessionId),
        });

        getTranscriptV2State().setRewindReceipt(sessionId, result.receipt);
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
        setRewindError(describeError(error).text);
      } finally {
        setRewinding(false);
      }
    },
    [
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
        void queryClient.invalidateQueries({ queryKey: queryKeys.workbench() });
        void queryClient.invalidateQueries({
          queryKey: queryKeys.session(sessionId),
        });
        getTranscriptV2State().setRewindReceipt(sessionId, null);
        toast.success(t('rewind.restored'));
      } catch (error: unknown) {
        setRestoreError(describeError(error).text);
      } finally {
        setRestoring(false);
      }
    },
    [queryClient, restoring, sessionId, shell, t],
  );

  const handleInspectSideChat = useCallback((sideChatId: string) => {
    const thread = getSideChatState().threads[sideChatId];
    if (!thread) return;
    usePrefsStore.getState().setRightPanelOpen(true);
    getUiState().openPanelTab({
      id: thread.id,
      kind: 'fork',
      sourceSessionId: thread.sourceSessionId,
      sourceSeq: thread.sourceSeq,
      botId: thread.botId ?? undefined,
      title: thread.title,
      excerpt: thread.excerpt,
    });
  }, []);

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
          resumeOverride.currentHarness ?? pick(HARNESSES[ctx.engine].label),
        fallbackModels: resumeOverride.fallbackModels,
      };
    }
    const runningNow = session?.running_run_id != null;
    if (runningNow) return null;
    const isModelUnavailable =
      lastEndedStep?.status === 'failed' &&
      lastEndedStep.errorCode === 'MODEL_UNAVAILABLE';
    const isInterrupted =
      session?.last_run_status === 'interrupted' ||
      lastEndedStep?.status === 'interrupted';
    if (!isModelUnavailable && !isInterrupted) return null;
    const runKey = lastEndedStep?.runId ?? session?.updated_at ?? 'interrupted';
    if (dismissedResumeRun === runKey) return null;
    const harnessModels = HARNESSES[ctx.engine].models
      .filter((model) => model !== ctx.model)
      .map((model) => ({ model, harness: pick(HARNESSES[ctx.engine].label) }));
    const crossFallback: FallbackModelOption[] = [
      ...harnessModels,
      { model: 'Claude Sonnet 5.5', harness: 'Claude Code' },
      { model: 'GPT-5.5 Codex', harness: 'Codex' },
    ].filter(
      (item, idx, arr) =>
        item.model !== ctx.model &&
        arr.findIndex((other) => other.model === item.model) === idx,
    );
    return {
      runKey,
      kind: isModelUnavailable
        ? ('model_unavailable' as const)
        : ('interrupted' as const),
      reason: lastEndedStep?.errorMessage ?? null,
      unavailableModel: ctx.model,
      currentHarness: pick(HARNESSES[ctx.engine].label),
      fallbackModels: crossFallback,
    };
  }, [
    ctx.engine,
    ctx.model,
    dismissedResumeRun,
    lastEndedStep,
    pick,
    resumeOverride,
    session?.last_run_status,
    session?.running_run_id,
    session?.updated_at,
  ]);

  const handleResumeRun = useCallback(
    async (fallback?: FallbackModelOption) => {
      if (!activeResumeState || resuming) return;
      setResuming(true);
      setResumeError(null);
      try {
        if (shell && fallback) {
          await shell.api.updateSessionMeta(sessionId, {
            model: fallback.model,
          });
          await refreshWorkbench();
        }
        if (shell) {
          await shell.send(
            sessionId,
            fallback
              ? t('resume.promptWithModel', { model: fallback.model })
              : t('resume.prompt'),
            [],
          );
        }
        if (resumeOverride) {
          getTranscriptV2State().setResumeOverride(sessionId, {
            ...resumeOverride,
            resolved: true,
          });
        } else {
          getTranscriptV2State().dismissResumeForRun(
            sessionId,
            activeResumeState.runKey,
          );
        }
        toast.success(t('resume.resumed'));
      } catch (error: unknown) {
        setResumeError(describeError(error).text);
      } finally {
        setResuming(false);
      }
    },
    [
      activeResumeState,
      refreshWorkbench,
      resumeOverride,
      resuming,
      sessionId,
      shell,
      t,
    ],
  );

  if (transcript.status === 'missing') {
    return (
      <SessionFrame header={isSplitPane ? null : <PlainHeader title="会话" />}>
        <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm">
          <p className="text-muted-foreground">没有这个会话</p>
          <Button
            variant="outline"
            onClick={() => {
              navigate(null);
            }}
          >
            <Plus />
            新会话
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
    <PlainHeader title="会话" />
  );
  const banner = isSplitPane ? null : <ConnectionBanner />;

  if (transcript.status !== 'ready') {
    return (
      <SessionFrame header={header} banner={banner}>
        {transcript.status === 'error' && transcript.error ? (
          <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm">
            <p role="alert" className="text-destructive">
              读取记录失败：{transcript.error.text}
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
              重试
            </Button>
          </div>
        ) : (
          <div className="flex-1">{loading && <TranscriptSkeleton />}</div>
        )}
      </SessionFrame>
    );
  }
  const running = session?.running_run_id != null;
  if (session && child) {
    // 外部 Harness 的过程在原始记录里；原生的子会话和普通会话一样读会话记录（含流式输出）。
    const external =
      session.raw_format === CLAUDE_CODE_FORMAT ||
      session.raw_format === ANTIGRAVITY_FORMAT ||
      session.harness === 'claude-code' ||
      session.harness === 'antigravity';
    return (
      <SessionFrame header={header} banner={banner}>
        {external && runs ? (
          <RawTranscript
            sessionId={sessionId}
            harness={session.harness}
            endedRuns={runs.ended}
            running={running}
            tasks={runs.tasks}
          />
        ) : (
          <Transcript
            sessionId={sessionId}
            transcript={transcript}
            stepsResult={stepsResult}
            outgoing={outgoing}
            runningRunId={session.running_run_id}
            drafts={drafts}
            outbox={outbox.items}
            noiseLevel={noiseLevel}
          />
        )}
        <p className="shrink-0 border-t border-border px-6 py-3 text-center text-xs text-muted-foreground">
          这是 Ello 分派出去的任务，要调整请对 Ello 说。
        </p>
      </SessionFrame>
    );
  }

  const showOwnerPicker =
    !running &&
    !ctx.isHome &&
    transcript.records.length === 0 &&
    outgoing.length === 0 &&
    promotedTurns.length === 0 &&
    workbench !== null &&
    ctx.bot !== null;

  const memoryTidyRun =
    botIdForTidy && ctx.bot?.memTidy.on
      ? (storedTidyRun ?? defaultMemoryTidyForBot(botIdForTidy, locale))
      : null;

  const topNotice =
    handoffOrigin || memoryTidyRun ? (
      <>
        {handoffOrigin && (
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
              const res = await getTranscriptV2State().undoMemoryTidy(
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
    ? detectFileChangesAfter(stepsResult.steps, rewindTarget.key)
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
            getTranscriptV2State().setRewindReceipt(sessionId, null);
          }}
        />
      )}

      <Transcript
        sessionId={sessionId}
        transcript={transcript}
        stepsResult={stepsResult}
        outgoing={outgoing}
        runningRunId={session?.running_run_id ?? null}
        drafts={drafts}
        outbox={outbox.items}
        noiseLevel={noiseLevel}
        topNotice={topNotice}
        mergedSideChats={mergedSideChats}
        onInspectSideChat={handleInspectSideChat}
        promotedTurns={promotedTurns}
        sentReplies={sentReplies}
        onRequestRewind={shell ? handleRequestRewind : undefined}
        jumpHandleRef={jumpHandleRef}
        emptyState={
          showOwnerPicker && ctx.bot ? (
            <EmptySessionOwnerPicker
              sessionId={sessionId}
              bot={ctx.bot}
              bots={workbench.bots}
              onUpdated={refreshWorkbench}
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
            getTranscriptV2State().setReplyQuote(sessionId, null);
          }}
        />
      )}

      <Composer
        sessionId={sessionId}
        history={history}
        running={running}
        isSplitPane={isSplitPane}
        onSubmit={(text, attachments) => {
          const activeQuote = getTranscriptV2State().replyQuotes[sessionId];
          if (activeQuote) {
            getTranscriptV2State().recordSentReply(
              sessionId,
              text,
              activeQuote,
            );
            getTranscriptV2State().setReplyQuote(sessionId, null);
          }
          void shell?.send(sessionId, text, attachments);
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

/** 运行结束时给读屏播报一次结果。 */
function useRunAnnouncements(session: Session | undefined) {
  const last = useRef<string | null>(null);
  const runId = session?.running_run_id ?? null;
  const status = session?.last_run_status ?? null;
  useEffect(() => {
    const previous = last.current;
    last.current = runId;
    if (previous === null || runId !== null) return;
    if (status === 'completed') announce('回复已完成');
    else if (status === 'failed') announce('任务失败');
    else if (status === 'cancelled') announce('任务已取消');
    else if (status === 'interrupted') announce('任务被打断');
  }, [runId, status]);
}
