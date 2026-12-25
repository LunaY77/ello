import { Check, ChevronDown, Search, Users, X } from 'lucide-react';
import {
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type RefObject,
} from 'react';

import type { MissionControlScope } from '../model/work-item-helpers';

import { computeBotLiveStats } from './mission-control-helpers';
import type {
  MissionControlBot,
  MissionControlItem,
} from './mission-control-types';

import { BotAvatar } from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { isImeComposingEvent } from '@/features/approvals';
import { useI18n } from '@/hooks/use-i18n';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { cn } from '@/utils/cn';

/**
 * 单排芯片与下拉选择器的唯一入口切换阈值：
 * - `bots.length <= 6`：仅渲染单排 Bot 筛选芯片（无重复下拉）；
 * - `bots.length > 6`：仅渲染单个多选下拉选择器（无下方重复芯片条）。
 */
export const INLINE_BOT_CHIP_LIMIT = 6;

/** 全站统一的静冷蓝运行呼吸圆点（`prefers-reduced-motion: reduce` 下自动停止呼吸动画）。 */
function RunningBreathDot({ className }: { className?: string }) {
  return (
    <span
      aria-hidden="true"
      data-slot="mc-running-breath-dot"
      className={cn(
        'inline-block size-1.5 shrink-0 animate-breathe rounded-full bg-running',
        className,
      )}
    />
  );
}

function FilterBotAvatar({
  bot,
  pureName,
  size = 16,
  stacked = false,
}: {
  bot: MissionControlBot;
  pureName: string;
  size?: 16 | 18;
  stacked?: boolean;
}) {
  return (
    <BotAvatar
      botId={bot.id}
      avatar={bot.avatar_ref}
      icon={bot.icon}
      color={bot.color}
      name={pureName}
      size={size === 16 ? '2xs' : 'xs'}
      className={stacked ? '-ml-1 ring-[1.5px] ring-paper' : undefined}
    />
  );
}

export interface MissionControlFilterBarProps {
  /** 当前可见活跃任务计数（实时显示于页标题右侧，与可见活跃行数 1:1 一致）。 */
  activeRootCount: number;
  /** 可选常驻 Bot 列表（已自动保留含活跃任务或已选中的已暂停 Bot）。 */
  bots: readonly MissionControlBot[];
  /** 全量已加载工作项（用于计算活态计数，不受当前单 Bot 过滤遮蔽）。 */
  allItems: readonly MissionControlItem[];
  selectedBotIds: readonly string[];
  onToggleBot: (botId: string) => void;
  onClearBots: () => void;
  pickerOpen: boolean;
  onPickerOpenChange: (open: boolean) => void;
  searchText: string;
  onSearchChange: (next: string) => void;
  scope: MissionControlScope;
  onScopeChange: (next: MissionControlScope) => void;
  searchInputRef?: RefObject<HTMLInputElement | null>;
  firstChipRef?: RefObject<HTMLButtonElement | null>;
  headingLevel?: 'h1' | 'h2';
}

/**
 * 全局任务页顶部筛选栏（零 `+ New Item`，Bot 筛选绝不双套叠加）：
 * - Bot 数量 `<= 6`：仅渲染单排可多选芯片（`全部` + 各 Bot 头像纯名 + 待处理数 / 静冷蓝呼吸点），绝不叠加下拉选择器；
 * - Bot 数量 `> 6`：仅在顶栏右侧渲染单个纵向可搜索多选下拉选择器（`B` 键呼出），绝不叠加第二行芯片条。
 */
export function MissionControlFilterBar({
  activeRootCount,
  bots,
  allItems,
  selectedBotIds,
  onToggleBot,
  onClearBots,
  pickerOpen,
  onPickerOpenChange,
  searchText,
  onSearchChange,
  scope,
  onScopeChange,
  searchInputRef,
  firstChipRef,
  headingLevel = 'h1',
}: MissionControlFilterBarProps) {
  const { pick } = useI18n();
  const [botSearchQuery, setBotSearchQuery] = useState('');
  const botTriggerRef = useRef<HTMLButtonElement>(null);
  const localSearchRef = useRef<HTMLInputElement>(null);
  const resolvedSearchRef = searchInputRef ?? localSearchRef;
  const popoverSearchRef = useRef<HTMLInputElement>(null);

  const useInlineChips = bots.length <= INLINE_BOT_CHIP_LIMIT;
  const effectivePickerOpen = !useInlineChips && pickerOpen;

  // Electron 原生 WebContentsView 遮挡协议：仅在下拉 Popover 真正开启时 +1，关闭或卸载对称归零
  useNativeBrowserOcclusion(effectivePickerOpen);

  const selectedSet = useMemo(() => new Set(selectedBotIds), [selectedBotIds]);

  const { allStats, activeBots, otherBots } = useMemo(
    () => computeBotLiveStats(bots, allItems),
    [allItems, bots],
  );

  // 单排芯片按活跃优先（needs_you -> running -> waiting -> 名称）稳定展示全部 <= 6 个 Bot
  const orderedInlineStats = useMemo(
    () => [...activeBots, ...otherBots],
    [activeBots, otherBots],
  );

  const selectedStats = useMemo(
    () => allStats.filter((stat) => selectedSet.has(stat.bot.id)),
    [allStats, selectedSet],
  );

  const normalizedBotQuery = botSearchQuery.trim().toLowerCase();
  const filteredActiveBots = useMemo(() => {
    if (!normalizedBotQuery) return activeBots;
    return activeBots.filter((stat) =>
      stat.pureName.toLowerCase().includes(normalizedBotQuery),
    );
  }, [activeBots, normalizedBotQuery]);

  const filteredOtherBots = useMemo(() => {
    if (!normalizedBotQuery) return otherBots;
    return otherBots.filter((stat) =>
      stat.pureName.toLowerCase().includes(normalizedBotQuery),
    );
  }, [normalizedBotQuery, otherBots]);

  useEffect(() => {
    if (!effectivePickerOpen) {
      setBotSearchQuery('');
      return;
    }
    const raf = window.requestAnimationFrame(() => {
      popoverSearchRef.current?.focus();
    });
    return () => {
      window.cancelAnimationFrame(raf);
    };
  }, [effectivePickerOpen]);

  const HeadingTag = headingLevel;
  const pageTitle = pick({ zh: '任务', en: 'Mission Control' });
  const countLabel = pick({
    zh: `${activeRootCount} 项任务`,
    en: activeRootCount === 1 ? '1 mission' : `${activeRootCount} missions`,
  });
  const searchPlaceholder = pick({ zh: '搜索事项…', en: 'Search items…' });
  const botPickerTooltip = pick({
    zh: '多选 Bot（快捷键 B）',
    en: 'Multi-select bots (press B)',
  });

  const handleSearchKeyDown = (event: ReactKeyboardEvent<HTMLInputElement>) => {
    if (event.key !== 'Escape') return;
    if (isImeComposingEvent(event.nativeEvent) || event.repeat) {
      event.stopPropagation();
      return;
    }
    event.preventDefault();
    event.stopPropagation();
    event.currentTarget.blur();
  };

  const handleClearBotsFromTrigger = () => {
    onClearBots();
    botTriggerRef.current?.focus();
  };

  const handleClearBotsFromPopover = () => {
    onClearBots();
    popoverSearchRef.current?.focus();
  };

  const handleClearSearch = () => {
    onSearchChange('');
    resolvedSearchRef.current?.focus();
  };

  return (
    <div data-testid="mc-filter-bar" className="flex flex-col gap-2">
      {/* 第 1 行：标题与计数 + 搜索 + 范围切换（仅 >6 个 Bot 时于此承载唯一 Bot 下拉选择器） */}
      <div className="flex min-h-[40px] flex-wrap items-center justify-between gap-x-3 gap-y-2">
        <div className="flex min-w-0 items-baseline gap-2.5">
          <HeadingTag
            data-testid="mc-title"
            className="truncate text-xl leading-[1.3] font-semibold tracking-[-0.015em] text-foreground"
          >
            {pageTitle}
          </HeadingTag>
          <span
            data-testid="mc-active-count"
            className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums"
          >
            {countLabel}
          </span>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          {/* 仅当 Bot 数量 > 6 时渲染唯一多选 Bot 下拉选择器 */}
          {!useInlineChips && (
            <div className="flex items-center">
              <Popover
                open={effectivePickerOpen}
                onOpenChange={onPickerOpenChange}
              >
                <Tooltip>
                  <TooltipTrigger asChild>
                    <PopoverTrigger asChild>
                      <button
                        ref={botTriggerRef}
                        type="button"
                        data-testid="mc-bot-trigger"
                        aria-expanded={effectivePickerOpen}
                        aria-haspopup="dialog"
                        className={cn(
                          'ello-press-subtle inline-flex h-[30px] items-center gap-1.5 rounded-[var(--radius-md)] bg-paper px-2.5 text-xs font-medium whitespace-nowrap text-foreground shadow-[var(--paper-lift)] transition-[background-color,box-shadow] duration-[150ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring',
                          selectedStats.length > 0
                            ? 'ring-1 ring-ring'
                            : 'pointer-hover:hover:bg-popover',
                        )}
                      >
                        {selectedStats.length === 0 ? (
                          <>
                            <Users
                              aria-hidden="true"
                              className="size-3.5 shrink-0 text-muted-foreground"
                            />
                            <span>
                              {pick({ zh: '全部 Bots', en: 'All bots' })}
                            </span>
                            <span className="font-mono text-2xs text-muted-foreground tabular-nums">
                              {bots.length}
                            </span>
                            <ChevronDown
                              aria-hidden="true"
                              className="size-3 shrink-0 text-muted-foreground"
                            />
                          </>
                        ) : selectedStats.length === 1 && selectedStats[0] ? (
                          <>
                            <FilterBotAvatar
                              bot={selectedStats[0].bot}
                              pureName={selectedStats[0].pureName}
                            />
                            <span className="max-w-[116px] truncate">
                              {selectedStats[0].pureName}
                            </span>
                          </>
                        ) : (
                          <>
                            <span className="inline-flex items-center">
                              {selectedStats.slice(0, 3).map((stat, idx) => (
                                <FilterBotAvatar
                                  key={stat.bot.id}
                                  bot={stat.bot}
                                  pureName={stat.pureName}
                                  stacked={idx > 0}
                                />
                              ))}
                            </span>
                            <span className="tabular-nums">
                              {pick({
                                zh: `${selectedStats.length} Bots`,
                                en: `${selectedStats.length} bots`,
                              })}
                            </span>
                          </>
                        )}
                      </button>
                    </PopoverTrigger>
                  </TooltipTrigger>
                  <TooltipContent side="bottom">
                    {botPickerTooltip}
                  </TooltipContent>
                </Tooltip>

                <PopoverContent
                  align="end"
                  sideOffset={6}
                  data-testid="mc-bot-popover"
                  onEscapeKeyDown={(event) => {
                    if (isImeComposingEvent(event) || event.repeat) {
                      event.preventDefault();
                    }
                  }}
                  className="z-[var(--z-overlay)] flex max-h-[360px] w-[292px] flex-col overflow-hidden rounded-[var(--radius-lg)] border border-border bg-popover p-0 shadow-md"
                >
                  {/* 顶部搜索框 */}
                  <div className="flex shrink-0 items-center gap-1.5 border-b border-border px-2.5 py-2">
                    <Search
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <input
                      ref={popoverSearchRef}
                      type="text"
                      value={botSearchQuery}
                      onChange={(event) => {
                        setBotSearchQuery(event.target.value);
                      }}
                      placeholder={pick({
                        zh: `筛选 ${bots.length} 个 Bot…`,
                        en: `Filter ${bots.length} bots…`,
                      })}
                      aria-label={pick({
                        zh: `筛选 ${bots.length} 个 Bot`,
                        en: `Filter ${bots.length} bots`,
                      })}
                      data-testid="mc-bot-popover-search"
                      className="min-w-0 flex-1 border-none bg-transparent text-xs text-foreground placeholder:text-muted-foreground focus:outline-none"
                    />
                    <kbd className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-[var(--radius-xs)] border border-foreground/12 bg-paper-inset px-1 font-mono text-2xs text-muted-foreground">
                      B
                    </kbd>
                  </div>

                  {/* 纵向多选列表（零横滑，连续勾选保持展开） */}
                  <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-x-hidden overflow-y-auto p-1.5">
                    <div className="flex h-[28px] items-center justify-between rounded-[var(--radius-sm)] px-2 text-xs">
                      {selectedStats.length === 0 ? (
                        <>
                          <span className="font-medium text-foreground">
                            {pick({
                              zh: `全部 Bots (${bots.length})`,
                              en: `All bots (${bots.length})`,
                            })}
                          </span>
                          <Check
                            aria-hidden="true"
                            className="size-3.5 text-muted-foreground"
                          />
                        </>
                      ) : (
                        <>
                          <span className="font-medium text-foreground tabular-nums">
                            {pick({
                              zh: `已选 ${selectedStats.length} 个 Bot`,
                              en: `${selectedStats.length} bots selected`,
                            })}
                          </span>
                          <button
                            type="button"
                            data-testid="mc-bot-popover-clear"
                            onClick={handleClearBotsFromPopover}
                            className="text-2xs font-medium text-muted-foreground transition-colors hover:text-foreground hover:underline"
                          >
                            {pick({ zh: '清空全部', en: 'Clear all' })}
                          </button>
                        </>
                      )}
                    </div>

                    {/* 分节 1：活跃中 */}
                    {filteredActiveBots.length > 0 ? (
                      <>
                        <div className="px-2 pt-1.5 pb-0.5 text-2xs font-semibold tracking-[0.02em] text-muted-foreground">
                          {pick({
                            zh: `活跃中 · ${filteredActiveBots.length}`,
                            en: `Active · ${filteredActiveBots.length}`,
                          })}
                        </div>
                        {filteredActiveBots.map((stat) => {
                          const checked = selectedSet.has(stat.bot.id);
                          const isPaused =
                            Boolean(stat.bot.paused) ||
                            stat.bot.enabled === false;
                          return (
                            <button
                              key={stat.bot.id}
                              type="button"
                              role="checkbox"
                              aria-checked={checked}
                              data-testid={`mc-bot-option-${stat.bot.id}`}
                              onClick={() => {
                                onToggleBot(stat.bot.id);
                              }}
                              className={cn(
                                'flex h-[30px] w-full items-center gap-2 rounded-[var(--radius-sm)] px-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent',
                                checked && 'bg-paper-inset',
                              )}
                            >
                              <span
                                aria-hidden="true"
                                className={cn(
                                  'inline-flex size-[14px] shrink-0 items-center justify-center rounded-[var(--radius-xs)] border transition-colors',
                                  checked
                                    ? 'border-primary bg-primary text-primary-foreground'
                                    : 'border-input bg-transparent',
                                )}
                              >
                                {checked ? (
                                  <Check className="size-2.5" />
                                ) : null}
                              </span>
                              <FilterBotAvatar
                                bot={stat.bot}
                                pureName={stat.pureName}
                                size={18}
                              />
                              <span className="min-w-0 flex-1 truncate">
                                {stat.pureName}
                                {isPaused ? (
                                  <span className="ml-1 text-2xs text-muted-foreground">
                                    ({pick({ zh: '已暂停', en: 'Paused' })})
                                  </span>
                                ) : null}
                              </span>
                              {stat.needsYouCount > 0 ? (
                                <span className="shrink-0 text-2xs font-medium text-warning tabular-nums">
                                  {pick({
                                    zh: `${stat.needsYouCount} 待处理`,
                                    en: `${stat.needsYouCount} needs you`,
                                  })}
                                </span>
                              ) : (
                                <span className="inline-flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground tabular-nums">
                                  <RunningBreathDot />
                                  <span>
                                    {pick({
                                      zh: `${stat.runningCount} 运行中`,
                                      en: `${stat.runningCount} running`,
                                    })}
                                  </span>
                                </span>
                              )}
                            </button>
                          );
                        })}
                      </>
                    ) : null}

                    {/* 分节 2：其余常驻 */}
                    {filteredOtherBots.length > 0 ? (
                      <>
                        <div className="px-2 pt-2 pb-0.5 text-2xs font-semibold tracking-[0.02em] text-muted-foreground">
                          {pick({
                            zh: `其余常驻 · ${filteredOtherBots.length}`,
                            en: `Other resident · ${filteredOtherBots.length}`,
                          })}
                        </div>
                        {filteredOtherBots.map((stat) => {
                          const checked = selectedSet.has(stat.bot.id);
                          const isPaused =
                            Boolean(stat.bot.paused) ||
                            stat.bot.enabled === false;
                          return (
                            <button
                              key={stat.bot.id}
                              type="button"
                              role="checkbox"
                              aria-checked={checked}
                              data-testid={`mc-bot-option-${stat.bot.id}`}
                              onClick={() => {
                                onToggleBot(stat.bot.id);
                              }}
                              className={cn(
                                'flex h-[30px] w-full items-center gap-2 rounded-[var(--radius-sm)] px-1.5 text-left text-xs text-foreground transition-colors hover:bg-accent',
                                checked && 'bg-paper-inset',
                              )}
                            >
                              <span
                                aria-hidden="true"
                                className={cn(
                                  'inline-flex size-[14px] shrink-0 items-center justify-center rounded-[var(--radius-xs)] border transition-colors',
                                  checked
                                    ? 'border-primary bg-primary text-primary-foreground'
                                    : 'border-input bg-transparent',
                                )}
                              >
                                {checked ? (
                                  <Check className="size-2.5" />
                                ) : null}
                              </span>
                              <FilterBotAvatar
                                bot={stat.bot}
                                pureName={stat.pureName}
                                size={18}
                              />
                              <span className="min-w-0 flex-1 truncate">
                                {stat.pureName}
                                {isPaused ? (
                                  <span className="ml-1 text-2xs text-muted-foreground">
                                    ({pick({ zh: '已暂停', en: 'Paused' })})
                                  </span>
                                ) : null}
                              </span>
                              {stat.waitingCount > 0 ? (
                                <span className="shrink-0 text-2xs text-muted-foreground tabular-nums">
                                  {pick({
                                    zh: `${stat.waitingCount} 等待中`,
                                    en: `${stat.waitingCount} waiting`,
                                  })}
                                </span>
                              ) : null}
                            </button>
                          );
                        })}
                      </>
                    ) : null}

                    {filteredActiveBots.length === 0 &&
                    filteredOtherBots.length === 0 ? (
                      <div className="px-2 py-4 text-center text-xs text-muted-foreground">
                        {pick({ zh: '无匹配 Bot', en: 'No matching bots' })}
                      </div>
                    ) : null}
                  </div>
                </PopoverContent>
              </Popover>

              {selectedStats.length > 0 ? (
                <button
                  type="button"
                  data-testid="mc-bot-clear"
                  aria-label={pick({
                    zh: '清空 Bot 筛选',
                    en: 'Clear bot filter',
                  })}
                  onClick={handleClearBotsFromTrigger}
                  className="ello-press ml-1 inline-flex size-6 items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground transition-colors hover:bg-foreground/[0.06] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <X aria-hidden="true" className="size-3" />
                </button>
              ) : null}
            </div>
          )}

          {/* 搜索框（/ 键聚焦，150ms 防抖） */}
          <div className="flex h-[30px] w-[136px] items-center gap-1.5 rounded-[var(--radius-md)] bg-paper px-2 text-xs text-muted-foreground shadow-[var(--paper-lift)] transition-shadow duration-[150ms] ease-[var(--ease-out)] focus-within:ring-1 focus-within:ring-ring @[780px]/mc-stage:w-[196px]">
            <Search
              aria-hidden="true"
              className="size-3.5 shrink-0 text-muted-foreground"
            />
            <input
              ref={resolvedSearchRef}
              type="text"
              value={searchText}
              onChange={(event) => {
                onSearchChange(event.target.value);
              }}
              onKeyDown={handleSearchKeyDown}
              placeholder={searchPlaceholder}
              aria-label={searchPlaceholder}
              data-testid="mc-search-input"
              className="min-w-0 flex-1 border-none bg-transparent text-xs text-foreground placeholder:text-muted-foreground focus:outline-none"
            />
            {searchText.length > 0 ? (
              <button
                type="button"
                data-testid="mc-search-clear"
                aria-label={pick({ zh: '清空搜索', en: 'Clear search' })}
                onClick={handleClearSearch}
                className="inline-flex size-4 shrink-0 items-center justify-center rounded text-muted-foreground transition-colors hover:text-foreground"
              >
                <X aria-hidden="true" className="size-3" />
              </button>
            ) : null}
          </div>

          {/* 范围分段器：活跃 / 全部 */}
          <div
            role="group"
            aria-label={pick({ zh: '范围筛选', en: 'Scope filter' })}
            data-testid="mc-scope-toggle"
            className="inline-flex h-[30px] items-center rounded-[var(--radius-md)] border border-foreground/12 bg-[color-mix(in_srgb,var(--foreground)_6.5%,var(--floor))] p-[2px]"
          >
            <button
              type="button"
              data-testid="mc-scope-active"
              aria-pressed={scope === 'active'}
              onClick={() => {
                onScopeChange('active');
              }}
              className={cn(
                'ello-press-subtle h-[24px] rounded-[var(--radius-sm)] px-2.5 text-2xs font-medium whitespace-nowrap transition-[background-color,color,box-shadow] duration-[150ms] ease-[var(--ease-out)]',
                scope === 'active'
                  ? 'bg-paper text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '活跃', en: 'Active' })}
            </button>
            <button
              type="button"
              data-testid="mc-scope-all"
              aria-pressed={scope === 'all'}
              onClick={() => {
                onScopeChange('all');
              }}
              className={cn(
                'ello-press-subtle h-[24px] rounded-[var(--radius-sm)] px-2.5 text-2xs font-medium whitespace-nowrap transition-[background-color,color,box-shadow] duration-[150ms] ease-[var(--ease-out)]',
                scope === 'all'
                  ? 'bg-paper text-foreground shadow-sm'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '全部', en: 'All' })}
            </button>
          </div>
        </div>
      </div>

      {/* 仅当 Bot 数量 <= 6 时渲染唯一单排 Bot 筛选芯片（绝不与下拉选择器并存） */}
      {useInlineChips && orderedInlineStats.length > 0 ? (
        <div
          role="group"
          aria-label={pick({ zh: '按 Bot 筛选', en: 'Filter by bot' })}
          data-testid="mc-live-strip"
          className="flex min-w-0 flex-wrap items-center gap-1.5"
        >
          <div
            data-testid="mc-live-chips"
            className="flex min-w-0 flex-wrap items-center gap-1.5"
          >
            <button
              type="button"
              aria-pressed={selectedSet.size === 0}
              data-testid="mc-bot-all-chip"
              onClick={onClearBots}
              className={cn(
                'ello-press-subtle inline-flex h-[26px] shrink-0 items-center gap-1 rounded-[var(--radius-sm)] border px-2 text-xs font-medium whitespace-nowrap transition-[background-color,border-color,box-shadow] duration-[150ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring',
                selectedSet.size === 0
                  ? 'border-ring bg-paper text-foreground shadow-[var(--paper-lift)]'
                  : 'border-transparent bg-transparent text-muted-foreground pointer-hover:hover:bg-foreground/[0.05] pointer-hover:hover:text-foreground',
              )}
            >
              <span>{pick({ zh: '全部', en: 'All' })}</span>
            </button>

            {orderedInlineStats.map((stat, idx) => {
              const selected = selectedSet.has(stat.bot.id);
              const isPaused =
                Boolean(stat.bot.paused) || stat.bot.enabled === false;
              return (
                <button
                  key={stat.bot.id}
                  ref={idx === 0 ? firstChipRef : undefined}
                  type="button"
                  aria-pressed={selected}
                  data-testid={`mc-live-chip-${stat.bot.id}`}
                  onClick={() => {
                    onToggleBot(stat.bot.id);
                  }}
                  className={cn(
                    'ello-press-subtle inline-flex h-[26px] max-w-[180px] shrink-0 items-center gap-1.5 rounded-[var(--radius-sm)] border pr-2 pl-1.5 text-xs whitespace-nowrap transition-[background-color,border-color,box-shadow] duration-[150ms] ease-[var(--ease-out)] focus-visible:outline-2 focus-visible:outline-ring',
                    selected
                      ? 'border-ring bg-paper text-foreground shadow-[var(--paper-lift)]'
                      : 'border-transparent bg-transparent text-foreground pointer-hover:hover:bg-foreground/[0.05]',
                  )}
                >
                  <FilterBotAvatar bot={stat.bot} pureName={stat.pureName} />
                  <span className="truncate">
                    {stat.pureName}
                    {isPaused ? (
                      <span className="ml-1 text-2xs text-muted-foreground">
                        ({pick({ zh: '已暂停', en: 'Paused' })})
                      </span>
                    ) : null}
                  </span>
                  {stat.needsYouCount > 0 ? (
                    <span className="shrink-0 font-mono text-2xs font-semibold text-warning tabular-nums">
                      {stat.needsYouCount}
                    </span>
                  ) : stat.runningCount > 0 ? (
                    <RunningBreathDot />
                  ) : null}
                </button>
              );
            })}
          </div>
        </div>
      ) : null}
    </div>
  );
}
