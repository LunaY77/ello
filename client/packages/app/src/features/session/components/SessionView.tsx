import type { CommandSpec, SessionState } from '@ello/client';
import { Plus } from 'lucide-react';
import { useCallback, useEffect, useRef, type ReactNode } from 'react';

import { useOpenSession, useSessionState } from '../api/use-session';

import { Composer } from './composer/Composer';
import { SessionFrame, TranscriptSkeleton } from './SessionFrame';
import { DraftHeader, SessionHeader } from './SessionHeader';
import { Transcript } from './transcript/Transcript';

import { announce } from '@/components/announcer';
import { Button } from '@/components/ui/button';
import {
  hostFor,
  refreshSessions,
  registry,
  type AppCommandHost,
} from '@/features/commands';
import { useIsLocalDaemon, type ConnectionEntry } from '@/features/connection';
import { useDelayed } from '@/hooks/use-delayed';
import { errorText } from '@/lib/errors';
import { baseName } from '@/utils/path';

interface Props {
  entry: ConnectionEntry;
  sessionId: string;
  /** header 下方的横幅（连接状态），由路由组装。 */
  banner?: ReactNode;
}

/** 一个已打开的会话：header、横幅、transcript 与 composer。 */
export function SessionView({ entry, sessionId, banner }: Props) {
  const host = hostFor(entry);
  const open = useOpenSession(entry.id, entry.client, sessionId);
  const state = useSessionState(entry.id, sessionId);
  const loading = useDelayed(!state && open.phase === 'opening');
  useRunAnnouncements(state, host);
  const onRewind = useCallback(
    (seq: number) => {
      const spec = registry.get('session.rewind') as
        CommandSpec<AppCommandHost> | undefined;
      spec?.run(host, String(seq)).catch(() => undefined);
    },
    [host],
  );
  const local = useIsLocalDaemon(entry);
  const location = local ? baseName(state?.cwd ?? '') : entry.label;

  if (open.phase === 'missing' || (state?.sync === 'gone' && !state.error)) {
    return (
      <SessionFrame header={<DraftHeader title="会话" location="" />}>
        <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm">
          <p className="text-muted-foreground">会话不存在或已删除</p>
          <Button variant="outline" onClick={() => void host.newSession()}>
            <Plus />
            新会话
          </Button>
        </div>
      </SessionFrame>
    );
  }
  if (!state) {
    return (
      <SessionFrame
        header={<DraftHeader title="会话" location="" />}
        banner={banner}
      >
        {open.phase === 'failed' ? (
          <div className="flex flex-1 items-center justify-center text-sm">
            <p role="alert" className="text-destructive">
              {open.error.text}
              {open.error.code && (
                <span className="ml-2 font-mono text-2xs text-muted-foreground">
                  {open.error.code}
                </span>
              )}
            </p>
          </div>
        ) : (
          loading && <TranscriptSkeleton />
        )}
      </SessionFrame>
    );
  }
  return (
    <SessionFrame
      header={<SessionHeader session={state} host={host} location={location} />}
      banner={banner}
    >
      <Transcript
        connectionId={entry.id}
        client={entry.client}
        state={state}
        onRewind={onRewind}
      />
      <Composer connectionId={entry.id} host={host} session={state} />
    </SessionFrame>
  );
}

/** 运行结束时播报一次结果，并刷新列表中的运行状态。 */
function useRunAnnouncements(
  state: SessionState | undefined,
  host: AppCommandHost,
) {
  const last = useRef<string | null>(null);
  const lastRun = state?.entries.findLast((entry) => entry.kind === 'run');
  useEffect(() => {
    if (!lastRun || lastRun.kind !== 'run') return;
    if (last.current === null) {
      last.current = lastRun.key;
      return;
    }
    if (last.current === lastRun.key) return;
    last.current = lastRun.key;
    if (lastRun.status === 'completed') announce('回答完成');
    else if (lastRun.status === 'failed')
      announce(
        errorText(lastRun.error?.code, lastRun.error?.message ?? '运行失败'),
      );
    else announce('已中断');
    refreshSessions(host.client);
  }, [lastRun, host]);
}
