import {
  AlertCircle,
  BarChart3,
  Check,
  ChevronDown,
  Info,
  RotateCcw,
  RotateCw,
} from 'lucide-react';
import { useCallback, useMemo, useState, type CSSProperties } from 'react';

import {
  adaptSettingsUsageApiReport,
  createEmptySettingsUsageReport,
  formatCacheHitRate,
  formatTokenCount,
  formatUsd,
  formatWindowButtonLabel,
  formatWindowSummaryLabel,
  hasActiveSettingsUsageFilters,
  isSettingsUsageReportEmpty,
  resolveBotFilterOptions,
  sanitizeBotDisplayName,
  sanitizeNonNegativeInt,
  SETTINGS_USAGE_WINDOWS,
} from './settings-usage-helpers';
import type {
  SettingsUsageBreakdownTab,
  SettingsUsageRedesignProps,
  SettingsUsageReport,
  SettingsUsageTrendMetric,
  SettingsUsageWindow,
} from './settings-usage-types';
import { SettingsUsageActivityCard } from './SettingsUsageActivityCard';
import { SettingsUsageBreakdownRow } from './SettingsUsageBreakdownRow';
import { SettingsUsageLimitsCard } from './SettingsUsageLimitsCard';
import { SettingsUsageProviderMixCard } from './SettingsUsageProviderMixCard';
import { SettingsUsageTrendCard } from './SettingsUsageTrendCard';

import { BotAvatar, HarnessIcon } from '@/components/bot-avatar';
import { useRedesignI18n } from '@/components/layouts/redesign';
import { Button } from '@/components/ui/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { Skeleton } from '@/components/ui/skeleton';
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useNativeBrowserOcclusion } from '@/hooks/use-native-browser-occlusion';
import { HARNESS_ORDER, type HarnessId } from '@/lib/api';
import { HARNESS_UI_META } from '@/lib/composer';
import { cn } from '@/utils/cn';

/**
 * 本页局部防融边语义变量：
 * 100% 由全局语义 Token 通过 `color-mix()` 实时派生，零硬编码颜色字面量，
 * 确保暗色 `--paper` 内的 `--paper-inset` 卡片、进度条轨道与热力图空格均清晰可辨。
 */
const USAGE_SURFACE_STYLE = {
  '--usage-inset-border':
    'color-mix(in srgb, var(--foreground) 10%, transparent)',
  '--usage-track-bg':
    'color-mix(in srgb, var(--foreground) 8%, var(--paper-inset))',
  '--usage-seg-bg':
    'color-mix(in srgb, var(--foreground) 6%, var(--paper-inset))',
  '--usage-hm-empty-bg':
    'color-mix(in srgb, var(--foreground) 5.5%, var(--paper-inset))',
  '--usage-hm-empty-ring':
    'color-mix(in srgb, var(--foreground) 8%, transparent)',
} as CSSProperties;

/**
 * `Redesign/11-SettingsUsage` 设置内嵌宽屏「用量」分析页。
 *
 * 架构与视觉不变量：
 * 1. 彻底去除旧弹窗标题栏与关闭按钮，直接融入全高 `--paper` 纸面，居中读宽 `max-w-[960px]`；
 * 2. 100% 消费 `GET /v1/usage` 真实字段与四档时间窗（`24h | 7d | 30d | 90d`），严禁虚构不存在指标；
 * 3. 四层宽屏信息层次：4 卡核心 KPI → 每日趋势 & 按引擎分布/Token 构成 → 按模型/按日 & 按 Bot → 44 周热力图 & 并发/订阅限额；
 * 4. 基于 `@container/usage-page` 容器查询在 `< 740px` / `< 780px`（含 `720px` 窄屏）平滑折叠为 `2×2` KPI 与单列卡片，中英文零横向溢出。
 */
export function SettingsUsageRedesign({
  report: reportProp,
  apiReport,
  botAvatars,
  bots,
  window: controlledWindow,
  defaultWindow = '30d',
  onWindowChange,
  botFilter: controlledBotFilter,
  defaultBotFilter = 'all',
  onBotFilterChange,
  harnessFilter: controlledHarnessFilter,
  defaultHarnessFilter = 'all',
  onHarnessFilterChange,
  trendMetric: controlledTrendMetric,
  defaultTrendMetric = 'cost',
  onTrendMetricChange,
  breakdownTab: controlledBreakdownTab,
  defaultBreakdownTab = 'model',
  onBreakdownTabChange,
  loading = false,
  refreshing = false,
  error = null,
  onRefresh,
  onRetry,
  onResetFilters,
  embeddedInShell = false,
  className,
}: SettingsUsageRedesignProps) {
  const { locale, t, pick } = useRedesignI18n();

  const [uncontrolledWindow, setUncontrolledWindow] =
    useState<SettingsUsageWindow>(defaultWindow);
  const [uncontrolledBotFilter, setUncontrolledBotFilter] =
    useState<string>(defaultBotFilter);
  const [uncontrolledHarnessFilter, setUncontrolledHarnessFilter] = useState<
    HarnessId | 'all'
  >(defaultHarnessFilter);
  const [uncontrolledTrendMetric, setUncontrolledTrendMetric] =
    useState<SettingsUsageTrendMetric>(defaultTrendMetric);
  const [uncontrolledBreakdownTab, setUncontrolledBreakdownTab] =
    useState<SettingsUsageBreakdownTab>(defaultBreakdownTab);
  const [botMenuOpen, setBotMenuOpen] = useState(false);
  const [harnessMenuOpen, setHarnessMenuOpen] = useState(false);

  // 对称维护 Electron 原生 WebContentsView 遮罩避让计数，确保下拉浮层不被原生浏览器视口遮挡
  useNativeBrowserOcclusion(botMenuOpen);
  useNativeBrowserOcclusion(harnessMenuOpen);

  const activeWindow = controlledWindow ?? uncontrolledWindow;
  const activeBotFilter = controlledBotFilter ?? uncontrolledBotFilter;
  const activeHarnessFilter =
    controlledHarnessFilter ?? uncontrolledHarnessFilter;
  const activeTrendMetric = controlledTrendMetric ?? uncontrolledTrendMetric;
  const activeBreakdownTab = controlledBreakdownTab ?? uncontrolledBreakdownTab;

  const handleWindowChange = useCallback(
    (next: SettingsUsageWindow) => {
      if (controlledWindow === undefined) {
        setUncontrolledWindow(next);
      }
      onWindowChange?.(next);
    },
    [controlledWindow, onWindowChange],
  );

  const handleBotFilterChange = useCallback(
    (next: string) => {
      if (controlledBotFilter === undefined) {
        setUncontrolledBotFilter(next);
      }
      onBotFilterChange?.(next);
    },
    [controlledBotFilter, onBotFilterChange],
  );

  const handleHarnessFilterChange = useCallback(
    (next: HarnessId | 'all') => {
      if (controlledHarnessFilter === undefined) {
        setUncontrolledHarnessFilter(next);
      }
      onHarnessFilterChange?.(next);
    },
    [controlledHarnessFilter, onHarnessFilterChange],
  );

  const handleTrendMetricChange = useCallback(
    (next: SettingsUsageTrendMetric) => {
      if (controlledTrendMetric === undefined) {
        setUncontrolledTrendMetric(next);
      }
      onTrendMetricChange?.(next);
    },
    [controlledTrendMetric, onTrendMetricChange],
  );

  const handleBreakdownTabChange = useCallback(
    (next: SettingsUsageBreakdownTab) => {
      if (controlledBreakdownTab === undefined) {
        setUncontrolledBreakdownTab(next);
      }
      onBreakdownTabChange?.(next);
    },
    [controlledBreakdownTab, onBreakdownTabChange],
  );

  const handleResetFilters = useCallback(() => {
    if (controlledWindow === undefined) setUncontrolledWindow('30d');
    if (controlledBotFilter === undefined) setUncontrolledBotFilter('all');
    if (controlledHarnessFilter === undefined)
      setUncontrolledHarnessFilter('all');
    onWindowChange?.('30d');
    onBotFilterChange?.('all');
    onHarnessFilterChange?.('all');
    onResetFilters?.();
  }, [
    controlledBotFilter,
    controlledHarnessFilter,
    controlledWindow,
    onBotFilterChange,
    onHarnessFilterChange,
    onResetFilters,
    onWindowChange,
  ]);

  const resolvedReport = useMemo<SettingsUsageReport>(() => {
    if (reportProp) return reportProp;
    if (apiReport) {
      return adaptSettingsUsageApiReport(apiReport, { botAvatars });
    }
    return createEmptySettingsUsageReport(activeWindow);
  }, [activeWindow, apiReport, botAvatars, reportProp]);

  const botOptions = useMemo(
    () => resolveBotFilterOptions(bots, resolvedReport.byBot),
    [bots, resolvedReport.byBot],
  );

  const selectedBotOption = botOptions.find((b) => b.id === activeBotFilter);
  const botTriggerLabel =
    activeBotFilter === 'all'
      ? t('usage.allBots')
      : sanitizeBotDisplayName(
          selectedBotOption?.name ?? activeBotFilter,
          activeBotFilter,
        );

  const harnessTriggerLabel =
    activeHarnessFilter === 'all'
      ? t('usage.allHarnesses')
      : pick(HARNESS_UI_META[activeHarnessFilter].label);

  const isEmpty =
    !loading && !error && isSettingsUsageReportEmpty(resolvedReport);
  const filtersActive = hasActiveSettingsUsageFilters({
    window: activeWindow,
    botFilter: activeBotFilter,
    harnessFilter: activeHarnessFilter,
  });

  const safeTotalSessions = sanitizeNonNegativeInt(
    resolvedReport.totalSessions,
  );
  const safeTotalRuns = sanitizeNonNegativeInt(resolvedReport.totalRuns);

  const windowSummaryText = formatWindowSummaryLabel(activeWindow, locale);
  const subtitleText = loading
    ? pick({ zh: '正在加载用量数据…', en: 'Loading usage telemetry…' })
    : error
      ? windowSummaryText
      : `${windowSummaryText} · ${t('usage.sessionsCount', { n: safeTotalSessions })}`;

  const cacheHitRateText = formatCacheHitRate(
    resolvedReport.tokens.input,
    resolvedReport.tokens.cacheRead,
    resolvedReport.tokens.cacheWrite,
  );

  const sessionsUnitLabel = pick({ zh: '次会话', en: 'sessions' });
  const runsCountLabel =
    locale === 'en'
      ? `${safeTotalRuns} ${safeTotalRuns === 1 ? 'run' : 'runs'}`
      : `${safeTotalRuns} 次运行`;

  const inputOutputSubText =
    locale === 'en'
      ? `In ${formatTokenCount(resolvedReport.tokens.input)} · Out ${formatTokenCount(resolvedReport.tokens.output)}`
      : `输入 ${formatTokenCount(resolvedReport.tokens.input)} · 输出 ${formatTokenCount(resolvedReport.tokens.output)}`;

  const cacheDetailSubText =
    locale === 'en'
      ? `Read ${formatTokenCount(resolvedReport.tokens.cacheRead)} · Write ${formatTokenCount(resolvedReport.tokens.cacheWrite)}`
      : `命中 ${formatTokenCount(resolvedReport.tokens.cacheRead)} · 写入 ${formatTokenCount(resolvedReport.tokens.cacheWrite)}`;

  const content = (
    <div
      style={USAGE_SURFACE_STYLE}
      data-testid="settings-usage-redesign"
      className={cn(
        '@container/usage-page flex min-h-0 w-full flex-1 flex-col bg-paper text-foreground',
        !embeddedInShell &&
          'overflow-hidden rounded-[var(--radius-paper)] shadow-[var(--paper-lift)]',
        className,
      )}
    >
      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-5 @[740px]/usage-page:px-7 @[740px]/usage-page:py-6">
        <div className="mx-auto flex w-full max-w-[960px] flex-col gap-3.5">
          {/* 顶栏控制条：标题 + 实时范围汇总 + Bot 筛选 + 引擎筛选 + 四档真实时间窗 + 刷新 */}
          <header className="flex flex-wrap items-center justify-between gap-x-3 gap-y-2.5">
            <div className="flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
              <h1 className="text-[18px] leading-[1.3] font-semibold tracking-[-0.02em] text-foreground">
                {t('usage.title')}
              </h1>
              <span
                data-testid="settings-usage-subtitle"
                className="text-[12px] text-muted-foreground tabular-nums"
              >
                {subtitleText}
              </span>
            </div>

            <div className="flex max-w-full flex-wrap items-center gap-[7px]">
              {/* Bot 筛选下拉（纯名零 @，受控接入原生浏览器遮挡避让） */}
              <DropdownMenu open={botMenuOpen} onOpenChange={setBotMenuOpen}>
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    data-testid="settings-usage-bot-filter"
                    aria-label={`${t('usage.filterBot')}: ${botTriggerLabel}`}
                    className="ello-press-subtle inline-flex h-[29px] max-w-[168px] items-center gap-1.5 rounded-[7px] border border-[var(--usage-inset-border)] bg-paper-inset px-2.5 text-[12px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.06]"
                  >
                    <span className="truncate">{botTriggerLabel}</span>
                    <ChevronDown
                      aria-hidden="true"
                      className="size-3 shrink-0 text-muted-foreground"
                    />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="min-w-[180px]">
                  <DropdownMenuItem
                    onSelect={() => {
                      handleBotFilterChange('all');
                    }}
                    className="justify-between text-[12px]"
                  >
                    <span>{t('usage.allBots')}</span>
                    {activeBotFilter === 'all' ? (
                      <Check
                        aria-hidden="true"
                        className="size-3.5 text-primary"
                      />
                    ) : null}
                  </DropdownMenuItem>
                  {botOptions.map((bot) => (
                    <DropdownMenuItem
                      key={bot.id}
                      onSelect={() => {
                        handleBotFilterChange(bot.id);
                      }}
                      className="justify-between gap-2 text-[12px]"
                    >
                      <span className="flex min-w-0 items-center gap-1.5">
                        <BotAvatar
                          botId={bot.id}
                          avatar={bot.avatar}
                          name={bot.name}
                          size="2xs"
                        />
                        <span className="truncate">{bot.name}</span>
                      </span>
                      {activeBotFilter === bot.id ? (
                        <Check
                          aria-hidden="true"
                          className="size-3.5 shrink-0 text-primary"
                        />
                      ) : null}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>

              {/* 引擎筛选下拉（受控接入原生浏览器遮挡避让） */}
              <DropdownMenu
                open={harnessMenuOpen}
                onOpenChange={setHarnessMenuOpen}
              >
                <DropdownMenuTrigger asChild>
                  <button
                    type="button"
                    data-testid="settings-usage-harness-filter"
                    aria-label={`${t('usage.filterHarness')}: ${harnessTriggerLabel}`}
                    className="ello-press-subtle inline-flex h-[29px] max-w-[168px] items-center gap-1.5 rounded-[7px] border border-[var(--usage-inset-border)] bg-paper-inset px-2.5 text-[12px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.06]"
                  >
                    <span className="truncate">{harnessTriggerLabel}</span>
                    <ChevronDown
                      aria-hidden="true"
                      className="size-3 shrink-0 text-muted-foreground"
                    />
                  </button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end" className="min-w-[180px]">
                  <DropdownMenuItem
                    onSelect={() => {
                      handleHarnessFilterChange('all');
                    }}
                    className="justify-between text-[12px]"
                  >
                    <span>{t('usage.allHarnesses')}</span>
                    {activeHarnessFilter === 'all' ? (
                      <Check
                        aria-hidden="true"
                        className="size-3.5 text-primary"
                      />
                    ) : null}
                  </DropdownMenuItem>
                  {HARNESS_ORDER.map((hid) => (
                    <DropdownMenuItem
                      key={hid}
                      onSelect={() => {
                        handleHarnessFilterChange(hid);
                      }}
                      className="justify-between gap-2 text-[12px]"
                    >
                      <span className="flex min-w-0 items-center gap-1.5">
                        <HarnessIcon engine={hid} size={13} />
                        <span className="truncate">
                          {pick(HARNESS_UI_META[hid].label)}
                        </span>
                      </span>
                      {activeHarnessFilter === hid ? (
                        <Check
                          aria-hidden="true"
                          className="size-3.5 shrink-0 text-primary"
                        />
                      ) : null}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuContent>
              </DropdownMenu>

              {/* 真实四档时间窗分段（24h | 7d | 30d | 90d） */}
              <div
                role="group"
                data-testid="settings-usage-window-group"
                aria-label={pick({ zh: '时间范围', en: 'Time range' })}
                className="inline-flex h-[29px] items-center rounded-[7px] border border-[var(--usage-inset-border)] bg-paper-inset p-[2px]"
              >
                {SETTINGS_USAGE_WINDOWS.map((win) => {
                  const selected = activeWindow === win;
                  return (
                    <button
                      key={win}
                      type="button"
                      data-testid={`settings-usage-window-${win}`}
                      aria-pressed={selected}
                      onClick={() => {
                        handleWindowChange(win);
                      }}
                      className={cn(
                        'ello-press-subtle inline-flex h-[23px] items-center rounded-[5px] px-[9px] text-[11.5px] font-medium whitespace-nowrap tabular-nums transition-colors duration-[120ms]',
                        selected
                          ? 'bg-paper text-foreground shadow-sm'
                          : 'text-muted-foreground hover:text-foreground',
                      )}
                    >
                      {formatWindowButtonLabel(win, locale)}
                    </button>
                  );
                })}
              </div>

              {/* 刷新按钮（带旋转加载态） */}
              <Tooltip>
                <TooltipTrigger asChild>
                  <button
                    type="button"
                    data-testid="settings-usage-refresh"
                    aria-label={t('usage.refresh')}
                    aria-busy={refreshing || undefined}
                    disabled={refreshing}
                    onClick={() => {
                      onRefresh?.();
                    }}
                    className="ello-press inline-flex size-[29px] shrink-0 items-center justify-center rounded-[7px] border border-[var(--usage-inset-border)] bg-paper-inset text-muted-foreground transition-colors duration-[120ms] hover:bg-foreground/[0.06] hover:text-foreground disabled:pointer-events-none disabled:opacity-60"
                  >
                    <RotateCw
                      aria-hidden="true"
                      className={cn(
                        'size-[13.5px]',
                        refreshing && 'animate-spin motion-reduce:animate-none',
                      )}
                    />
                  </button>
                </TooltipTrigger>
                <TooltipContent side="bottom">
                  {t('usage.refresh')}
                </TooltipContent>
              </Tooltip>
            </div>
          </header>

          {/* 报错恢复态 */}
          {error ? (
            <section
              role="alert"
              data-testid="settings-usage-error"
              className="flex flex-col items-center justify-center gap-2.5 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-6 py-14 text-center"
            >
              <AlertCircle
                aria-hidden="true"
                className="size-5 text-destructive"
              />
              <h2 className="text-[14px] font-semibold text-foreground">
                {t('usage.errorTitle')}
              </h2>
              <p className="max-w-md text-[12px] text-muted-foreground">
                {error}
              </p>
              <Button
                type="button"
                variant="outline"
                size="sm"
                data-testid="settings-usage-retry"
                onClick={() => {
                  (onRetry ?? onRefresh)?.();
                }}
                className="mt-1 gap-1.5"
              >
                <RotateCcw aria-hidden="true" className="size-3.5" />
                <span>{pick({ zh: '重试', en: 'Retry' })}</span>
              </Button>
            </section>
          ) : loading ? (
            /* 加载骨架态（精确对齐 4 层高度，避免载入跳动） */
            <div
              role="status"
              data-testid="settings-usage-loading"
              aria-busy="true"
              aria-label={pick({ zh: '正在加载用量数据', en: 'Loading usage' })}
              className="flex flex-col gap-3.5"
            >
              <div className="grid grid-cols-2 gap-2.5 @[740px]/usage-page:grid-cols-4">
                {[0, 1, 2, 3].map((idx) => (
                  <div
                    key={idx}
                    className="flex flex-col gap-2 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[14px] py-[12px]"
                  >
                    <Skeleton className="h-3.5 w-20 animate-shimmer bg-foreground/[0.08]" />
                    <Skeleton className="h-6 w-24 animate-shimmer bg-foreground/[0.10]" />
                    <Skeleton className="h-3 w-32 animate-shimmer bg-foreground/[0.07]" />
                  </div>
                ))}
              </div>

              <div className="grid grid-cols-1 gap-2.5 @[780px]/usage-page:grid-cols-[minmax(0,1.52fr)_minmax(0,1fr)]">
                <div className="rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset p-4">
                  <Skeleton className="mb-3 h-4 w-36 animate-shimmer bg-foreground/[0.08]" />
                  <Skeleton className="h-[160px] w-full animate-shimmer rounded-[8px] bg-foreground/[0.07]" />
                </div>
                <div className="flex flex-col gap-3 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset p-4">
                  <Skeleton className="h-4 w-28 animate-shimmer bg-foreground/[0.08]" />
                  <Skeleton className="h-7 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="h-7 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="mt-2 h-14 w-full animate-shimmer bg-foreground/[0.07]" />
                </div>
              </div>

              <div className="grid grid-cols-1 gap-2.5 @[780px]/usage-page:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
                <div className="flex flex-col gap-2.5 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset p-4">
                  <Skeleton className="h-4 w-28 animate-shimmer bg-foreground/[0.08]" />
                  <Skeleton className="h-8 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="h-8 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="h-8 w-full animate-shimmer bg-foreground/[0.07]" />
                </div>
                <div className="flex flex-col gap-2.5 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset p-4">
                  <Skeleton className="h-4 w-28 animate-shimmer bg-foreground/[0.08]" />
                  <Skeleton className="h-7 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="h-7 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="h-7 w-full animate-shimmer bg-foreground/[0.07]" />
                </div>
              </div>

              <div className="grid grid-cols-1 gap-2.5 @[780px]/usage-page:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
                <div className="rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset p-4">
                  <Skeleton className="mb-3 h-4 w-36 animate-shimmer bg-foreground/[0.08]" />
                  <Skeleton className="h-[104px] w-full animate-shimmer rounded-[8px] bg-foreground/[0.07]" />
                </div>
                <div className="flex flex-col gap-3 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset p-4">
                  <Skeleton className="h-4 w-32 animate-shimmer bg-foreground/[0.08]" />
                  <Skeleton className="h-10 w-full animate-shimmer bg-foreground/[0.07]" />
                  <Skeleton className="h-10 w-full animate-shimmer bg-foreground/[0.07]" />
                </div>
              </div>
            </div>
          ) : isEmpty ? (
            /* 零用量空态 / 筛选无结果空态（保留实时 limits 面板） */
            <div className="flex flex-col gap-3.5">
              <section
                data-testid="settings-usage-empty"
                aria-label={t('usage.emptyTitle')}
                className="flex flex-col items-center justify-center gap-2 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-6 py-14 text-center"
              >
                <BarChart3
                  aria-hidden="true"
                  className="size-5 text-muted-foreground"
                />
                <h2 className="text-[14px] font-semibold text-foreground">
                  {filtersActive
                    ? t('usage.emptyTitle')
                    : pick({
                        zh: '暂无用量记录',
                        en: 'No usage recorded yet',
                      })}
                </h2>
                <p className="max-w-sm text-[12px] text-muted-foreground">
                  {filtersActive
                    ? t('usage.emptyDesc')
                    : pick({
                        zh: '与 Bot 开始对话或运行任务后，这里会自动汇总 Token、估算费用与活跃度。',
                        en: 'Start a conversation or run a task with a bot to see tokens, estimated cost, and activity here.',
                      })}
                </p>
                {filtersActive ? (
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    data-testid="settings-usage-reset-filters"
                    onClick={handleResetFilters}
                    className="mt-1.5"
                  >
                    {t('usage.resetFilters')}
                  </Button>
                ) : null}
              </section>

              {resolvedReport.limits.length > 0 ? (
                <SettingsUsageLimitsCard limits={resolvedReport.limits} />
              ) : null}
            </div>
          ) : (
            /* 完整 4 层宽屏数据分析区 */
            <>
              {/* 第 1 层：4 卡核心 KPI 行 */}
              <div
                data-testid="settings-usage-kpi-grid"
                className="grid grid-cols-2 gap-2.5 @[740px]/usage-page:grid-cols-4"
              >
                {/* KPI 1: 总 Tokens */}
                <section
                  aria-label={pick({ zh: '总 Tokens', en: 'Total tokens' })}
                  className="flex min-w-0 flex-col gap-1 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[14px] py-[12px]"
                >
                  <h2 className="text-[11.5px] font-medium text-muted-foreground">
                    {pick({ zh: '总 Tokens', en: 'Total tokens' })}
                  </h2>
                  <div
                    data-testid="settings-usage-kpi-tokens"
                    className="font-mono text-[22px] leading-[1.15] font-semibold tracking-[-0.02em] text-foreground tabular-nums"
                  >
                    {formatTokenCount(resolvedReport.tokens.total)}
                  </div>
                  <div className="truncate text-[11px] text-muted-foreground tabular-nums">
                    {inputOutputSubText}
                  </div>
                </section>

                {/* KPI 2: 参考估算费用 */}
                <section
                  aria-label={pick({ zh: '参考估算费用', en: 'Est. cost' })}
                  className="flex min-w-0 flex-col gap-1 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[14px] py-[12px]"
                >
                  <div className="flex items-center gap-1.5">
                    <h2 className="truncate text-[11.5px] font-medium text-muted-foreground">
                      {pick({ zh: '参考估算费用', en: 'Est. cost' })}
                    </h2>
                    <Tooltip>
                      <TooltipTrigger asChild>
                        <button
                          type="button"
                          data-testid="settings-usage-cost-info"
                          aria-label={t('usage.apiEstimate')}
                          className="inline-flex shrink-0 items-center justify-center rounded-[4px] text-muted-foreground transition-colors duration-[120ms] hover:text-foreground"
                        >
                          <Info aria-hidden="true" className="size-3" />
                        </button>
                      </TooltipTrigger>
                      <TooltipContent side="bottom" className="max-w-60">
                        {t('usage.apiEstimateTip')}
                      </TooltipContent>
                    </Tooltip>
                  </div>
                  <div
                    data-testid="settings-usage-kpi-cost"
                    className="font-mono text-[22px] leading-[1.15] font-semibold tracking-[-0.02em] text-foreground tabular-nums"
                  >
                    {formatUsd(resolvedReport.netSpendUsd)}
                  </div>
                  <div className="truncate text-[11px] text-muted-foreground tabular-nums">
                    <span>{t('usage.cacheSavings')} </span>
                    <span className="font-medium text-success">
                      {formatUsd(resolvedReport.cacheSavingsUsd)}
                    </span>
                  </div>
                </section>

                {/* KPI 3: 会话与运行 */}
                <section
                  aria-label={pick({ zh: '会话与运行', en: 'Sessions & runs' })}
                  className="flex min-w-0 flex-col gap-1 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[14px] py-[12px]"
                >
                  <h2 className="text-[11.5px] font-medium text-muted-foreground">
                    {pick({ zh: '会话与运行', en: 'Sessions & runs' })}
                  </h2>
                  <div
                    data-testid="settings-usage-kpi-sessions"
                    className="flex items-baseline gap-1 font-mono text-[22px] leading-[1.15] font-semibold tracking-[-0.02em] text-foreground tabular-nums"
                  >
                    <span>{safeTotalSessions}</span>
                    <span className="font-sans text-[12px] font-medium text-muted-foreground">
                      {sessionsUnitLabel}
                    </span>
                  </div>
                  <div className="truncate text-[11px] text-muted-foreground tabular-nums">
                    {runsCountLabel}
                  </div>
                </section>

                {/* KPI 4: 缓存命中率 */}
                <section
                  aria-label={pick({ zh: '缓存命中率', en: 'Cache hit rate' })}
                  className="flex min-w-0 flex-col gap-1 rounded-[11px] border border-[var(--usage-inset-border)] bg-paper-inset px-[14px] py-[12px]"
                >
                  <h2 className="text-[11.5px] font-medium text-muted-foreground">
                    {pick({ zh: '缓存命中率', en: 'Cache hit rate' })}
                  </h2>
                  <div
                    data-testid="settings-usage-kpi-cache"
                    className="font-mono text-[22px] leading-[1.15] font-semibold tracking-[-0.02em] text-foreground tabular-nums"
                  >
                    {cacheHitRateText}
                  </div>
                  <div className="truncate text-[11px] text-muted-foreground tabular-nums">
                    {cacheDetailSubText}
                  </div>
                </section>
              </div>

              {/* 第 2 层：每日趋势 + 按引擎分布 & Token 构成 */}
              <div className="grid grid-cols-1 gap-2.5 @[780px]/usage-page:grid-cols-[minmax(0,1.52fr)_minmax(0,1fr)]">
                <SettingsUsageTrendCard
                  daily={resolvedReport.daily}
                  providers={resolvedReport.providers}
                  metric={activeTrendMetric}
                  onMetricChange={handleTrendMetricChange}
                />
                <SettingsUsageProviderMixCard
                  providers={resolvedReport.providers}
                  tokens={resolvedReport.tokens}
                  metric={activeTrendMetric}
                />
              </div>

              {/* 第 3 层：按模型/按日分解 + 按 Bot 分解 */}
              <SettingsUsageBreakdownRow
                byModel={resolvedReport.byModel}
                byBot={resolvedReport.byBot}
                daily={resolvedReport.daily}
                netSpendUsd={resolvedReport.netSpendUsd}
                totalTokens={resolvedReport.tokens.total}
                metric={activeTrendMetric}
                breakdownTab={activeBreakdownTab}
                onBreakdownTabChange={handleBreakdownTabChange}
              />

              {/* 第 4 层：44 周活跃度热力图 + 并发与订阅限额 */}
              <div className="grid grid-cols-1 gap-2.5 @[780px]/usage-page:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
                <SettingsUsageActivityCard calendar={resolvedReport.activity} />
                <SettingsUsageLimitsCard limits={resolvedReport.limits} />
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );

  return <TooltipProvider>{content}</TooltipProvider>;
}
