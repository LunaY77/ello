import { useQueryClient } from '@tanstack/react-query';
import {
  ChevronDown,
  ChevronRight,
  Columns2,
  CornerDownRight,
  Ellipsis,
  Home,
  MessageSquare,
  Pencil,
  Plus,
  Search,
  Trash2,
} from 'lucide-react';
import { useMemo, useState } from 'react';
import { toast } from 'sonner';

import {
  buildBotChatTree,
  computeChatRowGeometry,
  filterChatTree,
  formatAncestorChainTitle,
  type ChatTreeNode,
} from './bot-chats-tree';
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
  /** 可选默认展开的父会话 ID 列表（供 Storybook 与测试直接展示多层嵌套态）。 */
  defaultExpandedIds?: readonly string[];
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

/**
 * 右侧 Bot 栏「会话（Chats）」总览页：
 * - 顶部紧凑搜索框 + `+ 新建` 按钮（直接开启主工作区子会话草稿）；
 * - 第 1 行固定置顶当前 Bot 的 `主会话 / Home`；下方按活跃态（待确认 / 运行中 / 含活跃深层子派发）优先 + `updated_at` 倒序排列；
 * - 严格按 R5 多层树几何规范对齐：全行统一预留 `16px` 折叠箭头槽、`BASE_PAD_LEFT = 6px`、`INDENT_STEP = 14px`、`MAX_VISUAL_DEPTH = 3`，
 *   图标严格落于 `26 / 40 / 54 / 68px`，`1px` 竖向引导线对准上级箭头中轴（`14 / 28 / 42px`）；
 * - 递归渲染任意深度后代（防环 + 20 层熔断）；`depth >= 4` 视觉缩进封顶在 `48px`，于 `56px` 绘制虚线引导轨并在第 2 行前置 `↳ <父会话名>` 溯源；
 * - 单击在主工作区打开或激活对应标签（若已在右分屏打开则直接聚焦右分屏，绝不重复开双份）；`⌘Click` 直接在右分屏打开。
 */
export function BotChatsPanel({
  botId,
  botName,
  homeSessionId,
  defaultExpandedIds,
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
  >(() => {
    const initial: Record<string, boolean> = {};
    for (const id of defaultExpandedIds ?? []) {
      initial[id] = true;
    }
    return initial;
  });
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

  const fallbackChatTitle = pick({ zh: '新对话', en: 'New chat' });

  const chatTree = useMemo(
    () => buildBotChatTree(botSessions, homeSession?.id, fallbackChatTitle),
    [botSessions, fallbackChatTitle, homeSession?.id],
  );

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

  const filteredTree = useMemo(() => {
    if (!needle) return chatTree;
    return filterChatTree(chatTree, (session) =>
      matchesSession(session, false),
    );
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [chatTree, needle]);

  const visibleRootNodes = filteredTree.slice(0, visibleCount);
  const hiddenCount = Math.max(
    0,
    filteredTree.length - visibleRootNodes.length,
  );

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
    const title = session.title.trim() || fallbackChatTitle;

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
    options: {
      isHome: boolean;
      depth?: number;
      children?: readonly ChatTreeNode[];
      parentTitle?: string | null;
      ancestorTitles?: readonly string[];
    },
  ) => {
    const {
      isHome,
      depth = 0,
      children = [],
      parentTitle = null,
      ancestorTitles = [],
    } = options;
    const rowId = isHome ? 'home' : (session?.id ?? 'unknown');
    const isActive = isHome
      ? activeTabInfo.activeKind === 'home' ||
        (session !== null && activeTabInfo.activeSessionId === session.id)
      : session !== null && activeTabInfo.activeSessionId === session.id;

    const runStatus = session?.active_run?.status;
    const isNeedsYou = runStatus === 'waiting_for_user';
    const isRunning =
      runStatus === 'running' ||
      runStatus === 'queued' ||
      runStatus === 'waiting_for_peer';
    const hasUnread = (session?.unread_count ?? 0) > 0;
    const isMuted = Boolean(session?.muted);

    const title = isHome
      ? pick({ zh: '主会话', en: 'Home' })
      : session?.title.trim() || fallbackChatTitle;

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
    const geometry = computeChatRowGeometry(depth, hasChildren);
    const ancestorChainTitle = formatAncestorChainTitle(ancestorTitles);

    const iconSlot = (
      <span
        data-slot="chat-icon-slot"
        className={cn(
          'relative mr-1.5 inline-flex h-[18px] w-[14px] shrink-0 items-center justify-center',
          isActive ? 'text-foreground' : 'text-muted-foreground',
        )}
      >
        {isHome ? (
          <Home aria-hidden="true" className="size-[13.5px]" />
        ) : (
          <MessageSquare aria-hidden="true" className="size-[13.5px]" />
        )}
        {isNeedsYou ? (
          <span
            aria-hidden="true"
            className={cn(
              'absolute -right-0.5 bottom-[1px] size-[7px] rounded-full bg-warning-dot ring-2',
              isActive ? 'ring-accent' : 'ring-card',
            )}
          />
        ) : isRunning ? (
          <span
            aria-hidden="true"
            className={cn(
              'absolute -right-0.5 bottom-[1px] size-[7px] animate-breathe rounded-full bg-running ring-2',
              isActive ? 'ring-accent' : 'ring-card',
            )}
          />
        ) : hasUnread ? (
          <span
            aria-hidden="true"
            className={cn(
              'absolute -right-0.5 bottom-[1px] size-[7px] rounded-full ring-2',
              isActive ? 'ring-accent' : 'ring-card',
              isMuted ? 'bg-muted-foreground/55' : 'bg-foreground',
            )}
          />
        ) : null}
      </span>
    );

    const line2Content = (
      <span className="mt-0.5 flex h-[16px] min-w-0 items-center gap-1.5">
        {geometry.isCappedDeep && parentTitle ? (
          <>
            <span
              data-slot="chat-parent-origin"
              className="inline-flex max-w-[62%] shrink-0 items-center gap-[3px] text-[11.5px] text-muted-foreground"
            >
              <CornerDownRight
                aria-hidden="true"
                className="size-[10.5px] shrink-0 opacity-80"
              />
              <span className="truncate">{parentTitle}</span>
            </span>
            <span
              aria-hidden="true"
              className="shrink-0 text-[11.5px] text-muted-foreground/45"
            >
              ·
            </span>
            <span className="min-w-0 flex-1 truncate text-[11.5px] text-muted-foreground">
              {summaryText}
            </span>
          </>
        ) : (
          <span className="min-w-0 flex-1 truncate text-[11.5px] text-muted-foreground">
            {summaryText}
          </span>
        )}
      </span>
    );

    return (
      <div key={rowId} className="flex flex-col">
        <div
          data-testid={`bot-chat-row-${rowId}`}
          data-active={isActive ? 'true' : 'false'}
          data-depth={String(geometry.depth)}
          data-visual-depth={String(geometry.visualDepth)}
          data-capped={geometry.isCappedDeep ? 'true' : 'false'}
          title={ancestorChainTitle}
          style={{ paddingLeft: `${String(geometry.paddingLeft)}px` }}
          className={cn(
            'group/chat-row relative flex w-full min-w-0 items-start rounded-[7px] py-[7px] pr-2 text-left transition-none select-none',
            isActive
              ? 'bg-accent text-foreground'
              : 'bg-transparent hover:bg-accent/55',
          )}
        >
          {/* 1px 竖向引导线（精准对准上级箭头中轴：14 / 28 / 42px） */}
          {geometry.solidGuideXs.map((guideX) => (
            <span
              key={`guide-${String(guideX)}`}
              aria-hidden="true"
              data-slot="tree-guide"
              data-guide-x={String(guideX)}
              style={{ left: `${String(guideX)}px` }}
              className="pointer-events-none absolute inset-y-0 w-px bg-foreground/[0.11]"
            />
          ))}

          {/* depth >= 4 封顶虚线引导轨（于 56px 承接 depth = 3 折叠箭头中轴） */}
          {geometry.cappedDashedGuideX !== null ? (
            <span
              aria-hidden="true"
              data-slot="tree-guide-capped"
              data-guide-x={String(geometry.cappedDashedGuideX)}
              style={{ left: `${String(geometry.cappedDashedGuideX)}px` }}
              className="pointer-events-none absolute inset-y-0 border-l border-dashed border-foreground/[0.24]"
            />
          ) : null}

          {/* 16px 统一折叠箭头槽（全行强制预留，彻底根治缩进倒挂） */}
          {hasChildren ? (
            <button
              type="button"
              data-testid={`bot-chat-expand-${rowId}`}
              aria-expanded={isExpanded}
              aria-label={pick({
                zh: '展开子派发',
                en: 'Toggle sub-dispatches',
              })}
              onClick={() => {
                setExpandedParents((prev) => ({
                  ...prev,
                  [rowId]: !prev[rowId],
                }));
              }}
              className="mr-1 inline-flex h-[18px] w-4 shrink-0 cursor-pointer items-center justify-center rounded-[4px] text-muted-foreground hover:bg-background/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              {isExpanded ? (
                <ChevronDown aria-hidden="true" className="size-3" />
              ) : (
                <ChevronRight aria-hidden="true" className="size-3" />
              )}
            </button>
          ) : (
            <span
              aria-hidden="true"
              data-slot="chat-chevron-placeholder"
              className="mr-1 inline-flex h-[18px] w-4 shrink-0"
            />
          )}

          {/* 主交互区（与折叠按钮 / 操作菜单兄弟并列，零嵌套交互元素） */}
          {isRenaming ? (
            <div className="flex min-w-0 flex-1 items-start">
              {iconSlot}
              <div className="min-w-0 flex-1">
                <div className="flex h-[18px] min-w-0 items-center">
                  <input
                    type="text"
                    autoFocus
                    aria-label={pick({ zh: '重命名会话', en: 'Rename chat' })}
                    value={renameDraft}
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
                </div>
                {line2Content}
              </div>
            </div>
          ) : (
            <button
              type="button"
              data-testid={`bot-chat-open-${rowId}`}
              onClick={(event) => {
                openChatInWorkspace(
                  session,
                  isHome,
                  event.metaKey || event.ctrlKey,
                );
              }}
              className="flex min-w-0 flex-1 cursor-pointer items-start rounded-[4px] text-left outline-none focus-visible:outline-2 focus-visible:outline-ring"
            >
              {iconSlot}
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="flex h-[18px] min-w-0 items-center">
                  <span
                    className={cn(
                      'min-w-0 flex-1 truncate text-[13px] text-foreground',
                      isActive || hasUnread ? 'font-semibold' : 'font-medium',
                    )}
                  >
                    {title}
                  </span>
                </span>
                {line2Content}
              </span>
            </button>
          )}

          {/* 右侧列：上行短时间 / `⋯` 原位互换，下行状态微标 */}
          <div className="ml-1.5 flex shrink-0 flex-col items-end">
            <div className="relative flex h-[18px] min-w-[34px] items-center justify-end">
              {ageLabel ? (
                <span
                  className={cn(
                    'font-mono text-2xs text-muted-foreground tabular-nums',
                    isMenuOpen ? 'invisible' : 'group-hover/chat-row:invisible',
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
                        'absolute right-0 inline-flex size-5 cursor-pointer items-center justify-center rounded-[4px] text-muted-foreground hover:bg-background/80 hover:text-foreground focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring',
                        isMenuOpen
                          ? 'opacity-100'
                          : 'opacity-0 group-hover/chat-row:opacity-100',
                      )}
                    >
                      <Ellipsis aria-hidden="true" className="size-3.5" />
                    </button>
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-44">
                    <DropdownMenuItem
                      onSelect={() => {
                        openChatInWorkspace(session, isHome, true);
                      }}
                    >
                      <Columns2 aria-hidden="true" className="size-3.5" />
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
                        <Pencil aria-hidden="true" className="size-3.5" />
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
                          <Trash2 aria-hidden="true" className="size-3.5" />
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

            {isNeedsYou || isRunning ? (
              <div className="mt-0.5 flex h-[16px] items-center justify-end">
                {isNeedsYou ? (
                  <span className="shrink-0 text-2xs font-medium text-warning">
                    {pick({ zh: '待确认', en: 'Needs you' })}
                  </span>
                ) : (
                  <span className="shrink-0 text-2xs text-running">
                    {pick({ zh: '运行中', en: 'Running' })}
                  </span>
                )}
              </div>
            ) : null}
          </div>
        </div>

        {/* 递归渲染任意深度子派发 */}
        {hasChildren && isExpanded ? (
          <div className="flex flex-col">
            {children.map((childNode) => renderTreeNode(childNode))}
          </div>
        ) : null}
      </div>
    );
  };

  const renderTreeNode = (node: ChatTreeNode) =>
    renderSessionRow(node.session, {
      isHome: false,
      depth: node.depth,
      children: node.children,
      parentTitle: node.parentTitle,
      ancestorTitles: node.ancestorTitles,
    });

  return (
    <div
      data-testid="bot-chats-panel"
      className="flex h-full min-h-0 flex-col bg-card"
    >
      {/* Top search & new bar */}
      <div className="flex shrink-0 items-center gap-1.5 px-2.5 pt-2.5 pb-2">
        <div className="relative min-w-0 flex-1">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-muted-foreground"
          />
          <input
            type="text"
            data-testid="bot-chats-search"
            aria-label={pick({ zh: '搜索会话', en: 'Search chats' })}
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
          <Plus aria-hidden="true" className="size-3.5" />
          <span>{pick({ zh: '新建', en: 'New' })}</span>
        </button>
      </div>

      {/* Chat list (gap-0 确保 1px 竖向引导线上下连续无断缝；overflow-x-hidden 确保 320px 零横向溢出) */}
      <div className="flex min-h-0 flex-1 flex-col gap-0 overflow-x-hidden overflow-y-auto px-1.5 pb-3">
        {showHomeRow ? renderSessionRow(homeSession, { isHome: true }) : null}

        {visibleRootNodes.map((node) => renderTreeNode(node))}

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
        {!needle && chatTree.length === 0 ? (
          <div className="px-3 py-6 text-center text-xs leading-[18px] text-muted-foreground">
            {pick({
              zh: '暂无子会话。点击右上角「新建」可开启独立并行对话。',
              en: 'No side chats yet. Click "New" above to start a parallel conversation.',
            })}
          </div>
        ) : null}

        {/* Search no results */}
        {needle && !showHomeRow && filteredTree.length === 0 ? (
          <div className="px-3 py-8 text-center text-xs text-muted-foreground">
            {pick({ zh: '未找到匹配的会话', en: 'No matching chats' })}
          </div>
        ) : null}
      </div>
    </div>
  );
}
