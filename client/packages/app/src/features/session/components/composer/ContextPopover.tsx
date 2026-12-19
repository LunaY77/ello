import { Layers, Minimize2 } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';

import { usePaneActive } from '@/components/layouts';
import { Button } from '@/components/ui/button';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import type { ContextBreakdown } from '@/lib/api';
import {
  computeExactContextStats,
  formatCompactTokens,
  formatExactContextPct,
  formatExactTokens,
  formatMaxTokensLabel,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

const RING_RADIUS = 6;
const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;
const HOVER_OPEN_DELAY_MS = 150;
const HOVER_CLOSE_DELAY_MS = 180;

export interface ContextPopoverProps {
  /** 当前已用上下文（精确整型 Token 数）。 */
  ctxTokens: number;
  /** 上一条回复后的快照值（精确整型 Token 数），运行中展示且绝不归零。 */
  ctxPrevTokens: number;
  /** 上下文窗口大小（精确整型 Token 数）。 */
  ctxWindow?: number;
  /** 是否正在运行/流式输出。 */
  running: boolean;
  /** 可选精确整型 7 行明细（直连后端 `session.context.breakdown`）。 */
  breakdown?: ContextBreakdown | null;
  compacting?: boolean;
  onCompact?: () => void;
  /** 点击「查看提示词与上下文」时打开/聚焦右侧工作台原生 Tab。 */
  onOpenInspector?: () => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultOpen?: boolean;
}

/**
 * C16 双态精确整型 Context 进度环与 7 行明细弹层：
 * - `<90%` 中性灰、`90%–94%` `--warning-dot` 环 + `--warning` 字、`>=95%` `--destructive`；
 * - 仅 Hover 预览态不抢编辑器焦点；点击/键盘固定态正常移焦，`Esc` 归还触发钮；
 * - 透明鼠标过渡桥随 Radix `data-side`（`top` / `bottom`）动态贴合；
 * - `usePaneActive() === false` 自动收起。
 */
export function ContextPopover({
  ctxTokens,
  ctxPrevTokens,
  ctxWindow,
  running,
  breakdown,
  compacting = false,
  onCompact,
  onOpenInspector,
  defaultOpen = false,
}: ContextPopoverProps) {
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const [open, setOpen] = useState(defaultOpen);
  const pinnedRef = useRef(defaultOpen);
  const [lastNonZeroTokens, setLastNonZeroTokens] = useState(0);
  const hoverOpenTimerRef = useRef<number | null>(null);
  const hoverCloseTimerRef = useRef<number | null>(null);

  const clearHoverTimers = useCallback(() => {
    if (hoverOpenTimerRef.current !== null) {
      window.clearTimeout(hoverOpenTimerRef.current);
      hoverOpenTimerRef.current = null;
    }
    if (hoverCloseTimerRef.current !== null) {
      window.clearTimeout(hoverCloseTimerRef.current);
      hoverCloseTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearHoverTimers, [clearHoverTimers]);

  useEffect(() => {
    if (!paneActive) {
      clearHoverTimers();
      pinnedRef.current = false;
      setOpen(false);
    }
  }, [clearHoverTimers, paneActive]);

  const scheduleHoverOpen = () => {
    if (pinnedRef.current) return;
    if (hoverCloseTimerRef.current !== null) {
      window.clearTimeout(hoverCloseTimerRef.current);
      hoverCloseTimerRef.current = null;
    }
    if (open) return;
    if (hoverOpenTimerRef.current !== null) return;
    hoverOpenTimerRef.current = window.setTimeout(() => {
      hoverOpenTimerRef.current = null;
      pinnedRef.current = false;
      setOpen(true);
    }, HOVER_OPEN_DELAY_MS);
  };

  const scheduleHoverClose = () => {
    if (pinnedRef.current) return;
    if (hoverOpenTimerRef.current !== null) {
      window.clearTimeout(hoverOpenTimerRef.current);
      hoverOpenTimerRef.current = null;
    }
    if (hoverCloseTimerRef.current !== null) {
      window.clearTimeout(hoverCloseTimerRef.current);
    }
    hoverCloseTimerRef.current = window.setTimeout(() => {
      hoverCloseTimerRef.current = null;
      if (!pinnedRef.current) {
        setOpen(false);
      }
    }, HOVER_CLOSE_DELAY_MS);
  };

  const candidateNonZero = Math.max(
    Math.round(Math.max(0, ctxTokens)),
    Math.round(Math.max(0, ctxPrevTokens)),
  );
  useEffect(() => {
    if (candidateNonZero > 0) {
      setLastNonZeroTokens(candidateNonZero);
    }
  }, [candidateNonZero]);

  const effectiveLastNonZero =
    candidateNonZero > 0 ? candidateNonZero : lastNonZeroTokens;

  const stats = computeExactContextStats({
    tokens: ctxTokens,
    prevTokens: ctxPrevTokens,
    window: ctxWindow,
    running,
    breakdown,
    lastNonZeroTokens: effectiveLastNonZero,
  });

  const isCritical = stats.usedPct >= 95;
  const isWarning = stats.usedPct >= 90 && stats.usedPct < 95;

  const ringStrokeClass = isCritical
    ? 'stroke-[var(--destructive)]'
    : isWarning
      ? 'stroke-[var(--warning-dot)]'
      : 'stroke-foreground/80';
  const barFillClass = isCritical
    ? 'bg-[var(--destructive)]'
    : isWarning
      ? 'bg-[var(--warning-dot)]'
      : 'bg-foreground/80';
  const summaryToneClass = isCritical
    ? 'text-[var(--destructive)]'
    : isWarning
      ? 'text-[var(--warning)]'
      : 'text-muted-foreground';

  const dashOffset = RING_CIRCUMFERENCE * (1 - stats.usedPct / 100);
  const compactTotal = formatCompactTokens(stats.totalTokens);
  const maxLabel = formatMaxTokensLabel(stats.maxTokens);
  const summaryLabel = `${t('ctx.title')} ${compactTotal}/${maxLabel}`;
  const showCompactAction =
    !running && Boolean(onCompact) && stats.totalTokens > 0;
  const showActionsSection = Boolean(onOpenInspector) || showCompactAction;

  return (
    <Popover
      open={open}
      onOpenChange={(nextOpen) => {
        clearHoverTimers();
        if (nextOpen) {
          pinnedRef.current = true;
          setOpen(true);
        } else {
          pinnedRef.current = false;
          setOpen(false);
        }
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          aria-label={summaryLabel}
          data-testid="context-popover-trigger"
          data-context-tone={
            isCritical ? 'critical' : isWarning ? 'warning' : 'normal'
          }
          onMouseEnter={scheduleHoverOpen}
          onMouseLeave={scheduleHoverClose}
          className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <svg
            viewBox="0 0 16 16"
            aria-hidden="true"
            className="size-4 -rotate-90"
          >
            <circle
              cx="8"
              cy="8"
              r={RING_RADIUS}
              fill="none"
              strokeWidth="2"
              className="stroke-border"
            />
            <circle
              cx="8"
              cy="8"
              r={RING_RADIUS}
              fill="none"
              strokeWidth="2"
              strokeLinecap="round"
              strokeDasharray={RING_CIRCUMFERENCE.toFixed(2)}
              strokeDashoffset={dashOffset.toFixed(2)}
              data-testid="context-ring-progress"
              className={cn(
                'transition-[stroke-dashoffset] duration-300 motion-reduce:transition-none',
                ringStrokeClass,
              )}
            />
          </svg>
        </button>
      </PopoverTrigger>
      <PopoverContent
        aria-label={t('ctx.title')}
        side="top"
        align="end"
        sideOffset={8}
        collisionPadding={8}
        onMouseEnter={scheduleHoverOpen}
        onMouseLeave={scheduleHoverClose}
        onOpenAutoFocus={(event) => {
          // 仅 Hover 预览态不抢编辑器焦点；点击/键盘固定态正常移焦
          if (!pinnedRef.current) {
            event.preventDefault();
          }
        }}
        className="group relative w-[288px] max-w-[calc(100vw-16px)] rounded-[8px] border border-border bg-popover p-3 text-popover-foreground shadow-none"
      >
        {/* 动态透明 Hover 过渡桥：随 Radix data-side 贴合触发钮与弹层间隙 */}
        <span
          aria-hidden="true"
          className="pointer-events-auto absolute inset-x-0 h-3 group-data-[side=bottom]:-top-3 group-data-[side=top]:-bottom-3"
        />

        <div className="flex items-baseline justify-between gap-2 text-xs">
          <span className="font-medium text-foreground">{t('ctx.title')}</span>
          <span
            data-testid="context-total-summary"
            className={cn('font-mono text-xs tabular-nums', summaryToneClass)}
          >
            {compactTotal}/{maxLabel}
          </span>
        </div>

        <div
          role="progressbar"
          aria-label={t('ctx.title')}
          aria-valuemin={0}
          aria-valuemax={100}
          aria-valuenow={Number(stats.usedPct.toFixed(1))}
          className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-muted"
        >
          <div
            className={cn(
              'h-full w-full origin-left rounded-full transition-transform duration-[220ms] ease-[var(--ease-out)] motion-reduce:transition-none',
              barFillClass,
            )}
            style={{
              transform: `scaleX(${(Math.min(100, Math.max(1, stats.usedPct)) / 100).toFixed(4)})`,
            }}
          />
        </div>

        {running ? (
          <div className="mt-2.5 flex flex-col gap-1">
            <p className="text-xs text-muted-foreground">
              {t('ctx.estimated')}
            </p>
            <p
              data-testid="context-streaming-exact"
              className="font-mono text-2xs text-foreground tabular-nums"
            >
              {formatExactTokens(stats.totalTokens)} /{' '}
              {formatExactTokens(stats.maxTokens)}
            </p>
          </div>
        ) : (
          <dl className="mt-2.5 flex flex-col gap-1 text-xs">
            {stats.rows.map((row) => (
              <div
                key={row.key}
                className="flex items-center justify-between gap-2"
              >
                <dt className="truncate text-muted-foreground">{t(row.key)}</dt>
                <dd className="flex shrink-0 items-center gap-2 font-mono text-2xs tabular-nums">
                  <span className="text-foreground">
                    {formatExactTokens(row.tokens)}
                  </span>
                  <span className="w-10 text-right text-muted-foreground">
                    {formatExactContextPct(row.pct)}
                  </span>
                </dd>
              </div>
            ))}
          </dl>
        )}

        {showActionsSection ? (
          <div className="mt-3 flex flex-col gap-1.5 border-t border-border pt-2.5">
            {onOpenInspector ? (
              <Button
                type="button"
                variant="secondary"
                size="sm"
                data-testid="context-open-inspector"
                onClick={() => {
                  clearHoverTimers();
                  pinnedRef.current = false;
                  setOpen(false);
                  onOpenInspector();
                }}
                className="ello-press h-7 w-full gap-1.5 border border-border bg-accent text-xs font-medium text-foreground hover:bg-accent/80"
              >
                <Layers aria-hidden className="size-3.5" />
                <span>{t('ctx.inspectPrompt')}</span>
              </Button>
            ) : null}
            {showCompactAction && onCompact ? (
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={compacting}
                onClick={onCompact}
                className="ello-press h-7 w-full gap-1.5 text-xs"
              >
                <Minimize2 aria-hidden className="size-3.5" />
                <span>{t('ctx.compact')}</span>
              </Button>
            ) : null}
          </div>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
