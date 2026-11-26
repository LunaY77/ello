import { useQuery } from '@tanstack/react-query';
import { ChevronRight, CircleStop } from 'lucide-react';
import { useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { ConfirmDialog } from '@/components/confirm';
import { PageHeader } from '@/components/layouts';
import { Breathing, StatusDot } from '@/components/status';
import { Button } from '@/components/ui/button';
import { routeHref } from '@/config/paths';
import { queryKeys, useShell } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Session } from '@/lib/api';
import {
  boundaryText,
  CHILD_STATUS_TEXT,
  childStatus,
  harnessText,
} from '@/lib/delegation';
import { clock } from '@/utils/format';

interface Props {
  session: Session;
  /** 最近一次运行的开始与结束时间（结束为 null 时还在跑），来自记录。 */
  startedAt: string | null;
  endedAt: string | null;
}

/**
 * 子会话的 header：面包屑回到父会话；Agent（悬停看说明）、Harness、执行边界、状态与耗时；
 * 运行中有“叫停”。子会话不能改名（外壳拒绝），标题只显示。
 */
export function ChildHeader({ session, startedAt, endedAt }: Props) {
  const shell = useShell();
  const parentId = session.parent_id ?? '';
  const parentQuery = useQuery({
    queryKey: queryKeys.session(parentId),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.getSession(parentId, signal);
    },
    enabled: shell !== null && parentId !== '',
  });
  const agentsQuery = useQuery({
    queryKey: queryKeys.agents(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listAgents(signal);
    },
    enabled: shell !== null,
  });
  const parent = parentQuery.data;
  const agent = agentsQuery.data?.items.find((a) => a.name === session.agent);
  const status = childStatus(session, null);
  const running = status === 'running';
  const now = useNow(running, 1000);
  const [confirming, setConfirming] = useState(false);

  const title = session.title?.trim() || '委派的任务';
  const parentTitle = parent?.title?.trim() || '新会话';
  const started = startedAt ? Date.parse(startedAt) : NaN;
  const ended = endedAt ? Date.parse(endedAt) : now;
  const elapsed =
    Number.isFinite(started) && (running || endedAt)
      ? clock(ended - started)
      : null;
  const boundary = agent ? boundaryText(agent.boundary) : null;
  return (
    <PageHeader>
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
        title={agent?.description || undefined}
      >
        <span className="truncate font-medium text-foreground">
          {session.agent}
        </span>
        <span aria-hidden>·</span>
        <span className="shrink-0">{harnessText(session.harness)}</span>
        {boundary && (
          <>
            <span aria-hidden>·</span>
            <span className="truncate">{boundary}</span>
          </>
        )}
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
          aria-label={`叫停：${title}`}
        >
          <CircleStop />
          叫停
        </Button>
      )}
      {(running || confirming) && (
        <ConfirmDialog
          open={confirming}
          onOpenChange={setConfirming}
          title="叫停这个任务？"
          description={`${session.agent} 会停下手上的事，Ello 会收到“被叫停了”的回执。已经做完的部分不会撤销。`}
          confirmLabel="叫停"
          destructive
          onConfirm={async () => {
            if (!shell) return;
            const cancelled = await shell.cancelSession(session.id);
            if (cancelled.cancelled) toast('已叫停');
            else toast('它已经做完了，不用叫停。');
          }}
        />
      )}
    </PageHeader>
  );
}
