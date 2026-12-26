import {
  ChevronDown,
  ChevronRight,
  FolderMinus,
  LayoutGrid,
  MoreHorizontal,
  Pencil,
  Plus,
  RefreshCw,
  WifiOff,
} from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';

import {
  countAttentionItemsByBot,
  DEFAULT_VIRTUAL_ROOT_MARGIN,
  shouldEagerlyMountLane,
  sortFolderGroups,
  summarizeCollapsedFolder,
  type AllBotsCanvasProps,
  type AllBotsFolderOption,
  type AllBotsLaneModel,
  type AllBotsVirtualizationConfig,
} from './all-bots-types';
import { AttentionShortcutStrip } from './AttentionShortcutStrip';
import { BotSwimlaneCard } from './BotSwimlaneCard';

import { BotAvatar } from '@/components/bot-avatar';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Skeleton } from '@/components/ui/skeleton';
import { formatPureBotName } from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

/**
 * 文件夹标题行右侧受控操作菜单（重命名 / 解散文件夹），对称接入 `useNativeBrowserOcclusion` 避让原生浏览器。
 */
function FolderActionsMenu({
  folderId,
  folderTitle,
  onRenameFolder,
  onDeleteFolder,
}: {
  readonly folderId: string;
  readonly folderTitle: string;
  readonly onRenameFolder?: (folderId: string) => void;
  readonly onDeleteFolder?: (folderId: string) => void;
}) {
  const { pick } = useI18n();
  const [open, setOpen] = useState(false);

  useNativeBrowserOcclusion(open);

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          data-testid={`all-bots-folder-menu-${folderId}`}
          aria-label={pick({
            zh: `管理文件夹 ${folderTitle}`,
            en: `Manage folder ${folderTitle}`,
          })}
          className="ello-press inline-flex size-6 shrink-0 cursor-pointer items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
        >
          <MoreHorizontal aria-hidden="true" className="size-3.5" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent
        align="end"
        data-testid={`all-bots-folder-menu-content-${folderId}`}
        className="min-w-40"
      >
        {onRenameFolder ? (
          <DropdownMenuItem
            data-testid={`all-bots-folder-rename-${folderId}`}
            onSelect={() => {
              onRenameFolder(folderId);
            }}
            className="text-xs"
          >
            <Pencil aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '重命名文件夹', en: 'Rename folder' })}</span>
          </DropdownMenuItem>
        ) : null}
        {onDeleteFolder ? (
          <DropdownMenuItem
            variant="destructive"
            data-testid={`all-bots-folder-delete-${folderId}`}
            onSelect={() => {
              onDeleteFolder(folderId);
            }}
            className="text-xs"
          >
            <FolderMinus aria-hidden="true" className="size-3.5" />
            <span>{pick({ zh: '解散文件夹', en: 'Ungroup folder' })}</span>
          </DropdownMenuItem>
        ) : null}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * 视口懒渲染泳道槽位（基于 `IntersectionObserver` 预热懒挂载）：
 * - 首屏前 `initialEagerCount` 条泳道直接挂载，零首屏闪烁；
 * - 超出首屏的泳道在具备 `IntersectionObserver` 的浏览器环境先渲染 `min-h-[200px]` 等高轻骨架（零缩略图挂载），
 *   进入 `rootMargin` 预热区后原地挂载真实 `BotSwimlaneCard`；
 * - 一旦某条泳道完成挂载（无论源自首屏 `eager`、键盘焦点命中、上方折叠后前移或视口命中），挂载态永久锁存，
 *   避免上方折叠分组展开或头部新增 Bot 令 `laneIndex` 后移时闪回骨架、丢失焦点与横向滚动位置；
 * - 在无 `IntersectionObserver`（如未注入桩的 jsdom）环境自动优雅降级为直渲染。
 */
function LazySwimlaneSlot({
  bot,
  laneIndex,
  attentionCount,
  focused,
  folderOptions,
  onMoveBotToFolder,
  virtualization,
  now,
  onOpenBot,
  onOpenSession,
  onStartNewChat,
}: {
  readonly bot: AllBotsLaneModel;
  readonly laneIndex: number;
  readonly attentionCount: number;
  readonly focused: boolean;
  readonly folderOptions?: readonly AllBotsFolderOption[];
  readonly onMoveBotToFolder?: (botId: string, folderId: string | null) => void;
  readonly virtualization?: AllBotsVirtualizationConfig;
  readonly now?: number;
  readonly onOpenBot?: (botId: string) => void;
  readonly onOpenSession?: (sessionId: string, botId: string) => void;
  readonly onStartNewChat?: (botId: string) => void;
}) {
  const canObserve =
    virtualization?.enabled !== false &&
    typeof IntersectionObserver !== 'undefined';
  const eager = focused || shouldEagerlyMountLane(laneIndex, virtualization);
  const shouldDefer = canObserve && !eager;
  const rootMargin = virtualization?.rootMargin ?? DEFAULT_VIRTUAL_ROOT_MARGIN;

  const [hasMounted, setHasMounted] = useState<boolean>(() => !shouldDefer);
  if (!hasMounted && !shouldDefer) {
    setHasMounted(true);
  }
  const slotRef = useRef<HTMLDivElement | null>(null);
  const isMounted = hasMounted || !shouldDefer;

  useEffect(() => {
    if (isMounted) return;
    const node = slotRef.current;
    if (!node || typeof IntersectionObserver === 'undefined') return;

    const observer = new IntersectionObserver(
      (entries) => {
        if (entries.some((entry) => entry.isIntersecting)) {
          setHasMounted(true);
          observer.disconnect();
        }
      },
      { rootMargin },
    );
    observer.observe(node);
    return () => {
      observer.disconnect();
    };
  }, [isMounted, rootMargin]);

  useEffect(() => {
    if (!focused) return;
    const node = slotRef.current;
    if (node && typeof node.scrollIntoView === 'function') {
      node.scrollIntoView({ block: 'nearest' });
    }
  }, [focused]);

  const pureBotName = formatPureBotName(bot.name, bot.id);

  return (
    <div
      ref={slotRef}
      data-slot="all-bots-lane-slot"
      data-virtualized-state={isMounted ? 'mounted' : 'placeholder'}
      className="min-w-0"
    >
      {isMounted ? (
        <BotSwimlaneCard
          bot={bot}
          attentionCount={attentionCount}
          focused={focused}
          folderOptions={folderOptions}
          onMoveBotToFolder={onMoveBotToFolder}
          now={now}
          onOpenBot={onOpenBot}
          onOpenSession={onOpenSession}
          onStartNewChat={onStartNewChat}
        />
      ) : (
        <article
          aria-label={pureBotName}
          data-testid={`bot-swimlane-placeholder-${bot.id}`}
          className="flex min-h-[200px] min-w-0 flex-col gap-2"
        >
          <div className="flex h-9 items-center gap-2.5">
            <Skeleton className="size-8 shrink-0 rounded-[var(--radius-md)] bg-paper shadow-[var(--paper-lift)]" />
            <span className="truncate text-sm font-semibold text-foreground">
              {pureBotName}
            </span>
          </div>
          <div
            aria-hidden="true"
            className="flex items-start gap-2.5 overflow-hidden pt-2"
          >
            <Skeleton className="h-[116px] w-[184px] shrink-0 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
            <Skeleton className="h-[116px] w-[184px] shrink-0 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
          </div>
        </article>
      )}
    </div>
  );
}

/**
 * 「所有 Bot」总览画布（`AllBotsCanvas`）：
 * - 顶部克制断线横幅（非 `connected` 时呈现，保留已有缓存泳道可读）；
 * - 顶部「等你处理」快捷区（0 条时整块不渲染；最多展示前 6 条 + 「查看全部 N 项 ↗」；严格以 `itemId` 为 key）；
 * - 下方原分组完整保留（`未分组` + 各用户文件夹），绝不因产生 `Needs you` 将 Bot 从原分组抽走；
 * - 支持分组折叠/展开（折叠态保留分组名、Bot 数量、紧凑头像叠层与待处理微标）；
 * - 容器自适应响应式泳道栅格（列下限 `672px`，`>=1440px` 双列零裁切，`1280px/960px/720px` 平滑退让单列零横向溢出）；
 * - 内置 `IntersectionObserver` 预热懒渲染（已挂载态永久锁存），保障 20 Bot / 100+ 会话零掉帧与 0 真 `Transcript` 挂载。
 */
export function AllBotsCanvas({
  groups,
  attentionItems = [],
  totalAttentionCount,
  hideAttentionStrip = false,
  connectionState = 'connected',
  offlineMessage,
  onReconnect,
  onOpenItem,
  onOpenAllTasks,
  onOpenBot,
  onOpenSession,
  onStartNewChat,
  onCreateFirstBot,
  collapsedFolderIds,
  defaultCollapsedFolderIds,
  onToggleFolderCollapse,
  preserveEmptyFolders = false,
  focusedBotId = null,
  folderOptions,
  onRenameFolder,
  onDeleteFolder,
  onMoveBotToFolder,
  topBar,
  now,
  virtualization,
  className,
}: AllBotsCanvasProps & {
  /** 展开态侧栏已展示「等你处理」时隐藏首页顶部重复快捷条，同时保留泳道与折叠分组上的待办计数。 */
  readonly hideAttentionStrip?: boolean;
}) {
  const { pick } = useI18n();
  const idPrefix = useId();

  const [uncontrolledCollapsed, setUncontrolledCollapsed] = useState<
    ReadonlySet<string>
  >(() => new Set(defaultCollapsedFolderIds ?? []));

  const activeCollapsedSet = useMemo(() => {
    if (collapsedFolderIds === undefined) {
      return uncontrolledCollapsed;
    }
    return collapsedFolderIds instanceof Set
      ? collapsedFolderIds
      : new Set(collapsedFolderIds);
  }, [collapsedFolderIds, uncontrolledCollapsed]);

  const sortedGroups = useMemo(
    () => sortFolderGroups(groups, { preserveEmptyFolders }),
    [groups, preserveEmptyFolders],
  );

  const attentionByBot = useMemo(
    () => countAttentionItemsByBot(attentionItems),
    [attentionItems],
  );

  const totalBotCount = useMemo(
    () => sortedGroups.reduce((sum, group) => sum + group.bots.length, 0),
    [sortedGroups],
  );

  const groupRenderPlans = useMemo(() => {
    let cursor = 0;
    return sortedGroups.map((group) => {
      const collapsed = activeCollapsedSet.has(group.id);
      const startLaneIndex = cursor;
      if (!collapsed) {
        cursor += group.bots.length;
      }
      return {
        group,
        collapsed,
        startLaneIndex,
        summary: summarizeCollapsedFolder(group, attentionByBot),
      };
    });
  }, [activeCollapsedSet, attentionByBot, sortedGroups]);

  const handleToggleFolder = (folderId: string) => {
    const nextCollapsed = !activeCollapsedSet.has(folderId);
    if (collapsedFolderIds === undefined) {
      setUncontrolledCollapsed((prev) => {
        const next = new Set(prev);
        if (nextCollapsed) {
          next.add(folderId);
        } else {
          next.delete(folderId);
        }
        return next;
      });
    }
    onToggleFolderCollapse?.(folderId, nextCollapsed);
  };

  const isOffline = connectionState !== 'connected';
  const isReconnecting = connectionState === 'reconnecting';
  const hasFolderActions = Boolean(onRenameFolder || onDeleteFolder);

  return (
    <div
      data-slot="all-bots-canvas"
      data-testid="all-bots-canvas"
      data-connection-state={connectionState}
      className={cn(
        '@container/all-bots flex min-h-full w-full min-w-0 flex-col bg-floor px-6 pt-4 pb-10 text-foreground',
        className,
      )}
    >
      <div className="mx-auto flex w-full max-w-[1520px] min-w-0 flex-1 flex-col gap-5">
        {topBar ?? null}

        {/* 断线 / 离线顶部克制横幅（中性纸面，零琥珀/红底铺色；不阻塞下方已缓存泳道阅读） */}
        {isOffline ? (
          <div
            role="status"
            data-testid="all-bots-offline-banner"
            className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-xl)] bg-paper px-3.5 py-2.5 shadow-[var(--paper-lift)]"
          >
            <div className="flex min-w-0 flex-1 items-center gap-2 text-xs text-muted-foreground">
              {isReconnecting ? (
                <RefreshCw
                  aria-hidden="true"
                  className="size-3.5 shrink-0 animate-spin text-muted-foreground"
                />
              ) : (
                <WifiOff
                  aria-hidden="true"
                  className="size-3.5 shrink-0 text-muted-foreground"
                />
              )}
              <span className="min-w-0 truncate">
                {offlineMessage?.trim() ||
                  (isReconnecting
                    ? pick({
                        zh: '正在重新连接控制面，下方仍可查看最近缓存状态…',
                        en: 'Reconnecting to server — cached bot state remains readable…',
                      })
                    : pick({
                        zh: '与服务端连接已断开，下方展示最近缓存的 Bot 概览。',
                        en: 'Disconnected from server — showing last cached bot overview.',
                      }))}
              </span>
            </div>

            {onReconnect ? (
              <button
                type="button"
                data-testid="all-bots-reconnect-btn"
                disabled={isReconnecting}
                onClick={onReconnect}
                className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-3 text-xs font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none disabled:cursor-default disabled:opacity-60"
              >
                <RefreshCw aria-hidden="true" className="size-3" />
                <span>
                  {isReconnecting
                    ? pick({ zh: '重连中…', en: 'Reconnecting…' })
                    : pick({ zh: '重新连接', en: 'Reconnect' })}
                </span>
              </button>
            ) : null}
          </div>
        ) : null}

        {/* 0-Bot 空态：不展示任何空分组标题，居中呈现极简就绪卡 */}
        {totalBotCount === 0 ? (
          <div
            data-testid="all-bots-zero-state"
            className="flex flex-1 items-center justify-center py-12"
          >
            <div className="flex w-full max-w-[400px] flex-col items-center rounded-[var(--radius-paper)] bg-paper px-7 py-8 text-center shadow-[var(--paper-lift)]">
              <span
                aria-hidden="true"
                className="mb-3.5 grid size-11 place-items-center rounded-[var(--radius-xl)] bg-paper-inset text-foreground"
              >
                <LayoutGrid className="size-5" />
              </span>
              <h2 className="text-base font-semibold text-foreground">
                {pick({ zh: '还没有 Bot', en: 'No bots yet' })}
              </h2>
              <p className="mt-1.5 text-xs leading-relaxed text-muted-foreground">
                {pick({
                  zh: '创建第一个 Bot，即可在一个画布里统筹对话、待办拍板与自动巡检。',
                  en: 'Create your first bot to manage chats, pending decisions, and automated runs from one canvas.',
                })}
              </p>
              <button
                type="button"
                data-testid="all-bots-create-first-btn"
                onClick={() => {
                  onCreateFirstBot?.();
                }}
                className="ello-press mt-5 inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-4 text-sm font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
              >
                <Plus aria-hidden="true" className="size-4" />
                <span>
                  {pick({ zh: '创建第一个 Bot', en: 'Create first bot' })}
                </span>
              </button>
            </div>
          </div>
        ) : (
          <>
            {/* 顶部「等你处理」快捷区（仅存在待处理项且侧栏未重复展示时渲染） */}
            {!hideAttentionStrip ? (
              <AttentionShortcutStrip
                items={attentionItems}
                totalAttentionCount={totalAttentionCount}
                onOpenItem={onOpenItem}
                onOpenAllTasks={onOpenAllTasks}
                now={now}
              />
            ) : null}

            {/* 原分组区域（未分组 + 各用户文件夹完整保留，支持折叠/展开） */}
            <div
              data-testid="all-bots-folder-list"
              className="flex min-w-0 flex-col gap-6"
            >
              {groupRenderPlans.map(
                ({ group, collapsed, startLaneIndex, summary }) => {
                  const folderTitle = group.isUngrouped
                    ? group.name.trim() ||
                      pick({ zh: '未分组', en: 'Ungrouped' })
                    : group.name.trim();
                  const panelId = `${idPrefix}-folder-${group.id}`;
                  const isSingleBotGroup = group.bots.length === 1;

                  return (
                    <section
                      key={group.id}
                      data-slot="all-bots-folder-group"
                      data-testid={`all-bots-folder-${group.id}`}
                      data-collapsed={collapsed ? 'true' : 'false'}
                      className="flex min-w-0 flex-col gap-3"
                    >
                      {/* 分组标题行 + 折叠态紧凑头像叠层 + 暗/亮防融边分隔线 + 可选文件夹管理菜单 */}
                      <div className="flex min-w-0 items-center gap-2.5">
                        <button
                          type="button"
                          data-testid={`all-bots-folder-toggle-${group.id}`}
                          aria-expanded={!collapsed}
                          aria-controls={!collapsed ? panelId : undefined}
                          onClick={() => {
                            handleToggleFolder(group.id);
                          }}
                          className="ello-press -ml-1.5 inline-flex min-h-7 max-w-full min-w-0 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] px-1.5 py-1 text-left transition-[background-color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                        >
                          {collapsed ? (
                            <ChevronRight
                              aria-hidden="true"
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                          ) : (
                            <ChevronDown
                              aria-hidden="true"
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                          )}

                          <span className="truncate text-xs font-semibold text-muted-foreground">
                            {folderTitle}
                          </span>

                          <span className="shrink-0 text-xs font-medium text-muted-foreground tabular-nums">
                            {summary.botCount}
                          </span>

                          {/* 折叠态：紧凑头像叠层 + <= 20px 待处理微标 */}
                          {collapsed ? (
                            <span
                              data-testid={`all-bots-folder-collapsed-summary-${group.id}`}
                              className="ml-1 inline-flex shrink-0 items-center gap-2"
                            >
                              {summary.previewBots.length > 0 ? (
                                <span
                                  aria-hidden="true"
                                  className="flex items-center -space-x-1.5"
                                >
                                  {summary.previewBots.map((previewBot) => (
                                    <BotAvatar
                                      key={previewBot.id}
                                      botId={previewBot.id}
                                      avatar={previewBot.avatar}
                                      name={formatPureBotName(
                                        previewBot.name,
                                        previewBot.id,
                                      )}
                                      size="xs"
                                      className="size-5 rounded-[var(--radius-xs)] ring-2 ring-floor"
                                    />
                                  ))}
                                  {summary.extraBotCount > 0 ? (
                                    <span className="inline-flex h-5 min-w-5 items-center justify-center rounded-[var(--radius-xs)] bg-paper px-1 text-2xs font-medium text-muted-foreground tabular-nums ring-2 ring-floor">
                                      +{summary.extraBotCount}
                                    </span>
                                  ) : null}
                                </span>
                              ) : null}

                              {summary.attentionCount > 0 ? (
                                <span
                                  data-testid={`all-bots-folder-attention-badge-${group.id}`}
                                  className="inline-flex h-[18px] items-center gap-1 rounded-[var(--radius-xs)] bg-paper px-1.5 text-2xs font-semibold text-warning tabular-nums shadow-[var(--paper-lift)]"
                                >
                                  <span
                                    aria-hidden="true"
                                    className="size-1.5 shrink-0 rounded-full bg-warning-dot"
                                  />
                                  <span>{summary.attentionCount}</span>
                                  <span className="sr-only">
                                    {pick({
                                      zh: ' 项等你处理',
                                      en: ' needs you',
                                    })}
                                  </span>
                                </span>
                              ) : null}
                            </span>
                          ) : null}
                        </button>

                        {/* 落在 --floor 底板上的自适应透明前景色阶细分隔线（亮/暗双主题防融边） */}
                        <span
                          aria-hidden="true"
                          className="h-px min-w-4 flex-1 bg-foreground/[0.12]"
                        />

                        {!group.isUngrouped && hasFolderActions ? (
                          <FolderActionsMenu
                            folderId={group.id}
                            folderTitle={folderTitle}
                            onRenameFolder={onRenameFolder}
                            onDeleteFolder={onDeleteFolder}
                          />
                        ) : null}
                      </div>

                      {/* 展开态泳道响应式栅格：列下限 672px（3×184 + 3×10 + 88 = 670px），>=1440px 双列零裁切，1280/960/720px 平滑退让单列；单 Bot 自然全宽 */}
                      {!collapsed ? (
                        group.bots.length === 0 ? (
                          <div
                            id={panelId}
                            data-testid={`all-bots-folder-empty-${group.id}`}
                            className="flex h-12 items-center rounded-[var(--radius-lg)] border border-dashed border-foreground/[0.14] px-3.5 text-xs text-muted-foreground"
                          >
                            {pick({
                              zh: '此文件夹暂无 Bot，可在任意 Bot 右上角将其移入此处。',
                              en: 'No bots in this folder yet. Move a bot here from its folder menu.',
                            })}
                          </div>
                        ) : (
                          <div
                            id={panelId}
                            data-slot="all-bots-lanes-grid"
                            className={cn(
                              'grid min-w-0 gap-x-[26px] gap-y-4',
                              isSingleBotGroup
                                ? 'grid-cols-1'
                                : 'grid-cols-[repeat(auto-fill,minmax(min(672px,100%),1fr))]',
                            )}
                          >
                            {group.bots.map((bot, idx) => (
                              <LazySwimlaneSlot
                                key={bot.id}
                                bot={bot}
                                laneIndex={startLaneIndex + idx}
                                attentionCount={attentionByBot.get(bot.id) ?? 0}
                                focused={focusedBotId === bot.id}
                                folderOptions={folderOptions}
                                onMoveBotToFolder={onMoveBotToFolder}
                                virtualization={virtualization}
                                now={now}
                                onOpenBot={onOpenBot}
                                onOpenSession={onOpenSession}
                                onStartNewChat={onStartNewChat}
                              />
                            ))}
                          </div>
                        )
                      ) : null}
                    </section>
                  );
                },
              )}
            </div>
          </>
        )}
      </div>
    </div>
  );
}
