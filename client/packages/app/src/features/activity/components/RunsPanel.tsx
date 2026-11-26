import { useMemo, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { RUN_STATUS_TEXT, runErrorText, triggerText } from '../model/labels';
import { useRunsQuery } from '../model/use-activity-queries';
import { useEnsureSessions } from '../model/use-ensure-sessions';

import { LoadMore, PanelState, SectionTitle } from './PanelState';

import { ConfirmDialog } from '@/components/confirm';
import { Breathing } from '@/components/status';
import { DurationClock, RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { routeHref } from '@/config/paths';
import { useShell } from '@/features/connection';
import type { Run, Session } from '@/lib/api';
import { isConflict } from '@/lib/errors';
import { cn } from '@/utils/cn';

/** 运行：正在跑的在前（可取消），其后是最近结束的；点一行打开它所在的会话。 */
export function RunsPanel() {
  const { list, reload, loadMore } = useRunsQuery();
  const runSessionIds = useMemo(
    () => list.items.map((run) => run.session_id),
    [list.items],
  );
  const runSessions = useEnsureSessions(runSessionIds);
  const parentIds = useMemo(() => {
    const ids: (string | null)[] = [];
    for (const session of runSessions.values()) {
      if (session.parent_id) ids.push(session.parent_id);
    }
    return ids;
  }, [runSessions]);
  const parentSessions = useEnsureSessions(parentIds);

  const running = list.items.filter((run) => run.status === 'running');
  const recent = list.items.filter((run) => run.status !== 'running');
  return (
    <PanelState
      list={list}
      what="运行"
      empty={
        <>现在没有在做的事。对 Ello 说一句话，它开始工作后会出现在这里。</>
      }
      onRetry={reload}
    >
      {running.length > 0 && (
        <section aria-label="正在运行">
          <SectionTitle count={running.length}>正在运行</SectionTitle>
          <ul className="flex flex-col gap-2">
            {running.map((run) => (
              <RunRow
                key={run.id}
                run={run}
                sessions={runSessions}
                parents={parentSessions}
              />
            ))}
          </ul>
        </section>
      )}
      {recent.length > 0 && (
        <section aria-label="最近">
          <SectionTitle>最近</SectionTitle>
          <ul className="flex flex-col gap-2">
            {recent.map((run) => (
              <RunRow
                key={run.id}
                run={run}
                sessions={runSessions}
                parents={parentSessions}
              />
            ))}
          </ul>
          <LoadMore list={list} onMore={loadMore} />
        </section>
      )}
    </PanelState>
  );
}

function RunRow({
  run,
  sessions,
  parents,
}: {
  run: Run;
  sessions: Map<string, Session>;
  parents: Map<string, Session>;
}) {
  const shell = useShell();
  const session = sessions.get(run.session_id);
  const parentId = session?.parent_id ?? null;
  const parent = parentId ? parents.get(parentId) : undefined;
  const scheduled = session?.timer_id != null;
  const parentTitle = parentId ? parent?.title?.trim() || '新会话' : null;
  const delegated = parentId !== null;
  const [confirming, setConfirming] = useState(false);
  const running = run.status === 'running';
  const error = runErrorText(run);
  const title = run.session_title?.trim() || '新会话';
  return (
    <li
      className={cn(
        'flex items-start gap-2 rounded-lg border border-border px-3 py-2.5 transition-colors duration-[120ms] hover:bg-accent/40',
        run.status === 'failed' && 'border-destructive/40',
      )}
    >
      <Link
        to={routeHref(run.session_id)}
        className="flex min-w-0 flex-1 flex-col gap-1 rounded-sm outline-none focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      >
        <span className="flex items-center gap-2 text-sm">
          {running && <Breathing label="运行中" />}
          {delegated && (
            <span className="shrink-0 rounded-sm border border-border px-1.5 text-2xs text-muted-foreground">
              {run.agent}
            </span>
          )}
          <span className="min-w-0 flex-1 truncate font-medium" title={title}>
            {title}
          </span>
          <span
            className={cn(
              'shrink-0 text-2xs text-muted-foreground',
              run.status === 'failed' && 'text-destructive',
              run.status === 'interrupted' && 'text-warning',
              running && 'text-success',
            )}
          >
            {RUN_STATUS_TEXT[run.status]}
          </span>
        </span>
        <span className="flex flex-wrap items-center gap-x-2 text-2xs text-muted-foreground tabular-nums">
          <span>
            {delegated
              ? `Ello 在「${parentTitle ?? '…'}」里委派`
              : triggerText(run, scheduled)}
          </span>
          <span aria-hidden>·</span>
          <RelativeTime
            value={run.started_at}
            mode="ago"
            suffix={running ? '开始' : ''}
          />
          <span aria-hidden>·</span>
          <DurationClock
            startedAt={run.started_at}
            endedAt={run.ended_at}
            running={running}
            prefix={running ? '已运行 ' : '用时 '}
          />
        </span>
        {error && (
          <span className="text-xs break-words text-destructive">{error}</span>
        )}
      </Link>
      {running && (
        <Button
          variant="ghost"
          size="xs"
          aria-label={`取消运行：${title}`}
          onClick={() => {
            setConfirming(true);
          }}
        >
          取消
        </Button>
      )}
      {(running || confirming) && (
        <ConfirmDialog
          open={confirming}
          onOpenChange={setConfirming}
          title="取消这次运行？"
          description={`Ello 会停下「${title}」正在做的事。已经完成的部分不会撤销。`}
          confirmLabel="取消这次运行"
          destructive
          onConfirm={async () => {
            if (!shell) return;
            try {
              await shell.cancelRun(run.id);
            } catch (error) {
              if (!isConflict(error)) throw error;
              toast.error('这次运行已经结束了，列表已更新。');
              return;
            }
            toast('已取消这次运行');
          }}
        />
      )}
    </li>
  );
}
