import { PauseCircle, RefreshCw, WifiOff } from 'lucide-react';
import {
  useId,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
} from 'react';

import { sanitizeOverviewAvatarRef } from '../../model/bot-overview-mappers';

import { formatPureBotName } from './bot-overview-helpers';
import type {
  BotOverviewAboutData,
  BotOverviewItemStatusFilter,
  BotOverviewLoadState,
  BotOverviewProfile,
  BotOverviewRuntimeSection,
  BotOverviewTab,
  BotOverviewWorkItem,
  SessionThumbnailItem,
} from './bot-overview-types';
import { BotOverviewAboutTab } from './BotOverviewAboutTab';
import { BotOverviewChatsTab } from './BotOverviewChatsTab';
import { BotOverviewItemsTab } from './BotOverviewItemsTab';

import { BotAvatar } from '@/components/bot-avatar';
import { Skeleton } from '@/components/ui/skeleton';
import { useI18n, type LocalizedText } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const TAB_ORDER: readonly BotOverviewTab[] = [
  'chats',
  'items',
  'memory',
  'about',
];

export interface BotOverviewPageProps {
  readonly bot: BotOverviewProfile;
  readonly sessions: readonly SessionThumbnailItem[];
  readonly items: readonly BotOverviewWorkItem[];
  /** 静态资料切页数据；当传入 `renderAboutTab` 时可省略。 */
  readonly about?: BotOverviewAboutData;
  /** 可选受控切页（未传时内部维护状态，默认 `'chats'`）。 */
  readonly tab?: BotOverviewTab;
  readonly defaultTab?: BotOverviewTab;
  readonly onTabChange?: (tab: BotOverviewTab) => void;
  /** 「人设与记忆」页签文案覆盖（默认 `{ zh: '人设与记忆', en: 'Persona & Memory' }`）。 */
  readonly memoryTabLabel?: LocalizedText;
  /** 可选自定义「人设与记忆」页签内容渲染器（用于直接嵌入扁平 2 栏 `LiveBotConfigView`）。 */
  readonly renderMemoryTab?: () => ReactNode;
  /** 「配置」页签文案覆盖（默认 `{ zh: '配置', en: 'Config' }`）。 */
  readonly aboutTabLabel?: LocalizedText;
  /** 可选自定义「配置」页签内容渲染器（用于直接嵌入单栏 `LiveBotConfigView`）。 */
  readonly renderAboutTab?: () => ReactNode;
  /** 是否在「任务」切页展示状态筛选条。 */
  readonly showItemsStatusFilter?: boolean;
  readonly itemsStatusFilter?: BotOverviewItemStatusFilter;
  readonly onItemsStatusFilterChange?: (
    next: BotOverviewItemStatusFilter,
  ) => void;
  /** 可选服务端返回的非归档会话总数（用于 100+ 分页场景头部计数精确展示）。 */
  readonly totalSessionCount?: number;
  /** 可选服务端返回的安静会话总数（用于精确展示「更早的 N 个」）。 */
  readonly totalQuietCount?: number;
  readonly initialQuietCount?: number;
  readonly quietPageSize?: number;
  /** 页面加载态：`ready`（默认）、`loading`（骨架）、`error`（断线/报错恢复卡）。 */
  readonly loadState?: BotOverviewLoadState;
  readonly errorMessage?: string | null;
  readonly onRetry?: () => void;
  /** 确定性基准时间（Storybook 与单测传入）。 */
  readonly now?: number;
  readonly onOpenSession?: (sessionId: string) => void;
  readonly onOpenBeside?: (sessionId: string) => void;
  readonly onLoadMoreQuiet?: () => void;
  readonly onCreateSession?: () => void;
  readonly isCreatingSession?: boolean;
  readonly onRenameSession?: (
    sessionId: string,
    nextTitle: string,
  ) => Promise<void> | void;
  readonly onArchiveSession?: (
    sessionId: string,
    archived: boolean,
  ) => Promise<void> | void;
  readonly onDeleteSession?: (sessionId: string) => Promise<void> | void;
  readonly pendingSessionIds?: ReadonlySet<string>;
  readonly onOpenItem?: (itemId: string) => void;
  readonly onOpenRuntimeSection?: (section: BotOverviewRuntimeSection) => void;
  readonly onOpenSoul?: () => void;
  readonly onOpenMemoryIndex?: () => void;
  readonly onOpenMemoryTopic?: (topicName: string) => void;
  readonly onTriggerMemoryTidy?: () => void;
  readonly onTogglePaused?: (nextPaused: boolean) => void;
  readonly onToggleNotificationsMuted?: (nextMuted: boolean) => void;
  readonly className?: string;
}

export type BotOverviewProps = BotOverviewPageProps;

/** 加载骨架态：还原顶部检索工具栏 + 置顶主对话紧凑卡 + 纵向会话列表几何占位。 */
function BotOverviewSkeleton() {
  return (
    <div
      data-testid="bot-overview-loading"
      className="flex flex-col gap-4"
      aria-busy="true"
    >
      <div className="flex items-center gap-2">
        <Skeleton className="h-10 flex-1 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
        <Skeleton className="h-10 w-24 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
        <Skeleton className="h-10 w-24 rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />
      </div>

      <Skeleton className="h-[62px] w-full rounded-[var(--radius-xl)] bg-paper shadow-[var(--paper-lift)]" />

      <div className="flex flex-col gap-2.5 pt-1">
        <Skeleton className="h-3.5 w-16 rounded-[var(--radius-xs)]" />
        {[0, 1, 2, 3].map((row) => (
          <div key={row} className="flex items-center gap-3 px-2.5 py-2">
            <Skeleton className="size-6 shrink-0 rounded-[var(--radius-sm)]" />
            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
              <Skeleton className="h-3.5 w-44 rounded-[var(--radius-xs)]" />
              <Skeleton className="h-3 w-72 max-w-full rounded-[var(--radius-xs)]" />
            </div>
            <Skeleton className="h-3 w-12 shrink-0 rounded-[var(--radius-xs)]" />
          </div>
        ))}
      </div>
    </div>
  );
}

/**
 * 「一个 Bot」概览页（`Sessions/BotOverview`）：
 * - 头部：60px 大号 `BotAvatar` + 纯 Bot 名称（自动剥离 `@`）+ 角色描述 + `会话 N` / `任务 N` / `人设与记忆` / `配置` 四平级页签；
 * - 承接外层 `[data-bot-floor]` 的 `--floor` 柔和底色，内部纸面卡片采用 `--paper` 与 `--paper-lift`；
 * - 支持受控/非受控切页、键盘方向键切页、加载骨架态、断线恢复态与暂停 Bot 态。
 */
export function BotOverviewPage({
  bot,
  sessions,
  items,
  about,
  tab: controlledTab,
  defaultTab = 'chats',
  onTabChange,
  memoryTabLabel,
  renderMemoryTab,
  aboutTabLabel,
  renderAboutTab,
  showItemsStatusFilter = false,
  itemsStatusFilter,
  onItemsStatusFilterChange,
  totalSessionCount,
  totalQuietCount,
  initialQuietCount,
  quietPageSize,
  loadState = 'ready',
  errorMessage,
  onRetry,
  now,
  onOpenSession,
  onOpenBeside,
  onLoadMoreQuiet,
  onCreateSession,
  isCreatingSession,
  onRenameSession,
  onArchiveSession,
  onDeleteSession,
  pendingSessionIds,
  onOpenItem,
  onOpenRuntimeSection,
  onOpenSoul,
  onOpenMemoryIndex,
  onOpenMemoryTopic,
  onTriggerMemoryTidy,
  onTogglePaused,
  onToggleNotificationsMuted,
  className,
}: BotOverviewPageProps) {
  const { pick } = useI18n();
  const [uncontrolledTab, setUncontrolledTab] =
    useState<BotOverviewTab>(defaultTab);
  const tabIdPrefix = useId();
  const tabButtonRefs = useRef<
    Partial<Record<BotOverviewTab, HTMLButtonElement | null>>
  >({});

  const activeTab = controlledTab ?? uncontrolledTab;
  const displayName = formatPureBotName(bot.name, bot.id);
  const safeAvatar = sanitizeOverviewAvatarRef(bot.avatar);
  const isPaused = bot.paused ?? about?.controls.paused ?? false;
  const isCustomFullPanel =
    (activeTab === 'about' && Boolean(renderAboutTab)) ||
    (activeTab === 'memory' && Boolean(renderMemoryTab));

  const nonArchivedSessionCount = sessions.filter((s) => !s.archived).length;
  const chatsCount =
    totalSessionCount !== undefined
      ? Math.max(totalSessionCount, nonArchivedSessionCount)
      : nonArchivedSessionCount;
  const openItemsCount = items.filter((item) => item.status !== 'done').length;

  const selectTab = (nextTab: BotOverviewTab) => {
    if (controlledTab === undefined) {
      setUncontrolledTab(nextTab);
    }
    onTabChange?.(nextTab);
  };

  const handleTabKeyDown = (
    event: KeyboardEvent<HTMLButtonElement>,
    current: BotOverviewTab,
  ) => {
    const idx = TAB_ORDER.indexOf(current);
    let nextIdx: number | null = null;
    if (event.key === 'ArrowRight') {
      nextIdx = (idx + 1) % TAB_ORDER.length;
    } else if (event.key === 'ArrowLeft') {
      nextIdx = (idx - 1 + TAB_ORDER.length) % TAB_ORDER.length;
    } else if (event.key === 'Home') {
      nextIdx = 0;
    } else if (event.key === 'End') {
      nextIdx = TAB_ORDER.length - 1;
    }
    if (nextIdx === null) return;
    event.preventDefault();
    const nextTab = TAB_ORDER[nextIdx];
    if (!nextTab) return;
    selectTab(nextTab);
    tabButtonRefs.current[nextTab]?.focus();
  };

  const tabs: readonly {
    readonly id: BotOverviewTab;
    readonly label: string;
    readonly count?: number;
  }[] = [
    {
      id: 'chats',
      label: pick({ zh: '会话', en: 'Chats' }),
      count: chatsCount > 0 ? chatsCount : undefined,
    },
    {
      id: 'items',
      label: pick({ zh: '任务', en: 'Items' }),
      count: openItemsCount > 0 ? openItemsCount : undefined,
    },
    {
      id: 'memory',
      label: pick(
        memoryTabLabel ?? { zh: '人设与记忆', en: 'Persona & Memory' },
      ),
    },
    {
      id: 'about',
      label: pick(aboutTabLabel ?? { zh: '配置', en: 'Config' }),
    },
  ];

  return (
    <div
      data-slot="bot-overview-page"
      data-testid="bot-overview-page"
      className={cn(
        'flex min-h-full w-full flex-col bg-floor px-6 pt-5 pb-12 text-foreground sm:px-8',
        isCustomFullPanel && 'pb-5',
        className,
      )}
    >
      <div
        className={cn(
          'mx-auto flex w-full max-w-[1000px] flex-1 flex-col gap-5',
          isCustomFullPanel && 'max-w-[1160px]',
        )}
      >
        {/* 头部：60px 大号头像 + 纯 Bot 名称（零 @）+ 角色描述 + 三切页 */}
        <header className="flex flex-wrap items-center gap-4">
          <div className="flex min-w-0 flex-1 items-center gap-4">
            <BotAvatar
              botId={bot.id}
              avatar={safeAvatar}
              name={displayName}
              size="lg"
              className={cn(
                'size-[60px] rounded-[var(--radius-paper)]',
                isPaused && 'opacity-70 grayscale-[35%]',
              )}
            />

            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <h1 className="truncate text-2xl leading-[1.25] font-bold tracking-[-0.02em] text-foreground">
                  {displayName}
                </h1>
                {isPaused ? (
                  <span
                    data-testid="bot-overview-paused-badge"
                    className="inline-flex h-5 shrink-0 items-center rounded-[var(--radius-xs)] bg-paper px-1.5 text-2xs font-medium text-muted-foreground shadow-[var(--paper-lift)]"
                  >
                    {pick({ zh: '已暂停', en: 'Paused' })}
                  </span>
                ) : null}
              </div>
              {bot.role?.trim() ? (
                <p className="mt-0.5 truncate text-sm text-muted-foreground">
                  {bot.role.trim()}
                </p>
              ) : null}
            </div>
          </div>

          <div
            role="tablist"
            aria-label={pick({ zh: 'Bot 视图切换', en: 'Bot sections' })}
            className="flex shrink-0 items-center gap-1"
          >
            {tabs.map((item) => {
              const selected = activeTab === item.id;
              return (
                <button
                  key={item.id}
                  ref={(node) => {
                    tabButtonRefs.current[item.id] = node;
                  }}
                  id={`${tabIdPrefix}-tab-${item.id}`}
                  data-testid={`bot-overview-tab-${item.id}`}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  aria-controls={
                    selected && loadState === 'ready'
                      ? `${tabIdPrefix}-panel-${item.id}`
                      : undefined
                  }
                  tabIndex={selected ? 0 : -1}
                  onClick={() => {
                    selectTab(item.id);
                  }}
                  onKeyDown={(event) => {
                    handleTabKeyDown(event, item.id);
                  }}
                  className={cn(
                    'ello-press inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-lg)] px-3 text-sm font-medium transition-[background-color,color] duration-[var(--duration-tab)] ease-[var(--ease-tab)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                    selected
                      ? 'bg-foreground/[0.09] text-foreground dark:bg-foreground/[0.11]'
                      : 'text-muted-foreground hover:bg-foreground/[0.05] hover:text-foreground',
                  )}
                >
                  <span>{item.label}</span>
                  {item.count !== undefined ? (
                    <span className="text-xs text-muted-foreground tabular-nums">
                      {item.count}
                    </span>
                  ) : null}
                </button>
              );
            })}
          </div>
        </header>

        {/* 暂停态中性提示条（零琥珀大面积铺底） */}
        {isPaused && loadState === 'ready' ? (
          <div
            data-testid="bot-overview-paused-banner"
            className="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-paper)] bg-paper px-4 py-2.5 shadow-[var(--paper-lift)]"
          >
            <div className="flex min-w-0 items-center gap-2 text-xs text-muted-foreground">
              <PauseCircle
                aria-hidden="true"
                className="size-4 shrink-0 text-muted-foreground"
              />
              <span className="truncate">
                {pick({
                  zh: '该 Bot 已暂停，不会响应新消息或运行定时任务。',
                  en: 'This bot is paused and will not accept new messages or scheduled runs.',
                })}
              </span>
            </div>
            {onTogglePaused ? (
              <button
                type="button"
                onClick={() => {
                  onTogglePaused(false);
                }}
                className="ello-press inline-flex h-7 shrink-0 cursor-pointer items-center rounded-[var(--radius-md)] bg-primary px-3 text-xs font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90"
              >
                {pick({ zh: '恢复启用', en: 'Resume' })}
              </button>
            ) : null}
          </div>
        ) : null}

        {/* 主体区域：加载骨架 / 断线错误态 / 三切页面板 */}
        {loadState === 'loading' ? (
          <BotOverviewSkeleton />
        ) : loadState === 'error' ? (
          <div
            role="alert"
            data-testid="bot-overview-error"
            className="flex flex-col items-center justify-center gap-3 rounded-[var(--radius-paper)] bg-paper px-6 py-12 text-center shadow-[var(--paper-lift)]"
          >
            <WifiOff
              aria-hidden="true"
              className="size-6 text-muted-foreground"
            />
            <div className="flex flex-col gap-1">
              <p className="text-sm font-semibold text-foreground">
                {pick({
                  zh: '无法连接服务端',
                  en: 'Unable to reach server',
                })}
              </p>
              <p className="max-w-md text-xs text-muted-foreground">
                {errorMessage?.trim() ||
                  pick({
                    zh: '连接已中断，无法加载该 Bot 的会话与任务列表。',
                    en: 'Connection lost while loading this bot’s chats and items.',
                  })}
              </p>
            </div>
            {onRetry ? (
              <button
                type="button"
                onClick={onRetry}
                className="ello-press mt-1 inline-flex h-8 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-primary px-3.5 text-xs font-medium text-primary-foreground transition-[opacity] duration-[120ms] ease-[var(--ease-out)] hover:opacity-90"
              >
                <RefreshCw aria-hidden="true" className="size-3.5" />
                <span>{pick({ zh: '重新连接', en: 'Retry' })}</span>
              </button>
            ) : null}
          </div>
        ) : (
          <div
            id={`${tabIdPrefix}-panel-${activeTab}`}
            role="tabpanel"
            aria-labelledby={`${tabIdPrefix}-tab-${activeTab}`}
            className={cn(isCustomFullPanel && 'flex min-h-0 flex-1 flex-col')}
          >
            {activeTab === 'chats' ? (
              <BotOverviewChatsTab
                key={bot.id}
                sessions={sessions}
                totalQuietCount={totalQuietCount}
                initialQuietCount={initialQuietCount}
                quietPageSize={quietPageSize}
                now={now}
                onOpenSession={onOpenSession}
                onOpenBeside={onOpenBeside}
                onOpenItem={onOpenItem}
                onLoadMoreQuiet={onLoadMoreQuiet}
                onCreateSession={onCreateSession}
                isCreatingSession={isCreatingSession}
                onRenameSession={onRenameSession}
                onArchiveSession={onArchiveSession}
                onDeleteSession={onDeleteSession}
                pendingSessionIds={pendingSessionIds}
              />
            ) : activeTab === 'items' ? (
              <BotOverviewItemsTab
                key={bot.id}
                items={items}
                now={now}
                showStatusFilter={showItemsStatusFilter}
                statusFilter={itemsStatusFilter}
                onStatusFilterChange={onItemsStatusFilterChange}
                onOpenItem={onOpenItem}
              />
            ) : activeTab === 'memory' ? (
              renderMemoryTab ? (
                renderMemoryTab()
              ) : about ? (
                <div
                  data-testid="bot-overview-memory-static"
                  className="flex flex-col gap-4 rounded-[var(--radius-paper)] bg-paper p-5 shadow-[var(--paper-lift)]"
                >
                  <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle pb-3">
                    <span className="font-mono text-sm font-semibold text-foreground">
                      SOUL.md · MEMORY.md
                    </span>
                    {onTriggerMemoryTidy ? (
                      <button
                        type="button"
                        onClick={onTriggerMemoryTidy}
                        className="ello-press inline-flex h-7 cursor-pointer items-center rounded-[var(--radius-sm)] border border-border bg-paper px-2.5 text-xs font-medium text-foreground hover:bg-foreground/[0.05]"
                      >
                        {pick({ zh: '整理记忆', en: 'Tidy memory' })}
                      </button>
                    ) : null}
                  </div>
                  {about.personalityAndMemory.soulSummary ? (
                    onOpenSoul ? (
                      <button
                        type="button"
                        onClick={onOpenSoul}
                        className="flex cursor-pointer flex-col gap-1 rounded-[var(--radius-md)] bg-paper-inset px-3.5 py-2.5 text-left transition-colors hover:bg-foreground/[0.06]"
                      >
                        <span className="font-mono text-xs font-semibold text-foreground">
                          SOUL.md
                        </span>
                        <span className="text-xs text-muted-foreground">
                          {about.personalityAndMemory.soulSummary}
                        </span>
                      </button>
                    ) : (
                      <div className="flex flex-col gap-1 rounded-[var(--radius-md)] bg-paper-inset px-3.5 py-2.5 text-left">
                        <span className="font-mono text-xs font-semibold text-foreground">
                          SOUL.md
                        </span>
                        <span className="text-xs text-muted-foreground">
                          {about.personalityAndMemory.soulSummary}
                        </span>
                      </div>
                    )
                  ) : null}
                  {about.personalityAndMemory.memoryIndexSummary ? (
                    onOpenMemoryIndex ? (
                      <button
                        type="button"
                        onClick={onOpenMemoryIndex}
                        className="flex cursor-pointer flex-col gap-1 rounded-[var(--radius-md)] bg-paper-inset px-3.5 py-2.5 text-left transition-colors hover:bg-foreground/[0.06]"
                      >
                        <span className="font-mono text-xs font-semibold text-foreground">
                          MEMORY.md
                        </span>
                        <span className="text-xs text-muted-foreground">
                          {about.personalityAndMemory.memoryIndexSummary}
                        </span>
                      </button>
                    ) : (
                      <div className="flex flex-col gap-1 rounded-[var(--radius-md)] bg-paper-inset px-3.5 py-2.5 text-left">
                        <span className="font-mono text-xs font-semibold text-foreground">
                          MEMORY.md
                        </span>
                        <span className="text-xs text-muted-foreground">
                          {about.personalityAndMemory.memoryIndexSummary}
                        </span>
                      </div>
                    )
                  ) : null}
                  {about.personalityAndMemory.memoryTopics.length > 0 ? (
                    <div className="flex flex-col gap-1.5">
                      {about.personalityAndMemory.memoryTopics.map((topic) =>
                        onOpenMemoryTopic ? (
                          <button
                            key={topic.name}
                            type="button"
                            onClick={() => {
                              onOpenMemoryTopic(topic.name);
                            }}
                            className="flex cursor-pointer items-center justify-between gap-2 rounded-[var(--radius-md)] px-3 py-2 text-left text-xs transition-colors hover:bg-foreground/[0.05]"
                          >
                            <span className="font-mono font-medium text-foreground">
                              memory/{topic.name}.md
                            </span>
                            <span className="truncate text-muted-foreground">
                              {topic.description}
                            </span>
                          </button>
                        ) : (
                          <div
                            key={topic.name}
                            className="flex items-center justify-between gap-2 rounded-[var(--radius-md)] px-3 py-2 text-left text-xs"
                          >
                            <span className="font-mono font-medium text-foreground">
                              memory/{topic.name}.md
                            </span>
                            <span className="truncate text-muted-foreground">
                              {topic.description}
                            </span>
                          </div>
                        ),
                      )}
                    </div>
                  ) : null}
                </div>
              ) : null
            ) : renderAboutTab ? (
              renderAboutTab()
            ) : about ? (
              <BotOverviewAboutTab
                about={about}
                now={now}
                onOpenRuntimeSection={onOpenRuntimeSection}
                onOpenSoul={onOpenSoul}
                onOpenMemoryIndex={onOpenMemoryIndex}
                onOpenMemoryTopic={onOpenMemoryTopic}
                onTriggerMemoryTidy={onTriggerMemoryTidy}
                onTogglePaused={onTogglePaused}
                onToggleNotificationsMuted={onToggleNotificationsMuted}
              />
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}

/** `BotOverviewPage` 规范别名。 */
export const BotOverview = BotOverviewPage;
