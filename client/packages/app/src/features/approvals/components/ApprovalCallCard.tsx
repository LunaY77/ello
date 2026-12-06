import { ChevronRight, ShieldQuestion } from 'lucide-react';
import { useId, useState } from 'react';
import { Link } from 'react-router';

import { actionView, headline } from '../model/action';
import {
  approvalArgumentsOf,
  approvalStatusOf,
  approvalToolOf,
} from '../model/status';
import { ALREADY_ANSWERED_TEXT } from '../model/use-answer';
import { findApproval, useWatchApprovals } from '../model/use-approvals';

import { ActionDetail } from './ActionDetail';
import { AnswerButtons } from './AnswerButtons';
import { ResultBlock } from './ResultBlock';
import { StatusBadge } from './StatusBadge';

import { paths } from '@/config/paths';
import type { InboxItem } from '@/lib/api';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

export function ApprovalCallCard({
  approvalId,
  tool,
  args,
}: {
  approvalId: string;
  tool: string;
  args: string;
}) {
  const lists = useWatchApprovals();
  const approval = findApproval(lists, approvalId);
  if (!approval) {
    const failed =
      lists.pending.status === 'error' || lists.history.status === 'error';
    const loading =
      !failed &&
      (lists.pending.status === 'loading' ||
        lists.history.status === 'loading');
    return (
      <div
        role="group"
        aria-label={`审批 #${approvalId}`}
        className="flex flex-wrap items-center gap-2 py-1 text-xs text-muted-foreground"
      >
        <ShieldQuestion aria-hidden className="size-3.5" />
        <span>审批 #{approvalId}</span>
        {loading && <span>正在读取状态…</span>}
        {failed && (
          <>
            <span>没读到这条审批的状态</span>
            <button
              type="button"
              onClick={lists.reload}
              className="underline underline-offset-2 hover:text-foreground"
            >
              重试
            </button>
          </>
        )}
        {!loading && !failed && (
          <>
            <span>已经处理过了</span>
            <Link
              to={paths.missionControl.getHref()}
              className="underline underline-offset-2 hover:text-foreground"
            >
              去待办查看
            </Link>
          </>
        )}
      </div>
    );
  }
  return <Card approval={approval} tool={tool} args={args} />;
}

function decidedViaLabel(approval: InboxItem): string | null {
  const res = approval.resolution as { decided_via?: unknown } | null;
  if (!res || typeof res.decided_via !== 'string' || !res.decided_via) {
    return null;
  }
  return res.decided_via;
}

function Card({
  approval,
  tool,
  args,
}: {
  approval: InboxItem;
  tool: string;
  args: string;
}) {
  const [open, setOpen] = useState(false);
  const [resolvedElsewhere, setResolvedElsewhere] = useState(false);
  const id = useId();
  const view = actionView(
    approvalToolOf(approval) || tool,
    approvalArgumentsOf(approval) || args,
  );
  const status = approvalStatusOf(approval);

  if (status === 'pending' && !resolvedElsewhere) {
    return (
      <section
        aria-label={`等你批准 #${approval.id}`}
        data-testid="approval-call-card"
        data-security-surface="true"
        className="security-surface my-1 flex flex-col gap-3 rounded-[8px] border border-[var(--sec-border-amber)] bg-[var(--sec-surface-amber)] px-3.5 py-3 text-[var(--sec-fg)]"
      >
        <div className="flex items-center gap-2 text-sm">
          <ShieldQuestion
            aria-hidden
            className="size-4 shrink-0 text-[var(--sec-warning)]"
          />
          <span className="font-medium text-[var(--sec-fg)]">等你批准</span>
          <span className="font-mono text-xs text-[var(--sec-muted)]">
            #{approval.id}
          </span>
          <span className="min-w-0 flex-1 truncate text-[var(--sec-muted)]">
            {headline(view)}
          </span>
        </div>
        <ActionDetail view={view} />
        <AnswerButtons
          id={approval.id}
          kind={approval.kind}
          expectedRevision={approval.revision}
          expectedArgsHash={approval.args_hash}
          onAlreadyResolved={() => {
            setResolvedElsewhere(true);
          }}
        />
      </section>
    );
  }

  const via = decidedViaLabel(approval);
  const resolvedTime = approval.resolved_at
    ? timeOfDay(approval.resolved_at)
    : null;

  return (
    <section
      aria-label={`审批 #${approval.id}`}
      data-testid="approval-resolved-inline"
      className="flex flex-col gap-2 py-0.5"
    >
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => {
          setOpen(!open);
        }}
        className="flex h-7 w-full min-w-0 items-center gap-1.5 rounded-sm px-1 text-left text-xs transition-colors outline-none hover:bg-muted/60 focus-visible:outline-2 focus-visible:outline-ring"
      >
        <ChevronRight
          aria-hidden
          className={cn(
            'size-2.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
            open && 'rotate-90',
          )}
        />
        <ShieldQuestion
          aria-hidden
          className="size-3.5 shrink-0 text-muted-foreground"
        />
        <span className="shrink-0 font-mono text-muted-foreground">
          #{approval.id}
        </span>
        <span className="min-w-0 flex-1 truncate text-muted-foreground">
          {headline(view)}
        </span>
        {resolvedElsewhere && (
          <span
            data-testid="approval-resolved-elsewhere"
            className="shrink-0 text-2xs text-muted-foreground"
          >
            {ALREADY_ANSWERED_TEXT}
          </span>
        )}
        {via && (
          <span className="shrink-0 font-mono text-2xs text-muted-foreground">
            {via}
          </span>
        )}
        {resolvedTime && (
          <span className="shrink-0 font-mono text-2xs text-muted-foreground tabular-nums">
            {resolvedTime}
          </span>
        )}
        <span className="shrink-0 pl-1">
          <StatusBadge
            status={
              status === 'pending' && resolvedElsewhere ? 'resolved' : status
            }
          />
        </span>
      </button>
      <div id={id} hidden={!open} className="ml-6 flex flex-col gap-3">
        {open && (
          <>
            <ActionDetail view={view} />
            <ResultBlock approval={approval} />
          </>
        )}
      </div>
    </section>
  );
}
