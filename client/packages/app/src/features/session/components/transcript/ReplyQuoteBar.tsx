import { ChevronDown, Reply, X } from 'lucide-react';
import { useId, useState } from 'react';

import type { ReplyQuote } from './transcript-state';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface ReplyQuoteBarProps {
  quote: ReplyQuote;
  /** 点击引用摘录时平滑回跳到原回复并短暂高亮。 */
  onJumpToSource: (stepKey: string) => void;
  /** 清除 `reply_to_node_id` 绑定。 */
  onClear: () => void;
}

/**
 * 吸附在输入框正上方的引用回复条（FE-P1-2）：
 * 挂载在 `SessionView` 与 `Composer` 之间（不修改 `components/composer/`），
 * 支持点击回跳原消息、展开完整引用内容与一键取消。
 */
export function ReplyQuoteBar({
  quote,
  onJumpToSource,
  onClear,
}: ReplyQuoteBarProps) {
  const { t } = useI18n();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const detailsId = useId();
  const hasMoreDetails =
    quote.fullText.trim().length > quote.excerpt.trim().length;

  return (
    <div
      role="region"
      aria-label={t('reply.replyingTo')}
      data-testid="reply-quote-bar"
      data-reply-node-id={quote.nodeId}
      className="mx-auto w-full max-w-[calc(720rem/14+48rem/14)] px-6 pb-1.5"
    >
      <div className="rounded-lg border border-border bg-secondary/55 px-3 py-1.5 text-xs">
        <div className="flex items-center gap-2">
          <Reply
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <button
            type="button"
            title={t('reply.jumpToSource')}
            onClick={() => {
              onJumpToSource(quote.stepKey);
            }}
            className="flex min-w-0 flex-1 items-baseline gap-1.5 rounded-sm text-left transition-colors duration-[150ms] hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            <span className="shrink-0 font-medium text-muted-foreground">
              {t('reply.replyingTo')}
              {quote.authorLabel ? ` ${quote.authorLabel}` : ''}
            </span>
            <span className="min-w-0 truncate text-foreground">
              {quote.excerpt}
            </span>
          </button>

          {hasMoreDetails && (
            <button
              type="button"
              aria-expanded={detailsOpen}
              aria-controls={detailsId}
              onClick={() => {
                setDetailsOpen((prev) => !prev);
              }}
              className="inline-flex shrink-0 items-center gap-0.5 rounded-sm px-1.5 py-0.5 text-2xs text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <span>
                {detailsOpen ? t('reply.hideDetails') : t('reply.showDetails')}
              </span>
              <ChevronDown
                aria-hidden
                className={cn(
                  'size-3 transition-transform duration-[150ms]',
                  detailsOpen && 'rotate-180',
                )}
              />
            </button>
          )}

          <Tooltip>
            <TooltipTrigger asChild>
              <button
                type="button"
                aria-label={t('reply.clear')}
                onClick={onClear}
                className="flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors duration-[150ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <X aria-hidden className="size-3.5" />
              </button>
            </TooltipTrigger>
            <TooltipContent>{t('reply.clear')}</TooltipContent>
          </Tooltip>
        </div>

        {hasMoreDetails && (
          <div
            id={detailsId}
            hidden={!detailsOpen}
            className="mt-1.5 max-h-36 overflow-y-auto border-t border-border/70 pt-1.5 text-xs leading-relaxed break-words whitespace-pre-wrap text-muted-foreground"
          >
            {detailsOpen && quote.fullText}
          </div>
        )}
      </div>
    </div>
  );
}
