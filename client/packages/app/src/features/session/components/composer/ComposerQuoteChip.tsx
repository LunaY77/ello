import { X } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';

import {
  Popover,
  PopoverAnchor,
  PopoverContent,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import type { ComposerQuoteItem } from '@/store/composer-drafts';
import { cn } from '@/utils/cn';

const HOVER_OPEN_DELAY_MS = 180;
const HOVER_CLOSE_DELAY_MS = 90;

/** 折叠换行符为单个空格，供轻蓝引用胶囊单行截断展示。 */
function collapseQuoteSingleLine(text: string): string {
  return text.replace(/\s+/g, ' ').trim();
}

export interface ComposerQuoteChipProps {
  quote: ComposerQuoteItem;
  onRemove: (quoteId: string) => void;
  /** 仅用于 Storybook/测试态强制展开悬停全文浮层。 */
  defaultPreviewOpen?: boolean;
}

/**
 * Composer 顶部单条轻蓝引用胶囊（对标 Antigravity `uploaded_media_19`）：
 * - `bg-link/12 border-link/20 text-link`，左侧双引号锚点 + 单行截断 + `×` 移除；
 * - 悬停 180ms 弹出完整原文可滚浮层，鼠标移入浮层保持展开。
 */
export function ComposerQuoteChip({
  quote,
  onRemove,
  defaultPreviewOpen = false,
}: ComposerQuoteChipProps) {
  const { pick } = useI18n();
  const [open, setOpen] = useState(defaultPreviewOpen);
  const openTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearTimers = useCallback(() => {
    if (openTimerRef.current) {
      clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    if (closeTimerRef.current) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  useEffect(
    () => () => {
      clearTimers();
    },
    [clearTimers],
  );

  const scheduleOpen = useCallback(() => {
    if (closeTimerRef.current) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
    if (open) return;
    openTimerRef.current = setTimeout(() => {
      setOpen(true);
      openTimerRef.current = null;
    }, HOVER_OPEN_DELAY_MS);
  }, [open]);

  const scheduleClose = useCallback(() => {
    if (openTimerRef.current) {
      clearTimeout(openTimerRef.current);
      openTimerRef.current = null;
    }
    closeTimerRef.current = setTimeout(() => {
      setOpen(false);
      closeTimerRef.current = null;
    }, HOVER_CLOSE_DELAY_MS);
  }, []);

  const cancelClose = useCallback(() => {
    if (closeTimerRef.current) {
      clearTimeout(closeTimerRef.current);
      closeTimerRef.current = null;
    }
  }, []);

  const previewLine = collapseQuoteSingleLine(quote.text);

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverAnchor asChild>
        <div
          data-testid="composer-quote-chip"
          onMouseEnter={scheduleOpen}
          onMouseLeave={scheduleClose}
          className={cn(
            'ello-enter-chip group/quote inline-flex h-7 max-w-[min(100%,340px)] cursor-default items-center gap-1.5 rounded-[7px] border border-link/20 bg-link/12 px-2.5 text-link transition-colors duration-[120ms] select-none',
            'pointer-hover:hover:bg-link/18',
          )}
        >
          <span
            aria-hidden="true"
            className="shrink-0 text-sm leading-none font-semibold text-link"
          >
            “
          </span>
          <span className="min-w-0 truncate text-xs font-medium text-link">
            {previewLine}
          </span>
          <button
            type="button"
            data-testid="composer-quote-chip-remove"
            aria-label={pick({ zh: '移除引用', en: 'Remove quote' })}
            onClick={(event) => {
              event.stopPropagation();
              clearTimers();
              setOpen(false);
              onRemove(quote.id);
            }}
            className={cn(
              'inline-flex size-4 shrink-0 cursor-pointer items-center justify-center rounded-[4px] text-link/70 transition-[opacity,background-color,color,transform] duration-[120ms] hover:bg-link/15 hover:text-link focus-visible:opacity-100 focus-visible:outline-2 focus-visible:outline-ring active:scale-[0.95]',
              'pointer-hover:opacity-65 pointer-hover:group-hover/quote:opacity-100',
            )}
          >
            <X aria-hidden="true" className="size-[11px]" />
          </button>
        </div>
      </PopoverAnchor>
      <PopoverContent
        side="top"
        align="start"
        sideOffset={8}
        data-testid="composer-quote-popover"
        onOpenAutoFocus={(event) => {
          event.preventDefault();
        }}
        onCloseAutoFocus={(event) => {
          event.preventDefault();
        }}
        onMouseEnter={cancelClose}
        onMouseLeave={scheduleClose}
        className="max-h-[200px] w-auto max-w-[380px] min-w-[200px] origin-bottom-left overflow-y-auto rounded-[10px] border border-border bg-popover px-3.5 py-2.5 text-popover-foreground shadow-md duration-[130ms] data-[state=closed]:duration-[90ms] data-[state=closed]:ease-[var(--ease-out)]"
      >
        <p className="text-sm leading-[20px] break-words whitespace-pre-wrap text-foreground">
          {quote.text}
        </p>
      </PopoverContent>
    </Popover>
  );
}

/** Composer 顶部引用胶囊承托区：无引用时不占高度（0px），支持 1 条或多条轻蓝引用胶囊。 */
export function ComposerQuoteChipsBar({
  quotes,
  onRemove,
  defaultPreviewOpen = false,
}: {
  quotes: readonly ComposerQuoteItem[];
  onRemove: (quoteId: string) => void;
  defaultPreviewOpen?: boolean;
}) {
  if (quotes.length === 0) return null;
  return (
    <div
      data-testid="composer-quote-chips"
      className="flex flex-wrap items-center gap-1.5 px-3 pt-2.5 pb-0.5"
    >
      {quotes.map((quote, index) => (
        <ComposerQuoteChip
          key={quote.id}
          quote={quote}
          onRemove={onRemove}
          defaultPreviewOpen={defaultPreviewOpen && index === 0}
        />
      ))}
    </div>
  );
}
