import { ChevronRight } from 'lucide-react';
import { useId, useState } from 'react';
import { Link } from 'react-router';

import { actionView, headline, toolLabel } from '../model/action';
import { viaText } from '../model/status';

import { ActionDetail } from './ActionDetail';
import { AnswerButtons } from './AnswerButtons';
import { ResultBlock } from './ResultBlock';
import { StatusBadge } from './StatusBadge';

import { RelativeTime } from '@/components/time';
import { routeHref } from '@/config/paths';
import type { Approval } from '@/lib/api';
import { cn } from '@/utils/cn';
import { localDateTime } from '@/utils/format';

/**
 * 审批页上的一张单：编号（和飞书里看到的是同一个）、工具、要做的事、所属会话、提出的时间。
 * 等回答的直接显示完整内容和两个按钮；回答过的默认收起，点开看内容和执行结果。
 */
export function ApprovalItem({
  approval,
  now,
}: {
  approval: Approval;
  now?: number;
}) {
  const waiting = approval.status === 'pending';
  const [open, setOpen] = useState(false);
  const id = useId();
  const view = actionView(approval.tool, approval.arguments);
  const title = approval.session_title?.trim() || '未命名会话';
  const via = viaText(approval);
  return (
    <li
      aria-label={`审批 #${approval.id}`}
      className={cn(
        'flex flex-col gap-3 rounded-lg border border-border px-3.5 py-3',
        waiting && 'border-warning/50 bg-card',
        approval.status === 'failed' && 'border-destructive/40',
      )}
    >
      <div className="flex flex-col gap-1">
        <div className="flex items-center gap-2 text-sm">
          <span className="shrink-0 font-mono text-xs text-muted-foreground">
            #{approval.id}
          </span>
          <span className="shrink-0 rounded-sm bg-muted px-1.5 py-px text-2xs text-muted-foreground">
            {toolLabel(approval.tool)}
          </span>
          <span className="min-w-0 flex-1 truncate font-medium">
            {headline(view)}
          </span>
          <StatusBadge status={approval.status} />
        </div>
        <div className="flex flex-wrap items-center gap-x-2 text-2xs text-muted-foreground">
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
          <AnswerButtons id={approval.id} />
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
            {open ? '收起' : '看内容和结果'}
          </button>
          <div id={id} hidden={!open} className="flex flex-col gap-3">
            {open && (
              <>
                <ActionDetail view={view} />
                <ResultBlock approval={approval} />
              </>
            )}
          </div>
          {!open && approval.status === 'uncertain' && (
            <ResultBlock approval={{ ...approval, result: null }} />
          )}
        </>
      )}
    </li>
  );
}
