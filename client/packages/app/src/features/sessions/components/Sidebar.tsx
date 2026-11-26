import { useInfiniteQuery } from '@tanstack/react-query';
import { PanelLeftClose, Plus } from 'lucide-react';
import {
  Fragment,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  type ReactNode,
} from 'react';

import { buildScheduleGroups, buildSections } from '../model/groups';

import { ScheduleGroups } from './ScheduleGroups';
import { SessionTree } from './SessionTree';

import { Breathing } from '@/components/status';
import { Button } from '@/components/ui/button';
import { Kbd } from '@/components/ui/kbd';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { queryKeys, useShell, useSystemTimerIds } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import type { Page, Session } from '@/lib/api';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, useRoute } from '@/lib/navigation';
import { toPagedList } from '@/lib/query-list';

const ROOT_QUERY = { parent: 'root' } as const;

interface Props {
  /** 底部一行：外壳状态与设置按钮，由路由组装。 */
  footer: ReactNode;
  /** 新会话下面的入口（进行中的事），由路由组装。 */
  nav?: ReactNode;
  /** 窄屏抽屉中：选择会话后关闭抽屉。 */
  onNavigate?: () => void;
  onCollapse?: () => void;
}

/** 侧栏：新会话、门面的会话列表（正在运行的在最前，其余按最近活动分段）、外壳状态与设置。 */
export function Sidebar({ footer, nav, onNavigate, onCollapse }: Props) {
  const shell = useShell();
  const route = useRoute();
  const now = useNow(true, 30_000);
  const query = useInfiniteQuery<
    Page<Session>,
    Error,
    { pages: Page<Session>[]; pageParams: (string | null)[] },
    ReturnType<typeof queryKeys.sessions>,
    string | null
  >({
    queryKey: queryKeys.sessions(ROOT_QUERY),
    initialPageParam: null,
    queryFn: ({ pageParam, signal }) => {
      if (!shell) throw new Error('未连接');
      return shell.api.listSessions(
        { ...ROOT_QUERY, cursor: pageParam, limit: 50 },
        signal,
      );
    },
    getNextPageParam: (lastPage, _allPages, lastParam) => {
      if (!lastPage.next_cursor || lastPage.next_cursor === lastParam)
        return undefined;
      return lastPage.next_cursor;
    },
    enabled: shell !== null,
  });
  const list = toPagedList(query);
  const sessions = list.items;
  const sentinel = useRef<HTMLDivElement>(null);

  // 滚到列表底部 200px 内时读取下一页。
  useEffect(() => {
    const node = sentinel.current;
    if (!node || !list.nextCursor || !shell) return;
    if (typeof IntersectionObserver === 'undefined') return;
    const observer = new IntersectionObserver(
      (records) => {
        if (
          records.some((record) => record.isIntersecting) &&
          query.hasNextPage &&
          !query.isFetchingNextPage
        )
          void query.fetchNextPage();
      },
      { rootMargin: '0px 0px 200px 0px' },
    );
    observer.observe(node);
    return () => {
      observer.disconnect();
    };
  }, [shell, list.nextCursor, query]);

  const sections = useMemo(() => buildSections(sessions, now), [sessions, now]);
  const systemTimers = useSystemTimerIds();
  const groups = useMemo(
    () => buildScheduleGroups(sessions, systemTimers),
    [sessions, systemTimers],
  );

  const current = route?.sessionId ?? null;
  const onNewSession = route !== null && !route.activity && current === null;
  const rename = useCallback(
    async (id: string, title: string) => {
      if (shell) await shell.renameSession(id, title);
    },
    [shell],
  );

  const schedules = (
    <ScheduleGroups
      groups={groups}
      current={current}
      now={now}
      onRename={rename}
      onNavigate={onNavigate}
    />
  );

  return (
    <nav
      aria-label="会话"
      className="flex h-full min-h-0 flex-col bg-sidebar text-sidebar-foreground"
    >
      <div
        className="flex h-11 shrink-0 items-center justify-end px-2"
        data-tauri-drag-region
      >
        {onCollapse && (
          <Tooltip>
            <TooltipTrigger asChild>
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label="收起侧栏"
                aria-keyshortcuts={ariaShortcut('app.sidebar')}
                onClick={onCollapse}
              >
                <PanelLeftClose />
              </Button>
            </TooltipTrigger>
            <TooltipContent>
              收起侧栏 {shortcutText('app.sidebar')}
            </TooltipContent>
          </Tooltip>
        )}
      </div>
      <div className="flex flex-col gap-0.5 pb-2">
        <button
          type="button"
          onClick={() => {
            navigate(null);
            onNavigate?.();
          }}
          aria-current={onNewSession ? 'page' : undefined}
          aria-keyshortcuts={ariaShortcut('app.new-session')}
          className="mx-2 flex h-8 items-center gap-2 rounded-md px-3 text-sm text-sidebar-foreground transition-colors duration-[120ms] hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring aria-[current=page]:bg-sidebar-accent"
        >
          <Plus className="size-4 text-muted-foreground" />
          <span className="flex-1 text-left">新会话</span>
          <Kbd aria-hidden>{shortcutText('app.new-session')}</Kbd>
        </button>
        {nav}
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto pb-2" role="presentation">
        <SessionList
          status={list.status}
          error={list.error?.text ?? null}
          empty={sessions.length === 0}
          onRetry={() => void query.refetch()}
        >
          {sections[0]?.kind !== 'running' && schedules}
          {sections.map((section) => (
            <Fragment key={section.key}>
              <section aria-label={section.label} className="pt-1">
                <div className="flex items-center gap-1.5 px-5 pt-1 pb-0.5 text-2xs text-muted-foreground">
                  {section.kind === 'running' && <Breathing />}
                  {section.label}
                </div>
                {section.sessions.map((session: Session) => (
                  <SessionTree
                    key={session.id}
                    session={session}
                    current={current}
                    now={now}
                    onRename={rename}
                    onNavigate={onNavigate}
                  />
                ))}
              </section>
              {section.kind === 'running' && schedules}
            </Fragment>
          ))}
        </SessionList>
        {list.loadingMore && (
          <p className="px-5 py-2 text-2xs text-muted-foreground">正在加载…</p>
        )}
        <div ref={sentinel} aria-hidden className="h-px" />
      </div>
      <div className="flex shrink-0 items-center gap-1 border-t border-sidebar-border px-2 py-2">
        {footer}
      </div>
    </nav>
  );
}

function SessionList({
  status,
  error,
  empty,
  onRetry,
  children,
}: {
  status: 'loading' | 'ready' | 'error';
  error: string | null;
  empty: boolean;
  onRetry: () => void;
  children: ReactNode;
}) {
  if (empty && status === 'loading') return <ListSkeleton />;
  if (empty && status === 'error')
    return (
      <div className="flex flex-col items-start gap-1 px-5 py-2 text-sm">
        <p role="alert" className="text-destructive">
          读取会话失败{error ? `：${error}` : ''}
        </p>
        <button
          type="button"
          onClick={onRetry}
          className="text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
        >
          重试
        </button>
      </div>
    );
  if (empty)
    return (
      <p className="px-5 py-2 text-sm text-muted-foreground">
        还没有会话。发一句话开始，或者在飞书上找 Ello。
      </p>
    );
  return <>{children}</>;
}

function ListSkeleton() {
  return (
    <div className="flex flex-col gap-2 px-4 pt-3" aria-hidden>
      {[72, 56, 64].map((width) => (
        <Skeleton
          key={width}
          className="h-4 animate-shimmer rounded-sm bg-sidebar-accent"
          style={{ width: `${width}%` }}
        />
      ))}
    </div>
  );
}
