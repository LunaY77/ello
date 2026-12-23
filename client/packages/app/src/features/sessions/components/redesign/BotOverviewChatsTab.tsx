import {
  CalendarClock,
  ChevronDown,
  Columns2,
  CornerDownRight,
  ListFilter,
  MessageSquare,
  Search,
  X,
} from 'lucide-react';
import { useMemo, useRef, useState } from 'react';

import {
  collectOriginFilterOptions,
  formatPureBotName,
  groupSessionsByDate,
  matchesSessionFilter,
  partitionBotSessions,
} from './bot-overview-helpers';
import type { SessionThumbnailItem } from './bot-overview-types';
import { SessionThumbnailCard } from './SessionThumbnailCard';

import { RelativeTime } from '@/components/time';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { useNow } from '@/hooks/use-now';
import { cn } from '@/utils/cn';

/** 默认首屏渲染的安静会话条数（见设计定稿 README §3.2）。 */
const DEFAULT_INITIAL_QUIET_COUNT = 6;
/** 每次点击「更早的 N 个」增量展开条数，避免 100+ 会话一次性灌入 DOM。 */
const DEFAULT_QUIET_PAGE_SIZE = 20;
/** 来源下拉单选组中代表「全部来源」的哨兵值。 */
const ALL_ORIGINS_RADIO_VALUE = '__all__';

export interface BotOverviewChatsTabProps {
  readonly sessions: readonly SessionThumbnailItem[];
  /** 可选服务端返回的安静会话总数（分页未全量拉取时用于精确展示「更早的 N 个」）。 */
  readonly totalQuietCount?: number;
  /** 可选首屏安静会话展示条数，默认 6。 */
  readonly initialQuietCount?: number;
  /** 可选分页增量步长，默认 20。 */
  readonly quietPageSize?: number;
  /** 确定性基准时间（Storybook 与单测传入，避免相对时间漂移）。 */
  readonly now?: number;
  readonly onOpenSession?: (sessionId: string) => void;
  readonly onOpenBeside?: (sessionId: string) => void;
  readonly onLoadMoreQuiet?: () => void;
}

/** 单条安静/检索结果会话行，悬停或键盘聚焦时右侧浮现「放到旁边」操作。 */
function QuietSessionRow({
  session,
  now,
  onOpenSession,
  onOpenBeside,
}: {
  readonly session: SessionThumbnailItem;
  readonly now?: number;
  readonly onOpenSession?: (sessionId: string) => void;
  readonly onOpenBeside?: (sessionId: string) => void;
}) {
  const { pick } = useI18n();
  const cleanOriginBot = formatPureBotName(session.originBotName);
  const workflowName = session.originWorkflowName?.trim() || null;

  const resolvedTitle =
    session.title.trim() ||
    (session.kind === 'home'
      ? pick({ zh: '主对话', en: 'Home' })
      : pick({ zh: '未命名会话', en: 'Untitled session' }));

  const subtitle =
    session.state === 'asking' && session.pendingQuestionTitle?.trim()
      ? session.pendingQuestionTitle.trim()
      : session.lastMessagePreview?.trim() ||
        pick({ zh: '暂无消息', en: 'No messages yet' });

  const besideLabel = pick({ zh: '放到旁边', en: 'Open beside' });
  const canOpenBeside = Boolean(onOpenBeside);

  return (
    <div
      data-slot="bot-overview-session-row"
      data-testid={`bot-overview-session-row-${session.id}`}
      className="group/row relative flex items-center gap-1 rounded-[var(--radius-lg)] transition-[background-color] duration-[var(--duration-row)] ease-[var(--ease-row)] hover:bg-foreground/[0.05]"
    >
      <button
        type="button"
        onClick={() => {
          onOpenSession?.(session.id);
        }}
        className="flex min-w-0 flex-1 cursor-pointer items-center gap-3 rounded-[var(--radius-lg)] px-2.5 py-2 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        <span
          aria-hidden="true"
          className="grid size-[22px] shrink-0 place-items-center rounded-[var(--radius-sm)] bg-foreground/[0.06] text-muted-foreground"
        >
          {cleanOriginBot ? (
            <CornerDownRight className="size-3" />
          ) : workflowName ? (
            <CalendarClock className="size-3.5" />
          ) : (
            <MessageSquare className="size-3.5" />
          )}
        </span>

        <span className="min-w-0 flex-1">
          <span className="flex items-center gap-1.5">
            <span
              className={cn(
                'min-w-0 truncate text-sm text-foreground',
                session.state === 'quiet' ? 'font-[450]' : 'font-[550]',
              )}
            >
              {resolvedTitle}
            </span>
            {cleanOriginBot ? (
              <span
                data-slot="quiet-session-origin"
                className="max-w-[140px] shrink-0 truncate rounded-[var(--radius-xs)] bg-foreground/[0.06] px-1.5 text-2xs text-muted-foreground"
              >
                {pick({
                  zh: `${cleanOriginBot} 交代`,
                  en: `From ${cleanOriginBot}`,
                })}
              </span>
            ) : workflowName ? (
              <span className="max-w-[140px] shrink-0 truncate rounded-[var(--radius-xs)] bg-foreground/[0.06] px-1.5 text-2xs text-muted-foreground">
                {workflowName}
              </span>
            ) : null}
            {session.archived ? (
              <span className="shrink-0 rounded-[var(--radius-xs)] bg-muted px-1.5 text-2xs font-medium text-muted-foreground">
                {pick({ zh: '已归档', en: 'Archived' })}
              </span>
            ) : null}
          </span>
          <span
            className={cn(
              'block truncate text-xs',
              session.state === 'asking'
                ? 'text-warning'
                : 'text-muted-foreground',
            )}
          >
            {subtitle}
          </span>
        </span>

        <span
          className={cn(
            'flex shrink-0 items-center gap-1.5 text-xs text-muted-foreground tabular-nums',
            canOpenBeside &&
              'group-focus-within/row:opacity-0 pointer-hover:group-hover/row:opacity-0',
          )}
        >
          {session.state === 'asking' ? (
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-warning-dot"
            />
          ) : session.state === 'running' ? (
            <span
              aria-hidden="true"
              className="size-1.5 animate-breathe rounded-full bg-running"
            />
          ) : session.state === 'unread' ? (
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-foreground"
            />
          ) : null}
          <RelativeTime value={session.updatedAt} now={now} />
        </span>
      </button>

      {/* 右侧悬停 / 键盘聚焦显现「放到旁边」按钮（与行主按钮平级，零按钮嵌套；未传回调时不渲染，隐藏态屏蔽指针防触控误触） */}
      {canOpenBeside ? (
        <button
          type="button"
          aria-label={pick({
            zh: `放到旁边：${resolvedTitle}`,
            en: `Open beside: ${resolvedTitle}`,
          })}
          onClick={() => {
            onOpenBeside?.(session.id);
          }}
          className="ello-press pointer-events-none absolute right-2 inline-flex h-7 cursor-pointer items-center gap-1.5 rounded-[var(--radius-md)] bg-paper px-2.5 text-xs font-medium text-foreground opacity-0 shadow-[var(--paper-lift)] transition-[opacity,background-color] duration-[120ms] ease-[var(--ease-out)] group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 focus-visible:pointer-events-auto focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none pointer-hover:group-hover/row:pointer-events-auto pointer-hover:group-hover/row:opacity-100 pointer-hover:hover:bg-accent"
        >
          <Columns2
            aria-hidden="true"
            className="size-3.5 text-muted-foreground"
          />
          <span>{besideLabel}</span>
        </button>
      ) : null}
    </div>
  );
}

/**
 * Bot 概览页「会话」切页：
 * - 上半区：固定首张主对话缩略图（`home` 档 `292×150`）+ 活跃会话缩略图（`active` 档 `220×136`）；
 * - 中部：搜索框 + 轻量单色「来源筛选」下拉菜单（聚合委派 Bot 纯名与自动化来源，零他家 Bot 头像）+ 勾选「包含已归档」；
 * - 下半区：安静会话按日期分组（先展示 6 条 + 精确「更早的 N 个」增量加载按钮），悬停/聚焦显示「放到旁边」。
 */
export function BotOverviewChatsTab({
  sessions,
  totalQuietCount,
  initialQuietCount = DEFAULT_INITIAL_QUIET_COUNT,
  quietPageSize = DEFAULT_QUIET_PAGE_SIZE,
  now,
  onOpenSession,
  onOpenBeside,
  onLoadMoreQuiet,
}: BotOverviewChatsTabProps) {
  const { locale, pick } = useI18n();
  const [query, setQuery] = useState('');
  const [includeArchived, setIncludeArchived] = useState(false);
  const [selectedOriginKey, setSelectedOriginKey] = useState<string | null>(
    null,
  );
  const [originMenuOpen, setOriginMenuOpen] = useState(false);
  const [visibleQuietLimit, setVisibleQuietLimit] = useState(initialQuietCount);
  const originTriggerRef = useRef<HTMLButtonElement | null>(null);
  const closeOriginMenuByPointerRef = useRef(false);

  const liveNow = useNow(now === undefined, 60_000);
  const bucketNow = now ?? liveNow;

  const { homeSession, activeSessions, quietSessions, archivedCount } = useMemo(
    () => partitionBotSessions(sessions, includeArchived),
    [sessions, includeArchived],
  );

  const originOptions = useMemo(
    () => collectOriginFilterOptions(sessions, includeArchived),
    [sessions, includeArchived],
  );

  // 选项归零卸载下拉菜单时同步收敛受控开关态，防止后续选项重新出现时意外自动弹出，并确保原生浏览器遮挡计数归零。
  if (originMenuOpen && originOptions.length === 0) {
    setOriginMenuOpen(false);
  }
  const effectiveOriginMenuOpen = originMenuOpen && originOptions.length > 0;
  useNativeBrowserOcclusion(effectiveOriginMenuOpen);

  /** 当取消勾选归档导致当前选中的来源项消失时自动清空来源过滤。 */
  const activeOriginOption = useMemo(
    () =>
      selectedOriginKey
        ? (originOptions.find((option) => option.key === selectedOriginKey) ??
          null)
        : null,
    [originOptions, selectedOriginKey],
  );
  const activeOriginKey = activeOriginOption?.key ?? null;

  const isFiltering = query.trim().length > 0 || activeOriginKey !== null;

  const filteredActive = useMemo(() => {
    if (!isFiltering) return [];
    const pool = homeSession
      ? [homeSession, ...activeSessions]
      : activeSessions;
    return pool.filter((item) =>
      matchesSessionFilter(item, query, activeOriginKey),
    );
  }, [activeOriginKey, activeSessions, homeSession, isFiltering, query]);

  const filteredQuiet = useMemo(() => {
    if (!isFiltering) return quietSessions;
    return quietSessions.filter((item) =>
      matchesSessionFilter(item, query, activeOriginKey),
    );
  }, [activeOriginKey, isFiltering, query, quietSessions]);

  const shownQuiet = useMemo(() => {
    const limit = Math.max(initialQuietCount, visibleQuietLimit);
    return filteredQuiet.slice(0, limit);
  }, [filteredQuiet, initialQuietCount, visibleQuietLimit]);

  const dateBuckets = useMemo(
    () => groupSessionsByDate(shownQuiet, bucketNow, locale),
    [bucketNow, locale, shownQuiet],
  );

  const unfilteredQuietTotal =
    !includeArchived && totalQuietCount !== undefined
      ? Math.max(totalQuietCount, quietSessions.length)
      : quietSessions.length;

  const totalQuietForCount = isFiltering
    ? filteredQuiet.length
    : unfilteredQuietTotal;
  const remainingQuietCount = Math.max(
    0,
    totalQuietForCount - shownQuiet.length,
  );

  const searchPlaceholderCount =
    activeOriginKey !== null
      ? filteredActive.length + filteredQuiet.length
      : (homeSession ? 1 : 0) + activeSessions.length + unfilteredQuietTotal;

  const hasAnySessions = sessions.length > 0;
  const botOriginOptions = originOptions.filter((opt) => opt.kind === 'bot');
  const workflowOriginOptions = originOptions.filter(
    (opt) => opt.kind === 'workflow',
  );

  const handleLoadEarlier = () => {
    setVisibleQuietLimit((prev) => prev + quietPageSize);
    onLoadMoreQuiet?.();
  };

  const handleClearFilters = () => {
    setQuery('');
    setSelectedOriginKey(null);
  };

  /** 清除按钮卸载前将焦点安全归还给来源筛选触发器，避免焦点跌回 document.body。 */
  const handleClearOrigin = () => {
    setSelectedOriginKey(null);
    originTriggerRef.current?.focus();
  };

  if (!hasAnySessions) {
    return (
      <div
        data-testid="bot-overview-chats-empty"
        className="flex flex-col items-center justify-center rounded-[var(--radius-paper)] bg-paper px-6 py-12 text-center shadow-[var(--paper-lift)]"
      >
        <MessageSquare
          aria-hidden="true"
          className="mb-2.5 size-6 text-muted-foreground"
        />
        <p className="text-sm font-medium text-foreground">
          {pick({ zh: '还没有会话', en: 'No sessions yet' })}
        </p>
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      {/* 上半区：横向固定主对话缩略图（home 292×150）+ 活跃会话缩略图（active 220×136） */}
      {homeSession || activeSessions.length > 0 ? (
        <section
          aria-label={pick({
            zh: '主对话与活跃会话',
            en: 'Home and active sessions',
          })}
          data-testid="bot-overview-active-strip"
          className="-mx-2 -mb-2 flex items-end gap-3.5 overflow-x-auto px-2 pt-2 pb-3"
        >
          {homeSession ? (
            <SessionThumbnailCard
              session={homeSession}
              size="home"
              onOpen={onOpenSession}
            />
          ) : null}
          {activeSessions.map((session) => (
            <SessionThumbnailCard
              key={session.id}
              session={session}
              size="active"
              onOpen={onOpenSession}
            />
          ))}
        </section>
      ) : null}

      {/* 中部：搜索框 + 轻量单色「来源筛选」下拉触发器（零他家 Bot 彩色头像）+ 「包含已归档」勾选 */}
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <div className="flex min-h-[40px] min-w-[200px] flex-1 items-center gap-2 rounded-[var(--radius-xl)] bg-paper px-3 py-1.5 shadow-[var(--paper-lift)] focus-within:ring-1 focus-within:ring-ring">
            <Search
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <input
              type="search"
              value={query}
              onChange={(event) => {
                setQuery(event.target.value);
              }}
              aria-label={pick({ zh: '搜索会话', en: 'Search sessions' })}
              placeholder={pick({
                zh: `搜索 ${searchPlaceholderCount} 个会话`,
                en:
                  searchPlaceholderCount === 1
                    ? 'Search 1 chat'
                    : `Search ${searchPlaceholderCount} chats`,
              })}
              className="min-w-[140px] flex-1 bg-transparent text-sm text-foreground placeholder:text-muted-foreground focus:outline-none"
            />

            {query ? (
              <button
                type="button"
                aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
                onClick={() => {
                  setQuery('');
                }}
                className="grid size-6 shrink-0 cursor-pointer place-items-center rounded-[var(--radius-sm)] text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground"
              >
                <X aria-hidden="true" className="size-3.5" />
              </button>
            ) : null}
          </div>

          {originOptions.length > 0 ? (
            <div
              data-slot="bot-overview-origin-filter-group"
              data-active={activeOriginOption ? 'true' : 'false'}
              className={cn(
                'inline-flex h-10 shrink-0 items-center overflow-hidden rounded-[var(--radius-xl)] transition-[background-color,box-shadow] duration-[120ms] ease-[var(--ease-out)]',
                activeOriginOption
                  ? 'bg-foreground/[0.09] text-foreground ring-1 ring-foreground/20 dark:bg-foreground/[0.13] dark:ring-foreground/25'
                  : 'bg-paper text-muted-foreground shadow-[var(--paper-lift)]',
                'has-[:focus-visible]:ring-1 has-[:focus-visible]:ring-ring',
              )}
            >
              <DropdownMenu
                open={effectiveOriginMenuOpen}
                onOpenChange={(nextOpen) => {
                  if (nextOpen) {
                    closeOriginMenuByPointerRef.current = false;
                  }
                  setOriginMenuOpen(nextOpen);
                }}
              >
                <DropdownMenuTrigger asChild>
                  <button
                    ref={originTriggerRef}
                    type="button"
                    data-testid="bot-overview-origin-filter"
                    className={cn(
                      'ello-press inline-flex h-full cursor-pointer items-center gap-1.5 px-3 text-xs font-medium transition-colors duration-[120ms] outline-none focus-visible:bg-foreground/[0.06]',
                      activeOriginOption
                        ? 'rounded-l-[var(--radius-xl)] pr-2.5 text-foreground hover:bg-foreground/[0.05]'
                        : 'rounded-[var(--radius-xl)] text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {activeOriginOption?.kind === 'workflow' ? (
                      <CalendarClock
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-foreground/75"
                      />
                    ) : activeOriginOption?.kind === 'bot' ? (
                      <CornerDownRight
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-foreground/75"
                      />
                    ) : (
                      <ListFilter
                        aria-hidden="true"
                        className="size-3.5 shrink-0 text-muted-foreground"
                      />
                    )}
                    <span className="max-w-[160px] truncate">
                      {activeOriginOption
                        ? pick({
                            zh: `来源：${activeOriginOption.label}`,
                            en: `Origin: ${activeOriginOption.label}`,
                          })
                        : pick({ zh: '来源：全部', en: 'Origin: All' })}
                    </span>
                    <ChevronDown
                      aria-hidden="true"
                      className="size-3.5 shrink-0 opacity-70"
                    />
                  </button>
                </DropdownMenuTrigger>

                <DropdownMenuContent
                  align="end"
                  className="w-[220px]"
                  onPointerDownOutside={() => {
                    closeOriginMenuByPointerRef.current = true;
                  }}
                  onCloseAutoFocus={(event) => {
                    if (closeOriginMenuByPointerRef.current) {
                      closeOriginMenuByPointerRef.current = false;
                      event.preventDefault();
                    }
                  }}
                >
                  <DropdownMenuRadioGroup
                    value={activeOriginKey ?? ALL_ORIGINS_RADIO_VALUE}
                    onValueChange={(nextValue) => {
                      setSelectedOriginKey(
                        nextValue === ALL_ORIGINS_RADIO_VALUE
                          ? null
                          : nextValue,
                      );
                    }}
                  >
                    <DropdownMenuRadioItem
                      value={ALL_ORIGINS_RADIO_VALUE}
                      data-testid="bot-overview-origin-option-all"
                      onPointerDown={() => {
                        closeOriginMenuByPointerRef.current = true;
                      }}
                      className="flex cursor-pointer items-center gap-2 text-xs"
                    >
                      <span className="min-w-0 flex-1 truncate">
                        {pick({ zh: '全部来源', en: 'All origins' })}
                      </span>
                    </DropdownMenuRadioItem>

                    {botOriginOptions.length > 0 ? (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuLabel className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                          {pick({ zh: '委派来源', en: 'Delegated from' })}
                        </DropdownMenuLabel>
                        {botOriginOptions.map((option) => (
                          <DropdownMenuRadioItem
                            key={option.key}
                            value={option.key}
                            data-testid={`bot-overview-origin-option-${option.key}`}
                            onPointerDown={() => {
                              closeOriginMenuByPointerRef.current = true;
                            }}
                            className="flex cursor-pointer items-center gap-2 text-xs"
                          >
                            <CornerDownRight
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground/75"
                            />
                            <span className="min-w-0 flex-1 truncate">
                              {option.label}
                            </span>
                            <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                              {option.count}
                            </span>
                          </DropdownMenuRadioItem>
                        ))}
                      </>
                    ) : null}

                    {workflowOriginOptions.length > 0 ? (
                      <>
                        <DropdownMenuSeparator />
                        <DropdownMenuLabel className="px-2 py-1 text-2xs font-medium text-muted-foreground">
                          {pick({ zh: '自动化', en: 'Automations' })}
                        </DropdownMenuLabel>
                        {workflowOriginOptions.map((option) => (
                          <DropdownMenuRadioItem
                            key={option.key}
                            value={option.key}
                            data-testid={`bot-overview-origin-option-${option.key}`}
                            onPointerDown={() => {
                              closeOriginMenuByPointerRef.current = true;
                            }}
                            className="flex cursor-pointer items-center gap-2 text-xs"
                          >
                            <CalendarClock
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground/75"
                            />
                            <span className="min-w-0 flex-1 truncate">
                              {option.label}
                            </span>
                            <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                              {option.count}
                            </span>
                          </DropdownMenuRadioItem>
                        ))}
                      </>
                    ) : null}
                  </DropdownMenuRadioGroup>
                </DropdownMenuContent>
              </DropdownMenu>

              {activeOriginOption ? (
                <>
                  <span
                    aria-hidden="true"
                    className="h-4 w-px shrink-0 bg-foreground/15"
                  />
                  <button
                    type="button"
                    data-testid="bot-overview-origin-filter-clear"
                    aria-label={pick({
                      zh: '清除来源筛选',
                      en: 'Clear origin filter',
                    })}
                    onClick={handleClearOrigin}
                    className="inline-flex h-full shrink-0 cursor-pointer items-center justify-center rounded-r-[var(--radius-xl)] px-2.5 text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] outline-none hover:bg-foreground/[0.08] hover:text-foreground focus-visible:bg-foreground/[0.06]"
                  >
                    <X aria-hidden="true" className="size-3.5" />
                  </button>
                </>
              ) : null}
            </div>
          ) : null}
        </div>

        {/* 次行：包含已归档勾选 + 筛选重置 */}
        <div className="flex flex-wrap items-center gap-2 px-0.5">
          <label className="inline-flex cursor-pointer items-center gap-1.5 text-xs text-muted-foreground select-none hover:text-foreground">
            <input
              type="checkbox"
              checked={includeArchived}
              onChange={(event) => {
                setIncludeArchived(event.target.checked);
              }}
              className="size-3.5 cursor-pointer rounded-[3px] accent-primary"
            />
            <span>
              {archivedCount > 0
                ? pick({
                    zh: `包含已归档 (${archivedCount})`,
                    en: `Include archived (${archivedCount})`,
                  })
                : pick({ zh: '包含已归档', en: 'Include archived' })}
            </span>
          </label>

          {isFiltering ? (
            <button
              type="button"
              onClick={handleClearFilters}
              className="ml-auto cursor-pointer rounded-[var(--radius-sm)] px-2 py-0.5 text-xs text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground"
            >
              {pick({ zh: '清除筛选', en: 'Clear filters' })}
            </button>
          ) : null}
        </div>
      </div>

      {/* 检索/筛选态命中的活跃会话区 */}
      {isFiltering && filteredActive.length > 0 ? (
        <section className="flex flex-col gap-0.5">
          <h2 className="px-2.5 pb-1 text-xs font-medium text-muted-foreground">
            {pick({ zh: '活跃会话', en: 'Active sessions' })}
          </h2>
          {filteredActive.map((session) => (
            <QuietSessionRow
              key={session.id}
              session={session}
              now={now}
              onOpenSession={onOpenSession}
              onOpenBeside={onOpenBeside}
            />
          ))}
        </section>
      ) : null}

      {/* 下半区：安静会话按日期分组 + 精确「更早的 N 个」增量加载 */}
      {dateBuckets.length > 0 ? (
        <div
          data-testid="bot-overview-quiet-list"
          className="flex flex-col gap-3"
        >
          {dateBuckets.map((bucket) => (
            <section key={bucket.key} className="flex flex-col gap-0.5">
              <h2 className="px-2.5 pb-1 text-xs font-medium text-muted-foreground">
                {bucket.label}
              </h2>
              {bucket.sessions.map((session) => (
                <QuietSessionRow
                  key={session.id}
                  session={session}
                  now={now}
                  onOpenSession={onOpenSession}
                  onOpenBeside={onOpenBeside}
                />
              ))}
            </section>
          ))}

          {remainingQuietCount > 0 ? (
            <div className="px-2.5 pt-0.5">
              <button
                type="button"
                data-testid="bot-overview-load-earlier"
                onClick={handleLoadEarlier}
                className="ello-press inline-flex h-8 cursor-pointer items-center rounded-[var(--radius-md)] px-2 text-xs font-medium text-muted-foreground tabular-nums transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground"
              >
                {pick({
                  zh: `更早的 ${remainingQuietCount} 个`,
                  en: `${remainingQuietCount} earlier`,
                })}
              </button>
            </div>
          ) : null}
        </div>
      ) : isFiltering && filteredActive.length === 0 ? (
        <div
          data-testid="bot-overview-filter-empty"
          className="flex flex-col items-center justify-center gap-2 rounded-[var(--radius-paper)] bg-paper px-6 py-10 text-center shadow-[var(--paper-lift)]"
        >
          <p className="text-sm text-muted-foreground">
            {pick({ zh: '没有匹配的会话', en: 'No matching sessions' })}
          </p>
          <button
            type="button"
            onClick={handleClearFilters}
            className="ello-press cursor-pointer rounded-[var(--radius-md)] bg-secondary px-3 py-1.5 text-xs font-medium text-secondary-foreground hover:bg-accent"
          >
            {pick({ zh: '清除筛选', en: 'Clear filters' })}
          </button>
        </div>
      ) : null}
    </div>
  );
}
