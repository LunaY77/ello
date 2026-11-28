import { useQuery } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';
import { useShallow } from 'zustand/react/shallow';

import { childRuns } from '../model/child';
import { ownerHistory } from '../model/history';
import { buildSteps } from '../model/steps';
import { useTranscript } from '../model/use-transcript';

import { ChildHeader } from './ChildHeader';
import { Composer } from './composer/Composer';
import { RawTranscript } from './raw/RawTranscript';
import { SessionFrame, TranscriptSkeleton } from './SessionFrame';
import { PlainHeader, SessionHeader } from './SessionHeader';
import { Transcript } from './transcript/Transcript';

import { announce } from '@/components/announcer';
import { Button } from '@/components/ui/button';
import { ConnectionBanner, queryKeys, useShell } from '@/features/connection';
import { useDelayed } from '@/hooks/use-delayed';
import {
  ANTIGRAVITY_FORMAT,
  CLAUDE_CODE_FORMAT,
  type Session,
} from '@/lib/api';
import { navigate } from '@/lib/navigation';
import { shellSelectors, useShellStore } from '@/store/shell';

/** 一个会话：header、连接横幅、对话视图与输入框。 */
export function SessionView({ sessionId }: { sessionId: string }) {
  const shell = useShell();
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

  useEffect(() => shell?.openStream(sessionId), [shell, sessionId]);
  useRunAnnouncements(session);

  if (transcript.status === 'missing') {
    return (
      <SessionFrame header={<PlainHeader title="会话" />}>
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
  const header = session ? (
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
  if (transcript.status !== 'ready') {
    return (
      <SessionFrame header={header} banner={<ConnectionBanner />}>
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
      <SessionFrame header={header} banner={<ConnectionBanner />}>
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
  return (
    <SessionFrame header={header} banner={<ConnectionBanner />}>
      <Transcript
        sessionId={sessionId}
        transcript={transcript}
        stepsResult={stepsResult}
        outgoing={outgoing}
        runningRunId={session?.running_run_id ?? null}
        drafts={drafts}
        outbox={outbox.items}
      />
      <Composer
        sessionId={sessionId}
        history={history}
        running={running}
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
