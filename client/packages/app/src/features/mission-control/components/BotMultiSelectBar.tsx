import { Check, ChevronDown, Search, Users, X } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type RefObject,
} from 'react';

import { computeVisibleActiveChipCount } from '../model/work-item-helpers';

import { BotAvatar } from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { pureBotName } from '@/features/workspace-panel';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, WorkItemView } from '@/lib/api';
import { cn } from '@/utils/cn';

const BRAILLE_FRAMES = [
  '⠋',
  '⠙',
  '⠹',
  '⠸',
  '⠼',
  '⠴',
  '⠦',
  '⠧',
  '⠇',
  '⠏',
] as const;

const CHIP_GAP_PX = 6;
const MORE_BTN_FALLBACK_WIDTH_PX = 64;

export interface BotLiveStats {
  bot: Bot;
  pureName: string;
  needsYouCount: number;
  runningCount: number;
  waitingCount: number;
  isActive: boolean;
}

export interface BotMultiSelectBarProps {
  bots: Bot[];
  allItems: readonly WorkItemView[];
  selectedBotIds: readonly string[];
  onToggleBot: (botId: string) => void;
  onClearBots: () => void;
  pickerOpen: boolean;
  onPickerOpenChange: (open: boolean) => void;
  pickerSearchInputRef?: RefObject<HTMLInputElement | null>;
}

function useBrailleFrame(enabled: boolean): string {
  const [idx, setIdx] = useState(0);

  useEffect(() => {
    if (!enabled) return;
    if (
      typeof window !== 'undefined' &&
      typeof window.matchMedia === 'function' &&
      window.matchMedia('(prefers-reduced-motion: reduce)').matches
    ) {
      return;
    }
    const timer = window.setInterval(() => {
      setIdx((prev) => (prev + 1) % BRAILLE_FRAMES.length);
    }, 95);
    return () => {
      window.clearInterval(timer);
    };
  }, [enabled]);

  return BRAILLE_FRAMES[idx] ?? '⠋';
}

function BotMiniAvatar({
  bot,
  pureName,
  size = 16,
  stacked = false,
}: {
  bot: Bot;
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
      className={stacked ? '-ml-1 ring-[1.5px] ring-card' : undefined}
    />
  );
}

/**
 * 9–15+ 常驻 Bot 零横滑多选筛选与活态信号条（§2.2）：
 * - 严禁 `overflow-x: auto` 平铺全部 Bot；
 * - 左：三态触发钮 + 可搜索纵向多选 Popover（`活跃中` 与 `其余常驻` 分节，连续勾选保持展开）；
 * - 右：`1px × 16px` 竖隔线 + ResizeObserver 按可用宽度动态铺满 Active-Only 活态微胶囊（绝不渲 idle，仅真实溢出时收敛 `+{K} 活跃`）。
 */
export function BotMultiSelectBar({
  bots,
  allItems,
  selectedBotIds,
  onToggleBot,
  onClearBots,
  pickerOpen,
  onPickerOpenChange,
  pickerSearchInputRef,
}: BotMultiSelectBarProps) {
  const { pick } = useI18n();
  const [searchQuery, setSearchQuery] = useState('');
  const localSearchRef = useRef<HTMLInputElement>(null);
  const searchRef = pickerSearchInputRef ?? localSearchRef;
  const activeAreaRef = useRef<HTMLDivElement>(null);
  const measureRefs = useRef<Map<string, HTMLSpanElement>>(new Map());
  const moreMeasureRef = useRef<HTMLSpanElement>(null);

  const selectedSet = useMemo(() => new Set(selectedBotIds), [selectedBotIds]);

  const botStats = useMemo<BotLiveStats[]>(() => {
    const counts = new Map<
      string,
      { needsYou: number; running: number; waiting: number }
    >();
    for (const item of allItems) {
      if (item.status === 'done' || item.status === 'cancelled') continue;
      const entry = counts.get(item.owner_bot_id) ?? {
        needsYou: 0,
        running: 0,
        waiting: 0,
      };
      if (item.status === 'needs_you' || item.pending_inbox_count > 0) {
        entry.needsYou += 1;
      } else if (item.status === 'in_progress') {
        entry.running += 1;
      } else if (item.status === 'waiting') {
        entry.waiting += 1;
      }
      counts.set(item.owner_bot_id, entry);
    }

    return bots.map((bot) => {
      const pureName = pureBotName(bot.name || bot.id);
      const stat = counts.get(bot.id) ?? {
        needsYou: 0,
        running: 0,
        waiting: 0,
      };
      return {
        bot,
        pureName,
        needsYouCount: stat.needsYou,
        runningCount: stat.running,
        waitingCount: stat.waiting,
        isActive: stat.needsYou > 0 || stat.running > 0,
      };
    });
  }, [allItems, bots]);

  const sortedActiveBots = useMemo(
    () =>
      botStats
        .filter((s) => s.isActive)
        .sort(
          (a, b) =>
            b.needsYouCount - a.needsYouCount ||
            b.runningCount - a.runningCount ||
            a.pureName.localeCompare(b.pureName),
        ),
    [botStats],
  );

  const otherBots = useMemo(
    () =>
      botStats
        .filter((s) => !s.isActive)
        .sort(
          (a, b) =>
            b.waitingCount - a.waitingCount ||
            a.pureName.localeCompare(b.pureName),
        ),
    [botStats],
  );

  const hasAnyRunning = useMemo(
    () => sortedActiveBots.some((s) => s.runningCount > 0),
    [sortedActiveBots],
  );
  const braille = useBrailleFrame(hasAnyRunning);

  const normalizedQuery = searchQuery.trim().toLowerCase();
  const filteredActiveBots = useMemo(() => {
    if (!normalizedQuery) return sortedActiveBots;
    return sortedActiveBots.filter((s) =>
      s.pureName.toLowerCase().includes(normalizedQuery),
    );
  }, [normalizedQuery, sortedActiveBots]);

  const filteredOtherBots = useMemo(() => {
    if (!normalizedQuery) return otherBots;
    return otherBots.filter((s) =>
      s.pureName.toLowerCase().includes(normalizedQuery),
    );
  }, [normalizedQuery, otherBots]);

  const selectedStats = useMemo(
    () => botStats.filter((s) => selectedSet.has(s.bot.id)),
    [botStats, selectedSet],
  );

  const [visibleChipCount, setVisibleChipCount] = useState(
    sortedActiveBots.length,
  );

  const recomputeVisibleChips = useCallback(() => {
    const area = activeAreaRef.current;
    if (!area || sortedActiveBots.length === 0) {
      setVisibleChipCount(sortedActiveBots.length);
      return;
    }
    const availableWidth = area.clientWidth;
    if (availableWidth <= 0) {
      setVisibleChipCount(sortedActiveBots.length);
      return;
    }
    const widths = sortedActiveBots.map((stat) => {
      const el = measureRefs.current.get(stat.bot.id);
      return el ? Math.ceil(el.getBoundingClientRect().width) : 96;
    });
    const moreWidth = moreMeasureRef.current
      ? Math.ceil(moreMeasureRef.current.getBoundingClientRect().width)
      : MORE_BTN_FALLBACK_WIDTH_PX;
    const next = computeVisibleActiveChipCount(
      widths,
      availableWidth,
      moreWidth,
      CHIP_GAP_PX,
    );
    setVisibleChipCount(next);
  }, [sortedActiveBots]);

  useLayoutEffect(() => {
    recomputeVisibleChips();
  }, [recomputeVisibleChips, selectedBotIds.length]);

  useEffect(() => {
    const area = activeAreaRef.current;
    if (!area || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(() => {
      recomputeVisibleChips();
    });
    observer.observe(area);
    return () => {
      observer.disconnect();
    };
  }, [recomputeVisibleChips]);

  const visibleActiveChips = sortedActiveBots.slice(0, visibleChipCount);
  const overflowActiveCount = Math.max(
    0,
    sortedActiveBots.length - visibleActiveChips.length,
  );

  useEffect(() => {
    if (!pickerOpen) {
      setSearchQuery('');
      return;
    }
    const raf = window.requestAnimationFrame(() => {
      searchRef.current?.focus();
    });
    return () => {
      window.cancelAnimationFrame(raf);
    };
  }, [pickerOpen, searchRef]);

  return (
    <div
      data-testid="mc-bot-bar"
      className="relative flex h-[40px] shrink-0 items-center gap-2 overflow-hidden border-b border-border bg-background px-3"
    >
      {/* Left: Searchable Multi-Select 9+ Bot Command Picker */}
      <div className="relative flex shrink-0 items-center">
        <Popover open={pickerOpen} onOpenChange={onPickerOpenChange}>
          <PopoverTrigger asChild>
            <button
              type="button"
              data-testid="mc-bot-picker-trigger"
              aria-expanded={pickerOpen}
              title={pick({
                zh: '按 B 键多选任意 Bot',
                en: 'Press B to multi-select bots',
              })}
              className={cn(
                'inline-flex h-[28px] items-center gap-1.5 rounded-[7px] border px-2 text-[12px] font-medium whitespace-nowrap transition-colors focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none',
                selectedStats.length > 0
                  ? 'border-[var(--ring)] bg-accent text-foreground'
                  : 'border-border bg-card text-foreground hover:border-[var(--input)] hover:bg-accent',
              )}
            >
              {selectedStats.length === 0 ? (
                <>
                  <Users
                    aria-hidden="true"
                    className="size-3.5 text-muted-foreground"
                  />
                  <span>{pick({ zh: '全部 Bots', en: 'All bots' })}</span>
                  <span className="font-mono text-[11px] text-muted-foreground tabular-nums">
                    {bots.length}
                  </span>
                  <ChevronDown
                    aria-hidden="true"
                    className="size-3 text-muted-foreground"
                  />
                </>
              ) : selectedStats.length === 1 && selectedStats[0] ? (
                <>
                  <BotMiniAvatar
                    bot={selectedStats[0].bot}
                    pureName={selectedStats[0].pureName}
                  />
                  <span className="max-w-[120px] truncate">
                    {selectedStats[0].pureName}
                  </span>
                </>
              ) : (
                <>
                  <span className="inline-flex items-center">
                    {selectedStats.slice(0, 3).map((stat, i) => (
                      <BotMiniAvatar
                        key={stat.bot.id}
                        bot={stat.bot}
                        pureName={stat.pureName}
                        stacked={i > 0}
                      />
                    ))}
                  </span>
                  <span className="tabular-nums">
                    {selectedStats.length} Bots
                  </span>
                </>
              )}
            </button>
          </PopoverTrigger>

          <PopoverContent
            align="start"
            sideOffset={6}
            data-testid="mc-bot-picker-popover"
            className="z-[65] flex max-h-[360px] w-[292px] flex-col overflow-hidden rounded-[10px] border border-border bg-popover p-0 shadow-popover"
          >
            {/* Sticky Search Input */}
            <div className="flex shrink-0 items-center gap-1.5 border-b border-border px-2.5 py-2">
              <Search
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <input
                ref={searchRef}
                type="text"
                value={searchQuery}
                onChange={(event) => {
                  setSearchQuery(event.target.value);
                }}
                placeholder={pick({
                  zh: `筛选 ${String(bots.length)} 个 Bot…`,
                  en: `Filter ${String(bots.length)} bots…`,
                })}
                aria-label={pick({
                  zh: `筛选 ${String(bots.length)} 个 Bot`,
                  en: `Filter ${String(bots.length)} bots`,
                })}
                data-testid="mc-bot-picker-search"
                className="min-w-0 flex-1 border-none bg-transparent text-[12px] text-foreground placeholder:text-muted-foreground focus:outline-none"
              />
              <kbd className="inline-flex h-[18px] min-w-[18px] shrink-0 items-center justify-center rounded-[4px] border border-border bg-muted px-1 font-mono text-[10px] text-muted-foreground">
                B
              </kbd>
            </div>

            {/* Scrollable Vertical Multi-Select List */}
            <div className="flex min-h-0 flex-1 flex-col gap-0.5 overflow-y-auto p-1.5">
              {/* Summary Row */}
              <div className="flex h-[28px] items-center justify-between rounded-[6px] px-2 text-[12px]">
                {selectedStats.length === 0 ? (
                  <>
                    <span className="font-medium text-foreground">
                      ✦ {pick({ zh: '全部 Bots', en: 'All bots' })} (
                      {bots.length})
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
                        zh: `已选 ${String(selectedStats.length)} 个 Bot`,
                        en: `${String(selectedStats.length)} bots selected`,
                      })}
                    </span>
                    <button
                      type="button"
                      data-testid="mc-bot-picker-clear-all"
                      onClick={onClearBots}
                      className="text-[11.5px] font-medium text-muted-foreground hover:text-foreground hover:underline"
                    >
                      {pick({ zh: '清空全部', en: 'Clear all' })}
                    </button>
                  </>
                )}
              </div>

              {/* Section 1: Active Bots */}
              {filteredActiveBots.length > 0 && (
                <>
                  <div className="px-2 pt-1.5 pb-0.5 text-[10.5px] font-semibold tracking-[0.02em] text-muted-foreground">
                    {pick({
                      zh: `活跃中 · ${String(filteredActiveBots.length)}`,
                      en: `Active · ${String(filteredActiveBots.length)}`,
                    })}
                  </div>
                  {filteredActiveBots.map((stat) => {
                    const checked = selectedSet.has(stat.bot.id);
                    return (
                      <button
                        key={stat.bot.id}
                        type="button"
                        role="option"
                        aria-selected={checked}
                        data-testid={`mc-bot-option-${stat.pureName}`}
                        onClick={() => {
                          onToggleBot(stat.bot.id);
                        }}
                        className={cn(
                          'flex h-[30px] w-full items-center gap-2 rounded-[6px] px-1.5 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent',
                          checked && 'bg-secondary',
                        )}
                      >
                        <span
                          aria-hidden="true"
                          className={cn(
                            'inline-flex size-[14px] shrink-0 items-center justify-center rounded-[4px] border transition-colors',
                            checked
                              ? 'border-primary bg-primary text-primary-foreground'
                              : 'border-[var(--input)] bg-transparent',
                          )}
                        >
                          {checked ? <Check className="size-2.5" /> : null}
                        </span>
                        <BotMiniAvatar
                          bot={stat.bot}
                          pureName={stat.pureName}
                          size={18}
                        />
                        <span className="min-w-0 flex-1 truncate">
                          {stat.pureName}
                          {stat.bot.paused || !stat.bot.enabled ? (
                            <span className="ml-1 text-[10.5px] text-muted-foreground">
                              ({pick({ zh: '已暂停', en: 'Paused' })})
                            </span>
                          ) : null}
                        </span>
                        {stat.needsYouCount > 0 ? (
                          <span className="shrink-0 text-[11px] font-medium text-warning tabular-nums">
                            {pick({
                              zh: `${String(stat.needsYouCount)} 项待拍板`,
                              en: `${String(stat.needsYouCount)} needs you`,
                            })}
                          </span>
                        ) : (
                          <span className="inline-flex shrink-0 items-center gap-1 text-[11px] text-muted-foreground tabular-nums">
                            <span
                              aria-hidden="true"
                              className="inline-block w-[10px] text-center font-mono text-[var(--status-running)]"
                            >
                              {braille}
                            </span>
                            <span>
                              {pick({
                                zh: `${String(stat.runningCount)} 运行中`,
                                en: `${String(stat.runningCount)} running`,
                              })}
                            </span>
                          </span>
                        )}
                      </button>
                    );
                  })}
                </>
              )}

              {/* Section 2: Remaining Resident Bots */}
              {filteredOtherBots.length > 0 && (
                <>
                  <div className="px-2 pt-2 pb-0.5 text-[10.5px] font-semibold tracking-[0.02em] text-muted-foreground">
                    {pick({
                      zh: `其余常驻 · ${String(filteredOtherBots.length)}`,
                      en: `Other resident · ${String(filteredOtherBots.length)}`,
                    })}
                  </div>
                  {filteredOtherBots.map((stat) => {
                    const checked = selectedSet.has(stat.bot.id);
                    return (
                      <button
                        key={stat.bot.id}
                        type="button"
                        role="option"
                        aria-selected={checked}
                        data-testid={`mc-bot-option-${stat.pureName}`}
                        onClick={() => {
                          onToggleBot(stat.bot.id);
                        }}
                        className={cn(
                          'flex h-[30px] w-full items-center gap-2 rounded-[6px] px-1.5 text-left text-[12.5px] text-foreground transition-colors hover:bg-accent',
                          checked && 'bg-secondary',
                        )}
                      >
                        <span
                          aria-hidden="true"
                          className={cn(
                            'inline-flex size-[14px] shrink-0 items-center justify-center rounded-[4px] border transition-colors',
                            checked
                              ? 'border-primary bg-primary text-primary-foreground'
                              : 'border-[var(--input)] bg-transparent',
                          )}
                        >
                          {checked ? <Check className="size-2.5" /> : null}
                        </span>
                        <BotMiniAvatar
                          bot={stat.bot}
                          pureName={stat.pureName}
                          size={18}
                        />
                        <span className="min-w-0 flex-1 truncate">
                          {stat.pureName}
                          {stat.bot.paused || !stat.bot.enabled ? (
                            <span className="ml-1 text-[10.5px] text-muted-foreground">
                              ({pick({ zh: '已暂停', en: 'Paused' })})
                            </span>
                          ) : null}
                        </span>
                        {stat.waitingCount > 0 ? (
                          <span className="shrink-0 text-[11px] text-muted-foreground tabular-nums">
                            {pick({
                              zh: `${String(stat.waitingCount)} 等待中`,
                              en: `${String(stat.waitingCount)} waiting`,
                            })}
                          </span>
                        ) : null}
                      </button>
                    );
                  })}
                </>
              )}

              {filteredActiveBots.length === 0 &&
                filteredOtherBots.length === 0 && (
                  <div className="px-2 py-4 text-center text-[12px] text-muted-foreground">
                    {pick({ zh: '无匹配 Bot', en: 'No matching bots' })}
                  </div>
                )}
            </div>
          </PopoverContent>
        </Popover>

        {/* Inline Clear Button when 1+ bots selected */}
        {selectedStats.length > 0 && (
          <button
            type="button"
            data-testid="mc-bot-trigger-clear"
            aria-label={pick({ zh: '清空 Bot 筛选', en: 'Clear bot filter' })}
            onClick={onClearBots}
            className="ml-1 inline-flex size-5 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
          >
            <X aria-hidden="true" className="size-3" />
          </button>
        )}
      </div>

      {/* Right: Dynamic ResizeObserver Active-Only Live Quick Chips (ZERO idle bots, ZERO horizontal scroll) */}
      {sortedActiveBots.length > 0 && (
        <>
          <span aria-hidden="true" className="h-4 w-px shrink-0 bg-border" />
          <div
            ref={activeAreaRef}
            data-testid="mc-active-bot-area"
            className="relative flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden"
          >
            <div
              data-testid="mc-active-bot-chips"
              className="flex min-w-0 items-center gap-1.5 overflow-hidden"
            >
              {visibleActiveChips.map((stat) => {
                const selected = selectedSet.has(stat.bot.id);
                return (
                  <button
                    key={stat.bot.id}
                    type="button"
                    aria-pressed={selected}
                    data-testid={`mc-active-chip-${stat.pureName}`}
                    onClick={() => {
                      onToggleBot(stat.bot.id);
                    }}
                    className={cn(
                      'inline-flex h-[26px] max-w-[160px] shrink-0 items-center gap-1.5 rounded-[7px] border pr-2 pl-1.5 text-[12px] whitespace-nowrap transition-colors focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none',
                      selected
                        ? 'border-[var(--ring)] bg-accent text-foreground'
                        : 'border-transparent bg-transparent text-foreground hover:border-border hover:bg-accent',
                    )}
                  >
                    <BotMiniAvatar bot={stat.bot} pureName={stat.pureName} />
                    <span className="truncate">{stat.pureName}</span>
                    {stat.needsYouCount > 0 ? (
                      <span className="shrink-0 text-[11px] font-medium text-warning tabular-nums">
                        {stat.needsYouCount}
                      </span>
                    ) : (
                      <span
                        aria-hidden="true"
                        className="shrink-0 font-mono text-[11px] text-[var(--status-running)]"
                      >
                        {braille}
                      </span>
                    )}
                  </button>
                );
              })}
            </div>

            {overflowActiveCount > 0 && (
              <button
                type="button"
                data-testid="mc-more-active-bots"
                onClick={() => {
                  onPickerOpenChange(true);
                }}
                className="ml-auto inline-flex h-6 shrink-0 items-center gap-1 rounded-[6px] border border-border bg-secondary px-2 text-[11px] font-medium whitespace-nowrap text-muted-foreground transition-colors hover:border-[var(--input)] hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
              >
                <span className="tabular-nums">
                  +{overflowActiveCount} {pick({ zh: '活跃', en: 'active' })}
                </span>
              </button>
            )}

            {/* Hidden measurement clones for exact ResizeObserver width calculation */}
            <div
              aria-hidden="true"
              className="pointer-events-none invisible absolute top-0 left-0 flex items-center gap-1.5 whitespace-nowrap"
            >
              {sortedActiveBots.map((stat) => (
                <span
                  key={stat.bot.id}
                  ref={(el) => {
                    if (el) measureRefs.current.set(stat.bot.id, el);
                    else measureRefs.current.delete(stat.bot.id);
                  }}
                  className="inline-flex h-[26px] max-w-[160px] shrink-0 items-center gap-1.5 rounded-[7px] border pr-2 pl-1.5 text-[12px]"
                >
                  <BotMiniAvatar bot={stat.bot} pureName={stat.pureName} />
                  <span className="truncate">{stat.pureName}</span>
                  <span className="shrink-0 font-mono text-[11px] tabular-nums">
                    {stat.needsYouCount > 0 ? stat.needsYouCount : '⠋'}
                  </span>
                </span>
              ))}
              <span
                ref={moreMeasureRef}
                className="inline-flex h-6 shrink-0 items-center gap-1 rounded-[6px] border px-2 text-[11px] font-medium tabular-nums"
              >
                +{sortedActiveBots.length} {pick({ zh: '活跃', en: 'active' })}
              </span>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
