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
import { memo, useId, type ReactNode } from 'react';
import { Link } from 'react-router';

import {
  cancelOutcome,
  cardStatus,
  DENIED_TEXT,
  fromDone,
  heldOutcome,
  heldText,
  roundStatus,
  withApprovals,
} from '../../model/delegation';
import type { EventInput } from '../../model/event-input';
import type { DelegationStep, HeldApproval, Step } from '../../model/steps';

type CancelStep = Extract<Step, { kind: 'delegation.cancel' }>;

import { Pill } from './Blocks';

import { Breathing } from '@/components/status';
import { routeHref } from '@/config/paths';
import {
  ApprovalCallCard,
  findApproval,
  useWatchApprovals,
} from '@/features/approvals';
import { queryKeys, useShell } from '@/features/connection';
import type { Agent, Approval, Session } from '@/lib/api';
import {
  CHILD_STATUS_TEXT,
  doneText,
  taskSummary,
  type ChildStatus,
} from '@/lib/delegation';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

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

/**
 * 被许可闸拦下、记录里还没终结的委派要看审批单：只在有这种委派时声明在看审批，返回按编号找单的函数。
 */
function useHeld(_watching: boolean): (id: number) => Approval | undefined {
  const lists = useWatchApprovals();
  return (id) => findApproval(lists, id);
}

function waiting(approval: HeldApproval | null): boolean {
  return approval?.state === 'waiting';
}

function StatusMark({ status }: { status: ChildStatus }) {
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
 * 门面的一次委派（`delegate` 调用）：“交给 coder：<任务摘要>”的卡片，带子会话的实时状态与
 * Agent 的说明；续接的任务列在同一张卡片里。点卡片打开子会话。
 */
export const DelegationCard = memo(function DelegationCard({
  step: recorded,
}: {
  step: DelegationStep;
}) {
  const find = useHeld(
    recorded.rounds.some((round) => waiting(round.approval)),
  );
  const step = withApprovals(recorded, find);
  const firstRound = step.rounds[0];
  if (!firstRound) return null;
  const held = firstRound.approval;
  // 第一次委派还没交出去：等回答、已同意还没执行完、结果不确定都用审批卡片（回答、409、读取失败都在那里）。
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

function Card({ step }: { step: DelegationStep }) {
  const session = useChild(step.childSessionId);
  const agent = useAgent(step.agent);
  const first = step.rounds[0];
  if (!first) return null;
  const denied = first.approval?.state === 'denied';
  // 批准之后外壳执行时拒绝了：这次委派失败，写外壳的原因。
  const refused = Boolean(step.error && first.approval);
  const status = refused ? 'failed' : cardStatus(step, session);
  const label = `交给 ${step.agent || 'Agent'}：${taskSummary(first.task)}`;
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
          <span className="text-muted-foreground">交给 </span>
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
            const status = roundStatus(round);
            const held = heldText(round);
            return (
              <li key={round.callId} className="text-2xs text-muted-foreground">
                <div className="flex min-w-0 items-center gap-1.5">
                  <CornerDownRight aria-hidden className="size-3 shrink-0" />
                  <span className="shrink-0">接着交代</span>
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
                  {!held && status && (
                    <span
                      className={cn(
                        'shrink-0',
                        status === 'failed' && 'text-destructive',
                      )}
                    >
                      {CHILD_STATUS_TEXT[status]}
                    </span>
                  )}
                </div>
                {round.error && (
                  <p className="pl-4.5 break-words text-destructive">
                    {round.approval ? '批准后外壳没有执行' : '没能交出去'}：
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
          {refused ? '批准后外壳没有执行' : '没能交出去'}：{step.error}
        </p>
      )}
    </CardShell>
  );
}

/**
 * 续接：同一个子会话又交代了一件事。卡片在第一次委派那里，这里只留一行；外壳拒绝了的续接在这一行下面
 * 写原因，也不链到子会话（它可能不存在）。
 */
export const DelegationMore = memo(function DelegationMore({
  agent,
  task,
  childSessionId: recordedChild,
  error: recordedError,
  approval: recordedApproval,
  args,
}: {
  agent: string;
  task: string;
  childSessionId: string | null;
  error: string | null;
  /** 被许可闸拦下时的审批；没被拦下时为 null。 */
  approval: HeldApproval | null;
  args: string;
}) {
  const find = useHeld(waiting(recordedApproval));
  const outcome = heldOutcome(recordedApproval, find);
  const approval = outcome?.approval ?? recordedApproval;
  const error = outcome ? outcome.error : recordedError;
  const childSessionId = recordedChild ?? outcome?.childSessionId ?? null;
  // 还没交出去的续接在这一行回答（卡片上那一轮只写“等你批准”）。
  if (
    approval &&
    (approval.state === 'waiting' || approval.state === 'uncertain')
  )
    return (
      <ApprovalCallCard approvalId={approval.id} tool="delegate" args={args} />
    );
  const inner = (
    <>
      <CornerDownRight aria-hidden className="size-3.5 shrink-0" />
      <span className="shrink-0">接着交给 {agent || 'Agent'}：</span>
      <span className="min-w-0 truncate text-foreground" title={task}>
        {taskSummary(task)}
      </span>
    </>
  );
  const shape =
    'flex max-w-[88%] min-w-0 items-center gap-1.5 rounded-sm text-xs text-muted-foreground';
  if (approval?.state === 'denied')
    return (
      <div>
        <div className={shape}>{inner}</div>
        <p className="mt-0.5 max-w-[88%] pl-5 text-xs text-muted-foreground">
          {DENIED_TEXT}
        </p>
      </div>
    );
  if (error)
    return (
      <div>
        <div className={shape}>{inner}</div>
        <p className="mt-0.5 max-w-[88%] pl-5 text-xs break-words text-destructive">
          {approval ? '批准后外壳没有执行' : '没能交出去'}：{error}
        </p>
      </div>
    );
  if (!childSessionId) return <div className={shape}>{inner}</div>;
  return (
    <Link
      to={routeHref(childSessionId)}
      className={cn(
        shape,
        'outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
      )}
    >
      {inner}
    </Link>
  );
});

/** Ello 用 `delegate` 叫停了一个子会话。 */
export function DelegationCancel({ step }: { step: CancelStep }) {
  const { approval, args } = step;
  // 叫停也可能被许可闸拦下：还没终结时用审批卡片，拒绝了只说没有叫停。
  const find = useHeld(waiting(approval));
  const outcome = cancelOutcome(step, find);
  if (approval?.state === 'denied')
    return <Pill icon={<CircleSlash />}>你没有批准，Ello 没有叫停任务</Pill>;
  if (approval && outcome.kind === 'pending')
    return (
      <ApprovalCallCard approvalId={approval.id} tool="delegate" args={args} />
    );
  if (outcome.kind === 'failed')
    return (
      <Pill icon={<CircleAlert />}>
        <span className="text-destructive">
          Ello 没有叫停成：{outcome.reason}
        </span>
      </Pill>
    );
  return (
    <Pill icon={<CircleSlash />}>
      {outcome.kind === 'withdrawn'
        ? 'Ello 撤销了还在排队的任务'
        : outcome.kind === 'ended'
          ? 'Ello 要叫停的任务已经结束了'
          : 'Ello 叫停了委派的任务'}
    </Pill>
  );
}

const RECEIPT_PREVIEW_LINES = 3;

/**
 * 委派的回执（`delegation.done`，一条事件，不是主人的话）：“coder 做完了”，带状态和结果的开头；
 * 长的可以展开看全文，可以跳到子会话。
 */
export const DelegationReceipt = memo(function DelegationReceipt({
  sessionId,
  stepKey,
  input,
  at,
}: {
  sessionId: string;
  stepKey: string;
  input: EventInput;
  at: string;
}) {
  const key = `${sessionId}/${stepKey}`;
  const expanded = useUiStore((state) => state.expanded[key] ?? false);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const id = useId();
  const delegation = input.delegation;
  if (!delegation) return null;
  const status = fromDone(delegation.status);
  const body = input.body;
  const long =
    body.split('\n').length > RECEIPT_PREVIEW_LINES || body.length > 240;
  const title = doneText(delegation.agent, delegation.status);
  return (
    <section
      aria-label={title}
      className={cn(
        'max-w-[88%] rounded-lg border border-border bg-card px-3 py-2',
        status === 'failed' && 'border-destructive/40',
      )}
    >
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <GitBranch aria-hidden className="size-3.5 shrink-0" />
        <span className="font-medium text-foreground">{title}</span>
        <StatusMark status={status} />
        <span className="ml-auto shrink-0 tabular-nums">{timeOfDay(at)}</span>
      </div>
      {body && (
        <div
          id={id}
          className={cn(
            'mt-1 text-sm break-words whitespace-pre-wrap text-muted-foreground',
            long && !expanded && 'line-clamp-3',
          )}
        >
          {body}
        </div>
      )}
      <div className="mt-1 flex items-center gap-3 text-2xs text-muted-foreground">
        {long && (
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={id}
            onClick={() => {
              setExpanded(key, !expanded);
            }}
            className="underline underline-offset-2 hover:text-foreground"
          >
            {expanded ? '收起' : '展开全文'}
          </button>
        )}
        {delegation.childSessionId && (
          <Link
            to={routeHref(delegation.childSessionId)}
            className="flex items-center gap-0.5 underline underline-offset-2 hover:text-foreground"
          >
            查看过程
            <ArrowUpRight aria-hidden className="size-3" />
          </Link>
        )}
      </div>
    </section>
  );
});
