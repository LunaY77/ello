import { ChevronRight, Pause, Play, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import {
  isEnded,
  isSystemTimer,
  timerConflictText,
  timerTitle,
  type TimerAction,
} from '../model/labels';
import { useTimerSessionsQuery } from '../model/use-activity-queries';

import { ConfirmDialog } from '@/components/confirm';
import { RelativeTime } from '@/components/time';
import { Button } from '@/components/ui/button';
import { routeHref } from '@/config/paths';
import { queryKeys, useShell } from '@/features/connection';
import type { Page, Timer } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { cn } from '@/utils/cn';
import { describeCron } from '@/utils/cron';

const STATUS_TEXT: Record<Timer['status'], string> = {
  active: '等待触发',
  paused: '已暂停',
  done: '已完成',
  cancelled: '已取消',
};

/** 单条定时器行：支持暂停/恢复、删除（带二次确认）及展开查看生成的会话。 */
export function TimerRow({ timer }: { timer: Timer }) {
  const shell = useShell();
  const [confirming, setConfirming] = useState(false);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const system = isSystemTimer(timer);
  const title = timerTitle(timer);
  const ended = isEnded(timer);
  const canDelete = !ended && !system;
  const paused = timer.status === 'paused';

  const explain = (action: TimerAction, error: unknown): string => {
    if (!isConflict(error)) return describeError(error).text;
    const cached = shell?.queryClient.getQueryData<{
      pages: Page<Timer>[];
    }>(queryKeys.timers({ status: 'active,paused' }));
    const latest = cached?.pages
      .flatMap((p) => p.items)
      .find((item) => item.id === timer.id);
    return timerConflictText(action, timer, latest);
  };

  const toggle = async () => {
    if (!shell) return;
    setBusy(true);
    try {
      await shell.setTimerStatus(timer.id, paused ? 'active' : 'paused');
    } catch (error) {
      if (isConflict(error)) {
        await shell.queryClient.refetchQueries({ queryKey: ['timers'] });
      }
      toast.error(
        `${paused ? '恢复' : '暂停'}失败：${explain(paused ? 'resume' : 'pause', error)}`,
      );
    } finally {
      setBusy(false);
    }
  };

  const when =
    timer.kind === 'schedule' && timer.cron
      ? describeCron(timer.cron)
      : '一次性';

  return (
    <li
      className={cn(
        'flex flex-col gap-1 rounded-lg border border-border px-3 py-2.5',
        ended && 'opacity-70',
      )}
    >
      <div className="flex items-start gap-2">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex items-center gap-2 text-sm">
            <span className="min-w-0 truncate font-medium" title={title}>
              {title}
            </span>
            {system && (
              <span className="shrink-0 rounded-sm border border-border px-1.5 text-2xs text-muted-foreground">
                系统日程
              </span>
            )}
          </div>
          {timer.kind === 'schedule' && timer.name && (
            <p className="line-clamp-2 text-xs text-muted-foreground">
              {timer.prompt}
            </p>
          )}
          <p className="flex flex-wrap items-center gap-x-2 text-2xs text-muted-foreground tabular-nums">
            <span>{when}</span>
            <span aria-hidden>·</span>
            <span className={cn(paused && 'text-warning')}>
              {timer.status === 'active' && timer.next_fire_local ? (
                <RelativeTime
                  value={timer.next_fire_local}
                  mode="localFire"
                  prefix="下次 "
                />
              ) : (
                STATUS_TEXT[timer.status]
              )}
            </span>
            {timer.last_fired_at && (
              <>
                <span aria-hidden>·</span>
                <RelativeTime
                  value={timer.last_fired_at}
                  mode="ago"
                  prefix="上次 "
                />
              </>
            )}
            {timer.skipped > 0 && (
              <>
                <span aria-hidden>·</span>
                <span className="text-warning">漏掉 {timer.skipped} 次</span>
              </>
            )}
          </p>
        </div>
        {!ended && (
          <Button
            variant="ghost"
            size="xs"
            disabled={busy}
            aria-label={`${paused ? '恢复' : '暂停'}：${title}`}
            onClick={() => void toggle()}
          >
            {paused ? <Play /> : <Pause />}
            {paused ? '恢复' : '暂停'}
          </Button>
        )}
        {canDelete && (
          <Button
            variant="ghost"
            size="icon-xs"
            aria-label={`删除：${title}`}
            onClick={() => {
              setConfirming(true);
            }}
          >
            <Trash2 />
          </Button>
        )}
        {(canDelete || confirming) && (
          <ConfirmDialog
            open={confirming}
            onOpenChange={setConfirming}
            title="删除这个定时器？"
            description={`「${title}」不会再触发。已经产生的会话不受影响。`}
            confirmLabel="删除"
            destructive
            onConfirm={async () => {
              if (!shell) return;
              try {
                await shell.deleteTimer(timer.id);
              } catch (error) {
                // 外壳已经重读，这一行多半马上消失，所以原因用 toast 说，不留在对话框里。
                if (!isConflict(error)) throw error;
                await shell.queryClient.refetchQueries({
                  queryKey: ['timers'],
                });
                toast.error(explain('delete', error));
              }
            }}
          />
        )}
      </div>
      {timer.kind === 'schedule' && (
        <>
          <button
            type="button"
            aria-expanded={open}
            onClick={() => {
              setOpen((value) => !value);
            }}
            className="flex w-fit items-center gap-1 rounded-sm text-2xs text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3 transition-transform duration-[120ms]',
                open && 'rotate-90',
              )}
            />
            它产生的会话
          </button>
          {open && <TimerSessions timerId={timer.id} />}
        </>
      )}
    </li>
  );
}

function TimerSessions({ timerId }: { timerId: number }) {
  const { list } = useTimerSessionsQuery(timerId, true);
  const sessions = list.items;
  if (!sessions.length && list.status === 'loading')
    return <p className="pl-4 text-2xs text-muted-foreground">正在读取…</p>;
  if (!sessions.length && list.status === 'error')
    return (
      <p role="alert" className="pl-4 text-2xs text-destructive">
        读取会话失败{list.error ? `：${list.error.text}` : ''}
      </p>
    );
  if (!sessions.length)
    return (
      <p className="pl-4 text-2xs text-muted-foreground">还没有触发过。</p>
    );
  return (
    <ul className="flex flex-col pl-4">
      {sessions.map((session) => (
        <li key={session.id}>
          <Link
            to={routeHref(session.id)}
            className="flex items-center gap-2 rounded-sm py-0.5 text-xs outline-none hover:underline focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span className="min-w-0 flex-1 truncate">
              {session.title?.trim() || '新会话'}
            </span>
            <RelativeTime
              value={session.updated_at}
              className="shrink-0 text-2xs text-muted-foreground tabular-nums"
            />
          </Link>
        </li>
      ))}
    </ul>
  );
}
