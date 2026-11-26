import { ChevronRight, ShieldQuestion } from 'lucide-react';
import { useId, useState } from 'react';
import { Link } from 'react-router';

import { actionView, headline } from '../model/action';
import { useWatchApprovals } from '../model/use-approvals';

import { ActionDetail } from './ActionDetail';
import { AnswerButtons } from './AnswerButtons';
import { ResultBlock } from './ResultBlock';
import { StatusBadge } from './StatusBadge';

import { paths } from '@/config/paths';
import { useShell } from '@/features/connection';
import type { Approval } from '@/lib/api';
import { findApproval } from '@/store/shell';
import { cn } from '@/utils/cn';

/**
 * 对话里被询问的那次工具调用（结果的 `metadata.approval_id`）：不是一次普通的成功调用，
 * 而是一张“等你批准”的卡片，可以直接允许或拒绝；状态随审批变化，回答之后收成一行。
 * 读不到这张单（比已读的历史更早）时只说明已经处理，并链接到审批页。
 */
export function ApprovalCallCard({
  approvalId,
  tool,
  args,
}: {
  approvalId: number;
  tool: string;
  args: string;
}) {
  const shell = useShell();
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
            <span>没读到这张审批的状态</span>
            <button
              type="button"
              onClick={() => shell?.reloadApprovals()}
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
              to={paths.approvals.getHref()}
              className="underline underline-offset-2 hover:text-foreground"
            >
              去审批页看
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
  approval: Approval;
  tool: string;
  args: string;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  // 以审批单上存的参数为准；它还没读到参数以外的内容时用对话里的调用。
  const view = actionView(approval.tool || tool, approval.arguments || args);
  if (approval.status === 'pending')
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
        <AnswerButtons id={approval.id} />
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
          <StatusBadge status={approval.status} />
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
