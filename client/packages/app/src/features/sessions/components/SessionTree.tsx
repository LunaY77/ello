import { useInfiniteQuery, useQuery } from '@tanstack/react-query';
import { ChevronRight, GitBranch } from 'lucide-react';
import { memo, useEffect, useRef } from 'react';
import { Link } from 'react-router';

import { rowTitle } from '../model/groups';

import { SessionRow } from './SessionRow';

import { Breathing } from '@/components/status';
import { routeHref } from '@/config/paths';
import { queryKeys, useShell } from '@/features/connection';
import type { Page, Session } from '@/lib/api';
import {
  CHILD_STATUS_TEXT,
  childStatus,
  type ChildStatus,
} from '@/lib/delegation';
import { toPagedList } from '@/lib/query-list';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

interface Props {
  session: Session;
  current: string | null;
  now?: number;
  onRename: (id: string, title: string) => Promise<void>;
  onNavigate?: () => void;
}

/**
 * 侧栏里的一个会话，以及 Ello 从它委派出去的任务（子会话）：子会话缩进挂在下面，不和主人自己的
 * 对话平铺。折叠态由 `Session.running_child_count` 驱动，仅展开时懒加载子会话列表。
 */
export const SessionTree = memo(function SessionTree({
  session,
  current,
  now,
  onRename,
  onNavigate,
}: Props) {
  if (session.child_count === 0)
    return (
      <SessionRow
        session={session}
        current={session.id === current}
        now={now}
        onRename={onRename}
        onNavigate={onNavigate}
      />
    );
  return (
    <WithChildren
      session={session}
      current={current}
      now={now}
      onRename={onRename}
      onNavigate={onNavigate}
    />
  );
});

function WithChildren({ session, current, now, onRename, onNavigate }: Props) {
  const shell = useShell();
  const toggleKey = `sidebar/children:${session.id}`;
  const stored = useUiStore((state) => state.expanded[toggleKey]);
  const setExpanded = useUiStore((state) => state.setExpanded);
  const currentQuery = useQuery({
    queryKey: queryKeys.session(current ?? ''),
    queryFn: ({ signal }) => {
      if (!shell || !current) throw new Error('未连接');
      return shell.api.getSession(current, signal);
    },
    enabled:
      shell !== null &&
      current !== null &&
      current !== session.id &&
      stored === undefined &&
      session.running_child_count === 0,
  });
  const watching =
    current !== null && currentQuery.data?.parent_id === session.id;
  const open = stored ?? (session.running_child_count > 0 || watching);

  const query = useInfiniteQuery<
    Page<Session>,
    Error,
    { pages: Page<Session>[]; pageParams: (string | null)[] },
    ReturnType<typeof queryKeys.sessions>,
    string | null
  >({
    queryKey: queryKeys.sessions({ parent: session.id }),
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listSessions(
        { parent: session.id, cursor: pageParam, limit: 50 },
        signal,
      );
    },
    getNextPageParam: (lastPage, _allPages, lastParam) => {
      if (!lastPage.next_cursor || lastPage.next_cursor === lastParam)
        return undefined;
      return lastPage.next_cursor;
    },
    enabled: shell !== null && open,
  });

  const list = toPagedList(query);
  const children = list.items;

  // 又委派了一件事：外壳通知父会话 `child_count` 加一，展开时重读子会话列表。
  const seenCount = useRef(session.child_count);
  useEffect(() => {
    if (seenCount.current === session.child_count) return;
    seenCount.current = session.child_count;
    if (open) void query.refetch();
  }, [open, query, session.child_count]);

  const runningCount = open
    ? children.filter((child) => childStatus(child) === 'running').length ||
      session.running_child_count
    : session.running_child_count;
  return (
    <div role="group" aria-label={`${rowTitle(session)}及委派的任务`}>
      <SessionRow
        session={session}
        current={session.id === current}
        now={now}
        onRename={onRename}
        onNavigate={onNavigate}
        toggle={
          <button
            type="button"
            aria-expanded={open}
            aria-label={open ? '收起委派的任务' : '展开委派的任务'}
            onClick={() => {
              setExpanded(toggleKey, !open);
            }}
            className="absolute top-1/2 left-1 z-10 flex size-4 -translate-y-1/2 items-center justify-center rounded-sm text-muted-foreground hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <ChevronRight
              aria-hidden
              className={cn(
                'size-3 transition-transform duration-[120ms]',
                open && 'rotate-90',
              )}
            />
          </button>
        }
        marker={
          runningCount > 0 && session.running_run_id === null ? (
            <span
              className="flex shrink-0 items-center gap-0.5 text-muted-foreground"
              title={`${runningCount} 个委派的任务在运行`}
            >
              <GitBranch aria-hidden className="size-3" />
              <Breathing label={`${runningCount} 个委派的任务在运行`} />
            </span>
          ) : null
        }
      />
      {open && (
        <ul aria-label="委派的任务" className="flex flex-col">
          {children.map((child) => (
            <li key={child.id}>
              <ChildRow
                child={child}
                current={child.id === current}
                onNavigate={onNavigate}
              />
            </li>
          ))}
          {list.status === 'loading' && children.length === 0 && (
            <li className="py-1 pl-9 text-2xs text-muted-foreground">
              正在读取…
            </li>
          )}
          {list.status === 'error' && (
            <li className="flex items-center gap-2 py-1 pl-9 text-2xs">
              <span role="alert" className="text-destructive">
                读取委派的任务失败
              </span>
              <button
                type="button"
                onClick={() => void query.refetch()}
                className="text-muted-foreground underline underline-offset-2 hover:text-foreground"
              >
                重试
              </button>
            </li>
          )}
          {list.nextCursor && (
            <li className="py-0.5 pl-9">
              <button
                type="button"
                disabled={list.loadingMore}
                onClick={() => void query.fetchNextPage()}
                className="text-2xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
              >
                {list.loadingMore ? '正在加载…' : '更多'}
              </button>
            </li>
          )}
        </ul>
      )}
    </div>
  );
}

const STATUS_CLASS: Partial<Record<ChildStatus, string>> = {
  failed: 'text-destructive',
  interrupted: 'text-warning',
};

/** 一个委派出去的任务：Agent、任务摘要、状态。 */
function ChildRow({
  child,
  current,
  onNavigate,
}: {
  child: Session;
  current: boolean;
  onNavigate?: () => void;
}) {
  const status = childStatus(child, null);
  const title = rowTitle(child);
  return (
    <Link
      to={routeHref(child.id)}
      aria-current={current ? 'page' : undefined}
      aria-label={`${child.agent}：${title}，${CHILD_STATUS_TEXT[status]}`}
      onClick={() => onNavigate?.()}
      className={cn(
        'mx-2 flex h-7 min-w-0 items-center gap-1.5 rounded-md pr-3 pl-7 text-xs transition-colors duration-[120ms] outline-none hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring',
        current && 'bg-sidebar-accent',
      )}
    >
      <span aria-hidden className="h-3.5 w-px shrink-0 bg-sidebar-border" />
      <span className="shrink-0 font-medium text-muted-foreground">
        {child.agent}
      </span>
      <span
        className={cn('min-w-0 flex-1 truncate', current && 'font-medium')}
        title={title}
      >
        {title}
      </span>
      {status === 'running' ? (
        <Breathing />
      ) : (
        <span
          className={cn(
            'shrink-0 text-2xs text-muted-foreground',
            STATUS_CLASS[status],
          )}
        >
          {CHILD_STATUS_TEXT[status]}
        </span>
      )}
    </Link>
  );
}
