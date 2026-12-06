import { ChevronDown, ChevronUp, X } from 'lucide-react';
import { useEffect, useRef, type KeyboardEvent } from 'react';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface TerminalSearchBarProps {
  query: string;
  caseSensitive: boolean;
  /** 当前命中索引（0-based）；无命中时为 -1。 */
  resultIndex: number;
  /** 总命中条数。 */
  resultCount: number;
  onQueryChange: (next: string) => void;
  onToggleCaseSensitive: () => void;
  onFindPrevious: () => void;
  onFindNext: () => void;
  onClose: () => void;
  autoFocus?: boolean;
  className?: string;
}

/**
 * 终端右上角极简 `h-7` 单行查找条（⌘F 触发，Esc 关闭并归焦至 xterm）。
 */
export function TerminalSearchBar({
  query,
  caseSensitive,
  resultIndex,
  resultCount,
  onQueryChange,
  onToggleCaseSensitive,
  onFindPrevious,
  onFindNext,
  onClose,
  autoFocus = true,
  className,
}: TerminalSearchBarProps) {
  const { t } = useI18n();
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!autoFocus) return;
    inputRef.current?.focus();
    inputRef.current?.select();
  }, [autoFocus]);

  const handleKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Escape') {
      event.preventDefault();
      event.stopPropagation();
      onClose();
      return;
    }
    if (event.key === 'Enter' && !event.nativeEvent.isComposing) {
      event.preventDefault();
      if (event.shiftKey) {
        onFindPrevious();
      } else {
        onFindNext();
      }
    }
  };

  const hasQuery = query.length > 0;
  const counterLabel = !hasQuery
    ? ''
    : resultCount > 0
      ? `${String(Math.max(1, resultIndex + 1))}/${String(resultCount)}`
      : t('term.findNoResults');

  return (
    <div
      role="search"
      aria-label={t('term.find')}
      data-testid="terminal-search-bar"
      className={cn(
        'flex h-7 max-w-[calc(100%-16px)] items-center gap-1 rounded-[6px] border border-border bg-popover px-1.5 text-popover-foreground shadow-sm',
        className,
      )}
    >
      <input
        ref={inputRef}
        type="text"
        value={query}
        onChange={(event) => {
          onQueryChange(event.target.value);
        }}
        onKeyDown={handleKeyDown}
        placeholder={t('term.findPlaceholder')}
        aria-label={t('term.findPlaceholder')}
        autoComplete="off"
        spellCheck={false}
        className="w-32 min-w-16 flex-1 bg-transparent font-mono text-xs text-foreground placeholder:text-muted-foreground focus:outline-none"
      />
      {hasQuery ? (
        <span
          aria-live="polite"
          data-testid="terminal-search-count"
          className={cn(
            'shrink-0 px-1 text-2xs tabular-nums',
            resultCount === 0 ? 'text-destructive' : 'text-muted-foreground',
          )}
        >
          {counterLabel}
        </span>
      ) : null}
      <Button
        type="button"
        variant={caseSensitive ? 'secondary' : 'ghost'}
        size="icon-xs"
        aria-label={t('term.findCaseSensitive')}
        aria-pressed={caseSensitive}
        onClick={onToggleCaseSensitive}
        className="h-5 w-5 shrink-0 font-mono text-2xs"
      >
        Aa
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={t('term.findPrevious')}
        disabled={!hasQuery || resultCount === 0}
        onClick={onFindPrevious}
        className="h-5 w-5 shrink-0"
      >
        <ChevronUp aria-hidden className="size-3.5" />
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={t('term.findNext')}
        disabled={!hasQuery || resultCount === 0}
        onClick={onFindNext}
        className="h-5 w-5 shrink-0"
      >
        <ChevronDown aria-hidden className="size-3.5" />
      </Button>
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={t('term.findClose')}
        onClick={onClose}
        className="h-5 w-5 shrink-0"
      >
        <X aria-hidden className="size-3.5" />
      </Button>
    </div>
  );
}
