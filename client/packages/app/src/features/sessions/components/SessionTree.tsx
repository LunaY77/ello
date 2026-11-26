import { ChevronRight, GitBranch } from 'lucide-react';
import { memo, useEffect, useRef } from 'react';
import { Link } from 'react-router';
import { useShallow } from 'zustand/react/shallow';

import { rowTitle } from '../model/groups';

import { SessionRow } from './SessionRow';

import { Breathing } from '@/components/status';
import { routeHref } from '@/config/paths';
import { useShell } from '@/features/connection';
import type { Session } from '@/lib/api';
import {
  CHILD_STATUS_TEXT,
  childStatus,
  neverRan,
  type ChildStatus,
} from '@/lib/delegation';
import { listKey, shellSelectors, useShellStore } from '@/store/shell';
import { useUiStore } from '@/store/ui';
import { cn } from '@/utils/cn';

interface Props {
  session: Session;
  current: string | null;
  now: number;
  onRename: (id: string, title: string) => Promise<void>;
  onNavigate?: () => void;
}

/**
 * 侧栏里的一个会话，以及 Ello 从它委派出去的任务（子会话）：子会话缩进挂在下面，不和主人自己的
 * 对话平铺。默认只在有子会话在跑（或正在看其中一个）时展开；主人点过箭头之后按主人的意思。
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
  const query = { parent: session.id };
  const key = listKey(query);
  const list = useShellStore(shellSelectors.list(key));
  const children = useShellStore(
    useShallow((state) =>
      list.ids.flatMap((id) => {
        const child = state.sessions[id];
        return child ? [child] : [];
      }),
    ),
  );
  const toggleKey = `sidebar/children:${session.id}`;
  const stored = useUiStore((state) => state.expanded[toggleKey]);
  const setExpanded = useUiStore((state) => state.setExpanded);

  useEffect(
    () => shell?.watchList({ parent: session.id }),
    [shell, session.id],
  );
  // 又委派了一件事：外壳只通知父会话变了（`child_count` 加一），重读子会话列表。
  const seenCount = useRef(session.child_count);
  useEffect(() => {
    if (seenCount.current === session.child_count) return;
    seenCount.current = session.child_count;
    shell?.reloadList({ parent: session.id });
  }, [shell, session.id, session.child_count]);

  const running = children.filter((child) => childStatus(child) === 'running');
  const watching = children.some((child) => child.id === current);
  const open = stored ?? (running.length > 0 || watching);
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
          running.length > 0 && session.running_run_id === null ? (
            <span
              className="flex shrink-0 items-center gap-0.5 text-muted-foreground"
              title={`${running.length} 个委派的任务在运行`}
            >
              <GitBranch aria-hidden className="size-3" />
              <Breathing label={`${running.length} 个委派的任务在运行`} />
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
                onClick={() => shell?.reloadList(query)}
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
                onClick={() => void shell?.loadMoreSessions(query)}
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
  const shell = useShell();
  const receipt = useShellStore(shellSelectors.receipt(child.id));
  const unstarted = neverRan(child);
  useEffect(
    () => (unstarted ? shell?.watchReceipt(child.id) : undefined),
    [shell, child.id, unstarted],
  );
  const status = childStatus(child, receipt);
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
