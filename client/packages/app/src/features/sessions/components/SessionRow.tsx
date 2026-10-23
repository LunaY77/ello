import { MoreHorizontal } from 'lucide-react';
import { memo, useRef, useState } from 'react';
import { Link } from 'react-router';
import { toast } from 'sonner';

import type { SessionRowData } from '../model/groups';

import { InlineEdit } from '@/components/inline-edit';
import { StatusDot } from '@/components/status';
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from '@/components/ui/context-menu';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { routeHref } from '@/config/paths';
import type { AppCommandHost } from '@/features/commands';
import {
  deleteSession,
  exportSession,
  renameSession,
} from '@/features/commands';
import { describeError } from '@/lib/errors';
import { cn } from '@/utils/cn';
import { relativeTime } from '@/utils/format';

interface Props {
  row: SessionRowData;
  current: boolean;
  host: AppCommandHost;
  now: number;
  onNavigate?(): void;
}

type MenuKind = 'dropdown' | 'context';

/** 会话行：链接、标题、状态点与相对时间；右键或“更多”打开同一份菜单。重命名在行内完成。 */
export const SessionRow = memo(function SessionRow({
  row,
  current,
  host,
  now,
  onNavigate,
}: Props) {
  const [renaming, setRenaming] = useState(false);
  const linkRef = useRef<HTMLAnchorElement>(null);

  const items = (kind: MenuKind) => {
    const Item = kind === 'dropdown' ? DropdownMenuItem : ContextMenuItem;
    const Separator =
      kind === 'dropdown' ? DropdownMenuSeparator : ContextMenuSeparator;
    return (
      <>
        <Item onSelect={() => setRenaming(true)}>重命名</Item>
        <Item
          onSelect={() =>
            void exportSession(host, row.id, row.title, 'markdown')
          }
        >
          导出为 Markdown
        </Item>
        <Item
          onSelect={() => void exportSession(host, row.id, row.title, 'jsonl')}
        >
          导出为 JSONL
        </Item>
        <Separator />
        <Item
          variant="destructive"
          onSelect={() => void deleteSession(host, row.id, row.title, row.cwd)}
        >
          删除
        </Item>
      </>
    );
  };

  if (renaming) {
    return (
      <InlineEdit
        label="会话标题"
        className="mx-2 w-[calc(100%-1rem)]"
        initial={row.title}
        onDone={async (title) => {
          setRenaming(false);
          if (title !== null && title !== row.title) {
            try {
              await renameSession(host.client, row.id, title);
            } catch (error) {
              toast.error(`重命名失败：${describeError(error).text}`);
            }
          }
          requestAnimationFrame(() => linkRef.current?.focus());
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
          <Link
            ref={linkRef}
            to={routeHref(host.connectionId, row.id)}
            aria-current={current ? 'page' : undefined}
            onClick={() => onNavigate?.()}
            className="flex h-full min-w-0 flex-1 items-center gap-2 rounded-md pr-1 pl-3 text-sm outline-none focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
          >
            <span
              className="min-w-0 flex-1 animate-in truncate duration-160 fade-in-0"
              key={row.title}
            >
              {row.title}
            </span>
            <StatusDot status={row.status} />
            <span className="shrink-0 text-2xs font-normal text-muted-foreground tabular-nums group-focus-within/row:hidden group-hover/row:hidden">
              {relativeTime(row.updatedAt, now)}
            </span>
          </Link>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                aria-label="会话操作"
                className={cn(
                  'mr-1 hidden size-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring',
                  'group-focus-within/row:flex group-hover/row:flex data-[state=open]:flex [@media(pointer:coarse)]:flex',
                  current && 'flex',
                )}
              >
                <MoreHorizontal className="size-4" />
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="w-44">
              {items('dropdown')}
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </ContextMenuTrigger>
      <ContextMenuContent className="w-44">
        {items('context')}
      </ContextMenuContent>
    </ContextMenu>
  );
});
