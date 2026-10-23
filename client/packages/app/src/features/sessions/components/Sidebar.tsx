import { ChevronRight, PanelLeftClose, Plus, Search } from 'lucide-react';
import { useEffect, useMemo, useRef } from 'react';

import { groupSessions, rowData, type CwdGroup } from '../model/groups';
import { liveRowsKey, parseLiveRows } from '../model/live-rows';

import { SessionRow } from './SessionRow';

import { Button } from '@/components/ui/button';
import { Kbd } from '@/components/ui/kbd';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { hostFor, refreshSessions } from '@/features/commands';
import type { ConnectionEntry } from '@/features/connection';
import { useNow } from '@/hooks/use-now';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, useRoute } from '@/lib/navigation';
import { useConnectionView } from '@/store/connections';
import { groupKey, usePrefsStore } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

interface Props {
  entry: ConnectionEntry;
  /** 底部一行：连接状态与设置按钮，由路由组装。 */
  footer: React.ReactNode;
  /** 窄屏抽屉中：选择会话后关闭抽屉。 */
  onNavigate?(): void;
  onCollapse?(): void;
}

/** 侧栏：新会话、搜索、当前连接的会话列表（按执行目录分组）、连接状态与设置。 */
export function Sidebar({ entry, footer, onNavigate, onCollapse }: Props) {
  const route = useRoute();
  const host = hostFor(entry);
  const now = useNow(true, 30_000);
  const list = useConnectionView(entry.id, (state) => state?.sessionList);
  // 只取行需要的字段：transcript 的流式更新不让侧栏重渲染。
  const liveKey = useConnectionView(entry.id, (state) => liveRowsKey(state));
  const connected = useConnectionView(
    entry.id,
    (state) => state?.connection.status === 'connected',
  );
  const collapsedGroups = usePrefsStore((state) => state.collapsedGroups);
  const toggleGroup = usePrefsStore((state) => state.toggleGroup);
  const sentinel = useRef<HTMLDivElement>(null);

  // 连接建立、窗口获得焦点、页面重新可见时读取第一页。
  useEffect(() => {
    if (!connected) return;
    refreshSessions(entry.client);
    const refresh = () =>
      document.visibilityState === 'visible' && refreshSessions(entry.client);
    window.addEventListener('focus', refresh);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      window.removeEventListener('focus', refresh);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [connected, entry.client]);

  // 滚到列表底部 200px 内时读取下一页。
  useEffect(() => {
    const node = sentinel.current;
    if (!node || !list?.nextCursor) return;
    const observer = new IntersectionObserver(
      (records) => {
        if (records.some((record) => record.isIntersecting))
          entry.client.loadMoreSessions().catch(() => undefined);
      },
      { rootMargin: '0px 0px 200px 0px' },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [entry.client, list?.nextCursor]);

  const groups = useMemo(() => {
    const live = parseLiveRows(liveKey);
    return groupSessions(
      (list?.items ?? []).map((summary) =>
        rowData(summary, live.get(summary.id)),
      ),
      now,
    );
  }, [list?.items, liveKey, now]);
  const single = groups.length <= 1;
  const currentSession =
    route?.connectionId === entry.id ? route.sessionId : null;
  const loading = list?.loading && !list.items.length;

  const newSession = () => {
    void host.newSession();
    onNavigate?.();
  };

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
        <NavRow
          icon={<Plus className="size-4" />}
          label="新会话"
          shortcut="app.new-session"
          onClick={newSession}
          disabled={!connected}
        />
        <NavRow
          icon={<Search className="size-4" />}
          label="搜索会话…"
          shortcut="app.palette"
          onClick={() => getUiState().openPalette()}
        />
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto pb-2" role="presentation">
        {loading ? (
          <ListSkeleton />
        ) : groups.length === 0 ? (
          <p className="px-5 py-2 text-sm text-muted-foreground">
            {connected ? '暂无会话' : ''}
          </p>
        ) : (
          groups.map((group) => (
            <Group
              key={group.cwd}
              group={group}
              single={single}
              collapsed={Boolean(
                collapsedGroups[groupKey(entry.id, group.cwd)],
              )}
              onToggle={() => toggleGroup(entry.id, group.cwd)}
              onNew={() => {
                getUiState().setDraftCwd(entry.id, group.cwd);
                navigate(entry.id, null);
                onNavigate?.();
              }}
            >
              {group.sections.map((section) => (
                <div key={section.label} className="pt-1">
                  <div className="px-5 pt-1 pb-0.5 text-2xs text-muted-foreground">
                    {section.label}
                  </div>
                  {section.rows.map((row) => (
                    <SessionRow
                      key={row.id}
                      row={row}
                      current={row.id === currentSession}
                      host={host}
                      now={now}
                      onNavigate={onNavigate}
                    />
                  ))}
                </div>
              ))}
            </Group>
          ))
        )}
        <div ref={sentinel} aria-hidden className="h-px" />
      </div>
      <div className="flex shrink-0 items-center gap-1 border-t border-sidebar-border px-2 py-2">
        {footer}
      </div>
    </nav>
  );
}

function NavRow({
  icon,
  label,
  shortcut,
  onClick,
  disabled,
}: {
  icon: React.ReactNode;
  label: string;
  shortcut: 'app.new-session' | 'app.palette';
  onClick(): void;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      aria-keyshortcuts={ariaShortcut(shortcut)}
      className="mx-2 flex h-8 items-center gap-2 rounded-md px-3 text-sm text-sidebar-foreground transition-colors duration-[120ms] hover:bg-sidebar-accent focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring disabled:opacity-50"
    >
      <span className="text-muted-foreground">{icon}</span>
      <span className="flex-1 text-left">{label}</span>
      <Kbd aria-hidden>{shortcutText(shortcut)}</Kbd>
    </button>
  );
}

function Group({
  group,
  single,
  collapsed,
  onToggle,
  onNew,
  children,
}: {
  group: CwdGroup;
  single: boolean;
  collapsed: boolean;
  onToggle(): void;
  onNew(): void;
  children: React.ReactNode;
}) {
  // 连接内只有一个执行目录时不显示组头。
  if (single) return <div>{children}</div>;
  const id = `group-${encodeURIComponent(group.cwd)}`;
  return (
    <section className="pt-2" aria-labelledby={`${id}-label`}>
      <div className="group/head mx-2 flex h-8 items-center rounded-md hover:bg-sidebar-accent">
        <Tooltip>
          <TooltipTrigger asChild>
            <button
              type="button"
              aria-expanded={!collapsed}
              aria-controls={id}
              onClick={onToggle}
              className="flex h-full min-w-0 flex-1 items-center gap-1.5 rounded-md pl-1.5 text-left focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-ring"
            >
              <ChevronRight
                aria-hidden
                className={cn(
                  'size-3.5 shrink-0 text-muted-foreground transition-transform duration-[120ms]',
                  !collapsed && 'rotate-90',
                )}
              />
              <span id={`${id}-label`} className="truncate text-sm font-medium">
                {group.name}
              </span>
              <span className="ml-auto pr-2 text-2xs text-muted-foreground tabular-nums group-focus-within/head:hidden group-hover/head:hidden">
                {group.count}
              </span>
            </button>
          </TooltipTrigger>
          <TooltipContent side="right">{group.cwd}</TooltipContent>
        </Tooltip>
        <button
          type="button"
          aria-label={`在 ${group.name} 中新建会话`}
          onClick={onNew}
          className="mr-1 hidden size-6 items-center justify-center rounded-sm text-muted-foreground group-focus-within/head:flex group-hover/head:flex hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <Plus className="size-3.5" />
        </button>
      </div>
      <div id={id} hidden={collapsed}>
        {!collapsed && children}
      </div>
    </section>
  );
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
