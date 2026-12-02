import { ChevronDown, ChevronUp, MessageSquareText, X } from 'lucide-react';
import { useState } from 'react';

import { useI18n } from '@/hooks/use-i18n';
import { formatCommentHost } from '@/lib/desktop';
import type { BrowserElementComment } from '@/store/ui';

export interface BrowserCommentsBarProps {
  comments: readonly BrowserElementComment[];
  onRemove: (id: string) => void;
  onClearAll: () => void;
  defaultExpanded?: boolean;
}

/**
 * 左侧 Composer 容器最顶部的网页元素批注折叠条（对标 Antigravity `💬 N Comments`）。
 * 折叠时仅占一行主题色顶栏，展开后内联展示局部元素缩略图、选择器、域名与批注正文，不遮挡右侧原生浏览器视图。
 */
export function BrowserCommentsBar({
  comments,
  onRemove,
  onClearAll,
  defaultExpanded = false,
}: BrowserCommentsBarProps) {
  const { t } = useI18n();
  const [expanded, setExpanded] = useState(defaultExpanded);

  if (comments.length === 0) return null;

  const countLabel =
    comments.length === 1
      ? t('browser.commentsSingle')
      : t('browser.commentsPlural', { count: comments.length });

  return (
    <div
      data-testid="composer-browser-comments-bar"
      className="overflow-hidden rounded-t-[11px] border-b border-border bg-primary/10"
    >
      <div className="flex min-h-8 items-center justify-between gap-2 px-3 py-1">
        <button
          type="button"
          aria-expanded={expanded}
          data-testid="composer-browser-comments-toggle"
          onClick={() => {
            setExpanded((prev) => !prev);
          }}
          className="flex min-w-0 flex-1 items-center gap-1.5 rounded-sm py-0.5 text-left text-xs font-medium text-foreground focus-visible:outline-2 focus-visible:outline-ring"
        >
          <MessageSquareText
            aria-hidden
            className="size-3.5 shrink-0 text-primary"
          />
          <span className="truncate tabular-nums">{countLabel}</span>
          {expanded ? (
            <ChevronUp
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          ) : (
            <ChevronDown
              aria-hidden
              className="size-3.5 shrink-0 text-muted-foreground"
            />
          )}
        </button>

        {expanded ? (
          <button
            type="button"
            data-testid="composer-browser-comments-clear"
            onClick={onClearAll}
            className="shrink-0 rounded-sm px-1.5 py-0.5 text-2xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
          >
            {t('browser.commentsClearAll')}
          </button>
        ) : null}
      </div>

      {expanded ? (
        <ul
          aria-label={t('browser.commentsHeader')}
          data-testid="composer-browser-comments-list"
          className="max-h-56 divide-y divide-border overflow-y-auto border-t border-border bg-card"
        >
          {comments.map((item) => (
            <li
              key={item.id}
              data-testid="composer-browser-comment-item"
              className="flex items-start gap-2.5 px-3 py-2"
            >
              {item.screenshotDataUrl ? (
                <img
                  src={item.screenshotDataUrl}
                  alt={item.cssSelector || item.tagName}
                  className="mt-0.5 h-10 w-14 shrink-0 rounded border border-border bg-muted object-cover"
                />
              ) : null}

              <div className="min-w-0 flex-1 space-y-0.5">
                <div className="flex min-w-0 items-center gap-1.5">
                  <code className="max-w-[65%] truncate rounded bg-muted px-1.5 py-0.5 font-mono text-2xs text-foreground">
                    {item.cssSelector || item.tagName}
                  </code>
                  <span className="min-w-0 truncate text-2xs text-muted-foreground">
                    {formatCommentHost(item.url)}
                  </span>
                </div>
                <p className="line-clamp-2 text-xs leading-snug text-foreground">
                  {item.comment}
                </p>
              </div>

              <button
                type="button"
                aria-label={t('browser.commentsRemove')}
                onClick={() => {
                  onRemove(item.id);
                }}
                className="flex size-5 shrink-0 items-center justify-center rounded-sm text-muted-foreground hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
              >
                <X aria-hidden className="size-3.5" />
              </button>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
}
