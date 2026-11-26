import { BellRing, MessageCircle, MoreHorizontal } from 'lucide-react';
import { memo, useRef, useState, type ReactNode } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import { rowStatus, rowTitle } from '../model/groups';

import { InlineEdit } from '@/components/inline-edit';
import { StatusDot } from '@/components/status';
import { RelativeTime } from '@/components/time';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { routeHref } from '@/config/paths';
import { useSystemTimerIds } from '@/features/connection';
import type { Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';
import { timerDisplayName } from '@/utils/timer-name';

interface Props {
  session: Session;
  current: boolean;
  now?: number;
  onRename: (id: string, title: string) => Promise<void>;
  onNavigate?: () => void;
  /** 标题左边留白里的按钮（展开分派的任务），在链接之外，绝对定位，不挤标题。 */
  toggle?: ReactNode;
  /** 状态点前的标记（有分派的任务在跑）。 */
  marker?: ReactNode;
}

/** 会话行：标题、来源标记（日程、飞书当前会话）、状态点与相对时间；右键或“更多”可改名。 */
export const SessionRow = memo(function SessionRow({
  session,
  current,
  now,
  onRename,
  onNavigate,
  toggle,
  marker,
}: Props) {
  const [renaming, setRenaming] = useState(false);
  const linkRef = useRef<HTMLAnchorElement>(null);
  const title = rowTitle(session);
  const status = rowStatus(session);
  const systemTimers = useSystemTimerIds();

  if (renaming) {
    return (
      <InlineEdit
        label="会话标题"
        className="mx-2 w-[calc(100%-1rem)]"
        initial={title}
        onDone={(value) => {
          setRenaming(false);
          if (value !== null && value !== title) {
            void onRename(session.id, value)
              .catch((error: unknown) => {
                toast.error(`改名失败：${describeError(error).text}`);
              })
              .finally(() => {
                requestAnimationFrame(() => linkRef.current?.focus());
              });
          } else {
            requestAnimationFrame(() => linkRef.current?.focus());
          }
        }}
      />
    );
  }

  return (
    <ContextMenu>
      <ContextMenuTrigger asChild>
        <div
          className={cn(
            'group/row relative mx-2 flex h-8 items-center rounded-md transition-colors duration-[120ms]',
            current
              ? 'bg-sidebar-accent font-medium'
              : 'hover:bg-sidebar-accent',
          )}
        >
          {toggle}
          <Link
            ref={linkRef}
            to={routeHref(session.id)}
            aria-current={current ? 'page' : undefined}
            onClick={() => onNavigate?.()}
            className={cn(
              'flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md pr-1 text-sm outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
              toggle ? 'pl-5' : 'pl-3',
            )}
          >
            {session.timer_id !== null && (
              <BellRing
                aria-label={`日程：${timerDisplayName(session.timer_name, systemTimers.has(session.timer_id))}`}
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            <span className="min-w-0 flex-1 truncate" title={title}>
              {title}
            </span>
            {session.is_feishu_current && (
              <MessageCircle
                aria-label="飞书当前会话"
                className="size-3 shrink-0 text-muted-foreground"
              />
            )}
            {marker}
            <StatusDot status={status} />
            <RelativeTime
              value={session.updated_at}
              now={now}
              className="shrink-0 text-2xs font-normal text-muted-foreground tabular-nums group-focus-within/row:hidden group-hover/row:hidden"
            />
          </Link>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                aria-label="会话操作"
                className={cn(
                  'mr-1 hidden size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  'group-focus-within/row:flex group-hover/row:flex data-[state=open]:flex [@media(pointer:coarse)]:flex',
                )}
              >
                <MoreHorizontal className="size-4" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-36">
              <DropdownMenuItem
                onSelect={() => {
                  setRenaming(true);
                }}
              >
                改名
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </ContextMenuTrigger>
      <ContextMenuContent className="w-36">
        <ContextMenuItem
          onSelect={() => {
            setRenaming(true);
          }}
        >
          改名
        </ContextMenuItem>
      </ContextMenuContent>
    </ContextMenu>
  );
});
