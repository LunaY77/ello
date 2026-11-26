import { useQuery } from '@tanstack/react-query';
import { Pause, Play } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { AsyncState } from '@/components/async-state';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { paths } from '@/config/paths';
import { queryKeys, useShell } from '@/features/connection';
import type { DreamRun, Timer } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';
import { describeCron } from '@/utils/cron';
import { localDateTime } from '@/utils/format';

const STATUS_TEXT: Record<Timer['status'], string> = {
  active: '等待下一次整理',
  paused: '已暂停，不会再自动整理',
  done: '已完成',
  cancelled: '已取消',
};

/** 整理的记录：dream 是一条系统日程，每次触发是一个会话；这里直接消费 `GET /v1/dream/runs` 摘要。 */
export function DreamPanel() {
  const shell = useShell();
  const timersQuery = useQuery({
    queryKey: queryKeys.timers({ status: 'active,paused' }),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listTimers(
        { status: 'active,paused', limit: 200 },
        signal,
      );
    },
    enabled: shell !== null,
  });
  const items = timersQuery.data?.items ?? [];
  const dream = items.find(
    (timer) => timer.created_by === 'system' && timer.name === 'dream',
  );
  if (timersQuery.isLoading && !items.length)
    return (
      <p className="pt-2 text-sm text-muted-foreground">正在读取整理日程…</p>
    );
  if (timersQuery.isError && !items.length)
    return (
      <div className="flex flex-col items-start gap-2 pt-2 text-sm">
        <p role="alert" className="text-destructive">
          读取整理日程失败：{describeError(timersQuery.error).text}
        </p>
        <Button
          variant="outline"
          size="sm"
          onClick={() => void timersQuery.refetch()}
        >
          重试
        </Button>
      </div>
    );
  if (!dream)
    return (
      <p className="pt-2 text-sm text-muted-foreground">
        还没有自动整理的日程。Ello
        开始运行并开启记忆后，会每天自动整理一次记忆。
      </p>
    );
  return <DreamRuns timer={dream} />;
}

function DreamRuns({ timer }: { timer: Timer }) {
  const shell = useShell();
  const runsQuery = useQuery({
    queryKey: queryKeys.dreamRuns(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.dreamRuns({ limit: 20 }, signal);
    },
    enabled: shell !== null,
  });
  const [busy, setBusy] = useState(false);
  const paused = timer.status === 'paused';
  const toggle = async () => {
    if (!shell) return;
    setBusy(true);
    try {
      await shell.setTimerStatus(timer.id, paused ? 'active' : 'paused');
    } catch (error) {
      toast.error(
        `${paused ? '恢复' : '暂停'}失败：${describeError(error).text}`,
      );
    } finally {
      setBusy(false);
    }
  };
  const when = timer.cron ? describeCron(timer.cron) : '';
  const runs = runsQuery.data?.items ?? [];
  const status = runsQuery.isError
    ? 'error'
    : runsQuery.data
      ? 'ready'
      : 'loading';
  return (
    <>
      <div className="flex items-start gap-3 rounded-lg border border-border px-4 py-3">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex items-center gap-2 text-sm font-medium">
            <span>自动整理</span>
            {when && (
              <span className="text-xs font-normal text-muted-foreground">
                · {when}
              </span>
            )}
          </div>
          <p
            className={cn(
              'text-xs',
              paused ? 'text-warning' : 'text-muted-foreground',
            )}
          >
            {STATUS_TEXT[timer.status]}
            {!paused && timer.next_fire_local && (
              <>
                {' · 下次整理 '}
                <RelativeTime value={timer.next_fire_local} mode="localFire" />
              </>
            )}
          </p>
        </div>
        {(timer.status === 'active' || paused) && (
          <Button
            variant="outline"
            size="sm"
            disabled={busy}
            onClick={() => void toggle()}
          >
            {paused ? <Play /> : <Pause />}
            {paused ? '恢复' : '暂停'}
          </Button>
        )}
      </div>
      <h2 className="pt-1 text-xs font-medium text-muted-foreground">
        最近的整理
      </h2>
      <AsyncState
        status={status}
        hasContent={status === 'ready' || runs.length > 0}
        what="整理的记录"
        error={runsQuery.error ? describeError(runsQuery.error) : null}
        onRetry={() => void runsQuery.refetch()}
      >
        {runs.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            还没有整理过。第一次整理之后，每次写了、删了哪些记忆会列在这里。
          </p>
        ) : (
          <ul className="flex flex-col gap-2">
            {runs.map((run) => (
              <RunRow key={run.session_id} run={run} />
            ))}
          </ul>
        )}
      </AsyncState>
    </>
  );
}

function RunRow({ run }: { run: DreamRun }) {
  const changed = run.writes.length + run.deletes.length;
  return (
    <li className="flex flex-col gap-1.5 rounded-lg border border-border px-4 py-3">
      <div className="flex items-baseline gap-2">
        <span className="text-sm font-medium tabular-nums">
          {localDateTime(run.created_at)}
        </span>
        {run.running && (
          <span className="text-2xs text-muted-foreground">正在整理…</span>
        )}
        {run.last_run_status === 'failed' && (
          <span className="text-2xs text-destructive">这次出错了</span>
        )}
        <Link
          to={paths.session.getHref(run.session_id)}
          className="ml-auto shrink-0 rounded-sm text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          查看这次会话
        </Link>
      </div>
      {changed === 0 && (
        <p className="text-xs text-muted-foreground">这次没有改动记忆。</p>
      )}
      {run.writes.length > 0 && (
        <p className="text-xs">
          <span className="text-muted-foreground">写了：</span>
          {run.writes.map((write, index) => (
            <span key={write.name}>
              {index > 0 && '、'}
              <TopicLink name={write.name} />
              {write.operation === 'created' && (
                <span className="text-muted-foreground">（新建）</span>
              )}
              {write.operation === 'updated' && (
                <span className="text-muted-foreground">（更新）</span>
              )}
            </span>
          ))}
        </p>
      )}
      {run.deletes.length > 0 && (
        <p className="text-xs">
          <span className="text-muted-foreground">删了：</span>
          {run.deletes.map((name, index) => (
            <span key={name} className="font-mono">
              {index > 0 && '、'}
              {name}
            </span>
          ))}
        </p>
      )}
    </li>
  );
}

function TopicLink({ name }: { name: string }) {
  return (
    <Link
      to={paths.memory.getTopicHref(name)}
      className="rounded-sm font-mono outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring"
    >
      {name}
    </Link>
  );
}
