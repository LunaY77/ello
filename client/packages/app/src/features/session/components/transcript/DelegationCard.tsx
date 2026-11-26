import { useQuery } from '@tanstack/react-query';
import {
  ArrowUpRight,
  Check,
  CircleAlert,
  CircleSlash,
  CornerDownRight,
  GitBranch,
  X,
} from 'lucide-react';
import { memo, type ReactNode } from 'react';
import { Link } from 'react-router';

import {
  cardStatus,
  DENIED_TEXT,
  heldText,
  roundStatus,
  withApprovals,
} from '../../model/delegation';
import type { DelegationStep } from '../../model/steps';
import {
  isWaitingApproval,
  useApprovalById,
} from '../../model/use-approval-by-id';

import { Breathing } from '@/components/status';
import { routeHref } from '@/config/paths';
import { ApprovalCallCard } from '@/features/approvals';
import { queryKeys, useShell } from '@/features/connection';
import type { Agent, Session } from '@/lib/api';
import {
  CHILD_STATUS_TEXT,
  taskSummary,
  type ChildStatus,
} from '@/lib/delegation';
import { cn } from '@/utils/cn';

/** 卡片要显示子会话的实时状态与 Agent 的说明。 */
function useChild(childId: string | null): Session | undefined {
  const shell = useShell();
  const query = useQuery({
    queryKey: queryKeys.session(childId ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !childId) throw new Error('未连接');
      return shell.api.getSession(childId, signal);
    },
    enabled: shell !== null && childId !== null,
  });
  return query.data;
}

function useAgent(name: string | null | undefined): Agent | undefined {
  const shell = useShell();
  const query = useQuery({
    queryKey: queryKeys.agents(),
    queryFn: ({ signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listAgents(signal);
    },
    enabled: shell !== null && Boolean(name),
  });
  return name ? query.data?.items.find((a) => a.name === name) : undefined;
}

export function StatusMark({ status }: { status: ChildStatus }) {
  const text = CHILD_STATUS_TEXT[status];
  switch (status) {
    case 'running':
      return (
        <span className="flex items-center gap-1.5 text-2xs text-success">
          <Breathing />
          {text}
        </span>
      );
    case 'completed':
      return (
        <span className="flex items-center gap-1 text-2xs text-muted-foreground">
          <Check aria-hidden className="size-3" />
          {text}
        </span>
      );
    case 'failed':
      return (
        <span className="flex items-center gap-1 text-2xs text-destructive">
          <X aria-hidden className="size-3" />
          {text}
        </span>
      );
    case 'cancelled':
      return (
        <span className="flex items-center gap-1 text-2xs text-muted-foreground">
          <CircleSlash aria-hidden className="size-3" />
          {text}
        </span>
      );
    case 'interrupted':
      return (
        <span className="flex items-center gap-1 text-2xs text-warning">
          <CircleAlert aria-hidden className="size-3" />
          {text}
        </span>
      );
    default:
      return <span className="text-2xs text-muted-foreground">{text}</span>;
  }
}

/** 整张卡片可点时是一个链接，否则是一个区块。 */
function CardShell({
  to,
  label,
  className,
  children,
}: {
  to: string | null;
  label: string;
  className?: string;
  children: ReactNode;
}) {
  const shape = cn(
    'block max-w-[88%] rounded-lg border border-border bg-card px-3 py-2',
    className,
  );
  if (!to)
    return (
      <section aria-label={label} className={shape}>
        {children}
      </section>
    );
  return (
    <Link
      to={to}
      aria-label={`${label}，打开看过程`}
      className={cn(
        shape,
        'group/card transition-colors duration-[120ms] outline-none hover:border-ring/40 hover:bg-accent/40 focus-visible:outline-2 focus-visible:outline-ring',
      )}
    >
      {children}
    </Link>
  );
}

/**
 * 主助手的一次分派（`delegate` 调用）：“分派给 coder：<任务摘要>”的卡片，带子会话的实时状态与
 * Agent 的说明；追加指令的任务列在同一张卡片里。点卡片打开子会话。
 */
export const DelegationCard = memo(function DelegationCard({
  step: recorded,
}: {
  step: DelegationStep;
}) {
  const waitingIds = recorded.rounds
    .map((r) => (isWaitingApproval(r.approval) ? r.approval?.id : undefined))
    .filter((id): id is number => id !== undefined);
  const approvalById = useApprovalById(waitingIds);
  const step = waitingIds.length
    ? withApprovals(recorded, approvalById)
    : recorded;
  const firstRound = step.rounds[0];
  if (!firstRound) return null;
  const held = firstRound.approval;
  if (held && (held.state === 'waiting' || held.state === 'uncertain'))
    return (
      <ApprovalCallCard
        approvalId={held.id}
        tool="delegate"
        args={firstRound.args}
      />
    );
  return <Card step={step} />;
});

const Card = memo(function Card({ step }: { step: DelegationStep }) {
  const session = useChild(step.childSessionId);
  const agent = useAgent(step.agent);
  const first = step.rounds[0];
  if (!first) return null;
  const denied = first.approval?.state === 'denied';
  const refused = Boolean(step.error && first.approval);
  const status = refused ? 'failed' : cardStatus(step, session);
  const label = `分派给 ${step.agent || 'Agent'}：${taskSummary(first.task)}`;
  const last = step.rounds.filter((round) => !round.error).at(-1) ?? first;
  return (
    <CardShell
      to={step.childSessionId ? routeHref(step.childSessionId) : null}
      label={label}
      className={cn(step.error && 'border-destructive/40')}
    >
      <div className="flex items-center gap-1.5 text-xs">
        <GitBranch
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span className="min-w-0 flex-1 truncate">
          <span className="text-muted-foreground">分派给 </span>
          <span className="font-medium">{step.agent || 'Agent'}</span>
          <span className="text-muted-foreground">：</span>
          <span title={first.task}>{taskSummary(first.task)}</span>
        </span>
        {status && <StatusMark status={status} />}
        {step.childSessionId && (
          <ArrowUpRight
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover/card:opacity-100 group-focus-visible/card:opacity-100"
          />
        )}
      </div>
      {agent?.description && (
        <p className="mt-0.5 truncate pl-5 text-2xs text-muted-foreground">
          {agent.description}
        </p>
      )}
      {status === 'queued' && last.queuedBehind !== null && (
        <p className="mt-1 pl-5 text-2xs text-muted-foreground">
          同时能做的任务数满了，提交时前面有 {last.queuedBehind} 个任务
        </p>
      )}
      {step.rounds.length > 1 && (
        <ol className="mt-1.5 flex flex-col gap-0.5 border-t border-border pt-1.5 pl-5">
          {step.rounds.slice(1).map((round) => {
            const rStatus = roundStatus(round);
            const held = heldText(round);
            return (
              <li key={round.callId} className="text-2xs text-muted-foreground">
                <div className="flex min-w-0 items-center gap-1.5">
                  <CornerDownRight aria-hidden className="size-3 shrink-0" />
                  <span className="shrink-0">追加指令</span>
                  <span className="min-w-0 flex-1 truncate text-foreground">
                    {taskSummary(round.task)}
                  </span>
                  {held && (
                    <span
                      className={cn(
                        'shrink-0',
                        held !== DENIED_TEXT && 'text-warning',
                      )}
                    >
                      {held}
                    </span>
                  )}
                  {!held && rStatus && (
                    <span
                      className={cn(
                        'shrink-0',
                        rStatus === 'failed' && 'text-destructive',
                      )}
                    >
                      {CHILD_STATUS_TEXT[rStatus]}
                    </span>
                  )}
                </div>
                {round.error && (
                  <p className="pl-4.5 break-words text-destructive">
                    {round.approval ? '批准后服务未执行' : '分派失败'}：
                    {round.error}
                  </p>
                )}
              </li>
            );
          })}
        </ol>
      )}
      {denied && (
        <p className="mt-1 pl-5 text-xs text-muted-foreground">{DENIED_TEXT}</p>
      )}
      {step.error && (
        <p className="mt-1 pl-5 text-xs break-words text-destructive">
          {refused ? '批准后服务未执行' : '分派失败'}：{step.error}
        </p>
      )}
    </CardShell>
  );
});
