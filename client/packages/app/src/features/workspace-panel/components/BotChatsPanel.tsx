import { useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  Columns2,
  Ellipsis,
  Home,
  MessageSquare,
  Pencil,
  Plus,
  Search,
  Trash2,
} from 'lucide-react';
import { useMemo, useState, type KeyboardEvent } from 'react';
import { toast } from 'sonner';

import { formatCompactAge } from './items-helpers';

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { queryKeys, useSessions, useShell } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import type { RecordsPage, Session } from '@/lib/api';
import { describeError } from '@/lib/errors';
import { navigate as navigateSession } from '@/lib/navigation';
import {
  botSpaceKey,
  getWorkbenchActions,
  useSpaceLayout,
  type SpacePaneKey,
} from '@/store/workbench';
import { cn } from '@/utils/cn';

const INITIAL_VISIBLE_CHATS = 20;

export interface BotChatsPanelProps {
  botId: string;
  botName: string;
  homeSessionId?: string | null;
}

function stripMarkdownPreview(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/^[#>\-*+\s]+/gm, '')
    .replace(/[*_~[\]()]/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

function extractLastCachedMessagePreview(
  page: RecordsPage | undefined,
): string {
  const records = page?.records;
  if (!records?.length) return '';
  for (let i = records.length - 1; i >= 0; i -= 1) {
    const rec = records[i];
    if (!rec || rec.kind !== 'item') continue;
    const item = rec.data.item as unknown as Record<string, unknown>;
    if (item.type !== 'message') continue;
    const rawContent = item.content ?? item.parts;
    if (typeof rawContent === 'string' && rawContent.trim()) {
      return stripMarkdownPreview(rawContent);
    }
    if (Array.isArray(rawContent)) {
      const textPart = rawContent.find(
        (p): p is { text: string } =>
          Boolean(p) &&
          typeof p === 'object' &&
          'text' in p &&
          typeof (p as { text?: unknown }).text === 'string' &&
          Boolean((p as { text: string }).text.trim()),
      );
      if (textPart) {
        return stripMarkdownPreview(textPart.text);
      }
    }
  }
  return '';
}

function sessionActivityRank(
  session: Session,
  hasActiveChild: boolean,
): number {
  const status = session.active_run?.status;
  if (status === 'waiting_for_user') return 3;
  if (status === 'running' || status === 'queued' || hasActiveChild) return 2;
  if (session.unread_count > 0 && !session.muted) return 1;
  return 0;
}

/**
 * 右侧 Bot 栏「会话（Chats）」总览页（对齐 Orca `BotChatsPanel` + Wave 1 R2 设计规范 §2.2）：
 * - 顶部紧凑搜索框 + `+ 新建` 按钮（直接开启主工作区子会话草稿）；
 * - 第 1 行固定置顶当前 Bot 的 `主会话 / Home`；下方按活跃态（待确认 / 运行中 / 含活跃子派发）优先 + `updated_at` 倒序排列；
 * - 支持子派发会话（`parent_session_id`）独立折叠展开、单行纯文本摘要、原位时间/`⋯` 切换与 20 条渐进展开；
 * - 单击在主工作区打开或激活对应标签（若已在右分屏打开则直接聚焦右分屏，绝不重复开双份）；`⌘Click` 直接在右分屏打开。
 */
export function BotChatsPanel({
  botId,
  botName,
  homeSessionId,
}: BotChatsPanelProps) {
  const { pick } = useI18n();
  const shell = useShell();
  const queryClient = useQueryClient();
  const wbActions = getWorkbenchActions();

  const spaceLayout = useSpaceLayout(botSpaceKey(botId));

  const sessionsQuery = useSessions({
    bot_id: botId,
    include_home: true,
    limit: 100,
  });

  const [query, setQuery] = useState('');
  const [visibleCount, setVisibleCount] = useState(INITIAL_VISIBLE_CHATS);
  const [expandedParents, setExpandedParents] = useState<
    Record<string, boolean>
  >({});
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState('');
  const [menuOpenId, setMenuOpenId] = useState<string | null>(null);

  const botSessions = useMemo(
    () =>
      sessionsQuery.sessions.filter(
        (s) => s.bot_id === botId && !s.archived_at,
      ),
    [botId, sessionsQuery.sessions],
  );

  const homeSession = useMemo(() => {
    if (homeSessionId) {
      const exact = botSessions.find((s) => s.id === homeSessionId);
      if (exact) return exact;
    }
    return botSessions.find((s) => s.session_kind === 'home') ?? null;
  }, [botSessions, homeSessionId]);

  // Build parent -> child dispatches map
  const { rootSubSessions, childrenByParent } = useMemo(() => {
    const subs = botSessions.filter(
      (s) => s.id !== homeSession?.id && s.session_kind !== 'home',
    );
    const subIdSet = new Set(subs.map((s) => s.id));
    const childMap = new Map<string, Session[]>();
    const roots: Session[] = [];

    for (const session of subs) {
      const pid = session.parent_session_id;
      if (pid && subIdSet.has(pid)) {
        const list = childMap.get(pid) ?? [];
        list.push(session);
        childMap.set(pid, list);
      } else {
        roots.push(session);
      }
    }

    const sortByActivityAndTime = (a: Session, b: Session) => {
      const aChildren = childMap.get(a.id) ?? [];
      const bChildren = childMap.get(b.id) ?? [];
      const aHasActiveChild = aChildren.some(
        (c) =>
          c.active_run?.status === 'running' ||
          c.active_run?.status === 'waiting_for_user',
      );
      const bHasActiveChild = bChildren.some(
        (c) =>
          c.active_run?.status === 'running' ||
          c.active_run?.status === 'waiting_for_user',
      );
      const rankDiff =
        sessionActivityRank(b, bHasActiveChild) -
        sessionActivityRank(a, aHasActiveChild);
      if (rankDiff !== 0) return rankDiff;
      return (
        new Date(b.updated_at).getTime() - new Date(a.updated_at).getTime()
      );
    };

    roots.sort(sortByActivityAndTime);
    for (const children of childMap.values()) {
      children.sort(sortByActivityAndTime);
    }

    return { rootSubSessions: roots, childrenByParent: childMap };
  }, [botSessions, homeSession?.id]);

  const activeTabInfo = useMemo(() => {
    const primaryActive = spaceLayout?.primary.tabs.find(
      (t) => t.id === spaceLayout.primary.activeTabId,
    );
    const secondaryActive = spaceLayout?.secondary?.tabs.find(
      (t) => t.id === spaceLayout.secondary?.activeTabId,
    );
    const focusedTab =
      spaceLayout?.focusedPane === 'secondary' && secondaryActive
        ? secondaryActive
        : primaryActive;

    const secondarySessionIds = new Set(
      (spaceLayout?.secondary?.tabs ?? [])
        .filter((t) => t.kind === 'session' && t.sessionId)
        .map((t) => t.sessionId as string),
    );

    return {
      activeKind: focusedTab?.kind ?? null,
      activeSessionId:
        focusedTab?.kind === 'session'
          ? (focusedTab.sessionId ?? null)
          : focusedTab?.kind === 'home'
            ? (homeSession?.id ?? homeSessionId ?? '__home__')
            : null,
      secondarySessionIds,
    };
  }, [homeSession?.id, homeSessionId, spaceLayout]);

  const needle = query.trim().toLowerCase();

  const matchesSession = (session: Session, isHome: boolean): boolean => {
    if (!needle) return true;
    const title = isHome
      ? pick({ zh: '主会话 Home', en: 'Home' })
      : session.title;
    const cachedPreview = extractLastCachedMessagePreview(
      queryClient.getQueryData<RecordsPage>(queryKeys.transcript(session.id)),
    );
    const haystack =
      `${title} ${session.last_suggestion ?? ''} ${cachedPreview} ${session.branch ?? ''}`.toLowerCase();
    return haystack.includes(needle);
  };

  const showHomeRow = homeSession
    ? matchesSession(homeSession, true)
    : !needle ||
      pick({ zh: '主会话 home', en: 'home' }).toLowerCase().includes(needle);

  const filteredRootSubs = useMemo(() => {
    if (!needle) return rootSubSessions;
    return rootSubSessions.filter((session) => {
      if (matchesSession(session, false)) return true;
      const children = childrenByParent.get(session.id) ?? [];
      return children.some((child) => matchesSession(child, false));
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [childrenByParent, needle, rootSubSessions]);

  const visibleSubs = filteredRootSubs.slice(0, visibleCount);
  const hiddenCount = Math.max(0, filteredRootSubs.length - visibleSubs.length);

  const openChatInWorkspace = (
    session: Session | null,
    isHome: boolean,
    openInRightSplit: boolean,
  ) => {
    if (isHome) {
      if (openInRightSplit && session) {
        wbActions.openSessionTab({
          botId,
          sessionId: session.id,
          title: pick({ zh: '主会话', en: 'Home' }),
          pane: 'secondary',
        });
        return;
      }
      wbActions.openHomeTab(botId, 'Home');
      if (session) {
        navigateSession(session.id);
      }
      return;
    }

    if (!session) return;
    const title =
      session.title.trim() || pick({ zh: '新对话', en: 'New chat' });

    // 若未要求强开右分屏且该会话已在右分屏打开，直接聚焦右分屏绝不重复开双份
    if (
      !openInRightSplit &&
      activeTabInfo.secondarySessionIds.has(session.id)
    ) {
      const existingSecTab = spaceLayout?.secondary?.tabs.find(
        (t) => t.kind === 'session' && t.sessionId === session.id,
      );
      if (existingSecTab) {
        wbActions.selectSpaceTab(
          botSpaceKey(botId),
          'secondary',
          existingSecTab.id,
        );
        return;
      }
    }

    const targetPane: SpacePaneKey = openInRightSplit ? 'secondary' : 'primary';
    wbActions.openSessionTab({
      botId,
      sessionId: session.id,
      title,
      pane: targetPane,
    });
    if (targetPane === 'primary') {
      navigateSession(session.id);
    }
  };

  const handleRenameSubmit = async (session: Session) => {
    const nextTitle = renameDraft.trim();
    setRenamingId(null);
    if (!shell || !nextTitle || nextTitle === session.title) return;
    try {
      await shell.api.patchSession(session.id, {
        title: nextTitle,
        expected_revision: session.revision,
      });
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: queryKeys.sessionsRoot() }),
        queryClient.invalidateQueries({
          queryKey: queryKeys.session(session.id),
        }),
      ]);
      wbActions.updateSpaceTab(botSpaceKey(botId), `session:${session.id}`, {
        title: nextTitle,
      });
    } catch (err) {
      toast.error(describeError(err).text);
    }
  };

  const handleDeleteSession = async (session: Session) => {
    if (!shell) return;
    try {
      await shell.api.deleteSession(session.id);
      wbActions.closeSpaceTab(
        botSpaceKey(botId),
        'primary',
        `session:${session.id}`,
      );
      wbActions.closeSpaceTab(
        botSpaceKey(botId),
        'secondary',
        `session:${session.id}`,
      );
      await queryClient.invalidateQueries({
        queryKey: queryKeys.sessionsRoot(),
      });
      toast.success(pick({ zh: '已删除会话', en: 'Chat deleted' }));
    } catch (err) {
      toast.error(describeError(err).text);
    }
  };

  const renderSessionRow = (
    session: Session | null,
    options: { isHome: boolean; depth?: number; children?: Session[] },
  ) => {
    const { isHome, depth = 0, children = [] } = options;
    const rowId = isHome ? 'home' : (session?.id ?? 'unknown');
    const isActive = isHome
      ? activeTabInfo.activeKind === 'home' ||
        (session !== null && activeTabInfo.activeSessionId === session.id)
      : session !== null && activeTabInfo.activeSessionId === session.id;

    const runStatus = session?.active_run?.status;
    const isNeedsYou = runStatus === 'waiting_for_user';
    const isRunning = runStatus === 'running' || runStatus === 'queued';
    const hasUnread = (session?.unread_count ?? 0) > 0;
    const isMuted = Boolean(session?.muted);

    const title = isHome
      ? pick({ zh: '主会话', en: 'Home' })
      : session?.title.trim() || pick({ zh: '新对话', en: 'New chat' });

    const cachedPreview = session
      ? extractLastCachedMessagePreview(
          queryClient.getQueryData<RecordsPage>(
            queryKeys.transcript(session.id),
          ),
        )
      : '';
    const summaryText =
      cachedPreview ||
      (session?.last_suggestion
        ? stripMarkdownPreview(session.last_suggestion)
        : '') ||
      (isHome
        ? pick({
            zh: `向 ${botName} 发送第一条消息`,
            en: `Say hi to ${botName}`,
          })
        : session?.branch
          ? session.branch
          : pick({ zh: '暂无消息', en: 'No messages yet' }));

    const ageLabel = session ? formatCompactAge(session.updated_at) : '';
    const isMenuOpen = menuOpenId === rowId;
    const isRenaming = session !== null && renamingId === session.id;
    const hasChildren = children.length > 0;
    const isExpanded = Boolean(expandedParents[rowId] || needle);

    return (
      <div key={rowId} className="flex flex-col">
        <div
          data-testid={`bot-chat-row-${rowId}`}
          data-active={isActive ? 'true' : 'false'}
          style={
            depth > 0
              ? { paddingLeft: `${String(10 + depth * 14)}px` }
              : undefined
          }
          onClick={(event) => {
            if (isRenaming) return;
            openChatInWorkspace(
              session,
              isHome,
              event.metaKey || event.ctrlKey,
            );
          }}
          role="button"
          tabIndex={0}
          onKeyDown={(event: KeyboardEvent<HTMLDivElement>) => {
            if (isRenaming) return;
            if (event.key === 'Enter' || event.key === ' ') {
              event.preventDefault();
              openChatInWorkspace(
                session,
                isHome,
                event.metaKey || event.ctrlKey,
              );
            }
          }}
          className={cn(
            'group/chat-row relative flex w-full min-w-0 cursor-pointer items-start gap-2 rounded-[7px] px-2.5 py-2 text-left transition-none select-none focus-visible:outline-2 focus-visible:outline-ring',
            isActive
              ? 'bg-accent text-foreground'
              : 'bg-transparent hover:bg-accent/55',
          )}
        >
          {/* Optional sub-dispatch fold chevron */}
          {hasChildren ? (
            <button
              type="button"
              data-testid={`bot-chat-expand-${rowId}`}
              aria-expanded={isExpanded}
              aria-label={pick({
                zh: '展开子派发',
                en: 'Toggle sub-dispatches',
              })}
              onClick={(event) => {
                event.stopPropagation();
                setExpandedParents((prev) => ({
                  ...prev,
                  [rowId]: !prev[rowId],
                }));
              }}
              className="mt-0.5 inline-flex size-4 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground hover:bg-background/70 hover:text-foreground"
            >
              {isExpanded ? (
                <ChevronDown aria-hidden className="size-3" />
              ) : (
                <ChevronRight aria-hidden className="size-3" />
              )}
            </button>
          ) : null}

          {/* Leading icon + status dot */}
          <span className="relative mt-0.5 flex size-4 shrink-0 items-center justify-center text-muted-foreground">
            {isHome ? (
              <Home aria-hidden className="size-3.5" />
            ) : (
              <MessageSquare aria-hidden className="size-3.5" />
            )}
            {isNeedsYou ? (
              <span
                aria-hidden
                className="absolute -right-0.5 -bottom-0.5 size-2 rounded-full bg-warning-dot ring-2 ring-card"
              />
            ) : isRunning ? (
              <span
                aria-hidden
                className="absolute -right-0.5 -bottom-0.5 size-2 animate-breathe rounded-full bg-running ring-2 ring-card"
              />
            ) : hasUnread ? (
              <span
                aria-hidden
                className={cn(
                  'absolute -right-0.5 -bottom-0.5 size-2 rounded-full ring-2 ring-card',
                  isMuted ? 'bg-muted-foreground/55' : 'bg-foreground',
                )}
              />
            ) : null}
          </span>

          {/* Two-line content */}
          <div className="min-w-0 flex-1">
            <div className="flex h-[18px] min-w-0 items-center gap-1.5">
              {isRenaming ? (
                <input
                  type="text"
                  autoFocus
                  value={renameDraft}
                  onClick={(event) => {
                    event.stopPropagation();
                  }}
                  onChange={(event) => {
                    setRenameDraft(event.target.value);
                  }}
                  onBlur={() => {
                    void handleRenameSubmit(session);
                  }}
                  onKeyDown={(event) => {
                    event.stopPropagation();
                    if (event.key === 'Enter') {
                      void handleRenameSubmit(session);
                    } else if (event.key === 'Escape') {
                      setRenamingId(null);
                    }
                  }}
                  className="h-5 min-w-0 flex-1 rounded-[4px] border border-ring bg-background px-1.5 text-xs text-foreground outline-none"
                />
              ) : (
                <span
                  className={cn(
                    'min-w-0 flex-1 truncate text-sm text-foreground',
                    isActive || hasUnread ? 'font-semibold' : 'font-medium',
                  )}
                >
                  {title}
                </span>
              )}

              {/* Compact age <-> hover `⋯` menu in-place swap (zero jitter) */}
              <div
                className="relative flex h-5 min-w-[36px] shrink-0 items-center justify-end"
                onClick={(event) => {
                  event.stopPropagation();
                }}
              >
                {ageLabel ? (
                  <span
                    className={cn(
                      'font-mono text-2xs text-muted-foreground tabular-nums',
                      isMenuOpen
                        ? 'invisible'
                        : 'group-hover/chat-row:invisible',
                    )}
                  >
                    {ageLabel}
                  </span>
                ) : null}

                {session ? (
                  <DropdownMenu
                    open={isMenuOpen}
                    onOpenChange={(open) => {
                      setMenuOpenId(open ? rowId : null);
                    }}
                  >
                    <DropdownMenuTrigger asChild>
                      <button
                        type="button"
                        data-testid={`bot-chat-menu-${rowId}`}
                        aria-label={pick({
                          zh: '会话操作',
                          en: 'Chat actions',
                        })}
                        className={cn(
                          'absolute right-0 inline-flex size-5 items-center justify-center rounded-[4px] text-muted-foreground hover:bg-background/80 hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring',
                          isMenuOpen
                            ? 'opacity-100'
                            : 'opacity-0 group-hover/chat-row:opacity-100',
                        )}
                      >
                        <Ellipsis aria-hidden className="size-3.5" />
                      </button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end" className="w-44">
                      <DropdownMenuItem
                        onSelect={() => {
                          openChatInWorkspace(session, isHome, true);
                        }}
                      >
                        <Columns2 aria-hidden className="size-3.5" />
                        <span>
                          {pick({
                            zh: '在右分屏打开',
                            en: 'Open in right split',
                          })}
                        </span>
                      </DropdownMenuItem>
                      {!isHome ? (
                        <DropdownMenuItem
                          onSelect={() => {
                            setRenameDraft(session.title);
                            setRenamingId(session.id);
                          }}
                        >
                          <Pencil aria-hidden className="size-3.5" />
                          <span>{pick({ zh: '重命名', en: 'Rename' })}</span>
                        </DropdownMenuItem>
                      ) : null}
                      {!isHome ? (
                        <>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            onSelect={() => {
                              void handleDeleteSession(session);
                            }}
                            className="text-destructive focus:text-destructive"
                          >
                            <Trash2 aria-hidden className="size-3.5" />
                            <span>
                              {pick({ zh: '删除会话', en: 'Delete chat' })}
                            </span>
                          </DropdownMenuItem>
                        </>
                      ) : null}
                    </DropdownMenuContent>
                  </DropdownMenu>
                ) : null}
              </div>
            </div>

            <div className="mt-0.5 flex h-[16px] min-w-0 items-center gap-2">
              <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                {summaryText}
              </span>
              {isNeedsYou ? (
                <span className="shrink-0 text-2xs font-medium text-warning">
                  {pick({ zh: '待确认', en: 'Needs you' })}
                </span>
              ) : isRunning ? (
                <span className="shrink-0 text-2xs text-running">
                  {pick({ zh: '运行中', en: 'Running' })}
                </span>
              ) : null}
            </div>
          </div>
        </div>

        {/* Child dispatches */}
        {hasChildren && isExpanded ? (
          <div className="flex flex-col">
            {children.map((child) =>
              renderSessionRow(child, {
                isHome: false,
                depth: depth + 1,
              }),
            )}
          </div>
        ) : null}
      </div>
    );
  };

  return (
    <div
      data-testid="bot-chats-panel"
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {/* Top search & new bar */}
      <div className="flex shrink-0 items-center gap-1.5 px-2.5 pt-2.5 pb-2">
        <div className="relative min-w-0 flex-1">
          <Search
            aria-hidden
            className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-muted-foreground"
          />
          <input
            type="text"
            data-testid="bot-chats-search"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
            }}
            placeholder={pick({ zh: '搜索会话…', en: 'Search chats…' })}
            className="h-7 w-full rounded-[6px] border border-border bg-background pr-2 pl-7 text-xs text-foreground placeholder:text-muted-foreground focus:border-ring focus:outline-none"
          />
        </div>
        <button
          type="button"
          data-testid="bot-chats-new"
          onClick={() => {
            wbActions.openDraftTab(
              botId,
              pick({ zh: '新子会话', en: 'New chat' }),
            );
          }}
          className="inline-flex h-7 shrink-0 cursor-pointer items-center gap-1 rounded-[6px] border border-border bg-card px-2 text-xs font-medium text-foreground hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.97]"
        >
          <Plus aria-hidden className="size-3.5" />
          <span>{pick({ zh: '新建', en: 'New' })}</span>
        </button>
      </div>

      {/* Chat list */}
      <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto px-1.5 pb-3">
        {showHomeRow ? renderSessionRow(homeSession, { isHome: true }) : null}

        {visibleSubs.map((session) =>
          renderSessionRow(session, {
            isHome: false,
            children: childrenByParent.get(session.id) ?? [],
          }),
        )}

        {hiddenCount > 0 ? (
          <button
            type="button"
            data-testid="bot-chats-show-more"
            onClick={() => {
              setVisibleCount((prev) => prev + INITIAL_VISIBLE_CHATS);
            }}
            className="mt-1 h-7 w-full cursor-pointer rounded-[6px] px-2 text-center text-xs font-medium text-muted-foreground hover:bg-accent/55 hover:text-foreground"
          >
            {pick({
              zh: `展开其余 ${String(hiddenCount)} 条历史会话`,
              en: `Show ${String(hiddenCount)} older chats`,
            })}
          </button>
        ) : null}

        {/* Empty state: no side chats yet (when not searching) */}
        {!needle && rootSubSessions.length === 0 ? (
          <div className="px-3 py-6 text-center text-xs leading-[18px] text-muted-foreground">
            {pick({
              zh: '暂无子会话。点击右上角「新建」可开启独立并行对话。',
              en: 'No side chats yet. Click "New" above to start a parallel conversation.',
            })}
          </div>
        ) : null}

        {/* Search no results */}
        {needle && !showHomeRow && filteredRootSubs.length === 0 ? (
          <div className="px-3 py-8 text-center text-xs text-muted-foreground">
            {pick({ zh: '未找到匹配的会话', en: 'No matching chats' })}
          </div>
        ) : null}
      </div>
    </div>
  );
}
