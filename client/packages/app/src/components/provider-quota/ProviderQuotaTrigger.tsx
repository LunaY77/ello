import {
  ArrowUpRight,
  Bell,
  BellOff,
  ChevronsUpDown,
  Settings,
} from 'lucide-react';
import {
  forwardRef,
  useMemo,
  type ComponentPropsWithoutRef,
  type ReactNode,
} from 'react';

import {
  computeDisplayPercent,
  formatCompactReset,
  formatCompactTokens,
  selectPrimaryQuotaSummary,
  type HostConnectionStatus,
  type PrimaryQuotaSummary,
  type ProviderQuotaItem,
  type QuotaDisplayMode,
  type ServiceDiagnosticNotice,
} from './provider-quota-types';
import { ProviderIcon } from './ProviderIcon';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const FOCUS_RING =
  'focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring';

const HOST_DOT_CLASS: Record<HostConnectionStatus, string> = {
  online: 'bg-success',
  degraded: 'bg-warning-dot',
  probing: 'bg-input',
  offline: 'bg-destructive',
};

export interface ProviderQuotaTriggerButtonProps extends Omit<
  ComponentPropsWithoutRef<'button'>,
  'children'
> {
  /** 侧栏形态：`collapsed`（72px 居中 52×36 微块）或 `expanded`（272px 紧凑摘要行）。 */
  variant: 'collapsed' | 'expanded';
  /** 全部已配置供应商额度数据。 */
  providers: readonly ProviderQuotaItem[];
  /** 当前活跃会话使用的供应商 ID（健康态默认展示焦点）。 */
  activeProviderId?: string | null;
  /** 读数视角，默认 `remaining`（剩余）；健康色档位始终按已用率判定。 */
  displayMode?: QuotaDisplayMode;
  /** 冷启动首次探活尚未返回时的加载状态（展示中性骨架条，严禁闪现假报错「未配置供应商」）。 */
  loading?: boolean;
  /** Popover 展开时高亮触发器，避免视觉割裂。 */
  active?: boolean;
  /** 供单测与 Storybook 注入稳定时间戳。 */
  nowMsOverride?: number;
}

/**
 * 左下角多供应商额度可点击触发按钮（可独立作为 Radix `<PopoverTrigger asChild>` 的直接子节点）。
 *
 * 视觉克制约束：
 * - 全部供应商健康时严格采用 `tone="plain"` 中性灰细进度条，零红绿灯噪音；
 * - 任一供应商低额度预警（80–89%）或限流/紧急（>=90% / 429）时自动上浮焦点并温和着色数字、细条与 6px 圆点，
 *   严禁对整行铺琥珀底色。
 */
export const ProviderQuotaTriggerButton = forwardRef<
  HTMLButtonElement,
  ProviderQuotaTriggerButtonProps
>(function ProviderQuotaTriggerButton(
  {
    variant,
    providers,
    activeProviderId,
    displayMode = 'remaining',
    loading = false,
    active = false,
    nowMsOverride,
    className,
    ...buttonProps
  },
  ref,
) {
  const { pick } = useI18n();
  const nowMs = nowMsOverride ?? Date.now();
  const isColdStartProbing = loading && providers.length === 0;

  const summary = useMemo(
    () => selectPrimaryQuotaSummary(providers, activeProviderId),
    [providers, activeProviderId],
  );

  const displayPercent =
    summary.usedPercent !== null
      ? computeDisplayPercent(summary.usedPercent, displayMode)
      : null;

  const compactReset = formatCompactReset(summary.resetsAt, nowMs);
  const srContext = buildTriggerScreenReaderContext(
    summary,
    displayMode,
    compactReset,
    pick,
  );

  if (variant === 'collapsed') {
    if (isColdStartProbing) {
      const probingText = pick({ zh: '探测中…', en: 'Probing…' });
      return (
        <button
          ref={ref}
          type="button"
          data-testid="provider-quota-trigger-collapsed"
          data-quota-severity="healthy"
          data-quota-provider="probing"
          aria-label={probingText}
          className={cn(
            'ello-press-subtle relative mx-auto flex h-9 w-[44px] flex-col items-center justify-center gap-1 rounded-[var(--r-sm)] text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground',
            active && 'bg-accent text-foreground',
            FOCUS_RING,
            className,
          )}
          {...buttonProps}
        >
          <span
            aria-hidden="true"
            data-testid="provider-quota-trigger-skeleton"
            className="h-[8px] w-[26px] animate-breathe rounded-[var(--r-sm)] bg-muted"
          />
        </button>
      );
    }

    const collapsedDisplay = resolveCollapsedDisplay(
      summary,
      displayPercent,
      displayMode,
    );

    return (
      <button
        ref={ref}
        type="button"
        data-testid="provider-quota-trigger-collapsed"
        data-quota-severity={summary.severity}
        data-quota-provider={summary.provider?.providerId ?? 'none'}
        className={cn(
          'ello-press-subtle relative mx-auto flex h-9 w-[44px] flex-col items-center justify-center gap-1 rounded-[var(--r-sm)] text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground',
          active && 'bg-accent text-foreground',
          FOCUS_RING,
          className,
        )}
        {...buttonProps}
      >
        <span className="sr-only">{srContext.prefix}</span>
        {summary.severity !== 'healthy' && (
          <span
            aria-hidden="true"
            data-testid="provider-quota-collapsed-dot"
            className={cn(
              'absolute top-1 right-1.5 size-1.5 rounded-full',
              summary.severity === 'critical'
                ? 'bg-destructive'
                : 'bg-warning-dot',
            )}
          />
        )}

        {collapsedDisplay.kind === 'text' ? (
          <span
            className={cn(
              'max-w-[46px] truncate text-2xs leading-none font-semibold',
              summary.severity === 'critical'
                ? 'text-destructive'
                : summary.severity === 'warning'
                  ? 'text-warning'
                  : 'text-foreground',
            )}
          >
            {collapsedDisplay.text}
          </span>
        ) : (
          <span
            data-testid="provider-quota-collapsed-icon"
            className="inline-flex items-center justify-center"
          >
            <ProviderIcon
              iconKey={collapsedDisplay.iconKey ?? 'custom'}
              size={15}
              monochrome
              className={
                summary.severity === 'critical'
                  ? 'text-destructive'
                  : summary.severity === 'warning'
                    ? 'text-warning'
                    : 'text-muted-foreground'
              }
            />
          </span>
        )}

        {srContext.suffix && (
          <span className="sr-only">{srContext.suffix}</span>
        )}

        {collapsedDisplay.showBar ? (
          <span
            aria-hidden="true"
            data-testid="provider-quota-collapsed-bar"
            className="h-[3px] w-[30px] overflow-hidden rounded-full bg-foreground/12"
          >
            <span
              style={{
                transform: `scaleX(${(collapsedDisplay.barFillPercent / 100).toFixed(4)})`,
              }}
              className={cn(
                'block h-full w-full origin-left rounded-full transition-transform duration-[180ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                summary.severity === 'critical'
                  ? 'bg-destructive'
                  : summary.severity === 'warning'
                    ? 'bg-warning-dot'
                    : 'bg-muted-foreground',
              )}
            />
          </span>
        ) : null}
      </button>
    );
  }

  if (isColdStartProbing) {
    const probingText = pick({ zh: '探测中…', en: 'Probing…' });
    return (
      <button
        ref={ref}
        type="button"
        data-testid="provider-quota-trigger-expanded"
        data-quota-severity="healthy"
        data-quota-provider="probing"
        className={cn(
          'ello-press-subtle flex h-8 w-full min-w-0 items-center gap-[8px] rounded-[var(--r-sm)] px-2 text-xs text-muted-foreground tabular-nums hover:bg-accent hover:text-foreground',
          active && 'bg-accent text-foreground',
          FOCUS_RING,
          className,
        )}
        {...buttonProps}
      >
        <span
          aria-hidden="true"
          data-testid="provider-quota-trigger-skeleton"
          className="h-[10px] w-16 shrink-0 animate-breathe rounded-[var(--r-sm)] bg-muted"
        />
        <span className="ml-auto truncate text-2xs text-muted-foreground">
          {probingText}
        </span>
      </button>
    );
  }

  // Expanded (260px sidebar) single compact summary row
  const provider = summary.provider;
  const showBar =
    !summary.isRateLimited &&
    displayPercent !== null &&
    provider?.billingKind !== 'unlimited_local';

  return (
    <button
      ref={ref}
      type="button"
      data-testid="provider-quota-trigger-expanded"
      data-quota-severity={summary.severity}
      data-quota-provider={provider?.providerId ?? 'none'}
      className={cn(
        'ello-press-subtle flex h-8 w-full min-w-0 items-center gap-[7px] rounded-[var(--radius-md)] px-2 text-xs text-muted-foreground tabular-nums hover:bg-accent/70 hover:text-foreground',
        active && 'bg-accent text-foreground',
        FOCUS_RING,
        className,
      )}
      {...buttonProps}
    >
      {provider ? (
        <>
          <ProviderIcon
            iconKey={provider.iconKey}
            size={13}
            monochrome
            className="text-foreground"
          />
          <span className="min-w-0 truncate font-medium text-foreground">
            {provider.displayName}
          </span>

          <span className="ml-auto flex shrink-0 items-center gap-1.5">
            <ExpandedStatusReading
              summary={summary}
              displayPercent={displayPercent}
              displayMode={displayMode}
              compactReset={compactReset}
            />

            {showBar && (
              <span
                aria-hidden="true"
                data-testid="provider-quota-expanded-bar"
                className="h-1 w-7 shrink-0 overflow-hidden rounded-full bg-foreground/12"
              >
                <span
                  style={{
                    transform: `scaleX(${(displayPercent / 100).toFixed(4)})`,
                  }}
                  className={cn(
                    'block h-full w-full origin-left rounded-full transition-transform duration-[180ms] ease-[var(--ease-out)] motion-reduce:transition-none',
                    summary.severity === 'critical'
                      ? 'bg-destructive'
                      : summary.severity === 'warning'
                        ? 'bg-warning-dot'
                        : 'bg-muted-foreground/70',
                  )}
                />
              </span>
            )}

            {summary.additionalCount > 0 && (
              <span
                data-testid="provider-quota-additional-count"
                className="shrink-0 text-2xs text-muted-foreground"
              >
                +{summary.additionalCount}
              </span>
            )}
          </span>
        </>
      ) : (
        <span className="truncate text-muted-foreground">
          {pick({ zh: '未配置供应商', en: 'No providers' })}
        </span>
      )}
    </button>
  );
});

function ExpandedStatusReading({
  summary,
  displayPercent,
  displayMode,
  compactReset,
}: {
  summary: PrimaryQuotaSummary;
  displayPercent: number | null;
  displayMode: QuotaDisplayMode;
  compactReset: string | null;
}) {
  const { pick } = useI18n();
  const provider = summary.provider;
  if (!provider) return null;

  if (summary.isRateLimited) {
    return (
      <span className="inline-flex items-center gap-1 text-2xs font-medium whitespace-nowrap text-destructive">
        <span
          aria-hidden="true"
          className="size-1.5 shrink-0 rounded-full bg-destructive"
        />
        <span>
          {compactReset
            ? pick({
                zh: `已达上限 · ${compactReset}`,
                en: `Rate limited · ${compactReset}`,
              })
            : pick({ zh: '已达上限', en: 'Rate limited' })}
        </span>
      </span>
    );
  }

  if (displayPercent !== null) {
    if (summary.severity === 'warning' || summary.severity === 'critical') {
      const dotClass =
        summary.severity === 'critical' ? 'bg-destructive' : 'bg-warning-dot';
      const textClass =
        summary.severity === 'critical' ? 'text-destructive' : 'text-warning';
      return (
        <span
          className={cn(
            'inline-flex items-center gap-1 text-2xs font-medium whitespace-nowrap',
            textClass,
          )}
        >
          <span
            aria-hidden="true"
            className={cn('size-1.5 shrink-0 rounded-full', dotClass)}
          />
          <span>
            {compactReset
              ? `${displayPercent}% · ${compactReset}`
              : `${displayPercent}%`}
          </span>
        </span>
      );
    }

    return (
      <span className="text-2xs whitespace-nowrap text-muted-foreground">
        {displayMode === 'remaining'
          ? pick({
              zh: `剩余 ${displayPercent}%`,
              en: `${displayPercent}% left`,
            })
          : pick({
              zh: `已用 ${displayPercent}%`,
              en: `${displayPercent}% used`,
            })}
      </span>
    );
  }

  if (provider.loading) {
    return (
      <span className="text-2xs whitespace-nowrap text-muted-foreground">
        {pick({ zh: '加载中…', en: 'Loading…' })}
      </span>
    );
  }

  if (provider.billingKind === 'metered') {
    const cost = provider.meteredSummary?.todayCostText;
    const tokens = provider.meteredSummary?.todayTokens;
    const hasTokens =
      typeof tokens === 'number' && Number.isFinite(tokens) && tokens > 0;
    return (
      <span className="text-2xs whitespace-nowrap text-muted-foreground">
        {cost ||
          (hasTokens
            ? `${formatCompactTokens(tokens)} tok`
            : pick({ zh: '24h 计量', en: '24h metered' }))}
      </span>
    );
  }

  if (provider.billingKind === 'pay_as_you_go') {
    return (
      <span className="text-2xs whitespace-nowrap text-muted-foreground">
        {provider.meteredSummary?.todayCostText ||
          pick({ zh: '按量计费', en: 'Pay-as-you-go' })}
      </span>
    );
  }

  if (provider.billingKind === 'unlimited_local') {
    return (
      <span className="text-2xs whitespace-nowrap text-muted-foreground">
        {pick({ zh: '本地无限额', en: 'Unlimited' })}
      </span>
    );
  }

  if (provider.billingKind === 'unauthenticated') {
    return (
      <span className="text-2xs whitespace-nowrap text-muted-foreground">
        {provider.unauthenticatedReason === 'no_plan'
          ? pick({ zh: '无订阅', en: 'No plan' })
          : pick({ zh: '未登录', en: 'Signed out' })}
      </span>
    );
  }

  if (provider.billingKind === 'error') {
    return (
      <span className="text-2xs whitespace-nowrap text-destructive">
        {pick({ zh: '读取失败', en: 'Failed' })}
      </span>
    );
  }

  return (
    <span className="text-2xs whitespace-nowrap text-muted-foreground">
      {pick({ zh: '暂无额度数据', en: 'Unavailable' })}
    </span>
  );
}

interface CollapsedQuotaDisplay {
  readonly kind: 'text' | 'icon';
  readonly text?: string;
  readonly iconKey?: string;
  readonly showBar: boolean;
  readonly barFillPercent: number;
}

/**
 * 推导 72px 收起态微块的展示形态：
 * - 周期配额/限流态展示百分比与对应比例细进度条；
 * - 按量/24h 计量供应商优先展示紧凑金额（如 `$0.75`）或 Token 简写，无数据时退回单色供应商图标，
 *   始终隐藏无意义的 0% 细灰杠，绝不展示 `--` + 空条；
 * - 未登录 / 读取失败 / 无数据时展示单色供应商图标，不渲染假进度条。
 */
function resolveCollapsedDisplay(
  summary: PrimaryQuotaSummary,
  displayPercent: number | null,
  displayMode: QuotaDisplayMode,
): CollapsedQuotaDisplay {
  if (summary.isRateLimited) {
    return {
      kind: 'text',
      text: displayMode === 'used' ? '100%' : '0%',
      showBar: true,
      barFillPercent: 100,
    };
  }
  if (displayPercent !== null) {
    return {
      kind: 'text',
      text: `${displayPercent}%`,
      showBar: true,
      barFillPercent: displayPercent,
    };
  }
  if (summary.provider?.loading) {
    return {
      kind: 'text',
      text: '···',
      showBar: false,
      barFillPercent: 0,
    };
  }
  if (summary.provider?.billingKind === 'unlimited_local') {
    return {
      kind: 'text',
      text: '∞',
      showBar: false,
      barFillPercent: 0,
    };
  }
  if (
    summary.provider?.billingKind === 'metered' ||
    summary.provider?.billingKind === 'pay_as_you_go'
  ) {
    const rawCost = summary.provider.meteredSummary?.todayCostText?.trim();
    if (rawCost) {
      return {
        kind: 'text',
        text: rawCost.replace(/\s+/g, ''),
        showBar: false,
        barFillPercent: 0,
      };
    }
    const tokens = summary.provider.meteredSummary?.todayTokens;
    if (typeof tokens === 'number' && Number.isFinite(tokens) && tokens > 0) {
      return {
        kind: 'text',
        text: formatCompactTokens(tokens),
        showBar: false,
        barFillPercent: 0,
      };
    }
    return {
      kind: 'icon',
      iconKey: summary.provider.iconKey,
      showBar: false,
      barFillPercent: 0,
    };
  }
  return {
    kind: 'icon',
    iconKey: summary.provider?.iconKey ?? 'custom',
    showBar: false,
    barFillPercent: 0,
  };
}

function buildTriggerScreenReaderContext(
  summary: PrimaryQuotaSummary,
  displayMode: QuotaDisplayMode,
  compactReset: string | null,
  pick: (value: { zh: string; en: string }) => string,
): { prefix: string; suffix: string } {
  if (!summary.provider) {
    return {
      prefix: pick({ zh: '模型额度 ', en: 'Provider quotas ' }),
      suffix: pick({ zh: ' 未配置供应商', en: ' no providers configured' }),
    };
  }
  const name = summary.provider.displayName;
  const more =
    summary.additionalCount > 0
      ? pick({
          zh: `，另有 ${summary.additionalCount} 家供应商`,
          en: `, plus ${summary.additionalCount} more providers`,
        })
      : '';

  if (summary.isRateLimited) {
    return {
      prefix: `${name} `,
      suffix: pick({
        zh: ` 已达上限${compactReset ? `，${compactReset}后重置` : ''}${more}`,
        en: ` rate limited${compactReset ? `, resets in ${compactReset}` : ''}${more}`,
      }),
    };
  }
  if (summary.usedPercent !== null) {
    const modeLabel =
      displayMode === 'remaining'
        ? pick({ zh: ' 剩余', en: ' remaining' })
        : pick({ zh: ' 已用', en: ' used' });
    return {
      prefix: `${name} `,
      suffix: `${modeLabel}${more}`,
    };
  }
  if (summary.provider.loading) {
    return {
      prefix: `${name} `,
      suffix: pick({
        zh: ` 正在读取额度${more}`,
        en: ` loading quota${more}`,
      }),
    };
  }
  if (summary.provider.billingKind === 'unlimited_local') {
    return {
      prefix: `${name} `,
      suffix: pick({
        zh: ` 本地无限额${more}`,
        en: ` unlimited local${more}`,
      }),
    };
  }
  if (summary.provider.billingKind === 'metered') {
    const cost = summary.provider.meteredSummary?.todayCostText;
    return {
      prefix: `${name} `,
      suffix: cost
        ? pick({
            zh: ` 24h 计量 ${cost}${more}`,
            en: ` 24h metered ${cost}${more}`,
          })
        : pick({ zh: ` 24h 计量${more}`, en: ` 24h metered${more}` }),
    };
  }
  if (summary.provider.billingKind === 'pay_as_you_go') {
    const cost = summary.provider.meteredSummary?.todayCostText;
    return {
      prefix: `${name} `,
      suffix: cost
        ? pick({
            zh: ` 按量计费 ${cost}${more}`,
            en: ` pay-as-you-go ${cost}${more}`,
          })
        : pick({ zh: ` 按量计费${more}`, en: ` pay-as-you-go${more}` }),
    };
  }
  if (summary.provider.billingKind === 'unauthenticated') {
    return {
      prefix: `${name} `,
      suffix:
        summary.provider.unauthenticatedReason === 'no_plan'
          ? pick({ zh: ` 无订阅${more}`, en: ` no plan${more}` })
          : pick({ zh: ` 未登录${more}`, en: ` signed out${more}` }),
    };
  }
  if (summary.provider.billingKind === 'error') {
    return {
      prefix: `${name} `,
      suffix: pick({ zh: ` 读取失败${more}`, en: ` failed to load${more}` }),
    };
  }
  return {
    prefix: `${name} `,
    suffix: pick({
      zh: ` 暂无额度数据${more}`,
      en: ` quota unavailable${more}`,
    }),
  };
}

export interface ProviderQuotaHostInfo {
  /** 主机展示名称（如 `本机 · macbook-pro` 或 `linux-build`）。 */
  name: string;
  status: HostConnectionStatus;
  onClick?: () => void;
}

export interface ProviderQuotaTriggerProps {
  /** 侧栏展开或收起形态。 */
  variant: 'collapsed' | 'expanded';
  /** 全部已配置供应商额度列表。 */
  providers: readonly ProviderQuotaItem[];
  /** 当前活跃会话供应商 ID。 */
  activeProviderId?: string | null;
  /** 读数视角，默认 `remaining`。 */
  displayMode?: QuotaDisplayMode;
  /** 冷启动首次探活尚未返回时的加载状态。 */
  loading?: boolean;
  /** 展开态按需出现的服务降级 / 断线诊断行；正常在线时传 `null` 不占位。 */
  diagnostic?: ServiceDiagnosticNotice | null;
  /** 主机连接信息（收起态显示居中 7px 圆点，展开态显示左下 HostSwitcher）。 */
  host?: ProviderQuotaHostInfo;
  /** 是否开启免打扰（影响展开态底栏铃铛状态）。 */
  dndEnabled?: boolean;
  /** 保留以兼容外部调用方透传；明暗主题切换已收纳至「设置 → 外观」与 ⌘K 命令面板。 */
  isDarkTheme?: boolean;
  /** Popover 开启时高亮额度触发器。 */
  quotaActive?: boolean;
  /** 供单测与 Storybook 注入稳定时间戳。 */
  nowMsOverride?: number;
  /** 点击额度触发器回调。 */
  onQuotaClick?: () => void;
  /** 点击免打扰切换回调。 */
  onToggleDnd?: () => void;
  /** 保留以兼容外部调用方透传；明暗主题切换已收纳至「设置 → 外观」与 ⌘K 命令面板。 */
  onToggleTheme?: () => void;
  /** 点击设置图标回调。 */
  onOpenSettings?: () => void;
  /** 可选自定义额度触发槽（供 `ProviderQuotaPopover` 将 `<PopoverTrigger asChild>` 精确挂在额度行上）。 */
  renderQuotaTrigger?: (defaultTrigger: ReactNode) => ReactNode;
  className?: string;
}

/**
 * 侧栏左下角完整底栏容器（收起 `72px` / 展开 `272px`）：
 * - 收起态：居中 `52×36px` 额度微块 + 下方 `32×32px` 主机状态圆点；
 * - 展开态：按需顶部 `26px` 降级诊断条（正常态 0px）+ `32px` 通用多供应商额度触发行 + `32px` 主机/免打扰/设置收口行。
 */
export function ProviderQuotaTrigger({
  variant,
  providers,
  activeProviderId,
  displayMode = 'remaining',
  loading = false,
  diagnostic = null,
  host,
  dndEnabled = false,
  quotaActive = false,
  nowMsOverride,
  onQuotaClick,
  onToggleDnd,
  onOpenSettings,
  renderQuotaTrigger,
  className,
}: ProviderQuotaTriggerProps) {
  const { pick } = useI18n();

  const hostStatusLabel = host
    ? host.status === 'online'
      ? pick({ zh: '在线', en: 'Online' })
      : host.status === 'degraded'
        ? pick({ zh: '降级', en: 'Degraded' })
        : host.status === 'probing'
          ? pick({ zh: '探测中', en: 'Probing' })
          : pick({ zh: '断线', en: 'Offline' })
    : '';

  const defaultTrigger = (
    <ProviderQuotaTriggerButton
      variant={variant}
      providers={providers}
      activeProviderId={activeProviderId}
      displayMode={displayMode}
      loading={loading}
      active={quotaActive}
      nowMsOverride={nowMsOverride}
      onClick={onQuotaClick}
    />
  );

  const renderedTrigger = renderQuotaTrigger
    ? renderQuotaTrigger(defaultTrigger)
    : defaultTrigger;

  if (variant === 'collapsed') {
    return (
      <div
        data-testid="provider-quota-footer-collapsed"
        className={cn(
          'flex w-full flex-col items-center gap-1 border-t border-border-subtle px-2 py-2',
          className,
        )}
      >
        {renderedTrigger}

        {host && (
          <button
            type="button"
            data-testid="provider-quota-host-dot-btn"
            aria-label={`${host.name} · ${hostStatusLabel}`}
            title={`${host.name} · ${hostStatusLabel}`}
            onClick={host.onClick}
            className={cn(
              'ello-press-subtle inline-flex size-8 items-center justify-center rounded-[var(--radius-sm)] hover:bg-accent/70',
              FOCUS_RING,
            )}
          >
            <span
              aria-hidden="true"
              data-host-status={host.status}
              className={cn(
                'size-[7px] rounded-full',
                HOST_DOT_CLASS[host.status],
              )}
            />
          </button>
        )}
      </div>
    );
  }

  return (
    <div
      data-testid="provider-quota-footer-expanded"
      className={cn(
        'flex w-full flex-col gap-1 border-t border-border-subtle p-2',
        className,
      )}
    >
      {diagnostic && (
        <div
          data-testid="provider-quota-diagnostic-strip"
          className="flex h-[26px] items-center gap-1.5 rounded-[var(--radius-sm)] bg-paper-inset px-2 text-2xs"
        >
          <span
            aria-hidden="true"
            className={cn(
              'size-1.5 shrink-0 rounded-full',
              diagnostic.severity === 'critical'
                ? 'bg-destructive'
                : 'bg-warning-dot',
            )}
          />
          <span
            className={cn(
              'min-w-0 flex-1 truncate font-medium',
              diagnostic.severity === 'critical'
                ? 'text-destructive'
                : 'text-warning',
            )}
          >
            {pick(diagnostic.label)}
          </span>
          {diagnostic.actionLabel && (
            <button
              type="button"
              data-testid="provider-quota-diagnostic-action"
              onClick={diagnostic.onAction}
              className={cn(
                'inline-flex shrink-0 items-center gap-0.5 rounded-[var(--radius-xs)] px-1 text-2xs font-medium text-foreground transition-colors hover:bg-accent',
                FOCUS_RING,
              )}
            >
              <span>{pick(diagnostic.actionLabel)}</span>
              {diagnostic.actionKind === 'navigate' && (
                <ArrowUpRight aria-hidden="true" className="size-3" />
              )}
            </button>
          )}
        </div>
      )}

      {renderedTrigger}

      {host && (
        <div className="flex h-8 items-center gap-1">
          <button
            type="button"
            data-testid="provider-quota-host-btn"
            aria-label={`${host.name} · ${hostStatusLabel}`}
            onClick={host.onClick}
            className={cn(
              'ello-press-subtle flex h-[30px] min-w-0 flex-1 items-center gap-[7px] rounded-[var(--radius-sm)] px-2 text-xs font-medium text-foreground hover:bg-accent/70',
              FOCUS_RING,
            )}
          >
            <span
              aria-hidden="true"
              data-host-status={host.status}
              className={cn(
                'size-[7px] shrink-0 rounded-full',
                HOST_DOT_CLASS[host.status],
              )}
            />
            <span className="min-w-0 flex-1 truncate text-left">
              {host.name}
            </span>
            <ChevronsUpDown
              aria-hidden="true"
              className="size-3 shrink-0 text-muted-foreground"
            />
          </button>

          <div className="flex shrink-0 items-center gap-0.5">
            <button
              type="button"
              data-testid="provider-quota-dnd-btn"
              aria-label={
                dndEnabled
                  ? pick({ zh: '关闭免打扰', en: 'Disable do not disturb' })
                  : pick({ zh: '开启免打扰', en: 'Enable do not disturb' })
              }
              aria-pressed={dndEnabled}
              onClick={onToggleDnd}
              className={cn(
                'ello-press inline-flex size-[26px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground hover:bg-accent/70 hover:text-foreground',
                dndEnabled && 'bg-accent text-foreground',
                FOCUS_RING,
              )}
            >
              {dndEnabled ? (
                <BellOff aria-hidden="true" className="size-3.5" />
              ) : (
                <Bell aria-hidden="true" className="size-3.5" />
              )}
            </button>

            <button
              type="button"
              data-testid="provider-quota-settings-btn"
              aria-label={pick({ zh: '打开设置', en: 'Open settings' })}
              onClick={onOpenSettings}
              className={cn(
                'ello-press inline-flex size-[26px] items-center justify-center rounded-[var(--radius-sm)] text-muted-foreground hover:bg-accent/70 hover:text-foreground',
                FOCUS_RING,
              )}
            >
              <Settings aria-hidden="true" className="size-3.5" />
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
