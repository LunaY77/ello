import { Check, ChevronRight, CircleAlert, Copy, RotateCw } from 'lucide-react';
import { memo, useCallback, useEffect, useId, useRef, useState } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import type { ErrorOrigin } from '@/lib/api';
import { defaultErrorHint, errorOriginLabel, errorText } from '@/lib/errors';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

export interface RunErrorCardProps {
  /** 结构化错误码（如 `common.internal_error`、`harness.context_overflow`）。 */
  errorCode: string | null;
  /** 原始错误消息（支持超长/无空格堆栈安全折行）。 */
  errorMessage: string | null;
  /** 错误责任归属方（用户/配置、本机服务、上游引擎）。 */
  origin?: ErrorOrigin | null;
  /** 是否允许直接重试。 */
  retryable?: boolean | null;
  /** 建议退避等待秒数（来自 `retry_after_seconds`）。 */
  retryAfterSeconds?: number | null;
  /** 可执行的恢复提示（如引导 `/compact`）。 */
  hint?: string | null;
  /** 服务端请求关联 ID（`request_id`）。 */
  requestId?: string | null;
  /** OpenTelemetry 链路追踪 ID（`trace_id`）。 */
  traceId?: string | null;
  /** `retryable === true` 时触发的重试回调。 */
  onRetry?: () => void;
  /** 失败时间戳（可选，用于行尾展示 `HH:MM`）。 */
  at?: string | null;
  className?: string;
}

const LONG_DETAIL_CHARS = 360;
const LONG_DETAIL_LINES = 5;

function shortDiagnosticId(id: string): string {
  const trimmed = id.trim();
  return trimmed.length > 12 ? `${trimmed.slice(0, 12)}…` : trimmed;
}

/**
 * Run 失败显式状态卡片（遵守 DESIGN.md 中性单色面板 + 细危险描边规范，严禁大面积底色填充与原始 JSON 堆砌）：
 * 统一用于已落盘的 `run.ended (failed)` 与 SSE `error` / `run.state (failed)` 事件，
 * 展示归属方标签、可执行恢复提示、可重试入口以及可复制的 `trace_id`/`request_id` 排障锚点。
 */
export const RunErrorCard = memo(function RunErrorCard({
  errorCode,
  errorMessage,
  origin,
  retryable,
  retryAfterSeconds,
  hint,
  requestId,
  traceId,
  onRetry,
  at,
  className,
}: RunErrorCardProps) {
  const { locale, pick } = useI18n();
  const detailId = useId();
  const [expanded, setExpanded] = useState(false);
  const [copiedAnchor, setCopiedAnchor] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const normalizedCode = errorCode?.trim() || null;
  const rawMessage = errorMessage?.trim() || '';
  const fallbackSummary = pick({
    zh: '运行失败，请检查配置或重试。',
    en: 'Run failed. Check configuration or try again.',
  });
  const localizedSummary = errorText(
    normalizedCode,
    rawMessage || fallbackSummary,
    locale,
  );
  const effectiveHint =
    hint?.trim() || defaultErrorHint(normalizedCode, locale) || null;
  const showHint = Boolean(effectiveHint && effectiveHint !== localizedSummary);
  const showRawDetail = Boolean(rawMessage && rawMessage !== localizedSummary);
  const isLongText = (text: string) =>
    text.length > LONG_DETAIL_CHARS ||
    text.split('\n').length > LONG_DETAIL_LINES;
  const isLongDetail = showRawDetail && isLongText(rawMessage);
  const isLongPrimary = !showRawDetail && isLongText(localizedSummary);

  const normalizedTraceId = traceId?.trim() || null;
  const normalizedRequestId = requestId?.trim() || null;
  const diagnosticAnchorKind = normalizedTraceId
    ? ('trace' as const)
    : normalizedRequestId
      ? ('request' as const)
      : null;
  const diagnosticAnchorValue = normalizedTraceId ?? normalizedRequestId;
  const diagnosticAnchor =
    diagnosticAnchorKind && diagnosticAnchorValue
      ? { kind: diagnosticAnchorKind, value: diagnosticAnchorValue }
      : null;

  const showRetryButton = retryable === true && Boolean(onRetry);
  const showFooter = showRetryButton || diagnosticAnchor !== null;

  const handleCopyAnchor = useCallback(() => {
    if (!diagnosticAnchorValue) return;
    if (typeof navigator !== 'undefined') {
      const clipboard = navigator.clipboard as Clipboard | undefined;
      void clipboard?.writeText(diagnosticAnchorValue).catch(() => {});
    }
    setCopiedAnchor(true);
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
    }
    copyTimerRef.current = setTimeout(() => {
      copyTimerRef.current = null;
      setCopiedAnchor(false);
    }, 1500);
  }, [diagnosticAnchorValue]);

  return (
    <div
      role="alert"
      data-testid="run-error-card"
      className={cn(
        'relative w-full max-w-full min-w-0 overflow-hidden rounded-lg border border-border bg-card py-2.5 pr-3.5 pl-4 text-sm text-foreground',
        className,
      )}
    >
      <span
        aria-hidden
        className="absolute inset-y-0 left-0 w-0.5 bg-destructive"
      />
      <div className="flex items-start justify-between gap-2">
        <div className="flex min-w-0 flex-wrap items-center gap-1.5">
          <CircleAlert
            aria-hidden
            className="size-3.5 shrink-0 text-destructive"
          />
          <span className="font-medium text-foreground">
            {pick({ zh: '任务失败', en: 'Run failed' })}
          </span>
          {origin && (
            <span
              data-testid="run-error-origin"
              className="rounded-sm border border-border bg-muted/60 px-1.5 py-0.5 text-2xs text-muted-foreground"
            >
              {errorOriginLabel(origin, locale)}
            </span>
          )}
          {normalizedCode && (
            <code
              data-testid="run-error-code"
              className="rounded-[4px] border border-border bg-muted px-1.5 py-0.5 font-mono text-2xs text-muted-foreground"
            >
              {normalizedCode}
            </code>
          )}
        </div>
        {at && (
          <span className="shrink-0 pt-0.5 text-2xs text-muted-foreground tabular-nums">
            {timeOfDay(at, locale)}
          </span>
        )}
      </div>

      <p
        id={isLongPrimary ? detailId : undefined}
        data-testid={isLongPrimary ? 'run-error-detail' : undefined}
        className={cn(
          'mt-1.5 text-sm leading-[1.55] [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-foreground',
          isLongPrimary && !expanded && 'line-clamp-4',
        )}
      >
        {localizedSummary}
      </p>

      {showHint && effectiveHint && (
        <p
          data-testid="run-error-hint"
          className="mt-1.5 text-xs leading-[1.5] text-muted-foreground"
        >
          {effectiveHint}
        </p>
      )}

      {isLongPrimary && (
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={detailId}
          onClick={() => {
            setExpanded((prev) => !prev);
          }}
          className="mt-1.5 inline-flex items-center gap-1 text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronRight
            aria-hidden
            className={cn(
              'size-3 transition-transform duration-[120ms]',
              expanded && 'rotate-90',
            )}
          />
          <span>
            {expanded
              ? pick({ zh: '收起详情', en: 'Hide details' })
              : pick({ zh: '展开完整报错', en: 'Show full error' })}
          </span>
        </button>
      )}

      {showRawDetail && (
        <div className="mt-2 border-t border-border pt-2">
          <div
            id={detailId}
            data-testid="run-error-detail"
            className={cn(
              'font-mono text-xs leading-[1.5] [overflow-wrap:anywhere] break-words whitespace-pre-wrap text-muted-foreground',
              isLongDetail && !expanded && 'line-clamp-4',
            )}
          >
            {rawMessage}
          </div>
          {isLongDetail && (
            <button
              type="button"
              aria-expanded={expanded}
              aria-controls={detailId}
              onClick={() => {
                setExpanded((prev) => !prev);
              }}
              className="mt-1.5 inline-flex items-center gap-1 text-2xs text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <ChevronRight
                aria-hidden
                className={cn(
                  'size-3 transition-transform duration-[120ms]',
                  expanded && 'rotate-90',
                )}
              />
              <span>
                {expanded
                  ? pick({ zh: '收起详情', en: 'Hide details' })
                  : pick({ zh: '展开完整报错', en: 'Show full error' })}
              </span>
            </button>
          )}
        </div>
      )}

      {showFooter && (
        <div className="mt-2 flex flex-wrap items-center justify-between gap-2 border-t border-border/60 pt-2">
          <div className="flex items-center gap-2">
            {showRetryButton && onRetry && (
              <button
                type="button"
                data-testid="run-error-retry"
                onClick={onRetry}
                className="inline-flex h-6 cursor-pointer items-center gap-1 rounded-sm border border-border bg-background px-2 text-2xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
              >
                <RotateCw aria-hidden className="size-3 shrink-0" />
                <span>
                  {retryAfterSeconds && retryAfterSeconds > 0
                    ? pick({
                        zh: `重试（建议等待 ${retryAfterSeconds}s）`,
                        en: `Retry (wait ${retryAfterSeconds}s)`,
                      })
                    : pick({ zh: '重试', en: 'Retry' })}
                </span>
              </button>
            )}
          </div>
          {diagnosticAnchor && (
            <button
              type="button"
              data-testid="run-error-trace-anchor"
              title={diagnosticAnchor.value}
              onClick={handleCopyAnchor}
              className="ml-auto inline-flex cursor-pointer items-center gap-1 rounded-sm px-1.5 py-0.5 font-mono text-2xs text-muted-foreground transition-colors duration-[120ms] hover:bg-muted hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              {copiedAnchor ? (
                <>
                  <Check aria-hidden className="size-3 shrink-0" />
                  <span>{pick({ zh: '已复制', en: 'Copied' })}</span>
                  <span className="sr-only">
                    {pick({
                      zh: `排障标识 ${diagnosticAnchor.value}`,
                      en: `diagnostic ID ${diagnosticAnchor.value}`,
                    })}
                  </span>
                </>
              ) : (
                <>
                  <Copy aria-hidden className="size-3 shrink-0" />
                  <span>
                    {diagnosticAnchor.kind === 'trace' ? 'trace ' : 'req '}
                    {shortDiagnosticId(diagnosticAnchor.value)}
                  </span>
                  <span className="sr-only">
                    {pick({
                      zh: `，复制排障标识 ${diagnosticAnchor.value}`,
                      en: `, copy diagnostic ID ${diagnosticAnchor.value}`,
                    })}
                  </span>
                </>
              )}
            </button>
          )}
        </div>
      )}
    </div>
  );
});
