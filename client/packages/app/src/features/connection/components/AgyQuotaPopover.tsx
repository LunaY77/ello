import {
  AlertTriangle,
  Clock,
  KeyRound,
  Loader2,
  RefreshCw,
  Settings2,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';

import {
  clampPercent,
  earliestResetAt,
  formatFetchedAge,
  formatResetDetailed,
  groupQuotaBuckets,
  quotaHealthLevel,
} from './agy-quota-utils';
import { AgyQuotaChip } from './AgyQuotaChip';

import { HarnessIcon } from '@/components/bot-avatar/HarnessIcon';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import type { AgyQuotaSnapshot } from '@/lib/api';
import { shortcutText } from '@/lib/keymap';
import { getOverlaysActions } from '@/store/overlays';
import { cn } from '@/utils/cn';

export type QuotaDisplayMode = 'used' | 'remaining';

export interface AgyQuotaPopoverPanelProps {
  snapshot: AgyQuotaSnapshot | null;
  loading?: boolean;
  refreshing?: boolean;
  initialMode?: QuotaDisplayMode;
  nowMsOverride?: number;
  onRefresh?: () => void;
  onSignIn?: () => void;
  onSwitchAccount?: () => void;
  onOpenUsage?: () => void;
  onOpenEngines?: () => void;
  className?: string;
}

/**
 * 左下角向上弹出的 `w-[360px]` Antigravity 分组额度池详情面板（RFC-1C §3.3）：
 *
 * - 色彩仅在浮层内 `h-[6px]` 进度条启用（`<80%` 翠绿 `--success`、`80–89%` 琥珀 `--warning-dot`、`>=90%` 红 `--destructive`），
 *   严禁大面积铺底色；健康色档位始终按 `used_percent` 判定，即使切到「剩余」视角也不失真；
 * - 顶栏含标题、手动刷新按钮与「已用 / 剩余」切换开关；
 * - 异常态（未登录 / 无订阅 / 429 限流 / 过期缓存 / 请求失败）内置清晰可行动入口；
 * - 底栏直通 `UsageDialog (⌘U)` 与 `Settings -> Engines`。
 */
export function AgyQuotaPopoverPanel({
  snapshot,
  loading = false,
  refreshing = false,
  initialMode = 'used',
  nowMsOverride,
  onRefresh,
  onSignIn,
  onSwitchAccount,
  onOpenUsage,
  onOpenEngines,
  className,
}: AgyQuotaPopoverPanelProps) {
  const { locale, pick } = useI18n();
  const [mode, setMode] = useState<QuotaDisplayMode>(initialMode);
  const nowMs = nowMsOverride ?? Date.now();

  const groups = useMemo(
    () => groupQuotaBuckets(snapshot?.buckets ?? []),
    [snapshot?.buckets],
  );

  const status = snapshot?.status ?? (loading ? 'loading' : 'unavailable');
  const staleAge = formatFetchedAge(snapshot?.fetched_at, locale, nowMs);
  const rateLimitReset =
    status === 'rate_limited'
      ? formatResetDetailed(
          earliestResetAt(snapshot?.buckets ?? []),
          locale,
          nowMs,
        )
      : null;

  return (
    <div
      data-testid="agy-quota-popover"
      data-agy-quota-status={status}
      className={cn(
        'w-[360px] max-w-[calc(100vw-24px)] text-xs text-foreground tabular-nums',
        className,
      )}
    >
      {/* 顶栏：标题 + 已用/剩余切换 + 手动刷新 */}
      <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2.5">
        <div className="flex min-w-0 items-center gap-2">
          <HarnessIcon engine="agy" size={14} />
          <span className="truncate text-xs font-medium text-foreground">
            {pick({ zh: 'Antigravity 额度', en: 'Antigravity Quota' })}
          </span>
        </div>

        <div className="flex shrink-0 items-center gap-1.5">
          <div
            role="group"
            aria-label={pick({ zh: '额度显示方式', en: 'Quota display mode' })}
            className="inline-flex h-6 items-center rounded-[5px] bg-muted p-0.5 text-[11px]"
          >
            <button
              type="button"
              data-testid="agy-quota-mode-used"
              aria-pressed={mode === 'used'}
              onClick={() => {
                setMode('used');
              }}
              className={cn(
                'h-5 rounded-[4px] px-1.5 font-medium transition-colors',
                mode === 'used'
                  ? 'bg-background text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '已用', en: 'Used' })}
            </button>
            <button
              type="button"
              data-testid="agy-quota-mode-remaining"
              aria-pressed={mode === 'remaining'}
              onClick={() => {
                setMode('remaining');
              }}
              className={cn(
                'h-5 rounded-[4px] px-1.5 font-medium transition-colors',
                mode === 'remaining'
                  ? 'bg-background text-foreground shadow-xs'
                  : 'text-muted-foreground hover:text-foreground',
              )}
            >
              {pick({ zh: '剩余', en: 'Remaining' })}
            </button>
          </div>

          <button
            type="button"
            data-testid="agy-quota-refresh-btn"
            aria-label={pick({
              zh: '刷新 Antigravity 额度',
              en: 'Refresh Antigravity quota',
            })}
            disabled={refreshing || !onRefresh}
            onClick={onRefresh}
            className="inline-flex size-6 items-center justify-center rounded-[5px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:opacity-50"
          >
            <RefreshCw
              aria-hidden="true"
              className={cn('size-3.5', refreshing && 'animate-spin')}
            />
          </button>
        </div>
      </div>

      {/* 主体：异常态行动区 + 分组模型池明细 */}
      <div className="max-h-[320px] space-y-3 overflow-y-auto px-3 py-2.5">
        {loading && !snapshot && (
          <div className="flex items-center gap-2 py-3 text-muted-foreground">
            <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
            <span>
              {pick({
                zh: '正在读取 Antigravity 额度…',
                en: 'Loading Antigravity quota…',
              })}
            </span>
          </div>
        )}

        {status === 'missing_credentials' && (
          <div className="flex items-center justify-between gap-3 rounded-[6px] border border-border bg-muted/40 px-2.5 py-2">
            <div className="flex min-w-0 items-center gap-2">
              <KeyRound
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="truncate font-medium text-foreground">
                {pick({
                  zh: '尚未登录 Google 账号',
                  en: 'Google account not signed in',
                })}
              </span>
            </div>
            <Button
              type="button"
              size="xs"
              data-testid="agy-quota-signin-btn"
              onClick={onSignIn}
              className="h-7 shrink-0 px-2.5 text-[11px]"
            >
              {pick({ zh: '使用 Google 登录', en: 'Sign in with Google' })}
            </Button>
          </div>
        )}

        {status === 'no_subscription' && (
          <div className="flex items-center justify-between gap-3 rounded-[6px] border border-border bg-muted/40 px-2.5 py-2">
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere] text-foreground">
              {snapshot?.error_message ||
                pick({
                  zh: '当前 Google 账号暂无有效 Antigravity 订阅。',
                  en: 'No active Antigravity subscription on this account.',
                })}
            </span>
            <Button
              type="button"
              variant="outline"
              size="xs"
              data-testid="agy-quota-switch-btn"
              onClick={onSwitchAccount ?? onSignIn}
              className="h-7 shrink-0 px-2 text-[11px]"
            >
              {pick({ zh: '切换账号', en: 'Switch account' })}
            </Button>
          </div>
        )}

        {status === 'rate_limited' && (
          <div className="flex items-center justify-between gap-2 rounded-[6px] border border-border bg-muted/40 px-2.5 py-2">
            <div className="flex min-w-0 items-center gap-2">
              <span
                aria-hidden="true"
                className="size-1.5 shrink-0 rounded-full bg-[var(--destructive)]"
              />
              <span className="min-w-0 font-medium [overflow-wrap:anywhere] text-foreground">
                {pick({
                  zh: '已触发限流（429）',
                  en: 'Rate limited (429)',
                })}
              </span>
            </div>
            {rateLimitReset && (
              <span className="shrink-0 font-mono text-[11px] text-muted-foreground">
                {rateLimitReset}
              </span>
            )}
          </div>
        )}

        {snapshot &&
          (snapshot.stale ||
            (snapshot.status === 'error' && groups.length > 0)) && (
            <div
              data-testid="agy-quota-stale-notice"
              className="flex items-center justify-between gap-2 rounded-[6px] border border-border bg-muted/40 px-2.5 py-1.5 text-[11px] text-muted-foreground"
            >
              <div className="flex min-w-0 items-center gap-1.5">
                <AlertTriangle aria-hidden="true" className="size-3 shrink-0" />
                <span className="min-w-0 [overflow-wrap:anywhere]">
                  {staleAge
                    ? pick({
                        zh: `${staleAge}，上次刷新失败`,
                        en: `${staleAge}; last refresh failed`,
                      })
                    : pick({
                        zh: '缓存已过期，上次刷新失败',
                        en: 'Cached data is stale; last refresh failed',
                      })}
                </span>
              </div>
              {onRefresh && (
                <button
                  type="button"
                  disabled={refreshing}
                  onClick={onRefresh}
                  className="shrink-0 font-medium text-foreground underline-offset-2 hover:underline disabled:opacity-50"
                >
                  {pick({ zh: '重试', en: 'Retry' })}
                </button>
              )}
            </div>
          )}

        {status === 'error' && groups.length === 0 && (
          <div className="flex items-start justify-between gap-2 rounded-[6px] border border-border bg-muted/40 px-2.5 py-2">
            <span className="min-w-0 flex-1 [overflow-wrap:anywhere] text-[var(--destructive)]">
              {snapshot?.error_message ||
                pick({
                  zh: '读取 Antigravity 额度失败。',
                  en: 'Failed to fetch Antigravity quota.',
                })}
            </span>
            {onRefresh && (
              <Button
                type="button"
                variant="outline"
                size="xs"
                loading={refreshing}
                onClick={onRefresh}
                className="h-6 shrink-0 px-2 text-[11px]"
              >
                {pick({ zh: '重试', en: 'Retry' })}
              </Button>
            )}
          </div>
        )}

        {status === 'unavailable' && groups.length === 0 && !loading && (
          <div className="py-2 text-muted-foreground">
            {snapshot?.error_message ||
              pick({
                zh: '暂未获取到 Antigravity 额度数据。',
                en: 'Antigravity quota is currently unavailable.',
              })}
          </div>
        )}

        {/* 按 group 分组展示模型池明细 */}
        {groups.length > 0 && (
          <div className="space-y-3">
            {groups.map((group) => (
              <section
                key={group.group}
                aria-label={group.group}
                className="space-y-2"
              >
                <h4 className="text-[11px] font-medium [overflow-wrap:anywhere] text-muted-foreground">
                  {group.group}
                </h4>
                <div className="space-y-2.5">
                  {group.buckets.map((bucket) => {
                    const used = clampPercent(bucket.used_percent);
                    const remaining = clampPercent(100 - used);
                    const displayValue = mode === 'used' ? used : remaining;
                    // 健康色档位始终以已用比例判定：<80% 绿、80-89% 琥珀、>=90% 红
                    const health = quotaHealthLevel(used);
                    const barFillClass =
                      health === 'critical'
                        ? 'bg-[var(--destructive)]'
                        : health === 'warning'
                          ? 'bg-[var(--warning-dot)]'
                          : 'bg-[var(--success)]';
                    const resetText = formatResetDetailed(
                      bucket.resets_at,
                      locale,
                      nowMs,
                    );

                    return (
                      <div key={bucket.id} className="space-y-1">
                        <div className="flex items-baseline justify-between gap-2">
                          <span className="min-w-0 flex-1 text-xs [overflow-wrap:anywhere] text-foreground">
                            {bucket.label}
                          </span>
                          <span
                            data-testid={`agy-bucket-pct-${bucket.id}`}
                            className="shrink-0 font-mono text-xs font-medium text-foreground"
                          >
                            {displayValue}%
                          </span>
                        </div>

                        <div
                          role="progressbar"
                          aria-label={`${group.group} ${bucket.label}`}
                          aria-valuemin={0}
                          aria-valuemax={100}
                          aria-valuenow={displayValue}
                          data-health={health}
                          className="h-[6px] w-full overflow-hidden rounded-full bg-muted"
                        >
                          <div
                            style={{
                              transform: `scaleX(${(Math.min(100, Math.max(0, displayValue)) / 100).toFixed(4)})`,
                            }}
                            className={cn(
                              'h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                              barFillClass,
                            )}
                          />
                        </div>

                        {resetText && (
                          <div className="flex items-center gap-1 text-[11px] text-muted-foreground">
                            <Clock
                              aria-hidden="true"
                              className="size-3 shrink-0"
                            />
                            <span>{resetText}</span>
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            ))}
          </div>
        )}
      </div>

      {/* 底栏：快捷直通 UsageDialog (⌘U) 与引擎设置 */}
      <div className="flex items-center justify-between gap-2 border-t border-border px-2.5 py-2">
        <button
          type="button"
          data-testid="agy-quota-open-usage"
          onClick={onOpenUsage}
          className="inline-flex h-6 items-center gap-1.5 rounded-[4px] px-1.5 text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
        >
          <span>{pick({ zh: '查看完整用量', en: 'Full usage' })}</span>
          <span className="font-mono text-[10px] text-muted-foreground">
            {shortcutText('app.usage')}
          </span>
        </button>

        <button
          type="button"
          data-testid="agy-quota-open-engines"
          onClick={onOpenEngines}
          className="inline-flex h-6 items-center gap-1 rounded-[4px] px-1.5 text-[11px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none"
        >
          <Settings2 aria-hidden="true" className="size-3" />
          <span>{pick({ zh: '管理引擎设置', en: 'Engine settings' })}</span>
        </button>
      </div>
    </div>
  );
}

export interface AgyQuotaPopoverProps {
  snapshot: AgyQuotaSnapshot | null;
  loading?: boolean;
  refreshing?: boolean;
  compact?: boolean;
  defaultOpen?: boolean;
  initialMode?: QuotaDisplayMode;
  nowMsOverride?: number;
  onRefresh?: () => void;
  onSignIn?: () => void;
  onSwitchAccount?: () => void;
  onOpenUsage?: () => void;
  onOpenEngines?: () => void;
}

/**
 * 组合 `<AgyQuotaChip />` 触发器与向上弹出的 `<AgyQuotaPopoverPanel />`，
 * 并对称维护桌面端原生浏览器遮挡避让计数（`pushNativeBrowserOcclusion` / `popNativeBrowserOcclusion`）。
 */
export function AgyQuotaPopover({
  snapshot,
  loading = false,
  refreshing = false,
  compact = false,
  defaultOpen = false,
  initialMode = 'used',
  nowMsOverride,
  onRefresh,
  onSignIn,
  onSwitchAccount,
  onOpenUsage,
  onOpenEngines,
}: AgyQuotaPopoverProps) {
  const [open, setOpen] = useState(defaultOpen);
  const occludedRef = useRef(false);

  useEffect(() => {
    const overlays = getOverlaysActions();
    if (open && !occludedRef.current) {
      occludedRef.current = true;
      overlays.pushNativeBrowserOcclusion();
    } else if (!open && occludedRef.current) {
      occludedRef.current = false;
      overlays.popNativeBrowserOcclusion();
    }
    return () => {
      if (occludedRef.current) {
        occludedRef.current = false;
        overlays.popNativeBrowserOcclusion();
      }
    };
  }, [open]);

  const handleOpenUsage = () => {
    setOpen(false);
    if (onOpenUsage) {
      onOpenUsage();
    } else {
      getOverlaysActions().openDialog('usage');
    }
  };

  const handleOpenEngines = () => {
    setOpen(false);
    if (onOpenEngines) {
      onOpenEngines();
    } else {
      getOverlaysActions().openSettings('engines');
    }
  };

  const handleSignIn = () => {
    setOpen(false);
    if (onSignIn) {
      onSignIn();
    } else {
      getOverlaysActions().openSettings('engines');
    }
  };

  const handleSwitchAccount = () => {
    setOpen(false);
    if (onSwitchAccount) {
      onSwitchAccount();
    } else if (onSignIn) {
      onSignIn();
    } else {
      getOverlaysActions().openSettings('engines');
    }
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <AgyQuotaChip
          snapshot={snapshot}
          loading={loading}
          compact={compact}
          nowMsOverride={nowMsOverride}
        />
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="start"
        sideOffset={8}
        className="w-auto p-0"
      >
        <AgyQuotaPopoverPanel
          snapshot={snapshot}
          loading={loading}
          refreshing={refreshing}
          initialMode={initialMode}
          nowMsOverride={nowMsOverride}
          onRefresh={onRefresh}
          onSignIn={handleSignIn}
          onSwitchAccount={handleSwitchAccount}
          onOpenUsage={handleOpenUsage}
          onOpenEngines={handleOpenEngines}
        />
      </PopoverContent>
    </Popover>
  );
}
