import { useQuery } from '@tanstack/react-query';
import { Plus, X } from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';
import { useShallow } from 'zustand/react/shallow';

import { childRuns } from '../model/child';
import { ownerHistory } from '../model/history';
import { resolveSessionContext } from '../model/session-meta';
import { buildSteps } from '../model/steps';
import { useTranscript } from '../model/use-transcript';

import { ChildHeader } from './ChildHeader';
import { Composer } from './composer/Composer';
import { EmptySessionOwnerPicker } from './EmptySessionOwnerPicker';
import { RawTranscript } from './raw/RawTranscript';
import { SessionFrame, TranscriptSkeleton } from './SessionFrame';
import { PlainHeader, SessionHeader } from './SessionHeader';
import { Transcript } from './transcript/Transcript';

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
  type Session,
} from '@/lib/api';
import { navigate } from '@/lib/navigation';
import { shellSelectors, useShellStore } from '@/store/shell';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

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
            className="flex size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <X aria-hidden className="size-3.5" />
          </button>
        </TooltipTrigger>
        <TooltipContent>{t('session.closeSplit')}</TooltipContent>
      </Tooltip>
    </div>
  );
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

  useEffect(() => shell?.openStream(sessionId), [shell, sessionId]);
  useEffect(() => {
    if (!shell || !ctx.meta?.unread) return;
    void shell.api
      .updateSessionMeta(sessionId, { unread: false })
      .then(() => refreshWorkbench());
  }, [shell, sessionId, ctx.meta?.unread, refreshWorkbench]);
  useRunAnnouncements(session);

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
    workbench !== null &&
    ctx.bot !== null;

  return (
    <SessionFrame header={header} banner={banner}>
      <Transcript
        sessionId={sessionId}
        transcript={transcript}
        stepsResult={stepsResult}
        outgoing={outgoing}
        runningRunId={session?.running_run_id ?? null}
        drafts={drafts}
        outbox={outbox.items}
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
      <Composer
        sessionId={sessionId}
        history={history}
        running={running}
        isSplitPane={isSplitPane}
        onSubmit={(text, attachments) => {
          void shell?.send(sessionId, text, attachments);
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
