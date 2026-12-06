import {
  ArrowUpRight,
  CircleAlert,
  CircleSlash,
  CornerDownRight,
  GitBranch,
} from 'lucide-react';
import { memo, useId } from 'react';
import { Link } from 'react-router';

import {
  cancelOutcome,
  DENIED_TEXT,
  fromDone,
  heldOutcome,
} from '../../model/delegation';
import type { EventInput } from '../../model/event-input';
import type { HeldApproval, Step } from '../../model/steps';
import {
  isWaitingApproval,
  useApprovalById,
} from '../../model/use-approval-by-id';

import { Pill } from './Blocks';
import { StatusMark } from './DelegationCard';

import { routeHref } from '@/config/paths';
import { ApprovalCallCard } from '@/features/approvals';
import { doneText, taskSummary } from '@/lib/delegation';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

type CancelStep = Extract<Step, { kind: 'delegation.cancel' }>;

interface MoreProps {
  agent: string;
  task: string;
  childSessionId: string | null;
  error: string | null;
  approval: HeldApproval | null;
  args: string;
}

/** 追加指令：同一个子会话又追加了一项任务。 */
export const DelegationMore = memo(function DelegationMore({
  agent,
  task,
  childSessionId: recordedChild,
  error: recordedError,
  approval: recordedApproval,
  args,
}: MoreProps) {
  const waitingIds =
    isWaitingApproval(recordedApproval) && recordedApproval
      ? [recordedApproval.id]
      : [];
  const approvalById = useApprovalById(waitingIds);
  const outcome = heldOutcome(recordedApproval, approvalById);
  const approval = outcome?.approval ?? recordedApproval;
  const error = outcome ? outcome.error : recordedError;
  const childSessionId = recordedChild ?? outcome?.childSessionId ?? null;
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
      <span className="shrink-0">追加指令给 {agent || 'Agent'}：</span>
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
          {approval ? '批准后服务未执行' : '分派失败'}：{error}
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

/** Ello 用 `delegate` 停止了一个子会话。 */
export function DelegationCancel({ step }: { step: CancelStep }) {
  const { approval, args } = step;
  const waitingIds =
    isWaitingApproval(approval) && approval ? [approval.id] : [];
  const approvalById = useApprovalById(waitingIds);
  const outcome = cancelOutcome(step, approvalById);
  if (approval?.state === 'denied')
    return <Pill icon={<CircleSlash />}>你没有批准，Ello 没有停止任务</Pill>;
  if (approval && outcome.kind === 'pending')
    return (
      <ApprovalCallCard approvalId={approval.id} tool="delegate" args={args} />
    );
  if (outcome.kind === 'failed')
    return (
      <Pill icon={<CircleAlert />}>
        <span className="text-destructive">
          Ello 停止失败：{outcome.reason}
        </span>
      </Pill>
    );
  return (
    <Pill icon={<CircleSlash />}>
      {outcome.kind === 'withdrawn'
        ? 'Ello 撤销了还在排队的任务'
        : outcome.kind === 'ended'
          ? 'Ello 要停止的任务已经结束了'
          : 'Ello 停止了分派的任务'}
    </Pill>
  );
}

const RECEIPT_PREVIEW_LINES = 3;

/** 分派的回执（`delegation.done`）。 */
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
      data-testid="delegation-receipt"
      className={cn(
        'max-w-[min(88%,620px)] rounded-[8px] border border-border bg-card px-3 py-2',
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
