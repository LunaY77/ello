import { Pause, Play } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { ReadState } from './ReadState';

import { Button } from '@/components/ui/button';
import { paths } from '@/config/paths';
import { useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Timer } from '@/lib/api';
import { describeError } from '@/lib/errors';
import type { DreamRun } from '@/store/shell';
import { shellSelectors, useShellStore } from '@/store/shell';
import { cn } from '@/utils/cn';
import { describeCron } from '@/utils/cron';
import { localDateTime, localFire } from '@/utils/format';

const STATUS_TEXT: Record<Timer['status'], string> = {
  active: '等待下一次整理',
  paused: '已暂停，不会再自动整理',
  done: '已完成',
  cancelled: '已取消',
};

/** 整理的记录：dream 是一条系统日程，每次触发是一个会话；这里列出最近几次改了哪些记忆。 */
export function DreamPanel() {
  const shell = useShell();
  const timers = useShellStore(shellSelectors.activity('timers'));
  const now = useNow(true, 30_000);
  useEffect(() => shell?.watchPanel('timers'), [shell]);
  const dream = timers.items.find(
    (timer) => timer.created_by === 'system' && timer.name === 'dream',
  );
  if (timers.status === 'loading' && !timers.items.length)
    return (
      <p className="pt-2 text-sm text-muted-foreground">正在读取整理日程…</p>
    );
  if (timers.status === 'error' && !timers.items.length)
    return (
      <div className="flex flex-col items-start gap-2 pt-2 text-sm">
        <p role="alert" className="text-destructive">
          读取整理日程失败{timers.error ? `：${timers.error.text}` : ''}
        </p>
        <Button
          variant="outline"
          size="sm"
          onClick={() => shell?.reloadPanel('timers')}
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
  return <DreamRuns timer={dream} now={now} />;
}

function DreamRuns({ timer, now }: { timer: Timer; now: number }) {
  const shell = useShell();
  const state = useShellStore(shellSelectors.dream);
  const [busy, setBusy] = useState(false);
  useEffect(() => shell?.watchDream(timer.id), [shell, timer.id]);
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
  return (
    <>
      <section
        aria-label="整理日程"
        className="flex items-start gap-3 rounded-lg border border-border px-4 py-3"
      >
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <p className="text-sm font-medium">自动整理</p>
          <p className="text-xs text-muted-foreground">
            Ello 会定时回看最近的对话，把值得记的写进记忆，把重复和过时的删掉。
          </p>
          <p className="flex flex-wrap gap-x-2 text-2xs text-muted-foreground tabular-nums">
            {timer.cron && <span>{describeCron(timer.cron)}</span>}
            <span className={cn(paused && 'text-warning')}>
              {timer.status === 'active' && timer.next_fire_local
                ? `下次整理 ${localFire(timer.next_fire_local, now)}`
                : STATUS_TEXT[timer.status]}
            </span>
          </p>
        </div>
        {(timer.status === 'active' || paused) && (
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            onClick={() => void toggle()}
          >
            {paused ? (
              <Play aria-hidden className="size-3.5" />
            ) : (
              <Pause aria-hidden className="size-3.5" />
            )}
            {paused ? '恢复' : '暂停'}
          </Button>
        )}
      </section>
      <h2 className="pt-1 text-xs font-medium text-muted-foreground">
        最近的整理
      </h2>
      <ReadState
        status={state.status}
        hasContent={state.status === 'ready' || state.runs.length > 0}
        what="整理的记录"
        error={state.error}
        onRetry={() => shell?.reloadDream()}
      >
        {state.runs.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            还没有整理过。第一次整理之后，每次写了、删了哪些记忆会列在这里。
          </p>
        ) : (
          <ul className="flex flex-col gap-2">
            {state.runs.map((run) => (
              <RunRow key={run.sessionId} run={run} />
            ))}
          </ul>
        )}
      </ReadState>
    </>
  );
}

function RunRow({ run }: { run: DreamRun }) {
  const changed = run.writes.length + run.deletes.length;
  return (
    <li className="flex flex-col gap-1.5 rounded-lg border border-border px-4 py-3">
      <div className="flex items-baseline gap-2">
        <span className="text-sm font-medium tabular-nums">
          {localDateTime(run.createdAt)}
        </span>
        {run.running && (
          <span className="text-2xs text-muted-foreground">正在整理…</span>
        )}
        {run.lastRunStatus === 'failed' && (
          <span className="text-2xs text-destructive">这次出错了</span>
        )}
        <Link
          to={paths.session.getHref(run.sessionId)}
          className="ml-auto shrink-0 rounded-sm text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          查看这次会话
        </Link>
      </div>
      {run.detail === 'loading' && (
        <p className="text-2xs text-muted-foreground">正在读取改动…</p>
      )}
      {run.detail === 'error' && (
        <p role="alert" className="text-2xs text-destructive">
          读取这次的改动失败，可以点上面的会话查看。
        </p>
      )}
      {run.detail === 'ready' && changed === 0 && (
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
      {run.truncated && (
        <p className="text-2xs text-muted-foreground">
          这次的记录太长，只统计了最近的一部分。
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
