import { AlertTriangle } from 'lucide-react';
import {
  forwardRef,
  Fragment,
  useMemo,
  type ComponentPropsWithoutRef,
} from 'react';

import {
  clampPercent,
  earliestResetAt,
  formatResetCompact,
  groupQuotaBuckets,
} from './agy-quota-utils';

import { HarnessIcon } from '@/components/bot-avatar/HarnessIcon';
import { useI18n } from '@/hooks/use-i18n';
import type { AgyQuotaSnapshot } from '@/lib/api';
import { cn } from '@/utils/cn';

const FOCUS_RING =
  'focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring';

export interface AgyQuotaChipProps extends ComponentPropsWithoutRef<'button'> {
  /** Antigravity 实时额度快照；`null` 且 `loading` 为 `true` 时呈现加载态。 */
  snapshot: AgyQuotaSnapshot | null;
  /** 首次拉取中。 */
  loading?: boolean;
  /** 窄屏折叠模式：仅展示最紧约束分组。 */
  compact?: boolean;
  /** 供 Storybook / 单测注入固定时间戳，保证倒计时稳定。 */
  nowMsOverride?: number;
}

/**
 * 左下角 24px 状态栏常驻 Antigravity 额度微芯片（RFC-1C §3.3）：
 *
 * 严格遵循 Orca `tone="plain"` 视觉克制原则：
 * - 底栏内 4px 细进度条永远不着色（`bg-muted` 轨道 + `bg-muted-foreground/40` 填充），绝不在常驻底栏制造红绿灯噪音；
 * - 清晰区分 5 态：正常分组池（如 `Gemini 22%`）、过期缓存/刷新失败（保留上次读数 + 11px 灰色 `AlertTriangle`）、
 *   未登录（`未登录`）、429 限流（`已达上限` + 重置倒计时）、首次加载（`···`）。
 */
export const AgyQuotaChip = forwardRef<HTMLButtonElement, AgyQuotaChipProps>(
  function AgyQuotaChip(
    {
      snapshot,
      loading = false,
      compact = false,
      nowMsOverride,
      className,
      ...buttonProps
    },
    ref,
  ) {
    const { pick } = useI18n();
    const nowMs = nowMsOverride ?? Date.now();

    const groups = useMemo(
      () => groupQuotaBuckets(snapshot?.buckets ?? []),
      [snapshot?.buckets],
    );

    const visibleGroups = useMemo(() => {
      if (groups.length === 0) return [];
      if (compact) {
        let tightest = groups[0];
        for (const group of groups) {
          if (
            tightest &&
            group.mostConstrained.used_percent >
              tightest.mostConstrained.used_percent
          ) {
            tightest = group;
          }
        }
        return tightest ? [tightest] : [];
      }
      return groups.slice(0, 2);
    }, [compact, groups]);

    const status = snapshot?.status ?? (loading ? 'loading' : 'unavailable');
    const isStale = Boolean(
      snapshot &&
      (snapshot.stale || (snapshot.status === 'error' && groups.length > 0)),
    );
    const rateLimitReset =
      status === 'rate_limited'
        ? formatResetCompact(earliestResetAt(snapshot?.buckets ?? []), nowMs)
        : null;

    return (
      <button
        ref={ref}
        type="button"
        data-testid="agy-quota-chip"
        data-agy-quota-status={status}
        data-agy-quota-stale={isStale ? 'true' : 'false'}
        className={cn(
          'flex h-[18px] max-w-full min-w-0 shrink items-center gap-1.5 overflow-hidden rounded-[4px] px-1.5 text-[11px] text-muted-foreground tabular-nums transition-colors hover:bg-accent hover:text-foreground',
          FOCUS_RING,
          className,
        )}
        {...buttonProps}
      >
        <HarnessIcon engine="agy" size={12} monochrome />
        <span className="sr-only">Antigravity </span>

        {loading && !snapshot ? (
          <span data-testid="agy-quota-chip-loading">
            <span aria-hidden="true">···</span>
            <span className="sr-only">
              {pick({ zh: '额度加载中', en: 'Loading quota' })}
            </span>
          </span>
        ) : status === 'missing_credentials' ? (
          <span data-testid="agy-quota-chip-signed-out" className="truncate">
            {pick({ zh: '未登录', en: 'Signed out' })}
          </span>
        ) : status === 'no_subscription' ? (
          <span data-testid="agy-quota-chip-no-plan" className="truncate">
            {pick({ zh: '无订阅', en: 'No plan' })}
          </span>
        ) : status === 'rate_limited' ? (
          <span
            data-testid="agy-quota-chip-rate-limited"
            className="inline-flex min-w-0 items-center gap-1 overflow-hidden"
          >
            <span className="truncate">
              {pick({ zh: '已达上限', en: 'Rate limited' })}
            </span>
            {rateLimitReset && (
              <span className="shrink-0 text-muted-foreground">
                · {rateLimitReset}
              </span>
            )}
          </span>
        ) : visibleGroups.length > 0 ? (
          <>
            <span className="inline-flex min-w-0 flex-1 items-center gap-1.5 overflow-hidden">
              {visibleGroups.map((group, idx) => {
                const used = clampPercent(group.mostConstrained.used_percent);
                const resetCompact =
                  used >= 80
                    ? formatResetCompact(group.mostConstrained.resets_at, nowMs)
                    : null;
                return (
                  <Fragment key={group.group}>
                    {idx > 0 && (
                      <span
                        aria-hidden="true"
                        className="hidden h-3 w-px shrink-0 bg-border sm:inline-block"
                      />
                    )}
                    <span
                      className={cn(
                        'inline-flex min-w-0 items-center gap-1',
                        idx > 0 && 'hidden sm:inline-flex',
                      )}
                    >
                      <span className="max-w-[80px] min-w-0 truncate">
                        {group.shortName}
                      </span>
                      <span className="shrink-0">{used}%</span>
                      {/* 底栏 4px 细进度条严格遵循 tone="plain" 原则：永远不着色 */}
                      <span
                        aria-hidden="true"
                        data-testid="agy-quota-chip-bar"
                        className="inline-flex h-1 w-6 shrink-0 overflow-hidden rounded-full bg-muted"
                      >
                        <span
                          style={{ width: `${used}%` }}
                          className="h-full rounded-full bg-muted-foreground/40"
                        />
                      </span>
                      {resetCompact && (
                        <span className="shrink-0 text-muted-foreground">
                          ({resetCompact})
                        </span>
                      )}
                    </span>
                  </Fragment>
                );
              })}
            </span>
            {isStale && (
              <AlertTriangle
                aria-hidden="true"
                data-testid="agy-quota-stale-icon"
                className="size-[11px] shrink-0 text-muted-foreground"
              />
            )}
          </>
        ) : (
          <span className="inline-flex items-center gap-1">
            <span aria-hidden="true">--</span>
            <span className="sr-only">
              {pick({ zh: '额度暂不可用', en: 'Quota unavailable' })}
            </span>
            {status === 'error' && (
              <AlertTriangle
                aria-hidden="true"
                data-testid="agy-quota-stale-icon"
                className="size-[11px] shrink-0 text-muted-foreground"
              />
            )}
          </span>
        )}
      </button>
    );
  },
);
