import { ChevronRight, Pause, Play, Trash2 } from 'lucide-react';
import { useEffect, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';
import { useShallow } from 'zustand/react/shallow';

import {
  isEnded,
  isSystemTimer,
  timerConflictText,
  timerTitle,
  type TimerAction,
} from '../model/labels';

import { LoadMore, PanelState, SectionTitle } from './PanelState';

import { ConfirmDialog } from '@/components/confirm';
import { Button } from '@/components/ui/button';
import { routeHref } from '@/config/paths';
import { useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Timer } from '@/lib/api';
import { describeError, isConflict } from '@/lib/errors';
import { getShellState, shellSelectors, useShellStore } from '@/store/shell';
import { cn } from '@/utils/cn';
import { describeCron } from '@/utils/cron';
import { localFire, relativeAgo, relativeTime } from '@/utils/format';

const EXAMPLE = '“明天早上 9 点提醒我开会”或“每个工作日早上整理邮件”';

/** 定时器：跟进（一次性）与日程（重复）分开显示，完成和取消的默认折起。App 不建定时器，只看、暂停、恢复、删除。 */
export function TimersPanel() {
  const shell = useShell();
  const list = useShellStore(shellSelectors.activity('timers'));
  const now = useNow(list.items.length > 0, 30_000);
  useEffect(() => shell?.watchPanel('timers'), [shell]);
  const followups = list.items.filter((timer) => timer.kind === 'followup');
  const schedules = list.items.filter((timer) => timer.kind === 'schedule');
  return (
    <PanelState
      list={list}
      what="定时器"
      empty={
        <>
          <NoLiveTimers />
          <TimerHistory now={now} />
        </>
      }
      onRetry={() => shell?.reloadPanel('timers')}
    >
      {followups.length > 0 && (
        <TimerSection
          title="跟进"
          hint="一次性，到点提醒一次"
          timers={followups}
          now={now}
        />
      )}
      {schedules.length > 0 && (
        <TimerSection
          title="日程"
          hint="按时间重复"
          timers={schedules}
          now={now}
        />
      )}
      <TimerHistory now={now} />
    </PanelState>
  );
}

function NoLiveTimers() {
  return (
    <p className="pt-2 pb-4 text-sm text-muted-foreground">
      现在没有等着触发的定时器。对 Ello 说一句就行，比如{EXAMPLE}。
    </p>
  );
}

/** 已完成和已取消的历史：展开时才读，分页。 */
function TimerHistory({ now }: { now: number }) {
  const shell = useShell();
  const [open, setOpen] = useState(false);
  const list = useShellStore(shellSelectors.activity('timerHistory'));
  useEffect(
    () => (open ? shell?.watchPanel('timerHistory') : undefined),
    [shell, open],
  );
  const items = [...list.items].sort((a, b) => b.id - a.id);
  return (
    <section aria-label="已结束">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => {
          setOpen((value) => !value);
        }}
        className="flex items-center gap-1 rounded-sm text-xs font-medium text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-3.5 transition-transform duration-[120ms]',
            open && 'rotate-90',
          )}
        />
        已完成和已取消
        {open && list.status === 'ready' && (
          <span className="font-normal tabular-nums">
            {items.length}
            {list.nextCursor ? '+' : ''}
          </span>
        )}
      </button>
      {open && (
        <div className="pt-2">
          {list.status === 'loading' && !items.length && (
            <p className="text-2xs text-muted-foreground">正在读取…</p>
          )}
          {list.status === 'error' && !items.length && (
            <div className="flex flex-col items-start gap-2 text-sm">
              <p role="alert" className="text-destructive">
                读取已结束的定时器失败
                {list.error ? `：${list.error.text}` : ''}
              </p>
              <Button
                variant="outline"
                size="sm"
                onClick={() => shell?.reloadPanel('timerHistory')}
              >
                重试
              </Button>
            </div>
          )}
          {list.status === 'ready' && !items.length && (
            <p className="text-2xs text-muted-foreground">
              还没有已结束的定时器。
            </p>
          )}
          {items.length > 0 && (
            <ul className="flex flex-col gap-2">
              {items.map((timer) => (
                <TimerRow key={timer.id} timer={timer} now={now} />
              ))}
            </ul>
          )}
          <LoadMore
            list={list}
            onMore={() => void shell?.loadMorePanel('timerHistory')}
          />
        </div>
      )}
    </section>
  );
}

function TimerSection({
  title,
  hint,
  timers,
  now,
}: {
  title: string;
  hint: string;
  timers: Timer[];
  now: number;
}) {
  return (
    <section aria-label={title}>
      <SectionTitle count={timers.length} hint={hint}>
        {title}
      </SectionTitle>
      <ul className="flex flex-col gap-2">
        {timers.map((timer) => (
          <TimerRow key={timer.id} timer={timer} now={now} />
        ))}
      </ul>
    </section>
  );
}

const STATUS_TEXT: Record<Timer['status'], string> = {
  active: '等待触发',
  paused: '已暂停',
  done: '已完成',
  cancelled: '已取消',
};

function TimerRow({ timer, now }: { timer: Timer; now: number }) {
  const shell = useShell();
  const [confirming, setConfirming] = useState(false);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const system = isSystemTimer(timer);
  const title = timerTitle(timer);
  const ended = isEnded(timer);
  const paused = timer.status === 'paused';
  const toggle = async () => {
    if (!shell) return;
    setBusy(true);
    try {
      await shell.setTimerStatus(timer.id, paused ? 'active' : 'paused');
    } catch (error) {
      toast.error(
        `${paused ? '恢复' : '暂停'}失败：${explain(paused ? 'resume' : 'pause', error)}`,
      );
    } finally {
      setBusy(false);
    }
  };
  /** 被拒绝（409）时按情形说明；外壳已经重读过，界面是真实状态。 */
  const explain = (action: TimerAction, error: unknown): string =>
    isConflict(error)
      ? timerConflictText(
          action,
          timer,
          getShellState().activity.timers.items.find(
            (item) => item.id === timer.id,
          ),
        )
      : describeError(error).text;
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
              {timer.status === 'active' && timer.next_fire_local
                ? `下次 ${localFire(timer.next_fire_local, now)}`
                : STATUS_TEXT[timer.status]}
            </span>
            {timer.last_fired_at && (
              <>
                <span aria-hidden>·</span>
                <span>上次 {relativeAgo(timer.last_fired_at, now)}</span>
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
        {!ended && !system && (
          <>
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
                  toast.error(explain('delete', error));
                }
              }}
            />
          </>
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
          {open && <TimerSessions timerId={timer.id} now={now} />}
        </>
      )}
    </li>
  );
}

function TimerSessions({ timerId, now }: { timerId: number; now: number }) {
  const shell = useShell();
  const key = `timer=${timerId}`;
  const list = useShellStore(shellSelectors.list(key));
  const sessions = useShellStore(
    useShallow((state) =>
      list.ids.flatMap((id) => {
        const session = state.sessions[id];
        return session ? [session] : [];
      }),
    ),
  );
  useEffect(() => shell?.watchList({ timer: timerId }), [shell, timerId]);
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
            <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
              {relativeTime(session.updated_at, now)}
            </span>
          </Link>
        </li>
      ))}
    </ul>
  );
}
