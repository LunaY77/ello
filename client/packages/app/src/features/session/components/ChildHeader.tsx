import { ChevronRight, CircleStop } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { ConfirmDialog } from '@/components/confirm';
import { Breathing, StatusDot } from '@/components/status';
import { Button } from '@/components/ui/button';
import { routeHref } from '@/config/paths';
import { useBotDetail, useSession, useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Session } from '@/lib/api';
import { CHILD_STATUS_TEXT, childStatus, harnessText } from '@/lib/delegation';
import { clock } from '@/utils/format';

interface Props {
  session: Session;
  /** 最近一次运行的开始与结束时间（结束为 null 时还在跑），来自记录。 */
  startedAt: string | null;
  endedAt: string | null;
}

/**
 * 子会话的 header：面包屑回到父会话；负责 Bot、Harness、状态与耗时；运行中有“停止”。
 */
export function ChildHeader({ session, startedAt, endedAt }: Props) {
  const shell = useShell();
  const parentId = session.parent_session_id ?? '';
  const { data: parent } = useSession(parentId || null);
  const { data: botDetail } = useBotDetail(session.bot_id);
  const status = childStatus(session, null);
  const running = status === 'running';
  const now = useNow(running, 1000);
  const [confirming, setConfirming] = useState(false);

  const title = session.title.trim() || '分派的任务';
  const parentTitle = parent?.title.trim() || '新会话';
  const botLabel = `@${session.bot_handle}`;
  const started = startedAt ? Date.parse(startedAt) : NaN;
  const ended = endedAt ? Date.parse(endedAt) : now;
  const elapsed =
    Number.isFinite(started) && (running || endedAt)
      ? clock(ended - started)
      : null;

  return (
    <header className="flex h-8 shrink-0 items-center gap-2 border-b border-border/60 bg-background px-3 text-xs">
      <nav aria-label="位置" className="flex min-w-0 items-center gap-1">
        <Link
          to={routeHref(parentId)}
          className="max-w-48 shrink truncate rounded-sm text-muted-foreground hover:text-foreground hover:underline hover:underline-offset-4 focus-visible:outline-2 focus-visible:outline-ring"
          title={`回到：${parentTitle}`}
        >
          {parentTitle}
        </Link>
        <ChevronRight
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <h1 className="min-w-0 truncate font-medium" title={title}>
          {title}
        </h1>
      </nav>
      <span
        className="flex min-w-0 shrink items-center gap-1 rounded-sm border border-border px-1.5 text-2xs text-muted-foreground"
        title={botDetail?.role || undefined}
      >
        <span className="truncate font-medium text-foreground">{botLabel}</span>
        <span aria-hidden>·</span>
        <span className="shrink-0">{harnessText(session.harness_id)}</span>
      </span>
      <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground">
        {running ? (
          <Breathing label="运行中" />
        ) : status === 'failed' ? (
          <StatusDot status="failed" />
        ) : status === 'interrupted' ? (
          <StatusDot status="interrupted" />
        ) : null}
        <span>{CHILD_STATUS_TEXT[status]}</span>
        {elapsed && (
          <span className="tabular-nums">
            · {running ? '已运行' : '用时'} {elapsed}
          </span>
        )}
      </span>
      {running && (
        <Button
          variant="ghost"
          size="xs"
          onClick={() => {
            setConfirming(true);
          }}
          aria-label={`停止：${title}`}
        >
          <CircleStop />
          停止
        </Button>
      )}
      {(running || confirming) && (
        <ConfirmDialog
          open={confirming}
          onOpenChange={setConfirming}
          title="停止这个任务？"
          description={`${botLabel} 会停下手上的事，父会话会收到“已停止”的回执。已经完成的部分不会撤销。`}
          confirmLabel="停止"
          destructive
          onConfirm={async () => {
            if (!shell) return;
            const stopped = await shell.cancelSession(session.id);
            if (stopped.stopped) toast('已停止');
            else toast('它已经完成了，不用停止。');
          }}
        />
      )}
    </header>
  );
}
