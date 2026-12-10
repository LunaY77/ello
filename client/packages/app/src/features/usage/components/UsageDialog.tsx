import {
  AlertCircle,
  Check,
  ChevronDown,
  RotateCcw,
  RotateCw,
  X,
} from 'lucide-react';
import { useMemo, useState } from 'react';

import { adaptApiUsageReport, emptyUsageReport } from '../model/usage-data';
import type {
  UsageRange,
  UsageReport,
  UsageViewTab,
} from '../model/usage-types';

import { UsageCostView } from './UsageCostView';
import { UsageLimitsView } from './UsageLimitsView';
import { UsageTokensView } from './UsageTokensView';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog';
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
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useBots, useUsage } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_ORDER, type HarnessId } from '@/lib/api';
import { HARNESS_UI_META } from '@/lib/composer';
import { describeError } from '@/lib/errors';
import { getOverlaysActions, useDialog } from '@/store/overlays';
import { cn } from '@/utils/cn';

const RANGES: readonly {
  id: UsageRange;
  labelKey:
    'usage.range24h' | 'usage.range7d' | 'usage.range30d' | 'usage.range90d';
}[] = [
  { id: '24h', labelKey: 'usage.range24h' },
  { id: '7d', labelKey: 'usage.range7d' },
  { id: '30d', labelKey: 'usage.range30d' },
  { id: '90d', labelKey: 'usage.range90d' },
];

const VIEW_TABS: readonly {
  id: UsageViewTab;
  labelKey: 'usage.tabCost' | 'usage.tabTokens' | 'usage.tabLimits';
}[] = [
  { id: 'cost', labelKey: 'usage.tabCost' },
  { id: 'tokens', labelKey: 'usage.tabTokens' },
  { id: 'limits', labelKey: 'usage.tabLimits' },
];

export interface UsageDialogProps {
  /** 受控打开状态（供 Storybook 五态矩阵使用）。 */
  openOverride?: boolean;
  onOpenChangeOverride?: (open: boolean) => void;
  initialTab?: UsageViewTab;
  initialRange?: UsageRange;
  loadingOverride?: boolean;
  errorOverride?: string | null;
  emptyOverride?: boolean;
  /** 供 Storybook 注入静态演示报告；生产模式直接消费 `GET /v1/usage`。 */
  reportOverride?: UsageReport;
}

/**
 * 全局 FinOps Usage 看板弹窗（⌘U）：完整接入 `GET /v1/usage` 实时账本、缓存节省、
 * 精确整型 4 类 Token、每日趋势曲线、热力图与配额上限。
 */
export function UsageDialog({
  openOverride,
  onOpenChangeOverride,
  initialTab = 'cost',
  initialRange = '30d',
  loadingOverride = false,
  errorOverride = null,
  emptyOverride = false,
  reportOverride,
}: UsageDialogProps) {
  const { t, pick } = useI18n();
  const { bots } = useBots();
  const dialog = useDialog();

  const open = openOverride ?? dialog === 'usage';
  const handleOpenChange = (next: boolean) => {
    if (onOpenChangeOverride) {
      onOpenChangeOverride(next);
      return;
    }
    getOverlaysActions().openDialog(next ? 'usage' : null);
  };

  const [tab, setTab] = useState<UsageViewTab>(initialTab);
  const [range, setRange] = useState<UsageRange>(initialRange);
  const [botFilter, setBotFilter] = useState<string>('all');
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>('all');
  const [refreshTick, setRefreshTick] = useState(0);

  const usageQuery = useUsage(
    {
      window: range,
      harness: harnessFilter === 'all' ? undefined : harnessFilter,
      bot_id: botFilter === 'all' ? undefined : botFilter,
    },
    open &&
      !reportOverride &&
      !loadingOverride &&
      !errorOverride &&
      !emptyOverride,
  );

  const report = useMemo<UsageReport>(() => {
    if (emptyOverride) return emptyUsageReport(range);
    if (reportOverride) return reportOverride;
    if (usageQuery.data) return adaptApiUsageReport(usageQuery.data);
    return emptyUsageReport(range);
  }, [emptyOverride, range, reportOverride, usageQuery.data]);

  const isLoading =
    loadingOverride || (!reportOverride && usageQuery.isLoading);
  const errorMessage =
    errorOverride ??
    (!reportOverride && usageQuery.error
      ? describeError(usageQuery.error).text
      : null);

  const isEmpty =
    !isLoading &&
    !errorMessage &&
    report.totalSessions === 0 &&
    report.tokens.total === 0 &&
    report.models.length === 0;

  const hasActiveFilters =
    range !== '30d' || botFilter !== 'all' || harnessFilter !== 'all';

  const selectedBot = bots.find((b) => b.id === botFilter);
  const activeBotLabel =
    botFilter === 'all'
      ? t('usage.allBots')
      : `@${selectedBot?.handle ?? botFilter}`;
  const activeHarnessLabel =
    harnessFilter === 'all'
      ? t('usage.allHarnesses')
      : pick(HARNESS_UI_META[harnessFilter].label);

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent
        showCloseButton={false}
        data-refresh-tick={refreshTick}
        className="flex h-[min(86vh,780px)] max-h-[86vh] flex-col gap-0 overflow-hidden bg-background p-0 sm:max-w-[920px]"
      >
        <DialogTitle className="sr-only">{t('usage.title')}</DialogTitle>
        <DialogDescription className="sr-only">
          {t('usage.subtitle')}
        </DialogDescription>

        {/* Minimalist single-row header */}
        <div className="flex min-h-11 shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-1.5">
          <div className="flex min-w-0 items-center gap-1 text-xs">
            <span className="font-medium text-muted-foreground">
              {t('usage.title')}
            </span>
            <span aria-hidden className="px-0.5 text-muted-foreground/50">
              /
            </span>

            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={t('usage.filterBot')}
                  className="inline-flex h-7 items-center gap-1 rounded-md px-1.5 text-xs font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <span className="max-w-32 truncate">{activeBotLabel}</span>
                  <ChevronDown
                    aria-hidden
                    className="size-3 text-muted-foreground"
                  />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="min-w-44">
                <DropdownMenuItem
                  onSelect={() => {
                    setBotFilter('all');
                  }}
                  className="justify-between text-xs"
                >
                  <span>{t('usage.allBots')}</span>
                  {botFilter === 'all' ? (
                    <Check aria-hidden className="size-3.5 text-primary" />
                  ) : null}
                </DropdownMenuItem>
                {bots.map((bot) => (
                  <DropdownMenuItem
                    key={bot.id}
                    onSelect={() => {
                      setBotFilter(bot.id);
                    }}
                    className="justify-between font-mono text-xs"
                  >
                    <span>@{bot.handle}</span>
                    {botFilter === bot.id ? (
                      <Check aria-hidden className="size-3.5 text-primary" />
                    ) : null}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>

            <span aria-hidden className="px-0.5 text-muted-foreground/50">
              /
            </span>

            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button
                  type="button"
                  aria-label={t('usage.filterHarness')}
                  className="inline-flex h-7 items-center gap-1 rounded-md px-1.5 text-xs font-medium text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
                >
                  <span className="max-w-36 truncate">
                    {activeHarnessLabel}
                  </span>
                  <ChevronDown
                    aria-hidden
                    className="size-3 text-muted-foreground"
                  />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="min-w-44">
                <DropdownMenuItem
                  onSelect={() => {
                    setHarnessFilter('all');
                  }}
                  className="justify-between text-xs"
                >
                  <span>{t('usage.allHarnesses')}</span>
                  {harnessFilter === 'all' ? (
                    <Check aria-hidden className="size-3.5 text-primary" />
                  ) : null}
                </DropdownMenuItem>
                {HARNESS_ORDER.map((hid) => (
                  <DropdownMenuItem
                    key={hid}
                    onSelect={() => {
                      setHarnessFilter(hid);
                    }}
                    className="justify-between text-xs"
                  >
                    <span>{pick(HARNESS_UI_META[hid].label)}</span>
                    {harnessFilter === hid ? (
                      <Check aria-hidden className="size-3.5 text-primary" />
                    ) : null}
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
          </div>

          <div className="flex shrink-0 flex-wrap items-center gap-2">
            {tab !== 'limits' ? (
              <div
                role="group"
                aria-label={t('usage.range30d')}
                className="inline-flex h-7 items-center rounded-md border border-border bg-muted/40 p-0.5 text-2xs"
              >
                {RANGES.map((item) => (
                  <button
                    key={item.id}
                    type="button"
                    aria-pressed={range === item.id}
                    onClick={() => {
                      setRange(item.id);
                    }}
                    className={cn(
                      'h-6 rounded-sm px-2 font-medium tabular-nums transition-colors',
                      range === item.id
                        ? 'bg-background text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {t(item.labelKey)}
                  </button>
                ))}
              </div>
            ) : null}

            <div
              role="tablist"
              aria-label={t('usage.title')}
              className="inline-flex h-7 items-center rounded-md border border-border bg-muted/40 p-0.5 text-2xs"
            >
              {VIEW_TABS.map((item) => (
                <button
                  key={item.id}
                  type="button"
                  role="tab"
                  aria-selected={tab === item.id}
                  onClick={() => {
                    setTab(item.id);
                  }}
                  className={cn(
                    'h-6 rounded-sm px-2.5 font-medium transition-colors',
                    tab === item.id
                      ? 'bg-background text-foreground shadow-xs'
                      : 'text-muted-foreground hover:text-foreground',
                  )}
                >
                  {t(item.labelKey)}
                </button>
              ))}
            </div>

            <Tooltip>
              <TooltipTrigger asChild>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t('usage.refresh')}
                  onClick={() => {
                    setRefreshTick((n) => n + 1);
                    void usageQuery.refetch();
                  }}
                >
                  <RotateCw aria-hidden className="size-3.5" />
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                {t('usage.refresh')}
              </TooltipContent>
            </Tooltip>

            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label={t('common.close')}
              onClick={() => {
                handleOpenChange(false);
              }}
            >
              <X aria-hidden className="size-3.5" />
            </Button>
          </div>
        </div>

        <div className="min-h-0 flex-1 overflow-y-auto">
          <div className="mx-auto w-full max-w-[760px] px-6 py-7">
            {errorMessage ? (
              <div
                role="alert"
                className="flex flex-col items-center justify-center gap-2 py-16 text-center"
              >
                <AlertCircle aria-hidden className="size-5 text-destructive" />
                <p className="text-sm font-medium text-foreground">
                  {t('usage.errorTitle')}
                </p>
                <p className="max-w-sm text-xs text-muted-foreground">
                  {errorMessage || t('usage.errorDesc')}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  onClick={() => {
                    setBotFilter('all');
                    setHarnessFilter('all');
                    setRefreshTick((n) => n + 1);
                    void usageQuery.refetch();
                  }}
                >
                  <RotateCcw aria-hidden className="size-3" />
                  <span>{t('diff.errorRetry')}</span>
                </Button>
              </div>
            ) : isLoading ? (
              <div className="space-y-8" aria-busy="true">
                <div className="grid grid-cols-1 gap-8 md:grid-cols-[minmax(0,38%)_minmax(0,62%)]">
                  <div className="space-y-4">
                    <Skeleton className="h-9 w-36 animate-shimmer bg-muted" />
                    <Skeleton className="h-3.5 w-48 animate-shimmer bg-muted" />
                    <Skeleton className="h-10 w-full animate-shimmer bg-muted" />
                    <Skeleton className="h-10 w-full animate-shimmer bg-muted" />
                  </div>
                  <Skeleton className="h-44 w-full animate-shimmer rounded-md bg-muted" />
                </div>
                <Skeleton className="h-28 w-full animate-shimmer rounded-md bg-muted" />
                <Skeleton className="h-20 w-full animate-shimmer rounded-md bg-muted" />
              </div>
            ) : tab === 'limits' ? (
              <UsageLimitsView
                report={emptyOverride ? { ...report, limits: [] } : report}
              />
            ) : isEmpty ? (
              <div className="flex flex-col items-center justify-center gap-2 py-16 text-center">
                <p className="text-sm font-medium text-foreground">
                  {t('usage.emptyTitle')}
                </p>
                <p className="max-w-sm text-xs text-muted-foreground">
                  {t('usage.emptyDesc')}
                </p>
                {hasActiveFilters && (
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    onClick={() => {
                      setRange('30d');
                      setBotFilter('all');
                      setHarnessFilter('all');
                    }}
                  >
                    {t('usage.resetFilters')}
                  </Button>
                )}
              </div>
            ) : tab === 'cost' ? (
              <UsageCostView report={report} />
            ) : (
              <UsageTokensView report={report} />
            )}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
