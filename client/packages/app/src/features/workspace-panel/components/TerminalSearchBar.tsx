import { ChevronDown, ChevronUp, X } from 'lucide-react';
import { useEffect, useRef, type KeyboardEvent } from 'react';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface TerminalSearchBarProps {
  query: string;
  caseSensitive: boolean;
  regex: boolean;
  /** 当前命中索引（0-based）；无命中时为 -1。 */
  resultIndex: number;
  /** 总命中条数。 */
  resultCount: number;
  onQueryChange: (next: string) => void;
  onToggleCaseSensitive: () => void;
  onToggleRegex: () => void;
  onFindPrevious: () => void;
  onFindNext: () => void;
  onClose: () => void;
  autoFocus?: boolean;
  /** 每次递增时强制重新聚焦并全选查找框（用于已打开状态下再次按 ⌘F）。 */
  focusSeq?: number;
  className?: string;
}

/**
 * 终端右上角轻浮单行查找条（⌘F 专属，1:1 对标 Orca TerminalSearch）：
 * 无边框输入 + `Aa` + `.*` + `0/0` 或 `1/N` `tabular-nums` + 竖隔线 + `↑`/`↓` + 竖隔线 + `×`。
 */
export function TerminalSearchBar({
  query,
  caseSensitive,
  regex,
  resultIndex,
  resultCount,
  onQueryChange,
  onToggleCaseSensitive,
  onToggleRegex,
  onFindPrevious,
  onFindNext,
  onClose,
  autoFocus = true,
  focusSeq = 0,
  className,
}: TerminalSearchBarProps) {
  const { t } = useI18n();
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    if (!autoFocus && focusSeq === 0) return;
    inputRef.current?.focus();
    inputRef.current?.select();
  }, [autoFocus, focusSeq]);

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
    ? '0/0'
    : resultCount > 0
      ? `${String(Math.max(1, resultIndex + 1))}/${String(resultCount)}`
      : '0/0';

  return (
    <div
      role="search"
      aria-label={t('term.find')}
      data-testid="terminal-search-bar"
      className={cn(
        'flex h-[30px] w-[min(312px,calc(100%-16px))] min-w-0 items-center gap-1 overflow-hidden rounded-[8px] border border-border bg-popover/95 px-2 text-popover-foreground shadow-sm backdrop-blur-sm @max-[220px]:gap-0.5 @max-[220px]:px-1',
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
        className="w-20 min-w-0 flex-1 bg-transparent font-mono text-xs text-foreground placeholder:text-muted-foreground focus:outline-none"
      />
      <Button
        type="button"
        variant={caseSensitive ? 'secondary' : 'ghost'}
        size="icon-xs"
        aria-label={t('term.findCaseSensitive')}
        aria-pressed={caseSensitive}
        onClick={onToggleCaseSensitive}
        className="h-5 w-5 shrink-0 font-mono text-2xs @max-[220px]:hidden"
      >
        Aa
      </Button>
      <Button
        type="button"
        variant={regex ? 'secondary' : 'ghost'}
        size="icon-xs"
        aria-label={t('term.findRegex')}
        aria-pressed={regex}
        onClick={onToggleRegex}
        className="h-5 w-5 shrink-0 font-mono text-2xs @max-[240px]:hidden"
      >
        .*
      </Button>
      <span
        aria-live="polite"
        data-testid="terminal-search-count"
        className={cn(
          'shrink-0 px-0.5 font-mono text-2xs tabular-nums',
          hasQuery && resultCount === 0
            ? 'text-destructive'
            : 'text-muted-foreground',
        )}
      >
        {counterLabel}
      </span>
      <span aria-hidden="true" className="h-3.5 w-px shrink-0 bg-border" />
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
      <span aria-hidden="true" className="h-3.5 w-px shrink-0 bg-border" />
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
