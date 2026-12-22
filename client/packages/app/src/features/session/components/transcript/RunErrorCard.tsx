import { ChevronRight, CircleAlert } from 'lucide-react';
import { memo, useId, useState } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import { errorText } from '@/lib/errors';
import { cn } from '@/utils/cn';
import { timeOfDay } from '@/utils/format';

export interface RunErrorCardProps {
  /** 结构化错误码（如 `INTERNAL_ERROR`、`PERMISSION_DENIED`）。 */
  errorCode: string | null;
  /** 原始错误消息（支持超长/无空格堆栈安全折行）。 */
  errorMessage: string | null;
  /** 失败时间戳（可选，用于行尾展示 `HH:MM`）。 */
  at?: string | null;
  className?: string;
}

const LONG_DETAIL_CHARS = 360;
const LONG_DETAIL_LINES = 5;

/**
 * Run 失败显式状态卡片（遵守 DESIGN.md 中性单色面板 + 细危险描边/语义小圆点规范，严禁大面积底色填充）：
 * 统一用于已落盘的 `run.ended (failed)` 与 SSE `error` / `run.state (failed)` 事件。
 */
export const RunErrorCard = memo(function RunErrorCard({
  errorCode,
  errorMessage,
  at,
  className,
}: RunErrorCardProps) {
  const { locale, pick } = useI18n();
  const detailId = useId();
  const [expanded, setExpanded] = useState(false);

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
  const showRawDetail = Boolean(rawMessage && rawMessage !== localizedSummary);
  const isLongText = (text: string) =>
    text.length > LONG_DETAIL_CHARS ||
    text.split('\n').length > LONG_DETAIL_LINES;
  const isLongDetail = showRawDetail && isLongText(rawMessage);
  const isLongPrimary = !showRawDetail && isLongText(localizedSummary);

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
    </div>
  );
});
