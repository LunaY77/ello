import { AlertCircle, BarChart3, RotateCcw } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';

import { buildUsageReport } from '../model/usage-data';
import type { UsageRange, UsageViewTab } from '../model/usage-types';

import { UsageCostView } from './UsageCostView';
import { UsageLimitsView } from './UsageLimitsView';
import { UsageTokensView } from './UsageTokensView';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Skeleton } from '@/components/ui/skeleton';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useWorkbench } from '@/features/connection';
import { useI18n } from '@/hooks/use-i18n';
import { HARNESS_ORDER, HARNESSES, type HarnessId } from '@/lib/api';
import { getUiState, useUiStore } from '@/store/ui';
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

export interface UsageDialogProps {
  /** 受控打开状态（供 Storybook 五态矩阵使用）。 */
  openOverride?: boolean;
  onOpenChangeOverride?: (open: boolean) => void;
  initialTab?: UsageViewTab;
  initialRange?: UsageRange;
  loadingOverride?: boolean;
  errorOverride?: string | null;
  emptyOverride?: boolean;
  overflowOverride?: boolean;
}

/** 全局 Usage FinOps 弹窗（⌘U）：支持 Cost（缓存节省+日趋势）/ Tokens（4 分色）/ Limits 三视角与时间范围、Bot/Harness 过滤。 */
export function UsageDialog({
  openOverride,
  onOpenChangeOverride,
  initialTab = 'cost',
  initialRange = '7d',
  loadingOverride = false,
  errorOverride = null,
  emptyOverride = false,
  overflowOverride = false,
}: UsageDialogProps) {
  const { t, pick } = useI18n();
  const { data: workbench } = useWorkbench();
  const dialog = useUiStore((s) => s.dialog);

  const open = openOverride ?? dialog === 'usage';
  const handleOpenChange = (next: boolean) => {
    if (onOpenChangeOverride) {
      onOpenChangeOverride(next);
      return;
    }
    getUiState().openDialog(next ? 'usage' : null);
  };

  const [tab, setTab] = useState<UsageViewTab>(initialTab);
  const [range, setRange] = useState<UsageRange>(initialRange);
  const [botFilter, setBotFilter] = useState<string>('all');
  const [harnessFilter, setHarnessFilter] = useState<HarnessId | 'all'>('all');

  // Single-key C / T / L view switching while dialog is open
  useEffect(() => {
    if (!open) return;
    const onKey = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey || event.isComposing) {
        return;
      }
      const target = event.target;
      if (
        target instanceof HTMLInputElement ||
        target instanceof HTMLTextAreaElement ||
        target instanceof HTMLSelectElement
      ) {
        return;
      }
      const key = event.key.toLowerCase();
      if (key === 'c') {
        event.preventDefault();
        setTab('cost');
      } else if (key === 't') {
        event.preventDefault();
        setTab('tokens');
      } else if (key === 'l') {
        event.preventDefault();
        setTab('limits');
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.removeEventListener('keydown', onKey);
    };
  }, [open]);

  const bots = workbench?.bots ?? [];
  const report = useMemo(
    () =>
      buildUsageReport({
        range,
        botId: emptyOverride ? '__none__' : botFilter,
        harness: harnessFilter,
        overflow: overflowOverride,
      }),
    [range, emptyOverride, botFilter, harnessFilter, overflowOverride],
  );

  const isEmpty =
    !loadingOverride && !errorOverride && report.models.length === 0;

  return (
    <Dialog open={open} onOpenChange={handleOpenChange}>
      <DialogContent className="flex max-h-[85vh] flex-col gap-4 overflow-hidden sm:max-w-[740px]">
        <DialogHeader className="shrink-0">
          <DialogTitle className="flex items-center gap-2 text-base">
            <BarChart3 aria-hidden className="size-4 text-primary" />
            <span>{t('usage.title')}</span>
          </DialogTitle>
          <DialogDescription>{t('usage.subtitle')}</DialogDescription>
        </DialogHeader>

        {/* Controls row: Time range segmented switch + Bot & Harness filters */}
        <div className="flex shrink-0 flex-wrap items-center gap-2">
          <div
            role="group"
            aria-label={t('usage.title')}
            className="inline-flex h-8 items-center rounded-md border border-border bg-muted/60 p-0.5"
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
                  'h-7 rounded-sm px-2.5 text-xs font-medium tabular-nums transition-colors',
                  range === item.id
                    ? 'bg-background text-foreground shadow-sm'
                    : 'text-muted-foreground hover:text-foreground',
                )}
              >
                {t(item.labelKey)}
              </button>
            ))}
          </div>

          <select
            aria-label={t('usage.filterBot')}
            value={botFilter}
            onChange={(event) => {
              setBotFilter(event.target.value);
            }}
            className="h-8 rounded-md border border-border bg-card px-2.5 text-xs text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <option value="all">{t('usage.allBots')}</option>
            {bots.map((bot) => (
              <option key={bot.id} value={bot.id}>
                @{bot.id}
              </option>
            ))}
          </select>

          <select
            aria-label={t('usage.filterHarness')}
            value={harnessFilter}
            onChange={(event) => {
              const val = event.target.value;
              if (
                val === 'all' ||
                val === 'claude' ||
                val === 'agy' ||
                val === 'codex' ||
                val === 'native'
              ) {
                setHarnessFilter(val);
              }
            }}
            className="h-8 rounded-md border border-border bg-card px-2.5 text-xs text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <option value="all">{t('usage.allHarnesses')}</option>
            {HARNESS_ORDER.map((hid) => (
              <option key={hid} value={hid}>
                {pick(HARNESSES[hid].label)}
              </option>
            ))}
          </select>

          <span className="ml-auto hidden text-2xs text-muted-foreground sm:inline">
            {t('usage.shortcutHint')}
          </span>
        </div>

        {/* 3 FinOps views: Cost / Tokens / Limits */}
        <Tabs
          value={tab}
          onValueChange={(value) => {
            if (value === 'cost' || value === 'tokens' || value === 'limits') {
              setTab(value);
            }
          }}
          className="flex min-h-0 flex-1 flex-col overflow-hidden"
        >
          <TabsList className="shrink-0">
            <TabsTrigger value="cost">{t('usage.tabCost')}</TabsTrigger>
            <TabsTrigger value="tokens">{t('usage.tabTokens')}</TabsTrigger>
            <TabsTrigger value="limits">{t('usage.tabLimits')}</TabsTrigger>
          </TabsList>

          <div className="min-h-0 flex-1 overflow-y-auto pt-3 pr-1">
            {errorOverride ? (
              <div
                role="alert"
                className="flex flex-col items-center justify-center gap-2 rounded-lg border border-destructive/30 bg-card px-6 py-12 text-center"
              >
                <AlertCircle aria-hidden className="size-5 text-destructive" />
                <p className="text-sm font-medium text-foreground">
                  {t('usage.errorTitle')}
                </p>
                <p className="max-w-sm text-xs text-muted-foreground">
                  {errorOverride || t('usage.errorDesc')}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  size="xs"
                  onClick={() => {
                    setBotFilter('all');
                    setHarnessFilter('all');
                  }}
                >
                  <RotateCcw aria-hidden className="size-3" />
                  <span>{t('diff.errorRetry')}</span>
                </Button>
              </div>
            ) : loadingOverride ? (
              <div className="grid gap-3" aria-busy="true">
                <div className="grid gap-3 sm:grid-cols-3">
                  {[0, 1, 2].map((i) => (
                    <Skeleton
                      key={i}
                      className="h-24 animate-shimmer rounded-lg bg-muted"
                    />
                  ))}
                </div>
                <Skeleton className="h-44 animate-shimmer rounded-lg bg-muted" />
              </div>
            ) : isEmpty ? (
              <div className="flex flex-col items-center justify-center gap-2 rounded-lg border border-border bg-card px-6 py-12 text-center">
                <BarChart3
                  aria-hidden
                  className="size-5 text-muted-foreground opacity-60"
                />
                <p className="text-sm font-medium text-foreground">
                  {t('usage.emptyTitle')}
                </p>
                <p className="max-w-sm text-xs text-muted-foreground">
                  {t('usage.emptyDesc')}
                </p>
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
              </div>
            ) : (
              <>
                <TabsContent value="cost" className="mt-0">
                  <UsageCostView report={report} />
                </TabsContent>
                <TabsContent value="tokens" className="mt-0">
                  <UsageTokensView report={report} />
                </TabsContent>
                <TabsContent value="limits" className="mt-0">
                  <UsageLimitsView report={report} />
                </TabsContent>
              </>
            )}
          </div>
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
