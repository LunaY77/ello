import { ChevronRight } from 'lucide-react';
import { useId, useState } from 'react';
import { Link } from 'react-router';

import { actionView, headline, toolLabel } from '../model/action';
import {
  approvalArgumentsOf,
  approvalStatusOf,
  approvalToolOf,
  viaText,
} from '../model/status';

import { ActionDetail } from './ActionDetail';
import { AnswerButtons } from './AnswerButtons';
import { ResultBlock } from './ResultBlock';
import { StatusBadge } from './StatusBadge';

import { RelativeTime } from '@/components/time';
import { routeHref } from '@/config/paths';
import type { InboxItem } from '@/lib/api';
import { cn } from '@/utils/cn';
import { localDateTime } from '@/utils/format';

export function ApprovalItem({
  approval,
  now,
}: {
  approval: InboxItem;
  now?: number;
}) {
  const status = approvalStatusOf(approval);
  const waiting = status === 'pending';
  const [open, setOpen] = useState(false);
  const id = useId();
  const tool = approvalToolOf(approval);
  const view = actionView(tool, approvalArgumentsOf(approval));
  const title = approval.title || '未命名会话';
  const via = viaText(approval);
  return (
    <li
      aria-label={`审批 #${approval.id}`}
      className={cn(
        'flex flex-col gap-3 rounded-lg border border-border px-3.5 py-3',
        waiting && 'border-warning/50 bg-card',
      )}
    >
      <div className="flex flex-col gap-1">
        <div className="flex items-center gap-2 text-sm">
          <span className="shrink-0 font-mono text-xs text-muted-foreground">
            #{approval.id}
          </span>
          <span className="shrink-0 rounded-sm bg-muted px-1.5 py-px text-2xs text-muted-foreground">
            {toolLabel(tool)}
          </span>
          <span className="min-w-0 flex-1 truncate font-medium">
            {headline(view)}
          </span>
          <StatusBadge status={status} />
        </div>
        <div className="flex flex-wrap items-center gap-x-2 text-2xs text-muted-foreground">
          {approval.session_id && (
            <span>
              在会话
              <Link
                to={routeHref(approval.session_id)}
                className="mx-0.5 rounded-sm text-foreground underline underline-offset-2 outline-none focus-visible:outline-2 focus-visible:outline-ring"
              >
                {title}
              </Link>
              里
            </span>
          )}
          <span aria-hidden>·</span>
          <time
            dateTime={approval.created_at}
            title={localDateTime(approval.created_at)}
          >
            <RelativeTime
              value={approval.created_at}
              mode="ago"
              now={now}
              suffix="提出"
            />
          </time>
          {via && (
            <>
              <span aria-hidden>·</span>
              <span>{via}</span>
            </>
          )}
        </div>
      </div>
      {waiting ? (
        <>
          <ActionDetail view={view} />
          <AnswerButtons
            id={approval.id}
            expectedRevision={approval.revision}
            expectedArgsHash={approval.args_hash}
          />
        </>
      ) : (
        <>
          <button
            type="button"
            aria-expanded={open}
            aria-controls={id}
            onClick={() => {
              setOpen(!open);
            }}
            className="flex w-fit items-center gap-1 rounded-sm text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3 transition-transform duration-[120ms]',
                open && 'rotate-90',
              )}
            />
            {open ? '收起' : '查看详情'}
          </button>
          <div id={id} hidden={!open} className="flex flex-col gap-3">
            {open && (
              <>
                <ActionDetail view={view} />
                <ResultBlock approval={approval} />
              </>
            )}
          </div>
        </>
      )}
    </li>
  );
}
