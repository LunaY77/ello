import { rankItems, type Ranked } from '@ello/client';
import { Command as CommandPrimitive } from 'cmdk';
import {
  Check,
  ChevronLeft,
  ChevronRight,
  MessageSquare,
  Search,
} from 'lucide-react';
import { Dialog as DialogPrimitive } from 'radix-ui';
import { useEffect, useMemo, useRef, useState } from 'react';

import { usePrefetchSessions } from '../api/use-prefetch-sessions';
import {
  GROUP_ORDER,
  GROUP_TITLES,
  launcherSources,
  type LauncherGroup,
  type LauncherItem,
  type LauncherPage,
  type Navigator,
} from '../launcher';
import {
  allSessionsPage,
  sessionItems,
  staticItems,
  type PaletteData,
} from '../sources';

import { announce } from '@/components/announcer';
import { StatusDot } from '@/components/status';
import { Kbd } from '@/components/ui/kbd';
import { useConnectionEntries, useConnectionEnv } from '@/features/connection';
import { ariaShortcut, shortcutText } from '@/lib/keymap';
import { navigate, useRoute } from '@/lib/navigation';
import { isDesktop } from '@/lib/platform';
import { pickFolder } from '@/lib/tauri';
import { useConnections } from '@/store/connections';
import { usePrefsStore, getPrefsState } from '@/store/prefs';
import { useUiStore, getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

const SESSION_LIMIT = 8;
const CLOSED_VIEWS = {};

interface PageState {
  page: LauncherPage;
  items: readonly LauncherItem[] | null;
  /** 进入子页前根页的查询与高亮项。 */
  back: { query: string; value: string };
}

/** ⌘J 拉起的全局启动器：只回答“去哪”。条目全部来自内存，打开时不等网络。 */
export function CommandPalette() {
  const desktop = isDesktop();
  const { registry } = useConnectionEnv();
  const entries = useConnectionEntries();
  const route = useRoute();
  const open = useUiStore((state) => state.palette.open);
  const initialPage = useUiStore((state) => state.palette.initialPage);
  // 关闭时不订阅投影：流式更新不让面板重算。
  const views = useConnections((value) => (open ? value : CLOSED_VIEWS));
  const recentSessions = usePrefsStore((state) => state.recentSessions);
  const lastCwd = usePrefsStore((state) => state.lastCwd);
  const theme = usePrefsStore((state) => state.theme);
  const [query, setQuery] = useState('');
  const [value, setValue] = useState('');
  const [sub, setSub] = useState<PageState | null>(null);
  const focusTarget = useRef<'composer' | 'dialog' | null>(null);
  const input = useRef<HTMLInputElement>(null);
  usePrefetchSessions(entries, open);

  // 每次打开查询为空、高亮第一项。
  useEffect(() => {
    if (!open) return;
    setQuery('');
    setSub(null);
    setValue('');
    focusTarget.current = null;
  }, [open]);

  const data: PaletteData = useMemo(
    () => ({
      entries,
      views,
      prefs: { recentSessions, lastCwd, theme },
      desktop,
      now: Date.now(),
    }),
    [entries, views, recentSessions, lastCwd, theme, desktop],
  );

  const nav: Navigator = useMemo(
    () => ({
      openSession: (connectionId, sessionId) =>
        navigate(connectionId, sessionId),
      newDraft: (connectionId, cwd) => {
        if (cwd) getUiState().setDraftCwd(connectionId, cwd);
        navigate(connectionId, null);
      },
      pickFolder: desktop ? () => pickFolder() : null,
      switchConnection: (connectionId) =>
        navigate(
          connectionId,
          getPrefsState().lastSession[connectionId] ?? null,
        ),
      startLocalDaemon: () => {
        registry
          .get('local')
          ?.client.retry()
          .catch(() => undefined);
      },
      openDialog: (name) => getUiState().openDialog(name),
      setTheme: (next) => getPrefsState().setTheme(next),
    }),
    [desktop, registry],
  );

  const context = { query, route };
  const rootItems = useMemo(
    () => [
      ...sessionItems(data, context),
      ...staticItems(data, context),
      ...launcherSources().flatMap((source) => source(context)),
    ],
    // context 由 query 与 route 决定。
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [data, query, route],
  );

  // /resume 无参数：直接进入会话搜索（全部会话的子页）。
  useEffect(() => {
    if (!open || initialPage !== 'sessions') return;
    const all = sessionItems(data, { query: ' ', route });
    setSub({
      page: allSessionsPage(all, all.length),
      items: all,
      back: { query: '', value: '' },
    });
    // 只在打开时进入一次。
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, initialPage]);

  const groups = useMemo(() => {
    if (sub) {
      const ranked = rankItems(sub.items ?? [], query);
      return [
        {
          group: null as LauncherGroup | null,
          items: ranked,
          more: null as null | { count: number; items: LauncherItem[] },
        },
      ];
    }
    const ranked = rankItems(rootItems, query);
    return groupRanked(ranked, Boolean(query.trim()));
  }, [rootItems, sub, query]);

  // 结果数播报：查询停止变化 300ms 后。
  const total = groups.reduce((sum, group) => sum + group.items.length, 0);
  useEffect(() => {
    if (!open) return;
    const timer = setTimeout(() => announce(`${total} 个结果`), 300);
    return () => clearTimeout(timer);
  }, [open, total, query]);

  const close = (target: 'composer' | 'dialog' | null) => {
    focusTarget.current = target;
    getUiState().closePalette();
  };

  const execute = (item: LauncherItem) => {
    const current = item.trailing?.badge === '当前';
    if (current) {
      close('composer');
      return;
    }
    const result = item.run(nav);
    if (result) {
      setSub({ page: result, items: null, back: { query, value } });
      setQuery('');
      setValue('');
      announce(result.title);
      const controller = new AbortController();
      void Promise.resolve(result.items(controller.signal)).then((items) =>
        setSub((previous) =>
          previous && previous.page === result
            ? { ...previous, items }
            : previous,
        ),
      );
      return;
    }
    close(item.focus ?? null);
  };

  const back = () => {
    if (!sub) return false;
    setQuery(sub.back.query);
    setValue(sub.back.value);
    setSub(null);
    return true;
  };

  return (
    <DialogPrimitive.Root
      open={open}
      onOpenChange={(next) => !next && close(null)}
    >
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="fixed inset-0 z-50 bg-overlay data-[state=closed]:animate-out data-[state=closed]:duration-100 data-[state=closed]:fade-out-0 data-[state=open]:animate-in data-[state=open]:duration-160 data-[state=open]:fade-in-0" />
        <DialogPrimitive.Content
          aria-label="命令面板"
          onOpenAutoFocus={(event) => {
            event.preventDefault();
            input.current?.focus();
          }}
          onCloseAutoFocus={(event) => {
            const target = focusTarget.current;
            if (target === 'composer') {
              event.preventDefault();
              requestAnimationFrame(() =>
                window.dispatchEvent(new CustomEvent('ello:focus-composer')),
              );
            } else if (target === 'dialog') event.preventDefault();
            else {
              const previous = getUiState().palette.returnFocus;
              if (previous?.isConnected) {
                event.preventDefault();
                previous.focus();
              }
            }
          }}
          onEscapeKeyDown={(event) => {
            if (back()) event.preventDefault();
          }}
          className="fixed top-[15vh] left-1/2 z-50 w-[min(calc(640rem/14),calc(100vw-2rem))] -translate-x-1/2 overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-lg outline-none data-[state=closed]:animate-out data-[state=closed]:duration-100 data-[state=closed]:fade-out-0 data-[state=open]:animate-in data-[state=open]:duration-160 data-[state=open]:fade-in-0 data-[state=open]:slide-in-from-bottom-1"
        >
          <DialogPrimitive.Title className="sr-only">
            命令面板
          </DialogPrimitive.Title>
          <DialogPrimitive.Description className="sr-only">
            搜索会话、页面与操作
          </DialogPrimitive.Description>
          <CommandPrimitive
            shouldFilter={false}
            vimBindings={false}
            loop
            value={value}
            onValueChange={setValue}
            label="搜索会话、页面与操作"
            className="flex flex-col"
          >
            <div className="flex h-12 items-center gap-2 border-b border-border px-4">
              {sub ? (
                <button
                  type="button"
                  aria-label="返回"
                  onClick={back}
                  className="-ml-1 flex size-6 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <ChevronLeft className="size-4" />
                </button>
              ) : (
                <Search
                  aria-hidden
                  className="size-4 shrink-0 text-muted-foreground"
                />
              )}
              {sub && (
                <span className="shrink-0 rounded-sm bg-secondary px-1.5 py-0.5 text-2xs text-secondary-foreground">
                  {sub.page.title}
                </span>
              )}
              <CommandPrimitive.Input
                ref={input}
                value={query}
                onValueChange={setQuery}
                aria-label="搜索会话、页面与操作"
                placeholder={
                  sub ? sub.page.placeholder : '搜索会话、页面与操作…'
                }
                onKeyDown={(event) => {
                  if (event.key === 'Backspace' && query === '' && back())
                    event.preventDefault();
                }}
                className="h-full min-w-0 flex-1 bg-transparent text-base outline-none placeholder:text-muted-foreground"
              />
            </div>
            <CommandPrimitive.List
              label="结果"
              className="max-h-[min(calc(400rem/14),60vh)] overflow-y-auto overscroll-contain px-1.5 py-1.5"
            >
              {sub && sub.items === null && (
                <CommandPrimitive.Loading>加载中…</CommandPrimitive.Loading>
              )}
              {total === 0 && (sub ? sub.items !== null : true) && (
                <div className="px-3 py-6 text-center text-sm text-muted-foreground">
                  {query && !sub ? '没有匹配的结果' : '没有可显示的条目'}
                  {query && (
                    <div className="mt-1 text-2xs">
                      没有匹配的会话（每个连接只搜索最近的 200 个）
                    </div>
                  )}
                </div>
              )}
              {groups.map((group, index) =>
                group.items.length === 0 ? null : (
                  <CommandPrimitive.Group
                    key={group.group ?? `page-${index}`}
                    heading={
                      group.group ? GROUP_TITLES[group.group] : undefined
                    }
                    className="[&_[cmdk-group-heading]]:px-2.5 [&_[cmdk-group-heading]]:pt-2 [&_[cmdk-group-heading]]:pb-1 [&_[cmdk-group-heading]]:text-2xs [&_[cmdk-group-heading]]:font-medium [&_[cmdk-group-heading]]:text-muted-foreground"
                  >
                    {group.items.map((ranked) => (
                      <PaletteItem
                        key={ranked.item.key}
                        ranked={ranked}
                        onSelect={() => execute(ranked.item)}
                      />
                    ))}
                    {group.more && (
                      <CommandPrimitive.Item
                        value="__more"
                        onSelect={() => {
                          const more = group.more!;
                          execute({
                            key: '__more',
                            group: 'sessions',
                            title: '',
                            order: 0,
                            icon: MessageSquare,
                            run: () => allSessionsPage(more.items, more.count),
                          });
                        }}
                        className="flex h-10 cursor-default items-center gap-2.5 rounded-md px-2.5 text-sm text-muted-foreground data-[selected=true]:bg-accent data-[selected=true]:text-accent-foreground"
                      >
                        <span className="size-4" />
                        查看全部匹配的会话（{group.more.count}）
                        <ChevronRight aria-hidden className="ml-auto size-4" />
                      </CommandPrimitive.Item>
                    )}
                  </CommandPrimitive.Group>
                ),
              )}
            </CommandPrimitive.List>
            <div className="flex h-8 items-center gap-3 border-t border-border px-4 text-2xs text-muted-foreground">
              {sub ? '↩ 选择 · esc 返回' : '↑↓ 选择 · ↩ 打开 · esc 关闭'}
            </div>
          </CommandPrimitive>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

/** 空查询按固定组序；有查询时“最近”并入“会话”，组按组内最好条目的档位排序，会话最多 8 条。 */
function groupRanked(
  ranked: readonly Ranked<LauncherItem>[],
  searching: boolean,
) {
  const byGroup = new Map<LauncherGroup, Ranked<LauncherItem>[]>();
  for (const entry of ranked) {
    const group =
      searching && entry.item.group === 'recent'
        ? 'sessions'
        : entry.item.group;
    byGroup.set(group, [...(byGroup.get(group) ?? []), entry]);
  }
  let groups = GROUP_ORDER.filter((group) => byGroup.has(group)).map(
    (group) => {
      const items = byGroup.get(group)!;
      if (group === 'sessions' && items.length > SESSION_LIMIT) {
        return {
          group,
          items: items.slice(0, SESSION_LIMIT),
          more: {
            count: items.length,
            items: items.map((entry) => entry.item),
          },
        };
      }
      return {
        group,
        items,
        more: null as null | { count: number; items: LauncherItem[] },
      };
    },
  );
  if (searching) {
    groups = [...groups].sort(
      (a, b) =>
        Math.min(...a.items.map((item) => item.tier)) -
        Math.min(...b.items.map((item) => item.tier)),
    );
  }
  return groups as {
    group: LauncherGroup | null;
    items: Ranked<LauncherItem>[];
    more: null | { count: number; items: LauncherItem[] };
  }[];
}

function PaletteItem({
  ranked,
  onSelect,
}: {
  ranked: Ranked<LauncherItem>;
  onSelect(): void;
}) {
  const { item, matches } = ranked;
  const Icon = 'statusDot' in item.icon ? null : item.icon;
  const matched = new Set(matches);
  const shortcut = item.trailing?.shortcutId;
  return (
    <CommandPrimitive.Item
      value={item.key}
      onSelect={onSelect}
      aria-keyshortcuts={shortcut ? ariaShortcut(shortcut) : undefined}
      className="flex h-10 cursor-default items-center gap-2.5 rounded-md px-2.5 text-sm data-[selected=true]:bg-accent data-[selected=true]:text-accent-foreground"
    >
      <span className="flex size-4 shrink-0 items-center justify-center text-muted-foreground">
        {Icon ? (
          <Icon aria-hidden className="size-4" />
        ) : 'statusDot' in item.icon && item.icon.statusDot !== 'idle' ? (
          <StatusDot status={item.icon.statusDot} />
        ) : (
          <MessageSquare aria-hidden className="size-4" />
        )}
      </span>
      <span className="min-w-0 truncate">
        {Array.from(item.title).map((char, index) =>
          matched.has(index) ? (
            <span key={index} className="font-semibold">
              {char}
            </span>
          ) : (
            char
          ),
        )}
      </span>
      <span className="ml-auto flex shrink-0 items-center gap-2 pl-3 text-2xs text-muted-foreground">
        {item.trailing?.badge && (
          <span className="rounded-sm bg-secondary px-1.5 py-0.5 text-secondary-foreground">
            {item.trailing.badge}
          </span>
        )}
        {item.trailing?.text && (
          <span className="max-w-64 truncate">{item.trailing.text}</span>
        )}
        {shortcut && <Kbd aria-hidden>{shortcutText(shortcut)}</Kbd>}
        {item.trailing?.checked && (
          <Check aria-label="当前" className={cn('size-3.5 text-foreground')} />
        )}
        {item.trailing?.hasPage && (
          <ChevronRight aria-hidden className="size-4" />
        )}
      </span>
    </CommandPrimitive.Item>
  );
}
