import { ChevronRight, GitFork } from 'lucide-react';
import { useId, useState } from 'react';
import { Streamdown } from 'streamdown';

import type { MergedSideChatReceipt } from './side-chat-store';

import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface MergedSideChatNoticeProps {
  receipt: MergedSideChatReceipt;
  onInspectSideChat?: (sideChatId: string) => void;
}

/**
 * `btw` 旁路结论回并主对话尾部的结构化轻量回执（FE-P0-7）：
 * 仅追加在主线程尾部以保护前缀 KV Cache，默认展开关键结论，支持点击溯源查看原旁路记录。
 */
export function MergedSideChatNotice({
  receipt,
  onInspectSideChat,
}: MergedSideChatNoticeProps) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState(true);
  const bodyId = useId();

  return (
    <section
      aria-label={t('fork.mergedReceiptTitle', { title: receipt.title })}
      data-testid="merged-side-chat-notice"
      data-side-chat-id={receipt.sideChatId}
      className="rounded-lg border border-border bg-secondary/35 px-3.5 py-2.5 text-xs"
    >
      <div className="flex flex-wrap items-center gap-2">
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={bodyId}
          onClick={() => {
            setExpanded((prev) => !prev);
          }}
          className="inline-flex min-w-0 items-center gap-1.5 rounded-sm text-left font-medium text-foreground transition-colors duration-[150ms] hover:text-primary focus-visible:outline-2 focus-visible:outline-ring"
        >
          <ChevronRight
            aria-hidden
            className={cn(
              'size-3 shrink-0 text-muted-foreground transition-transform duration-[150ms]',
              expanded && 'rotate-90',
            )}
          />
          <GitFork
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <span className="truncate">
            {t('fork.mergedReceiptTitle', { title: receipt.title })}
          </span>
        </button>

        <span className="text-2xs text-muted-foreground tabular-nums">
          {t('fork.mergedReceiptMeta', { count: receipt.turnCount })}
        </span>

        {onInspectSideChat && (
          <button
            type="button"
            onClick={() => {
              onInspectSideChat(receipt.sideChatId);
            }}
            className="ml-auto shrink-0 rounded-sm text-2xs text-link underline-offset-2 hover:underline focus-visible:outline-2 focus-visible:outline-ring"
          >
            {t('fork.mergedInspect')}
          </button>
        )}
      </div>

      <div
        id={bodyId}
        hidden={!expanded}
        className="prose-sm mt-2 border-t border-border/70 pt-2 text-xs leading-relaxed break-words text-foreground [&_blockquote]:my-1 [&_blockquote]:border-l-2 [&_blockquote]:border-border [&_blockquote]:pl-2.5 [&_blockquote]:text-muted-foreground [&_code]:rounded [&_code]:bg-muted [&_code]:px-1 [&_code]:font-mono [&_code]:text-2xs [&_p]:my-1 [&_ul]:my-1 [&_ul]:list-disc [&_ul]:pl-4"
      >
        {expanded && <Streamdown>{receipt.summary}</Streamdown>}
      </div>
    </section>
  );
}
