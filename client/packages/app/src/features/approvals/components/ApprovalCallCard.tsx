import { ChevronRight, ShieldQuestion } from 'lucide-react';
import { useId, useState } from 'react';
import { Link } from 'react-router';

import { actionView, headline } from '../model/action';
import {
  approvalArgumentsOf,
  approvalStatusOf,
  approvalToolOf,
} from '../model/status';
import { findApproval, useWatchApprovals } from '../model/use-approvals';

import { ActionDetail } from './ActionDetail';
import { AnswerButtons } from './AnswerButtons';
import { ResultBlock } from './ResultBlock';
import { StatusBadge } from './StatusBadge';

import { paths } from '@/config/paths';
import type { InboxItem } from '@/lib/api';
import { cn } from '@/utils/cn';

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
              to={paths.root.getHref()}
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
  const id = useId();
  const view = actionView(
    approvalToolOf(approval) || tool,
    approvalArgumentsOf(approval) || args,
  );
  const status = approvalStatusOf(approval);
  if (status === 'pending')
    return (
      <section
        aria-label={`等你批准 #${approval.id}`}
        className="my-1 flex flex-col gap-3 rounded-lg border border-warning/50 bg-card px-3.5 py-3"
      >
        <div className="flex items-center gap-2 text-sm">
          <ShieldQuestion
            aria-hidden
            className="size-4 shrink-0 text-warning"
          />
          <span className="font-medium">等你批准</span>
          <span className="font-mono text-xs text-muted-foreground">
            #{approval.id}
          </span>
          <span className="min-w-0 flex-1 truncate text-muted-foreground">
            {headline(view)}
          </span>
        </div>
        <ActionDetail view={view} />
        <AnswerButtons
          id={approval.id}
          expectedRevision={approval.revision}
          expectedArgsHash={approval.args_hash}
        />
      </section>
    );
  return (
    <section
      aria-label={`审批 #${approval.id}`}
      className="flex flex-col gap-2 py-0.5"
    >
      <button
        type="button"
        aria-expanded={open}
        aria-controls={id}
        onClick={() => {
          setOpen(!open);
        }}
        className="flex h-6 w-full min-w-0 items-center gap-1.5 rounded-sm text-left text-xs outline-none focus-visible:outline-2 focus-visible:outline-ring"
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
        <span className="min-w-0 truncate text-muted-foreground">
          {headline(view)}
        </span>
        <span className="ml-auto pl-2">
          <StatusBadge status={status} />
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
