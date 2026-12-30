import {
  ChevronDown,
  ChevronUp,
  Loader2,
  RefreshCw,
  SlidersHorizontal,
} from 'lucide-react';
import { useCallback, useMemo, useState } from 'react';

import {
  computeDisplayPercent,
  computeWindowSeverity,
  flattenProviderWindows,
  formatCompactTokens,
  formatDetailedReset,
  formatElapsedAge,
  isMeteredBillingKind,
  isProviderRateLimited,
  resolveMeteredBudgetPercent,
  resolveProviderPoolGroups,
  selectTopConstrainedWindows,
  sortProvidersForPopover,
  type ProviderQuotaItem,
  type QuotaDisplayMode,
  type QuotaWindow,
  type ServiceDiagnosticNotice,
} from './provider-quota-types';
import { ProviderIcon } from './ProviderIcon';
import {
  ProviderQuotaTrigger,
  ProviderQuotaTriggerButton,
  type ProviderQuotaHostInfo,
} from './ProviderQuotaTrigger';

import { Button } from '@/components/ui/button';
import { Kbd } from '@/components/ui/kbd';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { shortcutText } from '@/lib/keymap';
import { cn } from '@/utils/cn';

const FOCUS_RING =
  'focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring';

export interface ProviderQuotaPopoverPanelProps {
  /** 全部已配置供应商额度数据（支持 1 家到 4+ 家）。 */
  providers: readonly ProviderQuotaItem[];
  /** 当前活跃会话供应商 ID（置顶展示并标注「当前会话 / Active」）。 */
  activeProviderId?: string | null;
  /** 受控读数视角；缺省时由组件内部状态管理（默认 `remaining`）。 */
  displayMode?: QuotaDisplayMode;
  /** 非受控初始读数视角，默认 `remaining`。 */
  initialDisplayMode?: QuotaDisplayMode;
  /** 切换读数视角回调。 */
  onDisplayModeChange?: (mode: QuotaDisplayMode) => void;
  /** 可选 localStorage 持久化键；未传时不读写存储，保证单测与 Storybook 确定性。 */
  persistModeKey?: string;
  /** 首次拉取尚未完成时的加载状态（期间禁用重复刷新与重试按钮）。 */
  loading?: boolean;
  /** 正在刷新全部供应商额度。 */
  refreshing?: boolean;
  /** 供单测与 Storybook 注入稳定时间戳。 */
  nowMsOverride?: number;
  /** 隐藏底栏（用于纯异常态卡片展示场景），默认 `false`。 */
  hideFooter?: boolean;
  /** 隐藏顶栏（用于纯异常态速览卡片），默认 `false`。 */
  hideHeader?: boolean;
  /** 点击顶栏全部刷新回调。 */
  onRefreshAll?: () => void;
  /** 点击供应商「登录」按钮回调。 */
  onSignIn?: (providerId: string) => void;
  /** 点击供应商「切号」按钮回调。 */
  onSwitchAccount?: (providerId: string) => void;
  /** 点击供应商「重试」按钮回调。 */
  onRetry?: (providerId: string) => void;
  /** 点击底栏「完整用量 ⌘U」回调。 */
  onOpenUsage?: () => void;
  /** 点击底栏「管理供应商」回调。 */
  onManageProviders?: () => void;
  className?: string;
}

function readStoredMode(
  key: string | undefined,
  fallback: QuotaDisplayMode,
): QuotaDisplayMode {
  if (!key || typeof window === 'undefined') return fallback;
  try {
    const stored = window.localStorage.getItem(key);
    if (stored === 'remaining' || stored === 'used') return stored;
  } catch {
    // 隐私模式或受限环境忽略持久化读取失败。
  }
  return fallback;
}

/**
 * 通用多供应商额度详情面板（`w-[376px]`，无嵌套套卡，细分隔线通透排布）：
 *
 * - 顶栏：标题 + 多供应商数量微签 + 「剩余 | 已用」分段切换 + 全部刷新钮；
 * - 主体：1 家完整展开模型池分组；2–4+ 家自动按活跃会话 + 紧迫度排序，超出 2 个窗口的模型池折叠并提供「展开全部 N 个模型池」；
 * - 全形态覆盖：`windowed`、`pay_as_you_go`（无预算时不画假进度条）、`unauthenticated`、`error`（含旧缓存/无缓存重试）、`unlimited_local`；
 * - 底栏：直通「完整用量 ⌘U」与「管理供应商」。
 */
export function ProviderQuotaPopoverPanel({
  providers,
  activeProviderId,
  displayMode: controlledMode,
  initialDisplayMode = 'remaining',
  onDisplayModeChange,
  persistModeKey,
  loading = false,
  refreshing = false,
  nowMsOverride,
  hideFooter = false,
  hideHeader = false,
  onRefreshAll,
  onSignIn,
  onSwitchAccount,
  onRetry,
  onOpenUsage,
  onManageProviders,
  className,
}: ProviderQuotaPopoverPanelProps) {
  const { locale, pick } = useI18n();
  const nowMs = nowMsOverride ?? Date.now();

  const [internalMode, setInternalMode] = useState<QuotaDisplayMode>(() =>
    readStoredMode(persistModeKey, initialDisplayMode),
  );
  const mode = controlledMode ?? internalMode;

  const [expandedProviders, setExpandedProviders] = useState<
    ReadonlySet<string>
  >(() => new Set());

  const handleModeSelect = useCallback(
    (next: QuotaDisplayMode) => {
      if (controlledMode === undefined) {
        setInternalMode(next);
      }
      if (persistModeKey && typeof window !== 'undefined') {
        try {
          window.localStorage.setItem(persistModeKey, next);
        } catch {
          // 忽略存储写入受限异常。
        }
      }
      onDisplayModeChange?.(next);
    },
    [controlledMode, onDisplayModeChange, persistModeKey],
  );

  const toggleProviderExpand = useCallback((providerId: string) => {
    setExpandedProviders((prev) => {
      const next = new Set(prev);
      if (next.has(providerId)) {
        next.delete(providerId);
      } else {
        next.add(providerId);
      }
      return next;
    });
  }, []);

  const sortedProviders = useMemo(
    () => sortProvidersForPopover(providers, activeProviderId),
    [providers, activeProviderId],
  );

  const resolvedActiveId = useMemo(() => {
    if (
      activeProviderId &&
      sortedProviders.some((p) => p.providerId === activeProviderId)
    ) {
      return activeProviderId;
    }
    return sortedProviders.find((p) => p.isActiveInSession)?.providerId ?? null;
  }, [activeProviderId, sortedProviders]);

  const isSingleProvider = sortedProviders.length === 1;

  return (
    <div
      data-testid="provider-quota-popover"
      data-display-mode={mode}
      className={cn(
        'w-[376px] max-w-[calc(100vw-24px)] overflow-hidden rounded-[var(--r-md)] bg-popover text-popover-foreground tabular-nums',
        className,
      )}
    >
      {!hideHeader && (
        <div className="flex h-[44px] items-center justify-between gap-2 border-b border-border bg-popover pr-3 pl-3.5">
          <div className="flex min-w-0 items-center gap-[7px]">
            <span className="truncate text-sm font-semibold text-foreground">
              {pick({ zh: '模型额度', en: 'Provider Quotas' })}
            </span>
            {sortedProviders.length > 1 && (
              <span
                data-testid="provider-quota-count"
                className="inline-flex h-[18px] shrink-0 items-center rounded-[var(--radius-xs)] bg-paper-inset px-1.5 text-2xs font-medium text-muted-foreground"
              >
                {sortedProviders.length}
              </span>
            )}
          </div>

          <div className="flex shrink-0 items-center gap-1.5">
            <div
              role="group"
              aria-label={pick({
                zh: '额度显示口径',
                en: 'Quota display mode',
              })}
              className="inline-flex h-6 items-center rounded-[var(--r-sm)] bg-muted p-0.5 text-2xs"
            >
              <button
                type="button"
                data-testid="provider-quota-mode-remaining"
                aria-pressed={mode === 'remaining'}
                onClick={() => {
                  handleModeSelect('remaining');
                }}
                className={cn(
                  'h-5 rounded-[var(--radius-xs)] px-2 font-medium transition-colors',
                  mode === 'remaining'
                    ? 'bg-popover text-foreground shadow-sm dark:bg-accent'
                    : 'text-muted-foreground hover:text-foreground',
                  FOCUS_RING,
                )}
              >
                {pick({ zh: '剩余', en: 'Remaining' })}
              </button>
              <button
                type="button"
                data-testid="provider-quota-mode-used"
                aria-pressed={mode === 'used'}
                onClick={() => {
                  handleModeSelect('used');
                }}
                className={cn(
                  'h-5 rounded-[var(--radius-xs)] px-2 font-medium transition-colors',
                  mode === 'used'
                    ? 'bg-popover text-foreground shadow-sm dark:bg-accent'
                    : 'text-muted-foreground hover:text-foreground',
                  FOCUS_RING,
                )}
              >
                {pick({ zh: '已用', en: 'Used' })}
              </button>
            </div>

            <button
              type="button"
              data-testid="provider-quota-refresh-all"
              aria-label={pick({
                zh: '刷新全部模型额度',
                en: 'Refresh all provider quotas',
              })}
              disabled={refreshing || loading}
              onClick={onRefreshAll}
              className={cn(
                'ello-press inline-flex size-6 items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground hover:bg-accent hover:text-foreground disabled:opacity-50',
                FOCUS_RING,
              )}
            >
              <RefreshCw
                aria-hidden="true"
                className={cn('size-3.5', refreshing && 'animate-spin')}
              />
            </button>
          </div>
        </div>
      )}

      <div className="max-h-[420px] divide-y divide-border-subtle overflow-y-auto bg-popover dark:divide-border">
        {loading && sortedProviders.length === 0 ? (
          <div
            role="status"
            data-testid="provider-quota-loading-skeleton"
            className="flex flex-col gap-2.5 bg-popover px-3.5 py-4"
          >
            <div className="flex items-center justify-between text-xs text-muted-foreground">
              <span>
                {pick({
                  zh: '探测中…',
                  en: 'Probing…',
                })}
              </span>
              <span className="h-[10px] w-12 animate-breathe rounded-[var(--r-sm)] bg-muted" />
            </div>
            <div className="h-[10px] w-3/4 animate-breathe rounded-[var(--r-sm)] bg-muted" />
            <div className="h-[10px] w-1/2 animate-breathe rounded-[var(--r-sm)] bg-muted" />
          </div>
        ) : sortedProviders.length === 0 ? (
          <div
            data-testid="provider-quota-empty"
            className="bg-popover px-3.5 py-5 text-center text-xs text-muted-foreground"
          >
            {pick({
              zh: '暂未配置可用模型供应商。',
              en: 'No model providers configured yet.',
            })}
          </div>
        ) : (
          sortedProviders.map((provider) => (
            <ProviderQuotaSection
              key={provider.providerId}
              provider={provider}
              isActive={provider.providerId === resolvedActiveId}
              isSingleProvider={isSingleProvider}
              isExpanded={expandedProviders.has(provider.providerId)}
              displayMode={mode}
              locale={locale}
              nowMs={nowMs}
              retryDisabled={refreshing || loading}
              onToggleExpand={toggleProviderExpand}
              onSignIn={onSignIn}
              onSwitchAccount={onSwitchAccount}
              onRetry={onRetry}
            />
          ))
        )}
      </div>

      {!hideFooter && (
        <div className="flex h-[38px] items-center justify-between gap-2 border-t border-border bg-popover px-2.5">
          <button
            type="button"
            data-testid="provider-quota-open-usage"
            onClick={onOpenUsage}
            className={cn(
              'ello-press-subtle inline-flex h-[26px] items-center gap-1.5 rounded-[var(--radius-xs)] px-1.5 text-2xs text-muted-foreground hover:bg-accent hover:text-foreground',
              FOCUS_RING,
            )}
          >
            <span>{pick({ zh: '完整用量', en: 'Full usage' })}</span>
            <Kbd>{shortcutText('app.usage')}</Kbd>
          </button>

          <button
            type="button"
            data-testid="provider-quota-manage-providers"
            onClick={onManageProviders}
            className={cn(
              'ello-press-subtle inline-flex h-[26px] items-center gap-1.5 rounded-[var(--radius-xs)] px-1.5 text-2xs text-muted-foreground hover:bg-accent hover:text-foreground',
              FOCUS_RING,
            )}
          >
            <SlidersHorizontal aria-hidden="true" className="size-3" />
            <span>{pick({ zh: '管理供应商', en: 'Providers' })}</span>
          </button>
        </div>
      )}
    </div>
  );
}

interface ProviderQuotaSectionProps {
  provider: ProviderQuotaItem;
  isActive: boolean;
  isSingleProvider: boolean;
  isExpanded: boolean;
  displayMode: QuotaDisplayMode;
  locale: 'zh-CN' | 'en';
  nowMs: number;
  retryDisabled: boolean;
  onToggleExpand: (providerId: string) => void;
  onSignIn?: (providerId: string) => void;
  onSwitchAccount?: (providerId: string) => void;
  onRetry?: (providerId: string) => void;
}

function ProviderQuotaSection({
  provider,
  isActive,
  isSingleProvider,
  isExpanded,
  displayMode,
  locale,
  nowMs,
  retryDisabled,
  onToggleExpand,
  onSignIn,
  onSwitchAccount,
  onRetry,
}: ProviderQuotaSectionProps) {
  const { pick } = useI18n();

  // 形态 5：本地模型无限额型（紧凑单行，零进度条）
  if (provider.billingKind === 'unlimited_local') {
    return (
      <section
        aria-label={provider.displayName}
        data-testid={`provider-section-${provider.providerId}`}
        data-billing-kind="unlimited_local"
        className="flex min-h-[38px] items-center gap-2 px-3.5 py-2.5"
      >
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <ProviderIcon iconKey={provider.iconKey} size={14} />
          <span className="min-w-0 truncate text-sm font-medium text-foreground">
            {provider.displayName}
          </span>
          {isActive && <ActiveSessionPill />}
        </div>
        <span className="shrink-0 text-2xs whitespace-nowrap text-muted-foreground">
          {pick({ zh: '无限额 · 本地运行', en: 'Unlimited · Local' })}
        </span>
      </section>
    );
  }

  // 形态 2：按量计费与 24h 计量聚合型（展示真实 Token 与费用，无合法月度预算时严禁画假进度条）
  if (isMeteredBillingKind(provider.billingKind)) {
    const is24hMetered = provider.billingKind === 'metered';
    const metered = provider.meteredSummary;
    const planLabel = metered?.planLabel
      ? pick(metered.planLabel)
      : is24hMetered
        ? pick({ zh: '24h 计量', en: '24h metered' })
        : pick({ zh: 'API Key · 按量计费', en: 'API Key · Pay-as-you-go' });
    const hasTokens =
      metered?.todayTokens !== undefined &&
      Number.isFinite(metered.todayTokens);
    const nonZeroTokens = hasTokens && (metered.todayTokens ?? 0) > 0;
    const tokenText = is24hMetered
      ? nonZeroTokens
        ? pick({
            zh: `近 24h 已用 ${formatCompactTokens(metered.todayTokens ?? 0)} tokens`,
            en: `Used ${formatCompactTokens(metered.todayTokens ?? 0)} tokens (24h)`,
          })
        : pick({ zh: '近 24h 暂无用量', en: 'No usage in 24h' })
      : hasTokens
        ? pick({
            zh: `今日已用 ${formatCompactTokens(metered.todayTokens ?? 0)} tokens`,
            en: `Used ${formatCompactTokens(metered.todayTokens ?? 0)} tokens today`,
          })
        : pick({ zh: '今日暂无用量', en: 'No usage today' });
    const budgetPercent = resolveMeteredBudgetPercent(metered);

    return (
      <section
        aria-label={provider.displayName}
        data-testid={`provider-section-${provider.providerId}`}
        data-billing-kind={provider.billingKind}
        className="flex flex-col gap-2.5 px-3.5 py-3"
      >
        <div className="flex min-w-0 items-center gap-2">
          <div className="flex min-w-0 flex-1 items-center gap-[7px]">
            <ProviderIcon iconKey={provider.iconKey} size={14} />
            <span className="min-w-0 truncate text-sm font-semibold text-foreground">
              {provider.displayName}
            </span>
            {isActive && <ActiveSessionPill />}
          </div>
          <span
            title={planLabel}
            className="max-w-[175px] shrink-0 truncate text-2xs text-muted-foreground"
          >
            {planLabel}
          </span>
        </div>

        <div className="flex items-baseline justify-between gap-2 text-xs">
          <span className="min-w-0 truncate text-muted-foreground">
            {tokenText}
          </span>
          {metered?.todayCostText && (
            <span className="shrink-0 font-mono font-semibold text-foreground">
              {metered.todayCostText}
            </span>
          )}
        </div>

        {budgetPercent !== null && (
          <QuotaWindowMeter
            providerId={provider.providerId}
            window={{
              id: `${provider.providerId}-monthly-budget`,
              label: { zh: '月度预算', en: 'Monthly budget' },
              usedPercent: budgetPercent,
            }}
            displayMode={displayMode}
            locale={locale}
            nowMs={nowMs}
            providerRateLimited={Boolean(provider.rateLimited)}
          />
        )}
      </section>
    );
  }

  // 形态 3：未登录 / 无订阅型
  if (provider.billingKind === 'unauthenticated') {
    const isNoPlan = provider.unauthenticatedReason === 'no_plan';
    const statusText = isNoPlan
      ? pick({ zh: '无订阅', en: 'No plan' })
      : pick({ zh: '未登录', en: 'Signed out' });
    const hintText = provider.unauthenticatedHint
      ? pick(provider.unauthenticatedHint)
      : isNoPlan
        ? pick({
            zh: '当前账号暂无有效订阅套餐',
            en: 'No active subscription on this account',
          })
        : pick({
            zh: '登录账号后同步 5h / 周窗口额度',
            en: 'Sign in to sync 5h / weekly quotas',
          });
    const ctaText = isNoPlan
      ? pick({ zh: '切号', en: 'Switch' })
      : pick({ zh: '登录', en: 'Sign in' });

    return (
      <section
        aria-label={provider.displayName}
        data-testid={`provider-section-${provider.providerId}`}
        data-billing-kind="unauthenticated"
        className="flex flex-col gap-2.5 px-3.5 py-3"
      >
        <div className="flex min-w-0 items-center gap-2">
          <div className="flex min-w-0 flex-1 items-center gap-[7px]">
            <ProviderIcon iconKey={provider.iconKey} size={14} />
            <span className="min-w-0 truncate text-sm font-semibold text-foreground">
              {provider.displayName}
            </span>
            {isActive && <ActiveSessionPill />}
          </div>
          <span className="shrink-0 text-2xs whitespace-nowrap text-muted-foreground">
            {statusText}
          </span>
        </div>

        <div className="flex items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset px-2.5 py-[7px] text-xs text-muted-foreground dark:border-border">
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
            {hintText}
          </span>
          <Button
            type="button"
            size="xs"
            data-testid={`provider-signin-${provider.providerId}`}
            onClick={() => {
              if (isNoPlan && onSwitchAccount) {
                onSwitchAccount(provider.providerId);
              } else {
                onSignIn?.(provider.providerId);
              }
            }}
            className="h-6 shrink-0 px-2.5 text-2xs"
          >
            {ctaText}
          </Button>
        </div>
      </section>
    );
  }

  // 形态 4 & 1：刷新失败/限流错误态，以及周期配额窗口型（支持有旧缓存的 error 降级展示与首次加载态）
  const allWindows = flattenProviderWindows(provider);
  const poolGroups = resolveProviderPoolGroups(provider);
  const isError = provider.billingKind === 'error';
  const providerIsRateLimited = isProviderRateLimited(provider);
  const accountLabelText = provider.accountLabel
    ? pick(provider.accountLabel)
    : null;
  const showFullPools = isSingleProvider || isExpanded;
  const elapsedAge = formatElapsedAge(provider.fetchedAt, locale, nowMs);

  const retryNoticeText =
    allWindows.length === 0 && provider.errorMessage
      ? pick(provider.errorMessage)
      : elapsedAge
        ? pick({
            zh: `上次刷新失败（${elapsedAge}）`,
            en: `Last refresh failed (${elapsedAge})`,
          })
        : provider.errorMessage
          ? pick(provider.errorMessage)
          : pick({ zh: '上次刷新失败', en: 'Last refresh failed' });

  const collapsedWindows =
    !showFullPools && allWindows.length > 2
      ? selectTopConstrainedWindows(provider, 2)
      : allWindows;

  return (
    <section
      aria-label={provider.displayName}
      data-testid={`provider-section-${provider.providerId}`}
      data-billing-kind={provider.billingKind}
      className="flex flex-col gap-2.5 px-3.5 py-3"
    >
      <div className="flex min-w-0 items-center gap-2">
        <div className="flex min-w-0 flex-1 items-center gap-[7px]">
          <ProviderIcon iconKey={provider.iconKey} size={14} />
          <span className="min-w-0 truncate text-sm font-semibold text-foreground">
            {provider.displayName}
          </span>
          {isActive && <ActiveSessionPill />}
        </div>

        <div className="flex shrink-0 items-center gap-1.5 text-2xs text-muted-foreground">
          {isError && allWindows.length === 0 ? (
            <span className="shrink-0 font-medium whitespace-nowrap text-destructive">
              {providerIsRateLimited
                ? pick({ zh: '已达上限', en: 'Rate limited' })
                : pick({ zh: '读取失败', en: 'Failed' })}
            </span>
          ) : (
            <>
              {providerIsRateLimited && (
                <span className="shrink-0 font-medium whitespace-nowrap text-destructive">
                  {pick({ zh: '已达上限', en: 'Rate limited' })}
                </span>
              )}
              {accountLabelText && (
                <span
                  title={accountLabelText}
                  className="max-w-[110px] truncate"
                >
                  {accountLabelText}
                </span>
              )}
              {provider.canSwitchAccount && (
                <button
                  type="button"
                  data-testid={`provider-switch-${provider.providerId}`}
                  onClick={() => {
                    onSwitchAccount?.(provider.providerId);
                  }}
                  className={cn(
                    'shrink-0 rounded-[var(--radius-xs)] px-1.5 py-0.5 text-2xs font-medium whitespace-nowrap text-foreground transition-colors hover:bg-accent',
                    FOCUS_RING,
                  )}
                >
                  {pick({ zh: '切号', en: 'Switch' })}
                </button>
              )}
            </>
          )}
        </div>
      </div>

      {/* 首次拉取加载态（无缓存窗口时呈现，绝不编造假额度） */}
      {provider.loading && allWindows.length === 0 && !isError && (
        <div
          data-testid={`provider-loading-strip-${provider.providerId}`}
          className="flex items-center gap-2 rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset px-2.5 py-[7px] text-xs text-muted-foreground dark:border-border"
        >
          <Loader2
            aria-hidden="true"
            className="size-3.5 shrink-0 animate-spin"
          />
          <span>{pick({ zh: '正在读取额度…', en: 'Loading quota…' })}</span>
        </div>
      )}

      {/* 周期配额型无可用窗口且非错误/加载态（如离线暂停或全桶禁用）时呈现中性空提示 */}
      {!provider.loading &&
        !isError &&
        !provider.stale &&
        !providerIsRateLimited &&
        allWindows.length === 0 && (
          <div
            data-testid={`provider-unavailable-strip-${provider.providerId}`}
            className="rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset px-2.5 py-[7px] text-xs text-muted-foreground dark:border-border"
          >
            {pick({ zh: '暂无额度数据', en: 'Quota data unavailable' })}
          </div>
        )}

      {/* 刷新失败或过期缓存提示条（有旧数据时保留进度条并附重试，无旧数据时直接重试） */}
      {(isError || provider.stale) && (
        <div
          data-testid={`provider-error-strip-${provider.providerId}`}
          className="flex items-center justify-between gap-2 rounded-[var(--radius-sm)] border border-border-subtle bg-paper-inset px-2.5 py-[7px] text-xs text-muted-foreground dark:border-border"
        >
          <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">
            {retryNoticeText}
          </span>
          <Button
            type="button"
            variant="outline"
            size="xs"
            data-testid={`provider-retry-${provider.providerId}`}
            disabled={retryDisabled}
            onClick={() => {
              onRetry?.(provider.providerId);
            }}
            className="h-6 shrink-0 bg-popover px-2 text-2xs"
          >
            {pick({ zh: '重试', en: 'Retry' })}
          </Button>
        </div>
      )}

      {/* 窗口进度条区 */}
      {allWindows.length > 0 && (
        <div className="flex flex-col gap-2.5">
          {showFullPools && poolGroups.length > 0
            ? poolGroups.map((group, groupIndex) => (
                <div
                  key={group.id}
                  className={cn(
                    'flex flex-col gap-2.5',
                    groupIndex > 0 && 'pt-1',
                  )}
                >
                  <div className="-mb-1 text-2xs font-medium [overflow-wrap:anywhere] text-muted-foreground">
                    {pick(group.label)}
                  </div>
                  {group.windows.map((win) => (
                    <QuotaWindowMeter
                      key={win.id}
                      providerId={provider.providerId}
                      window={win}
                      displayMode={displayMode}
                      locale={locale}
                      nowMs={nowMs}
                      providerRateLimited={Boolean(provider.rateLimited)}
                    />
                  ))}
                </div>
              ))
            : collapsedWindows.map((win) => (
                <QuotaWindowMeter
                  key={win.id}
                  providerId={provider.providerId}
                  window={win}
                  useSummaryLabel={!showFullPools}
                  displayMode={displayMode}
                  locale={locale}
                  nowMs={nowMs}
                  providerRateLimited={Boolean(provider.rateLimited)}
                />
              ))}

          {!isSingleProvider && allWindows.length > 2 && (
            <button
              type="button"
              data-testid={`provider-expand-${provider.providerId}`}
              aria-expanded={isExpanded}
              onClick={() => {
                onToggleExpand(provider.providerId);
              }}
              className={cn(
                'inline-flex w-fit items-center gap-1 rounded-[var(--radius-xs)] py-0.5 text-2xs text-muted-foreground transition-colors hover:text-foreground',
                FOCUS_RING,
              )}
            >
              <span>
                {isExpanded
                  ? pick({ zh: '收起模型池', en: 'Show fewer' })
                  : pick({
                      zh: `展开全部 ${allWindows.length} 个模型池`,
                      en: `Show all ${allWindows.length} pools`,
                    })}
              </span>
              {isExpanded ? (
                <ChevronUp aria-hidden="true" className="size-3" />
              ) : (
                <ChevronDown aria-hidden="true" className="size-3" />
              )}
            </button>
          )}
        </div>
      )}
    </section>
  );
}

function ActiveSessionPill() {
  const { pick } = useI18n();
  return (
    <span className="inline-flex h-[18px] shrink-0 items-center rounded-[var(--radius-xs)] border border-border bg-secondary px-1.5 text-2xs font-medium whitespace-nowrap text-foreground">
      {pick({ zh: '当前会话', en: 'Active' })}
    </span>
  );
}

function QuotaWindowMeter({
  providerId,
  window: win,
  useSummaryLabel = false,
  displayMode,
  locale,
  nowMs,
  providerRateLimited,
}: {
  providerId: string;
  window: QuotaWindow;
  useSummaryLabel?: boolean;
  displayMode: QuotaDisplayMode;
  locale: 'zh-CN' | 'en';
  nowMs: number;
  providerRateLimited: boolean;
}) {
  const { pick } = useI18n();
  const isRateLimited = win.rateLimited === true || providerRateLimited;
  // 关键不变量：健康色档位永远依据 usedPercent 与限流态判定，切换「剩余 / 已用」绝不反转颜色。
  const severity = computeWindowSeverity(win.usedPercent, isRateLimited);
  const displayPercent = isRateLimited
    ? displayMode === 'remaining'
      ? 0
      : 100
    : computeDisplayPercent(win.usedPercent, displayMode);
  const labelText = pick(
    useSummaryLabel && win.summaryLabel ? win.summaryLabel : win.label,
  );
  const resetText = formatDetailedReset(win.resetsAt, locale, nowMs);

  const barClass =
    severity === 'critical'
      ? 'bg-destructive'
      : severity === 'warning'
        ? 'bg-warning-dot'
        : 'bg-success';

  const pctClass =
    severity === 'critical'
      ? 'text-destructive'
      : severity === 'warning'
        ? 'text-warning'
        : 'text-foreground';

  return (
    <div className="flex flex-col gap-[5px]">
      <div className="flex items-baseline gap-2">
        <span className="min-w-0 flex-1 text-xs font-normal [overflow-wrap:anywhere] text-foreground">
          {labelText}
        </span>
        {resetText && (
          <span className="shrink-0 text-2xs whitespace-nowrap text-muted-foreground">
            {resetText}
          </span>
        )}
        <span
          data-testid={`quota-pct-${providerId}-${win.id}`}
          data-severity={severity}
          className={cn(
            'min-w-[34px] shrink-0 text-right font-mono text-xs font-semibold',
            pctClass,
          )}
        >
          {displayPercent}%
        </span>
      </div>

      <div
        role="progressbar"
        aria-label={labelText}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={displayPercent}
        data-testid={`quota-bar-${providerId}-${win.id}`}
        data-severity={severity}
        className="h-[5px] w-full overflow-hidden rounded-full bg-foreground/10"
      >
        <div
          style={{
            transform: `scaleX(${(displayPercent / 100).toFixed(4)})`,
          }}
          className={cn(
            'h-full w-full origin-left rounded-full transition-transform duration-[200ms] ease-[var(--ease-out)] motion-reduce:transition-none',
            barClass,
          )}
        />
      </div>
    </div>
  );
}

export interface ProviderQuotaPopoverProps extends Omit<
  ProviderQuotaPopoverPanelProps,
  'hideHeader' | 'hideFooter'
> {
  /** 侧栏触发形态：`collapsed` 向右上方弹出，`expanded` 向正上方弹出。 */
  variant?: 'collapsed' | 'expanded';
  /** 受控开关态。 */
  open?: boolean;
  /** 非受控初始开关态。 */
  defaultOpen?: boolean;
  /** 开关态变更回调（供侧栏悬停临时展开时锁定侧栏不自动收回）。 */
  onOpenChange?: (open: boolean) => void;
  /** 是否同时渲染底部主机/工具行；为 `false` 时仅渲染纯额度触发按钮。 */
  includeFooterChrome?: boolean;
  /** 展开态按需出现的服务降级诊断条（仅 `includeFooterChrome` 时生效）。 */
  diagnostic?: ServiceDiagnosticNotice | null;
  /** 主机状态信息（仅 `includeFooterChrome` 时生效）。 */
  host?: ProviderQuotaHostInfo;
  /** 免打扰开关态。 */
  dndEnabled?: boolean;
  /** 当前暗色状态。 */
  isDarkTheme?: boolean;
  onToggleDnd?: () => void;
  onToggleTheme?: () => void;
  onOpenSettings?: () => void;
  triggerClassName?: string;
}

/**
 * 组合侧栏左下角触发器与 Radix `<Popover>` 的完整交互入口：
 * - 严格使用 `--z-overlay` 层级定位，展开态 `side="top" align="start"`，收起态 `side="right" align="end"`；
 * - 开关期间对称调用 `useNativeBrowserOcclusion(open)` 避让 Electron 原生 `WebContentsView`；
 * - 支持 `onOpenChange` 供外层侧栏锁定悬停临时展开状态。
 */
export function ProviderQuotaPopover({
  variant = 'expanded',
  open: controlledOpen,
  defaultOpen = false,
  onOpenChange,
  includeFooterChrome = false,
  diagnostic = null,
  host,
  dndEnabled = false,
  isDarkTheme = false,
  onToggleDnd,
  onToggleTheme,
  onOpenSettings,
  triggerClassName,
  providers,
  activeProviderId,
  displayMode: controlledMode,
  initialDisplayMode = 'remaining',
  onDisplayModeChange,
  persistModeKey,
  loading = false,
  refreshing = false,
  nowMsOverride,
  onRefreshAll,
  onSignIn,
  onSwitchAccount,
  onRetry,
  onOpenUsage,
  onManageProviders,
  className,
}: ProviderQuotaPopoverProps) {
  const { pick } = useI18n();
  const [uncontrolledOpen, setUncontrolledOpen] = useState(defaultOpen);
  const open = controlledOpen ?? uncontrolledOpen;

  const [uncontrolledMode, setUncontrolledMode] = useState<QuotaDisplayMode>(
    () => readStoredMode(persistModeKey, initialDisplayMode),
  );
  const displayMode = controlledMode ?? uncontrolledMode;

  const handleOpenChange = useCallback(
    (next: boolean) => {
      if (controlledOpen === undefined) {
        setUncontrolledOpen(next);
      }
      onOpenChange?.(next);
    },
    [controlledOpen, onOpenChange],
  );

  const handleModeChange = useCallback(
    (next: QuotaDisplayMode) => {
      if (controlledMode === undefined) {
        setUncontrolledMode(next);
      }
      if (persistModeKey && typeof window !== 'undefined') {
        try {
          window.localStorage.setItem(persistModeKey, next);
        } catch {
          // 忽略存储受限异常。
        }
      }
      onDisplayModeChange?.(next);
    },
    [controlledMode, onDisplayModeChange, persistModeKey],
  );

  const popoverSide = variant === 'collapsed' ? 'right' : 'top';
  const popoverAlign = variant === 'collapsed' ? 'end' : 'start';

  const content = (
    <PopoverContent
      side={popoverSide}
      align={popoverAlign}
      sideOffset={8}
      aria-label={pick({ zh: '模型额度', en: 'Provider Quotas' })}
      className={cn(
        'z-[var(--z-overlay)] w-auto rounded-[var(--r-md)] border border-border bg-popover p-0 shadow-[var(--shadow-float)]',
        className,
      )}
    >
      <ProviderQuotaPopoverPanel
        providers={providers}
        activeProviderId={activeProviderId}
        displayMode={displayMode}
        onDisplayModeChange={handleModeChange}
        loading={loading}
        refreshing={refreshing}
        nowMsOverride={nowMsOverride}
        onRefreshAll={onRefreshAll}
        onSignIn={(id) => {
          handleOpenChange(false);
          onSignIn?.(id);
        }}
        onSwitchAccount={(id) => {
          handleOpenChange(false);
          onSwitchAccount?.(id);
        }}
        onRetry={onRetry}
        onOpenUsage={() => {
          handleOpenChange(false);
          onOpenUsage?.();
        }}
        onManageProviders={() => {
          handleOpenChange(false);
          onManageProviders?.();
        }}
      />
    </PopoverContent>
  );

  if (includeFooterChrome) {
    return (
      <Popover open={open} onOpenChange={handleOpenChange}>
        <ProviderQuotaTrigger
          variant={variant}
          providers={providers}
          activeProviderId={activeProviderId}
          displayMode={displayMode}
          loading={loading}
          diagnostic={diagnostic}
          host={host}
          dndEnabled={dndEnabled}
          isDarkTheme={isDarkTheme}
          quotaActive={open}
          nowMsOverride={nowMsOverride}
          onToggleDnd={onToggleDnd}
          onToggleTheme={onToggleTheme}
          onOpenSettings={onOpenSettings}
          className={triggerClassName}
          renderQuotaTrigger={(defaultTrigger) => (
            <PopoverTrigger asChild>{defaultTrigger}</PopoverTrigger>
          )}
        />
        {content}
      </Popover>
    );
  }

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <ProviderQuotaTriggerButton
          variant={variant}
          providers={providers}
          activeProviderId={activeProviderId}
          displayMode={displayMode}
          loading={loading}
          active={open}
          nowMsOverride={nowMsOverride}
          className={triggerClassName}
        />
      </PopoverTrigger>
      {content}
    </Popover>
  );
}
