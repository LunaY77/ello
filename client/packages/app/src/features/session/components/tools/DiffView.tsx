import { memo, useMemo, type CSSProperties } from 'react';

import { diffStats, hunkLines, type Hunk } from '../../model/diff';

import { cn } from '@/utils/cn';

/**
 * 统一 Diff 视图（三层语义 Token：行号栏 gutter + 整行底色 + 词级高亮）：
 * - `<table>` 采用 `min-w-full w-max`，超长行向右横向滚动时整行红/绿底色贯通铺满不断层；
 * - 左右双列行号栏 `sticky` 固定并铺设不透明 `bg-diff-*-gutter` / `bg-card`，避免代码滚动透底。
 */
export const DiffView = memo(function DiffView({
  path,
  hunks,
  compact = false,
}: {
  path: string;
  hunks: readonly Hunk[];
  /** 内嵌在 ChangedFilesCard 行内展开时隐藏重复的顶部文件路径条。 */
  compact?: boolean;
}) {
  const stats = useMemo(() => diffStats(hunks), [hunks]);
  const parsedHunks = useMemo(
    () => hunks.map((hunk) => ({ hunk, lines: hunkLines(hunk) })),
    [hunks],
  );
  const gutterCh = useMemo(() => {
    let maxLineNo = 0;
    for (const { lines } of parsedHunks) {
      for (const line of lines) {
        if (line.oldNo !== null && line.oldNo > maxLineNo) {
          maxLineNo = line.oldNo;
        }
        if (line.newNo !== null && line.newNo > maxLineNo) {
          maxLineNo = line.newNo;
        }
      }
    }
    return Math.max(3, String(maxLineNo).length);
  }, [parsedHunks]);
  const gutterWidth = `${gutterCh + 1}ch`;
  const gutterStyle = useMemo(
    () => ({ width: gutterWidth, minWidth: gutterWidth }),
    [gutterWidth],
  );
  const tableStyle = useMemo(
    () => ({ '--gutter-col-w': gutterWidth }) as CSSProperties,
    [gutterWidth],
  );
  return (
    <div
      data-testid="diff-view"
      data-gutter-ch={gutterCh}
      className={cn(
        'overflow-hidden bg-card',
        compact
          ? 'rounded-[6px] border border-border/80'
          : 'rounded-md border border-border',
      )}
    >
      {!compact && (
        <div className="flex items-center gap-2 border-b border-border/70 bg-muted px-2.5 py-1 font-mono text-xs">
          <span className="min-w-0 flex-1 truncate select-all">{path}</span>
          <DiffStats added={stats.added} removed={stats.removed} />
        </div>
      )}
      <div
        tabIndex={0}
        className="max-h-[calc(320rem/14)] overflow-auto bg-card focus-visible:outline-2 focus-visible:outline-ring"
      >
        <table
          style={tableStyle}
          className="w-max min-w-full border-collapse font-mono text-xs leading-[1.65]"
        >
          {parsedHunks.map(({ hunk, lines }, hunkIndex) => (
            <tbody key={hunkIndex}>
              <tr>
                <td
                  colSpan={3}
                  className="border-y border-border/60 bg-muted/65 px-2.5 py-1 font-mono text-2xs text-muted-foreground select-none"
                >
                  @@ -{hunk.old_start},{hunk.old_lines} +{hunk.new_start},
                  {hunk.new_lines} @@
                </td>
              </tr>
              {lines.map((line, index) => (
                <tr
                  key={index}
                  data-diff-line={line.kind}
                  className={cn(
                    line.kind === 'add' && 'bg-diff-add-bg',
                    line.kind === 'del' && 'bg-diff-del-bg',
                    line.kind === 'context' && 'bg-card',
                  )}
                >
                  <td
                    style={gutterStyle}
                    className={cn(
                      'sticky left-0 z-10 px-1.5 text-right align-top tabular-nums select-none',
                      line.kind === 'add' &&
                        'border-r border-diff-add-fg/20 bg-diff-add-gutter text-diff-add-fg shadow-[inset_2px_0_0_var(--diff-add-fg)]',
                      line.kind === 'del' &&
                        'border-r border-diff-del-fg/20 bg-diff-del-gutter text-diff-del-fg shadow-[inset_2px_0_0_var(--diff-del-fg)]',
                      line.kind === 'context' &&
                        'border-r border-border/60 bg-card text-muted-foreground',
                    )}
                  >
                    {line.oldNo ?? ''}
                  </td>
                  <td
                    style={gutterStyle}
                    className={cn(
                      'sticky left-[var(--gutter-col-w)] z-10 px-1.5 text-right align-top tabular-nums select-none',
                      line.kind === 'add' &&
                        'border-r border-diff-add-fg/20 bg-diff-add-gutter text-diff-add-fg',
                      line.kind === 'del' &&
                        'border-r border-diff-del-fg/20 bg-diff-del-gutter text-diff-del-fg',
                      line.kind === 'context' &&
                        'border-r border-border/60 bg-card text-muted-foreground',
                    )}
                  >
                    {line.newNo ?? ''}
                  </td>
                  <td
                    className={cn(
                      'w-full pr-4 pl-1.5 whitespace-pre',
                      line.kind === 'add' && 'bg-diff-add-bg text-foreground',
                      line.kind === 'del' && 'bg-diff-del-bg text-foreground',
                      line.kind === 'context' && 'bg-card text-foreground/90',
                    )}
                  >
                    <span
                      className={cn(
                        'inline-block w-[2ch] select-none',
                        line.kind === 'add' && 'font-medium text-diff-add-fg',
                        line.kind === 'del' && 'font-medium text-diff-del-fg',
                      )}
                    >
                      {line.kind === 'add'
                        ? '+'
                        : line.kind === 'del'
                          ? '-'
                          : ' '}
                    </span>
                    {line.segments.map((segment, part) => (
                      <span
                        key={part}
                        className={cn(
                          segment.changed &&
                            line.kind === 'add' &&
                            'rounded-[2px] bg-diff-add-word px-[1px]',
                          segment.changed &&
                            line.kind === 'del' &&
                            'rounded-[2px] bg-diff-del-word px-[1px]',
                        )}
                      >
                        {segment.text}
                      </span>
                    ))}
                  </td>
                </tr>
              ))}
            </tbody>
          ))}
        </table>
      </div>
    </div>
  );
});

export function DiffStats({
  added,
  removed,
}: {
  added: number;
  removed: number;
}) {
  return (
    <span className="shrink-0 font-mono text-xs tabular-nums">
      <span className="text-diff-add-fg">+{added}</span>{' '}
      <span className="text-diff-del-fg">−{removed}</span>
    </span>
  );
}
